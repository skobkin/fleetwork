package hookclient

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	updates "github.com/skobkin/go4updates"
	"github.com/skobkin/go4updates/selfupdate"
)

const (
	updateTimeout  = 5 * time.Minute
	versionTimeout = 5 * time.Second

	// An update is tried again after a while, and after a longer one if it
	// keeps failing.
	retryAfter    = time.Hour
	backOffAfter  = 24 * time.Hour
	backOffAtFail = 3

	// Where a download is tried before it takes the client's place.
	stagedName = ".fleetwork-client.next"

	groupWrite fs.FileMode = 0o020
)

// The reasons that stay when an update says nothing itself.
const (
	unfinished = "did not finish"
	notStarted = "the update could not be started"
)

// failure is a reason of ours, safe to save and to print.
type failure string

func (f failure) Error() string { return string(f) }

const (
	errOwnPath   failure = "the client's own file was not found"
	errLock      failure = "the client's directory cannot be locked"
	errInstalled failure = "the installed client did not report its version"
	errWritable  failure = "the client's directory is not writable"
	errNoRelease failure = "this build has no release address"
	errOwner     failure = "the client belongs to another user or group, who could no longer run it"
	errNewClient failure = "the downloaded client did not report the new version"
	errReplace   failure = "the client could not be replaced"
)

// These end an update without it having failed.
var (
	errBusy         = errors.New("another update is running")
	errCurrent      = errors.New("the installed client is not older than the server; nothing to do")
	errIncomparable = errors.New("cannot compare the installed client's version with the server's")
)

// Only release builds update. semver cuts suffixes, so this comes first.
var plainVersion = regexp.MustCompile(`^v?\d+\.\d+\.\d+$`)

func plain(v string) (parts [3]int, ok bool) {
	if !plainVersion.MatchString(v) {
		return parts, false
	}

	return semver(v)
}

// attempt is what is kept of the last update until one succeeds.
type attempt struct {
	Time     time.Time `json:"time"`
	Version  string    `json:"version"`
	Failures int       `json:"failures"` // in a row
	Error    string    `json:"error"`
}

func attemptPath(env Env) string {
	dir := xdgDir(env, "XDG_STATE_HOME", ".local/state")
	if dir == "" {
		return ""
	}

	return filepath.Join(dir, "fleetwork", "update.json")
}

// readAttempt is empty if there is none, if it cannot be read, or if it lies in
// the future, which means that the clock was set back.
func readAttempt(env Env) attempt {
	var a attempt
	b, err := os.ReadFile(attemptPath(env))
	if err != nil || json.Unmarshal(b, &a) != nil || a.Time.After(env.now()) {
		return attempt{}
	}

	return a
}

func saveAttempt(env Env, a attempt) error {
	path := attemptPath(env)
	if path == "" {
		return errors.New("no state directory")
	}
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}

	return writeFile(path, b)
}

func clearAttempt(env Env) {
	if path := attemptPath(env); path != "" {
		_ = os.Remove(path)
	}
}

func (a attempt) due(now time.Time) bool {
	wait := retryAfter
	if a.Failures >= backOffAtFail {
		wait = backOffAfter
	}

	return a.Time.IsZero() || now.Sub(a.Time) >= wait
}

// startUpdate starts an update to the server's version, if one is due. It does
// not wait for it, and says nothing: it runs inside a hook.
func startUpdate(env Env, cfg Config, server string) {
	target, sok := plain(server)
	own, cok := plain(env.Version)
	if !cfg.AutoUpdates() || env.Releases == "" || !sok || !cok || !older(own, target) {
		return
	}
	last := readAttempt(env)
	if !last.due(env.now()) {
		return
	}
	exe, err := ownPath(env)
	if err != nil {
		return
	}
	version := strings.TrimPrefix(server, "v")
	// Saved first, so that a killed update leaves a trace and is not retried at
	// once. Without the record nothing would hold back the next hook.
	a := attempt{Time: env.now(), Version: version, Failures: last.Failures + 1, Error: unfinished}
	if saveAttempt(env, a) != nil {
		return
	}
	start := env.start
	if start == nil {
		start = startDetached
	}
	if start(exe, version) != nil {
		a.Error = notStarted
		_ = saveAttempt(env, a)
	}
}

// startDetached runs the update in a session of its own and with none of the
// hook's streams, so that the harness neither waits for it nor stops it.
func startDetached(exe, version string) error {
	// No context: the update outlives the hook.
	cmd := exec.Command(exe, "update", "--background", version) //nolint:gosec // The client itself.
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	keepDescriptors()
	if err := cmd.Start(); err != nil {
		return err
	}

	return cmd.Process.Release()
}

// keepDescriptors stops the update from inheriting what the harness handed the
// hook besides its three streams: a reader of such a pipe would wait for it.
func keepDescriptors() {
	dir, err := os.Open("/dev/fd")
	if err != nil {
		return
	}
	defer func() { _ = dir.Close() }()
	names, _ := dir.Readdirnames(-1)
	for _, name := range names {
		if fd, err := strconv.Atoi(name); err == nil && fd > 2 {
			syscall.CloseOnExec(fd)
		}
	}
}

// Update is `fleetwork-client update`: it brings the client to the server's
// version, whether automatic updates are on or not.
func Update(ctx context.Context, stdout io.Writer, env Env) error {
	cfg, err := LoadConfig(env)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return errors.New("no configuration; run: fleetwork-client configure --url <server> --key -")
	case err != nil:
		return fmt.Errorf("configuration: %w; run fleetwork-client configure again", err)
	}
	server, err := serverVersion(ctx, env, cfg)
	if err != nil {
		return err
	}
	say := func(format string, args ...any) error {
		_, err := fmt.Fprintln(stdout, keyShaped.ReplaceAllString(fmt.Sprintf(format, args...), "[key]"))

		return err
	}
	target, sok := plain(server)
	own, cok := plain(env.Version)
	switch {
	case !sok || !cok:
		return say("client %s, server %s: cannot compare these versions", env.Version, server)
	case !older(own, target):
		return say("client %s is not older than the server %s; nothing to do", env.Version, server)
	}

	version := strings.TrimPrefix(server, "v")
	err = install(ctx, env, target, version)
	switch {
	case err == nil:
		clearAttempt(env)

		return say("updated the client to %s", version)
	case errors.Is(err, errCurrent):
		clearAttempt(env)

		return say("%v", err)
	case errors.Is(err, errBusy), errors.Is(err, errIncomparable):
		return say("%v", err)
	}
	why := reason(err)
	// Kept for doctor.
	_ = saveAttempt(env, attempt{
		Time: env.now(), Version: version, Failures: readAttempt(env).Failures + 1, Error: why,
	})

	return fmt.Errorf("update to %s failed: %s", version, why)
}

func serverVersion(ctx context.Context, env Env, cfg Config) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, doctorTimeout)
	defer cancel()
	version, status, err := handshake(ctx, env, cfg)
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return "", errors.New("the server rejected the key; create or replace it on the Machines page")
	case err != nil:
		return "", fmt.Errorf("cannot ask the server for its version: %w", cause(err))
	}

	return version, nil
}

// BackgroundUpdate is what a hook starts. Nobody sees it, so it only keeps the
// reason of a failure.
func BackgroundUpdate(ctx context.Context, env Env, version string) {
	target, ok := plain(version)
	if !ok {
		return
	}
	version = strings.TrimPrefix(version, "v")
	err := install(ctx, env, target, version)
	switch {
	case errors.Is(err, errBusy):
		// The other one reports.
	case err == nil, errors.Is(err, errCurrent), errors.Is(err, errIncomparable):
		clearAttempt(env)
	default:
		a := readAttempt(env) // counted when it was started
		if a.Failures == 0 {
			a = attempt{Time: env.now(), Failures: 1}
		}
		a.Version, a.Error = version, reason(err)
		_ = saveAttempt(env, a)
	}
}

// ownPath is the running client. After another update replaced it, this is
// still the path of the new one.
func ownPath(env Env) (string, error) {
	if env.executable != "" {
		return env.executable, nil
	}

	return os.Executable()
}

// install replaces the client with the release of version. The download is
// tried beside the client first, so that hooks never run an untested file and a
// killed update leaves a working one.
func install(ctx context.Context, env Env, target [3]int, version string) error {
	ctx, cancel := context.WithTimeout(ctx, updateTimeout)
	defer cancel()

	exe, err := ownPath(env)
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return errOwnPath
	}
	dir := filepath.Dir(exe)
	unlock, err := lockDir(dir)
	if err != nil {
		return err
	}
	defer unlock()

	if err := checkInstalled(ctx, env, exe, target); err != nil {
		return err
	}

	if err := prepare(dir); err != nil {
		return errWritable
	}
	next := filepath.Join(dir, stagedName)
	defer func() { _ = os.Remove(next) }() // gone already after the rename
	if err := download(ctx, env, exe, next, version); err != nil {
		return err
	}
	if err := keepOwner(exe, next); err != nil {
		return err
	}
	got, err := versionOf(ctx, env, next)
	if err != nil || strings.TrimPrefix(got, "v") != version {
		return errNewClient
	}
	// Asked again: the client may have been replaced during the download, and
	// the lock does not hold back a copy made by hand.
	if err := checkInstalled(ctx, env, exe, target); err != nil {
		return err
	}
	if err := os.Rename(next, exe); err != nil {
		return errReplace
	}

	return nil
}

// checkInstalled says whether the client at exe still needs the update. It asks
// the file, not the running process: something else may have replaced it.
func checkInstalled(ctx context.Context, env Env, exe string, target [3]int) error {
	installed, err := versionOf(ctx, env, exe)
	if err != nil {
		return errInstalled
	}
	current, ok := plain(installed)
	switch {
	case !ok:
		return errIncomparable
	case !older(current, target):
		return errCurrent
	}

	return nil
}

// lockDir keeps two updates of one client apart. The lock ends with the
// process, however that ends.
func lockDir(dir string) (unlock func(), err error) {
	f, err := os.Open(dir) //nolint:gosec // The client's own directory.
	if err != nil {
		return nil, errLock
	}
	fd := int(f.Fd()) //nolint:gosec // A file descriptor is small.
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errBusy
		}

		return nil, errLock
	}

	return func() {
		_ = syscall.Flock(fd, syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

func versionOf(ctx context.Context, env Env, path string) (string, error) {
	limit := env.versionTimeout
	if limit == 0 {
		limit = versionTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "version") //nolint:gosec // The client, installed or verified.
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()

	return strings.TrimSpace(string(out)), err
}

// prepare removes what an interrupted update left and checks that the directory
// takes new files, before anything is downloaded. The library's own cleanup is
// not used, as it can bring an old file back.
func prepare(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), stagedName) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	f, err := os.CreateTemp(dir, stagedName+"*")
	if err != nil {
		return err
	}

	return errors.Join(f.Close(), os.Remove(f.Name()))
}

// download puts the client of a release at next, after checking its checksum.
// The file names are those of .goreleaser.yaml, so no release list is needed.
func download(ctx context.Context, env Env, exe, next, version string) error {
	if env.Releases == "" {
		return errNoRelease
	}
	info, err := os.Stat(exe)
	if err != nil {
		return errOwnPath
	}
	client := env.client
	if client == nil {
		// Not the server's client: the key is not for the release host.
		client = &http.Client{}
	}
	updater, err := selfupdate.New(
		selfupdate.WithTargetPath(next),
		selfupdate.WithAppName("fleetwork-client"),
		// Its group is still the updater's, which must not get to write to it.
		// keepOwner gives the permission back.
		selfupdate.WithFileMode(info.Mode().Perm()&^groupWrite),
		selfupdate.WithHTTPClient(client),
	)
	if err != nil {
		return err
	}
	release := &updates.Release{Version: version}
	archive := fmt.Sprintf("fleetwork-client_%s_%s_%s.tar.gz", version, runtime.GOOS, runtime.GOARCH)
	for _, name := range []string{archive, "checksums.txt"} {
		release.Assets = append(release.Assets, updates.Asset{Name: name, URL: env.Releases + "/" + version + "/" + name})
	}
	_, err = updater.Apply(ctx, updates.Result{Status: updates.StatusUpdateAvailable, Latest: release})

	return err
}

// keepOwner gives next the owner and group of exe. The mode alone is not enough:
// a private client updated by root would no longer run for its user. Where that
// is not allowed, it fails if somebody would lose access, and leaves another
// group without the permission to write.
func keepOwner(exe, next string) error {
	from, err := os.Stat(exe)
	if err != nil {
		return errOwnPath
	}
	to, err := os.Stat(next)
	if err != nil {
		return errOwner
	}
	have, hok := from.Sys().(*syscall.Stat_t)
	got, gok := to.Sys().(*syscall.Stat_t)
	if !hok || !gok {
		return errOwner
	}
	owner, group := have.Uid != got.Uid, have.Gid != got.Gid
	if (owner || group) && os.Lchown(next, int(have.Uid), int(have.Gid)) != nil {
		if losesAccess(from.Mode(), owner, group) {
			return errOwner
		}
		if group {
			return nil
		}
	}
	if from.Mode()&groupWrite != 0 && os.Chmod(next, from.Mode().Perm()) != nil {
		return errReplace
	}

	return nil
}

// losesAccess says whether the old owner or group could read or run a client
// of this mode, but cannot as anybody else.
func losesAccess(mode fs.FileMode, owner, group bool) bool {
	const use = 0o5
	others := mode & use

	return (owner && mode>>6&use&^others != 0) || (group && mode>>3&use&^others != 0)
}

// reason says in our own words why an update failed. The errors' own messages
// can quote pages of the remote host, which agents would read from doctor.
func reason(err error) string {
	var (
		own       failure
		untrusted *tls.CertificateVerificationError
		status    *selfupdate.StatusError
		transport *url.Error
	)
	switch {
	case errors.As(err, &own):
		return string(own)
	case errors.As(err, &status) && status.StatusCode == http.StatusNotFound:
		return "the release was not found (HTTP 404)"
	case errors.As(err, &status):
		return fmt.Sprintf("the download was refused (HTTP %d)", status.StatusCode)
	case errors.Is(err, selfupdate.ErrInsecureURL):
		return "the download was redirected to an insecure address"
	case errors.Is(err, selfupdate.ErrChecksumMismatch):
		return "the download does not match its checksum"
	case errors.Is(err, selfupdate.ErrNoChecksum):
		return "the release has no checksum for the download"
	case errors.Is(err, selfupdate.ErrExecutableNotFound), errors.Is(err, selfupdate.ErrAmbiguousExecutable):
		return "the release archive has no usable client"
	case errors.Is(err, selfupdate.ErrAssetTooLarge), errors.Is(err, selfupdate.ErrExtractedTooLarge):
		return "the download is too large"
	case errors.Is(err, context.DeadlineExceeded):
		return "the update timed out"
	case errors.As(err, &untrusted):
		return "the download failed: the release host's certificate was not accepted"
	case errors.As(err, &transport):
		return "the download failed: no connection to the release host"
	default:
		return "the update failed"
	}
}
