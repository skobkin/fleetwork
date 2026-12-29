package hookclient

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"fleetwork/internal/hookproto"
)

const newVersion = "1.1.0"

// TestMain lets the test binary stand in for a client process.
func TestMain(m *testing.M) {
	switch os.Getenv("FW_TEST_HELPER") {
	case "":
		os.Exit(m.Run())
	case "hook":
		env := helperEnv()
		os.Exit(Run(context.Background(), "claude", os.Stdin, os.Stdout, env))
	case "update":
		if err := Update(context.Background(), os.Stdout, helperEnv()); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	case "background":
		BackgroundUpdate(context.Background(), helperEnv(), os.Args[3])
		os.Exit(0)
	}
	os.Exit(2)
}

func helperEnv() Env {
	env := Env{
		Getenv:     os.Getenv,
		Version:    "1.0.0",
		Releases:   os.Getenv("FW_TEST_RELEASES"),
		executable: os.Getenv("FW_TEST_EXE"),
	}
	if cert := os.Getenv("FW_TEST_CERT"); cert != "" {
		b, err := os.ReadFile(cert)
		if err != nil {
			panic(err)
		}
		pool := x509.NewCertPool()
		pool.AppendCertsFromPEM(b)
		env.client = &http.Client{Transport: &http.Transport{
			TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
		}}
	}

	return env
}

// helper starts the test binary as a client process of the environment e.
func (e *testEnv) helper(mode string, extra ...string) *exec.Cmd {
	cmd := exec.Command(os.Args[0])
	// The race detector would otherwise sleep a second before each exit.
	cmd.Env = append(os.Environ(), "FW_TEST_HELPER="+mode, "GORACE=atexit_sleep_ms=0")
	for k, v := range e.vars {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Env = append(cmd.Env, extra...)

	return cmd
}

// script is a stand-in for a client that reports a version.
func script(version string) string {
	return "#!/bin/sh\n[ \"$1\" = version ] && echo " + version + "\nexit 0\n"
}

func archive(t *testing.T, client string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	w := tar.NewWriter(gz)
	for _, f := range []struct {
		name, content string
		mode          int64
	}{{"LICENSE", "text\n", 0o644}, {"fleetwork-client", client, 0o755}} {
		if err := w.WriteHeader(&tar.Header{Name: f.name, Mode: f.mode, Size: int64(len(f.content))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(f.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(w.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}

	return b.Bytes()
}

func archiveName() string {
	return "fleetwork-client_" + newVersion + "_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz"
}

// releaseServer serves release files over TLS and records what was asked.
type releaseServer struct {
	*httptest.Server

	mu     sync.Mutex
	files  map[string][]byte
	paths  []string
	auth   []string
	handle func(w http.ResponseWriter, r *http.Request) bool // answers instead
}

func newReleaseServer(t *testing.T) *releaseServer {
	t.Helper()
	s := &releaseServer{files: map[string][]byte{}}
	s.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.paths = append(s.paths, r.URL.Path)
		s.auth = append(s.auth, r.Header.Get("Authorization"))
		b, ok := s.files[r.URL.Path]
		handle := s.handle
		s.mu.Unlock()
		if handle != nil && handle(w, r) {
			return
		}
		if !ok {
			w.WriteHeader(http.StatusNotFound)

			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(s.Close)

	return s
}

// publish adds the release of newVersion, whose client is the given script.
func (s *releaseServer) publish(t *testing.T, client string) {
	t.Helper()
	version, data := newVersion, archive(t, client)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files["/"+version+"/"+archiveName()] = data
	s.files["/"+version+"/checksums.txt"] = fmt.Appendf(nil, "%x  %s\n", sha256.Sum256(data), archiveName())
}

func (s *releaseServer) asked() []string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return slices.Clone(s.paths)
}

// updateSetup is a configured machine with an installed client and a release
// of the server's version.
type updateSetup struct {
	*testEnv

	release *releaseServer
	server  *httptest.Server
	bin     string // the installed client
}

func newUpdateSetup(t *testing.T) *updateSetup {
	t.Helper()
	s := &updateSetup{release: newReleaseServer(t), server: doctorServer(t, newVersion)}
	s.testEnv = newTestEnv(t, s.server.URL)
	s.bin = filepath.Join(s.home, "bin", "fleetwork-client")
	s.install(t, s.bin, "1.0.0")
	s.release.publish(t, script(newVersion))
	s.releases, s.executable, s.client = s.release.URL, s.bin, s.release.Client()

	return s
}

func (s *updateSetup) install(t *testing.T, path, version string) {
	t.Helper()
	write(t, path, script(version))
	if err := os.Chmod(path, 0o750); err != nil {
		t.Fatal(err)
	}
}

func (s *updateSetup) update() (string, error) {
	var out bytes.Buffer
	err := Update(context.Background(), &out, s.env())

	return out.String(), err
}

// files lists what lies beside the installed client.
func (s *updateSetup) files(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(s.bin))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}

	return names
}

func (s *updateSetup) expectClient(t *testing.T, version string) {
	t.Helper()
	b, err := os.ReadFile(s.bin)
	if err != nil || string(b) != script(version) {
		t.Errorf("installed client: %q %v, want version %s", b, err, version)
	}
	if got := s.files(t); !slices.Equal(got, []string{"fleetwork-client"}) {
		t.Errorf("files beside the client: %v", got)
	}
}

func (e *testEnv) statePath() string {
	return filepath.Join(e.home, "state", "fleetwork", "update.json")
}

// state is the saved attempt, or nil if there is none.
func (e *testEnv) state(t *testing.T) *attempt {
	t.Helper()
	b, err := os.ReadFile(e.statePath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var a attempt
	if err := json.Unmarshal(b, &a); err != nil {
		t.Fatalf("%q: %v", b, err)
	}

	return &a
}

// trigger is a configured machine whose hooks record the updates they start.
type trigger struct {
	*testEnv

	server  *fakeServer
	started []string
}

func newTrigger(t *testing.T, serverVersion string) *trigger {
	t.Helper()
	g := &trigger{server: newFakeServer(t)}
	g.testEnv = newTestEnv(t, g.server.URL)
	g.releases, g.executable = "https://releases.invalid", "/usr/bin/fleetwork-client"
	g.start = func(_, version string) error {
		g.started = append(g.started, version)

		return nil
	}
	g.serve(serverVersion)

	return g
}

func (g *trigger) serve(version string) {
	b, _ := json.Marshal(hookproto.Reply{ServerVersion: version})
	g.server.answer(http.StatusOK, string(b))
}

// hook runs one hook that is always sent, and reports whether it started an
// update.
func (g *trigger) hook(t *testing.T) bool {
	t.Helper()
	before := len(g.started)
	if out := g.run(t, "claude", false, payload(t, map[string]any{"hook_event_name": "Stop"})); out != "" {
		t.Errorf("output %q", out)
	}

	return len(g.started) > before
}

func TestUpdateStartsOnlyForANewerServer(t *testing.T) {
	for _, c := range []struct {
		client, server, want string
	}{
		{"v1.0.0", "1.1.0", "1.1.0"},
		{"1.0.0", "v1.1.0", "1.1.0"},
		{"1.9.0", "1.10.0", "1.10.0"},
		{"1.1.0", "1.1.0", ""},
		{"1.2.0", "1.1.0", ""},
		{"dev", "1.1.0", ""},
		{"1.0.0-rc1", "1.1.0", ""},
		{"1.0.0-dirty", "1.1.0", ""},
		{"1.0", "1.1.0", ""},
		{"1.0.0", "", ""},
		{"1.0.0", "dev", ""},
		{"1.0.0", "1.1", ""},
		{"1.0.0", "1.1.0-rc1", ""},
		{"1.0.0", "1.1.0/../..", ""},
		{"1.0.0", "1.1.0\n", ""},
		{"1.0.0", "99999999999999999999.0.0", ""},
	} {
		t.Run(c.client+" "+c.server, func(t *testing.T) {
			g := newTrigger(t, c.server)
			env := g.env()
			env.Version = c.client
			var out bytes.Buffer
			Run(context.Background(), "claude", bytes.NewReader(payload(t, map[string]any{"hook_event_name": "Stop"})), &out, env)
			if got := strings.Join(g.started, " "); got != c.want || out.Len() != 0 {
				t.Errorf("started %q, output %q, want %q", got, out.String(), c.want)
			}
			if (g.state(t) != nil) != (c.want != "") {
				t.Errorf("state %+v", g.state(t))
			}
		})
	}
}

func TestUpdateDoesNotStart(t *testing.T) {
	for name, change := range map[string]func(*testing.T, *trigger){
		"switched off": func(t *testing.T, g *trigger) {
			if err := SetAutoUpdate(g.env(), false); err != nil {
				t.Fatal(err)
			}
		},
		"no release host": func(_ *testing.T, g *trigger) { g.releases = "" },
		"state cannot be written": func(t *testing.T, g *trigger) {
			write(t, filepath.Join(g.home, "state", "fleetwork"), "a file")
		},
		"no state directory": func(_ *testing.T, g *trigger) {
			delete(g.vars, "XDG_STATE_HOME")
			g.vars["HOME"] = "relative"
		},
		"server fails": func(_ *testing.T, g *trigger) {
			g.server.answer(http.StatusInternalServerError, `{"server_version":"1.1.0"}`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			g := newTrigger(t, newVersion)
			change(t, g)
			if g.hook(t) {
				t.Error("an update started")
			}
		})
	}
}

// The record is written before the start, so a killed update leaves a reason.
func TestUpdateRecordsTheAttemptFirst(t *testing.T) {
	g := newTrigger(t, newVersion)
	var seen *attempt
	g.start = func(exe, version string) error {
		seen = g.state(t)
		if exe != "/usr/bin/fleetwork-client" || version != newVersion {
			t.Errorf("start %q %q", exe, version)
		}

		return nil
	}
	g.run(t, "claude", false, payload(t, map[string]any{"hook_event_name": "Stop"}))
	want := attempt{Time: g.env().Now(), Version: newVersion, Failures: 1, Error: "did not finish"}
	if seen == nil || !seen.Time.Equal(want.Time) || seen.Version != want.Version ||
		seen.Failures != 1 || seen.Error != want.Error {
		t.Errorf("state %+v", seen)
	}

	g.advance(2 * time.Hour)
	g.start = func(string, string) error { return errors.New("SECRET-CONTENT") }
	g.run(t, "claude", false, payload(t, map[string]any{"hook_event_name": "Stop"}))
	if a := g.state(t); a.Error != "the update could not be started" || a.Failures != 2 {
		t.Errorf("state %+v", a)
	}
}

func TestUpdateWaitsBetweenAttempts(t *testing.T) {
	g := newTrigger(t, newVersion)
	step := func(after time.Duration, want bool) {
		t.Helper()
		g.advance(after)
		if got := g.hook(t); got != want {
			t.Errorf("after %v: started %v, state %+v", after, got, g.state(t))
		}
	}
	step(0, true)
	step(0, false)
	step(59*time.Minute, false)
	g.serve("1.2.0") // another version waits too
	step(0, false)
	step(time.Minute, true)
	step(time.Hour, true) // the third
	step(time.Hour, false)
	step(22*time.Hour+59*time.Minute, false)
	step(time.Minute, true)
	// A success clears the file, and with it the wait.
	clearAttempt(g.env())
	step(0, true)
}

func TestUpdateIgnoresABrokenRecord(t *testing.T) {
	for name, content := range map[string]string{
		"empty":   "",
		"garbage": "{",
		"future":  `{"time":"2027-01-01T00:00:00Z","version":"1.1.0","failures":9,"error":"x"}`,
	} {
		t.Run(name, func(t *testing.T) {
			g := newTrigger(t, newVersion)
			write(t, g.statePath(), content)
			if !g.hook(t) {
				t.Error("no update started")
			}
			if a := g.state(t); a.Failures != 1 {
				t.Errorf("state %+v", a)
			}
		})
	}
}

func TestUpdateByHand(t *testing.T) {
	s := newUpdateSetup(t)
	write(t, s.statePath(), `{"time":"2026-12-29T11:59:00Z","version":"1.1.0","failures":5,"error":"x"}`)
	// Neither the wait nor the switch holds back an update by hand.
	if err := SetAutoUpdate(s.env(), false); err != nil {
		t.Fatal(err)
	}
	out, err := s.update()
	if err != nil || !strings.Contains(out, "updated") || !strings.Contains(out, newVersion) {
		t.Fatalf("%q %v", out, err)
	}
	s.expectClient(t, newVersion)
	if info, err := os.Stat(s.bin); err != nil || info.Mode().Perm() != 0o750 {
		t.Errorf("mode %v %v", info.Mode(), err)
	}
	if a := s.state(t); a != nil {
		t.Errorf("state %+v", a)
	}
	want := []string{"/1.1.0/" + archiveName(), "/1.1.0/checksums.txt"}
	if got := s.release.asked(); !slices.Equal(got, want) {
		t.Errorf("asked %v", got)
	}
	for _, auth := range s.release.auth {
		if auth != "" {
			t.Error("the release host got an Authorization header")
		}
	}
	if strings.Contains(out, "SECRETKEY") {
		t.Error("the key is in the output")
	}

	// The installed file is new, whatever the running one says.
	out, err = s.update()
	if err != nil || !strings.Contains(out, "installed client is not older") || len(s.release.asked()) != 2 {
		t.Errorf("again: %q %v %v", out, err, s.release.asked())
	}
}

// A release host may send the download elsewhere.
func TestUpdateFollowsRedirects(t *testing.T) {
	s := newUpdateSetup(t)
	s.release.handle = func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasPrefix(r.URL.Path, "/moved") {
			return false
		}
		http.Redirect(w, r, "/moved"+r.URL.Path, http.StatusFound)

		return true
	}
	for _, path := range []string{"/1.1.0/" + archiveName(), "/1.1.0/checksums.txt"} {
		s.release.files["/moved"+path] = s.release.files[path]
	}
	if out, err := s.update(); err != nil {
		t.Fatalf("%q %v", out, err)
	}
	s.expectClient(t, newVersion)
}

func TestUpdateRequestsNothingWithoutANewerServer(t *testing.T) {
	for name, c := range map[string]struct {
		client, server, want string
		fails                bool
	}{
		"same":          {client: "1.1.0", server: "1.1.0", want: "not older"},
		"newer client":  {client: "1.2.0", server: "1.1.0", want: "not older"},
		"dev client":    {client: "dev", server: "1.1.0", want: "cannot compare"},
		"dev server":    {client: "1.0.0", server: "dev", want: "cannot compare"},
		"suffix":        {client: "1.0.0-rc1", server: "1.1.0", want: "cannot compare"},
		"no version":    {client: "1.0.0", server: "", want: "cannot compare"},
		"installed new": {client: "1.0.0", server: "1.1.0", want: "installed client is not older"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newUpdateSetup(t)
			installed := c.client
			if name == "installed new" {
				installed = "1.1.0"
			}
			s.install(t, s.bin, installed)
			cfg, _ := LoadConfig(s.env())
			cfg.URL = doctorServer(t, c.server).URL
			if err := SaveConfig(s.env(), cfg); err != nil {
				t.Fatal(err)
			}
			env := s.env()
			env.Version = c.client
			var out bytes.Buffer
			err := Update(context.Background(), &out, env)
			if err != nil || !strings.Contains(out.String(), c.want) {
				t.Errorf("%q %v", out.String(), err)
			}
			if len(s.release.asked()) != 0 {
				t.Errorf("asked %v", s.release.asked())
			}
			s.expectClient(t, installed)
		})
	}
}

func TestUpdateWithoutTheServer(t *testing.T) {
	for name, c := range map[string]struct {
		cfg  Config
		want string
	}{
		"down":      {Config{URL: deadURL(t), Key: testKey}, "cannot ask the server"},
		"wrong key": {Config{Key: "fw_wrong"}, "rejected the key"},
		"none":      {Config{}, "configure"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newUpdateSetup(t)
			if c.cfg.URL == "" {
				c.cfg.URL = s.server.URL
			}
			if c.cfg.Key == "" {
				_ = os.Remove(ConfigPath(s.env()))
			} else if err := SaveConfig(s.env(), c.cfg); err != nil {
				t.Fatal(err)
			}
			_, err := s.update()
			if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "SECRETKEY") {
				t.Errorf("%v", err)
			}
			if len(s.release.asked()) != 0 {
				t.Errorf("asked %v", s.release.asked())
			}
		})
	}
}

// deny makes the client's directory read-only for the test.
func deny(t *testing.T, dir string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
}

func TestUpdateFailuresKeepTheClient(t *testing.T) {
	archivePath, sums := "/1.1.0/"+archiveName(), "/1.1.0/checksums.txt"
	botPage := func(status int) func(*testing.T, *updateSetup) {
		return func(_ *testing.T, s *updateSetup) {
			s.release.handle = func(w http.ResponseWriter, _ *http.Request) bool {
				w.WriteHeader(status)
				_, _ = io.WriteString(w, "<html>SECRET-CONTENT prove you are human</html>")

				return true
			}
		}
	}
	for name, c := range map[string]struct {
		breakIt func(*testing.T, *updateSetup)
		want    string
		offline bool // nothing may be asked
	}{
		"wrong checksum": {want: "does not match its checksum", breakIt: func(_ *testing.T, s *updateSetup) {
			s.release.files[sums] = []byte(strings.Repeat("0", 64) + "  " + archiveName() + "\n")
		}},
		"missing checksum": {want: "no checksum", breakIt: func(_ *testing.T, s *updateSetup) {
			s.release.files[sums] = []byte("")
		}},
		"missing checksums file": {want: "was not found (HTTP 404)", breakIt: func(_ *testing.T, s *updateSetup) {
			delete(s.release.files, sums)
		}},
		"missing release": {want: "was not found (HTTP 404)", breakIt: func(_ *testing.T, s *updateSetup) {
			clear(s.release.files)
		}},
		"missing archive": {want: "was not found (HTTP 404)", breakIt: func(_ *testing.T, s *updateSetup) {
			delete(s.release.files, archivePath)
		}},
		"bot check page": {want: "no checksum", breakIt: botPage(http.StatusOK)},
		"refused":        {want: "refused (HTTP 403)", breakIt: botPage(http.StatusForbidden)},
		"redirect to http": {want: "insecure address", breakIt: func(_ *testing.T, s *updateSetup) {
			s.release.handle = func(w http.ResponseWriter, r *http.Request) bool {
				http.Redirect(w, r, "http://127.0.0.1:1/SECRET-CONTENT", http.StatusFound)

				return true
			}
		}},
		"no connection": {want: "no connection", offline: true, breakIt: func(t *testing.T, s *updateSetup) {
			s.releases = "https://" + strings.TrimPrefix(deadURL(t), "http://")
		}},
		"unknown certificate": {want: "certificate", offline: true, breakIt: func(_ *testing.T, s *updateSetup) {
			s.client = &http.Client{}
		}},
		"no release host": {want: "no release address", offline: true, breakIt: func(_ *testing.T, s *updateSetup) {
			s.releases = ""
		}},
		"read-only directory": {want: "not writable", offline: true, breakIt: func(t *testing.T, s *updateSetup) {
			deny(t, filepath.Dir(s.bin))
		}},
		"new client does not start": {want: "did not report", breakIt: func(t *testing.T, s *updateSetup) {
			s.release.publish(t, "#!/does/not/exist\n")
		}},
		"new client fails": {want: "did not report", breakIt: func(t *testing.T, s *updateSetup) {
			s.release.publish(t, "#!/bin/sh\necho SECRET-CONTENT >&2\nexit 1\n")
		}},
		"new client has another version": {want: "did not report", breakIt: func(t *testing.T, s *updateSetup) {
			s.release.publish(t, script("SECRET-CONTENT"))
		}},
		"archive without a client": {want: "no usable client", breakIt: func(t *testing.T, s *updateSetup) {
			var b bytes.Buffer
			gz := gzip.NewWriter(&b)
			_ = errors.Join(tar.NewWriter(gz).Close(), gz.Close())
			s.release.files[archivePath] = b.Bytes()
			s.release.files[sums] = fmt.Appendf(nil, "%x  %s\n", sha256.Sum256(b.Bytes()), archiveName())
		}},
		"installed client is broken": {want: "installed client", offline: true,
			breakIt: func(t *testing.T, s *updateSetup) { write(t, s.bin, "#!/does/not/exist\n") }},
	} {
		t.Run(name, func(t *testing.T) {
			s := newUpdateSetup(t)
			c.breakIt(t, s)
			before, err := os.ReadFile(s.bin)
			if err != nil {
				t.Fatal(err)
			}
			check := func(how string, failures int) {
				t.Helper()
				after, err := os.ReadFile(s.bin)
				if err != nil || !bytes.Equal(before, after) {
					t.Errorf("%s: the client changed: %q %v", how, after, err)
				}
				if got := s.files(t); !slices.Equal(got, []string{"fleetwork-client"}) {
					t.Errorf("%s: files %v", how, got)
				}
				a := s.state(t)
				if a == nil || !strings.Contains(a.Error, c.want) || a.Failures != failures || a.Version != newVersion {
					t.Errorf("%s: state %+v", how, a)

					return
				}
				b, _ := os.ReadFile(s.statePath())
				if strings.Contains(string(b), "SECRET") {
					t.Errorf("%s: the state has foreign text: %s", how, b)
				}
			}
			_, err = s.update()
			if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "SECRET") {
				t.Errorf("by hand: %v", err)
			}
			check("by hand", 1)
			// In the background the record is already there.
			BackgroundUpdate(context.Background(), s.env(), newVersion)
			check("in the background", 1)
			if c.offline && len(s.release.asked()) != 0 {
				t.Errorf("asked %v", s.release.asked())
			}
		})
	}
}

func TestBackgroundUpdate(t *testing.T) {
	s := newUpdateSetup(t)
	write(t, s.statePath(), `{"time":"2026-12-29T11:59:00Z","version":"1.1.0","failures":2,"error":"did not finish"}`)
	for _, version := range []string{"", "dev", "1.1.0-rc1", "../1.1.0"} {
		BackgroundUpdate(context.Background(), s.env(), version)
	}
	if len(s.release.asked()) != 0 || s.state(t).Failures != 2 {
		t.Fatalf("asked %v, state %+v", s.release.asked(), s.state(t))
	}
	BackgroundUpdate(context.Background(), s.env(), newVersion)
	s.expectClient(t, newVersion)
	if a := s.state(t); a != nil {
		t.Errorf("state %+v", a)
	}
	// A hook of the old client may still record an attempt afterwards.
	write(t, s.statePath(), `{"time":"2026-12-29T11:59:00Z","version":"1.1.0","failures":1,"error":"did not finish"}`)
	BackgroundUpdate(context.Background(), s.env(), newVersion)
	if a := s.state(t); a != nil {
		t.Errorf("state %+v", a)
	}
}

// What a kill at each step leaves behind.
func TestUpdateAfterAnInterruptedRun(t *testing.T) {
	for name, left := range map[string][]string{
		"downloading": {".fleetwork-client.next.go4updates.download123"},
		"staging":     {".fleetwork-client.next.go4updates.download123", ".fleetwork-client.next.go4updates.new456"},
		"testing":     {".fleetwork-client.next"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newUpdateSetup(t)
			dir := filepath.Dir(s.bin)
			for _, f := range left {
				write(t, filepath.Join(dir, f), "half")
			}
			// Not the update's own, so not its to delete.
			write(t, filepath.Join(dir, "fleetwork-client.go4updates.old"), "old")
			write(t, s.statePath(), `{"time":"2026-12-29T10:00:00Z","version":"1.1.0","failures":1,"error":"did not finish"}`)
			if out, err := s.update(); err != nil {
				t.Fatalf("%q %v", out, err)
			}
			want := []string{"fleetwork-client", "fleetwork-client.go4updates.old"}
			if got := s.files(t); !slices.Equal(got, want) {
				t.Errorf("files %v", got)
			}
			if b, _ := os.ReadFile(s.bin); string(b) != script(newVersion) || s.state(t) != nil {
				t.Errorf("client %q, state %+v", b, s.state(t))
			}
		})
	}
}

func TestUpdateSurvivesAKill(t *testing.T) {
	s := newUpdateSetup(t)
	reached := make(chan struct{})
	var once sync.Once
	// The archive is downloaded, and its checksum never comes.
	s.release.handle = func(_ http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "checksums.txt") {
			return false
		}
		once.Do(func() { close(reached) })
		<-r.Context().Done()

		return true
	}
	cmd := s.helper("update", append(s.releaseEnv(t), "FW_TEST_EXE="+s.bin)...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- cmd.Wait() }()
	select {
	case <-reached:
	case err := <-ended:
		t.Fatalf("ended early: %v %s", err, out.String())
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("the download never came")
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-ended
	if b, err := os.ReadFile(s.bin); err != nil || string(b) != script("1.0.0") {
		t.Fatalf("client %q %v", b, err)
	}
	if len(s.files(t)) < 2 {
		t.Errorf("the kill left nothing to clean: %v", s.files(t))
	}

	s.release.mu.Lock()
	s.release.handle = nil
	s.release.mu.Unlock()
	if out, err := s.update(); err != nil {
		t.Fatalf("%q %v", out, err)
	}
	s.expectClient(t, newVersion)
}

func TestUpdateWhileAnotherRuns(t *testing.T) {
	s := newUpdateSetup(t)
	dir, err := os.Open(filepath.Dir(s.bin))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	out, err := s.update()
	if err != nil || !strings.Contains(out, "another update") {
		t.Errorf("%q %v", out, err)
	}
	BackgroundUpdate(context.Background(), s.env(), newVersion)
	if len(s.release.asked()) != 0 || s.state(t) != nil {
		t.Errorf("asked %v, state %+v", s.release.asked(), s.state(t))
	}
	s.expectClient(t, "1.0.0")
}

func TestParallelHooksInstallOnce(t *testing.T) {
	s := newUpdateSetup(t)
	events := newFakeServer(t)
	events.answer(http.StatusOK, `{"server_version":"1.1.0"}`)
	if err := SaveConfig(s.env(), Config{URL: events.URL, Key: testKey}); err != nil {
		t.Fatal(err)
	}
	var updates sync.WaitGroup
	s.start = func(_, version string) error {
		env := s.env()
		updates.Go(func() { BackgroundUpdate(context.Background(), env, version) })

		return nil
	}
	stop := payload(t, map[string]any{"hook_event_name": "Stop"})
	var hooks sync.WaitGroup
	for range 20 {
		hooks.Go(func() {
			var out bytes.Buffer
			Run(context.Background(), "claude", bytes.NewReader(stop), &out, s.env())
			if out.Len() != 0 {
				t.Errorf("output %q", out.String())
			}
		})
	}
	hooks.Wait()
	updates.Wait()
	s.expectClient(t, newVersion)
	if a := s.state(t); a != nil {
		t.Errorf("state %+v", a)
	}
	if got := s.release.asked(); len(got) != 2 {
		t.Errorf("asked %v", got)
	}
}

func TestUpdateThroughASymlink(t *testing.T) {
	s := newUpdateSetup(t)
	link := filepath.Join(t.TempDir(), "fleetwork-client")
	if err := os.Symlink(s.bin, link); err != nil {
		t.Fatal(err)
	}
	s.executable = link
	if out, err := s.update(); err != nil {
		t.Fatalf("%q %v", out, err)
	}
	s.expectClient(t, newVersion)
	if info, err := os.Lstat(link); err != nil || info.Mode()&fs.ModeSymlink == 0 {
		t.Errorf("the link is gone: %v %v", info, err)
	}
}

func TestUpdateKeepsTheOwner(t *testing.T) {
	uid, gid := os.Geteuid(), 12345
	if uid == 0 {
		uid = 12345
	} else {
		groups, err := os.Getgroups()
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(groups, func(g int) bool { return g != os.Getegid() })
		if i < 0 {
			t.Skip("needs root or a second group")
		}
		gid = groups[i]
	}
	s := newUpdateSetup(t)
	if err := os.Chown(s.bin, uid, gid); err != nil {
		t.Skip(err)
	}
	if err := os.Chmod(s.bin, 0o770); err != nil { //nolint:gosec // A client that its group may replace.
		t.Fatal(err)
	}
	if out, err := s.update(); err != nil {
		t.Fatalf("%q %v", out, err)
	}
	s.expectClient(t, newVersion)
	info, err := os.Stat(s.bin)
	if err != nil {
		t.Fatal(err)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != uid || int(st.Gid) != gid || info.Mode().Perm() != 0o770 {
		t.Errorf("owner and mode: %+v, want %d:%d 0770", info.Sys(), uid, gid)
	}
}

func TestLosesAccess(t *testing.T) {
	for _, c := range []struct {
		mode               fs.FileMode
		owner, group, want bool
	}{
		{0o755, true, true, false},
		{0o700, true, false, true},
		{0o700, false, true, false},
		{0o750, false, true, true},
		{0o711, true, false, true},
		{0o775, true, true, false},
	} {
		if got := losesAccess(c.mode, c.owner, c.group); got != c.want {
			t.Errorf("%o %v %v: %v", c.mode, c.owner, c.group, got)
		}
	}
}

// The harness reads the hook's output to its end, which the update must not
// hold open.
func TestHookEndsWhileTheUpdateRuns(t *testing.T) {
	events := newFakeServer(t)
	events.answer(http.StatusOK, `{"server_version":"1.1.0","context":"hello"}`)
	e := newTestEnv(t, events.URL)
	dir := t.TempDir()
	client := filepath.Join(dir, "client")
	write(t, client, `#!/bin/sh
d=`+dir+`
echo "$@" > $d/args
[ -e /proc/$$/fd/0 ] && readlink /proc/$$/fd/0 > $d/stdin
pwd > $d/cwd
[ -r /proc/$$/stat ] && cat /proc/$$/stat > $d/stat
echo $$ > $d/pid
: > $d/started
i=0
while [ ! -e $d/release ] && [ $i -lt 600 ]; do sleep 0.05; i=$((i+1)); done
: > $d/finished
`)
	if err := os.Chmod(client, 0o700); err != nil {
		t.Fatal(err)
	}
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))

		return err == nil
	}
	t.Cleanup(func() {
		write(t, filepath.Join(dir, "release"), "")
		if exists("started") {
			await(t, "finished", func() bool { return exists("finished") })
		}
	})

	cmd := e.helper("hook", "FW_TEST_EXE="+client, "FW_TEST_RELEASES=https://releases.invalid")
	cmd.Stdin = bytes.NewReader(payload(t, map[string]any{"hook_event_name": "SessionStart"}))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	// A harness may hand the hook a pipe of its own, without close-on-exec.
	extra, extraEnd, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = extra.Close() }()
	cmd.ExtraFiles = []*os.File{extraEnd}
	err = cmd.Start()
	_ = extraEnd.Close()
	if err != nil {
		t.Fatal(err)
	}
	read := make(chan string, 1)
	go func() {
		out, _ := io.ReadAll(stdout)
		errOut, _ := io.ReadAll(stderr)
		_, _ = io.ReadAll(extra)
		read <- string(out) + "|" + string(errOut)
	}()
	select {
	case got := <-read:
		if !strings.Contains(got, `"additionalContext":"hello"`) || !strings.HasSuffix(got, "|") {
			t.Errorf("output %q", got)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the hook's output stayed open")
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	await(t, "the update to start", func() bool { return exists("started") })
	if exists("finished") {
		t.Error("the update did not outlive the hook's output")
	}
	text := func(name string) string {
		b, _ := os.ReadFile(filepath.Join(dir, name))

		return strings.TrimSpace(string(b))
	}
	if text("args") != "update --background 1.1.0" || text("cwd") != "/" {
		t.Errorf("args %q in %q", text("args"), text("cwd"))
	}
	if runtime.GOOS == "linux" && text("stdin") != os.DevNull {
		t.Errorf("the update reads from %q", text("stdin"))
	}
	// The fields after the command's name: state, parent, group, session.
	if _, rest, ok := strings.Cut(text("stat"), ") "); ok {
		pid, _ := strconv.Atoi(text("pid"))
		if f := strings.Fields(rest); len(f) < 4 || f[3] != strconv.Itoa(pid) {
			t.Errorf("not in a session of its own: pid %d, %v", pid, f)
		}
	}
}

// releaseEnv is what a helper process needs to download from the release server.
func (s *updateSetup) releaseEnv(t *testing.T) []string {
	t.Helper()
	cert := filepath.Join(s.home, "cert.pem")
	write(t, cert, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.release.Certificate().Raw})))

	return []string{"FW_TEST_RELEASES=" + s.release.URL, "FW_TEST_CERT=" + cert}
}

// The client can be replaced by hand or by a build while the release is
// downloaded.
func TestUpdateChecksAgainBeforeReplacing(t *testing.T) {
	for name, c := range map[string]struct {
		content, want string
		cleared       bool
	}{
		"newer":    {script("1.2.0"), "installed client is not older", true},
		"the same": {script(newVersion), "installed client is not older", true},
		"a build":  {script("dev"), "cannot compare", true},
		"broken":   {"#!/does/not/exist\n", "did not report its version", false},
	} {
		t.Run(name, func(t *testing.T) {
			for _, background := range []bool{false, true} {
				s := newUpdateSetup(t)
				s.release.handle = func(_ http.ResponseWriter, r *http.Request) bool {
					if strings.HasSuffix(r.URL.Path, "checksums.txt") {
						if err := os.WriteFile(s.bin, []byte(c.content), 0o750); err != nil {
							t.Error(err)
						}
					}

					return false
				}
				var got string
				if background {
					write(t, s.statePath(), `{"time":"2026-12-29T11:59:00Z","version":"1.1.0","failures":1,"error":"did not finish"}`)
					BackgroundUpdate(context.Background(), s.env(), newVersion)
					switch a := s.state(t); {
					case c.cleared && a != nil, !c.cleared && (a == nil || !strings.Contains(a.Error, c.want)):
						t.Errorf("in the background: state %+v", a)
					}
				} else {
					out, err := s.update()
					got = out
					if err != nil {
						got += err.Error()
					}
					if !strings.Contains(got, c.want) || (err == nil) != c.cleared {
						t.Errorf("by hand: %q %v", out, err)
					}
				}
				if b, err := os.ReadFile(s.bin); err != nil || string(b) != c.content {
					t.Errorf("background %v: the client was overwritten: %q %v", background, b, err)
				}
				if files := s.files(t); !slices.Equal(files, []string{"fleetwork-client"}) {
					t.Errorf("background %v: files %v", background, files)
				}
			}
		})
	}
}

func TestUpdateKeepsAnInstalledClientThatNeedsNone(t *testing.T) {
	for _, installed := range []string{"1.2.0", "dev"} {
		t.Run(installed, func(t *testing.T) {
			s := newUpdateSetup(t)
			s.install(t, s.bin, installed)
			write(t, s.statePath(), `{"time":"2026-12-29T11:59:00Z","version":"1.1.0","failures":1,"error":"did not finish"}`)
			BackgroundUpdate(context.Background(), s.env(), newVersion)
			if a := s.state(t); a != nil {
				t.Errorf("state %+v", a)
			}
			if out, err := s.update(); err != nil {
				t.Errorf("%q %v", out, err)
			}
			if len(s.release.asked()) != 0 {
				t.Errorf("asked %v", s.release.asked())
			}
			s.expectClient(t, installed)
		})
	}
}

func TestUpdateGivesUpOnAHangingClient(t *testing.T) {
	const hangs = "#!/bin/sh\nexec sleep 60\n"
	for name, c := range map[string]struct {
		breakIt func(*testing.T, *updateSetup)
		limit   time.Duration
		want    string
	}{
		"installed": {limit: 100 * time.Millisecond, want: "installed client did not report",
			breakIt: func(t *testing.T, s *updateSetup) { write(t, s.bin, hangs) }},
		// The installed client has to answer within the limit here.
		"downloaded": {limit: 2 * time.Second, want: "downloaded client did not report",
			breakIt: func(t *testing.T, s *updateSetup) { s.release.publish(t, hangs) }},
	} {
		t.Run(name, func(t *testing.T) {
			s := newUpdateSetup(t)
			c.breakIt(t, s)
			s.versionTimeout = c.limit
			before, _ := os.ReadFile(s.bin)
			start := time.Now()
			_, err := s.update()
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%v", err)
			}
			if took := time.Since(start); took >= versionTimeout {
				t.Errorf("took %v", took)
			}
			if after, _ := os.ReadFile(s.bin); !bytes.Equal(before, after) {
				t.Errorf("the client changed: %q", after)
			}
			if files := s.files(t); !slices.Equal(files, []string{"fleetwork-client"}) {
				t.Errorf("files %v", files)
			}
		})
	}
}

// The lock is taken on the opened directory, which needs to be readable.
func TestUpdateWithoutALock(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads anything")
	}
	s := newUpdateSetup(t)
	dir := filepath.Dir(s.bin)
	if err := os.Chmod(dir, 0o300); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	_, err := s.update()
	if err == nil || !strings.Contains(err.Error(), "cannot be locked") {
		t.Errorf("%v", err)
	}
	if a := s.state(t); a == nil || !strings.Contains(a.Error, "cannot be locked") {
		t.Errorf("state %+v", a)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if len(s.release.asked()) != 0 {
		t.Errorf("asked %v", s.release.asked())
	}
	s.expectClient(t, "1.0.0")
}

// copyTestBinary installs the test binary at path.
func copyTestBinary(t *testing.T, path string) {
	t.Helper()
	self, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, self, 0o700); err != nil {
		t.Fatal(err)
	}
}

// await waits for what another process does.
func await(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("still waiting for %s", what)
		}
	}
}

// Another update may replace a hook's file while it runs. It must still find
// the client, which is then the new one.
func TestHookWhoseFileWasReplaced(t *testing.T) {
	events := newFakeServer(t)
	events.answer(http.StatusOK, `{"server_version":"1.1.0"}`)
	e := newTestEnv(t, events.URL)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin, args := filepath.Join(dir, "fleetwork-client"), filepath.Join(dir, "args")

	var cmd *exec.Cmd
	var stdin io.WriteCloser
	var out bytes.Buffer
	// Another test's fork can still hold the file open for writing.
	await(t, "the hook to start", func() bool {
		copyTestBinary(t, bin)
		cmd = e.helper("hook", "FW_TEST_RELEASES=https://releases.invalid")
		cmd.Path, cmd.Args[0] = bin, bin
		cmd.Stdout, cmd.Stderr = &out, &out
		if stdin, err = cmd.StdinPipe(); err != nil {
			t.Fatal(err)
		}
		if err = cmd.Start(); err != nil && !errors.Is(err, syscall.ETXTBSY) {
			t.Fatal(err)
		}

		return err == nil
	})
	// The hook waits for its input while the file is replaced.
	write(t, bin+".new", "#!/bin/sh\necho \"$@\" > "+args+".part\nmv "+args+".part "+args+"\n")
	if err := errors.Join(os.Chmod(bin+".new", 0o700), os.Rename(bin+".new", bin)); err != nil {
		t.Fatal(err)
	}
	_, err = stdin.Write(payload(t, map[string]any{"hook_event_name": "Stop"}))
	if err := errors.Join(err, stdin.Close(), cmd.Wait()); err != nil || out.Len() != 0 {
		t.Fatalf("%v %q", err, out.String())
	}
	var got []byte
	await(t, "the new client to be started", func() bool {
		got, err = os.ReadFile(args)

		return err == nil
	})
	if string(got) != "update --background 1.1.0\n" {
		t.Errorf("args %q", got)
	}
}

// inProcessList reports whether any process has text in its command line.
func inProcessList(text string) bool {
	files, _ := filepath.Glob("/proc/[0-9]*/cmdline")

	return slices.ContainsFunc(files, func(f string) bool {
		b, err := os.ReadFile(f)

		return err == nil && bytes.Contains(b, []byte(text))
	})
}

func TestParallelHookProcessesInstallOnce(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc to see the updates end")
	}
	s := newUpdateSetup(t)
	events := newFakeServer(t)
	events.answer(http.StatusOK, `{"server_version":"1.1.0"}`)
	if err := SaveConfig(s.env(), Config{URL: events.URL, Key: testKey}); err != nil {
		t.Fatal(err)
	}
	// A client of either version whose background update is the test binary.
	// The last argument marks the process as this test's.
	client := func(version string) string {
		return "#!/bin/sh\n[ \"$1\" = version ] && { echo " + version + "; exit; }\n" +
			"FW_TEST_HELPER=background FW_TEST_EXE=" + s.bin + " exec " + os.Args[0] + " \"$@\" " + s.home + "\n"
	}
	write(t, s.bin, client("1.0.0"))
	s.release.publish(t, client(newVersion))
	env := append(s.releaseEnv(t), "FW_TEST_EXE="+s.bin)
	stop := payload(t, map[string]any{"hook_event_name": "Stop"})
	var hooks sync.WaitGroup
	for range 20 {
		hooks.Go(func() {
			cmd := s.helper("hook", env...)
			cmd.Stdin = bytes.NewReader(stop)
			if out, err := cmd.CombinedOutput(); err != nil || len(out) != 0 {
				t.Errorf("%v %q", err, out)
			}
		})
	}
	hooks.Wait()
	// Each update was started before its hook ended.
	await(t, "the updates to end", func() bool { return !inProcessList(s.home) })
	if b, err := os.ReadFile(s.bin); err != nil || string(b) != client(newVersion) {
		t.Errorf("client %q %v", b, err)
	}
	if files := s.files(t); !slices.Equal(files, []string{"fleetwork-client"}) {
		t.Errorf("files %v", files)
	}
	if a := s.state(t); a != nil {
		t.Errorf("state %+v", a)
	}
	if got := s.release.asked(); len(got) != 2 {
		t.Errorf("asked %v", got)
	}
}
