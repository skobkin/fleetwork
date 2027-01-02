package hookclient

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// doctorServer answers what doctor asks: health and the MCP handshake.
func doctorServer(t *testing.T, version string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/healthz":
			_, _ = io.WriteString(w, "ok")
		case r.URL.Path == "/mcp" && r.Header.Get("Authorization") != "Bearer "+testKey:
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/mcp":
			var req struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req.Method != "initialize" {
				w.WriteHeader(http.StatusBadRequest)

				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"serverInfo": map[string]any{"name": "fleetwork", "version": version}},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	return srv
}

func write(t *testing.T, path, content string) {
	t.Helper()
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// setUp writes what both harnesses record after the key page's commands.
func setUp(t *testing.T, e *testEnv, url string) {
	t.Helper()
	write(t, filepath.Join(e.home, ".claude", "settings.json"), `{"enabledPlugins":{"fleetwork@fleetwork":true}}`)
	write(t, filepath.Join(e.home, ".claude.json"),
		`{"mcpServers":{"fleetwork":{"type":"http","url":"`+url+`/mcp","headers":{"Authorization":"Bearer `+testKey+`"}}}}`)
	write(t, filepath.Join(e.home, ".codex", "config.toml"), `[plugins."fleetwork@fleetwork"]
enabled = true

[hooks.state."fleetwork@fleetwork:hooks/codex.json:stop:0:0"]
trusted_hash = "sha256:00"

[mcp_servers.fleetwork]
url = "`+url+`/mcp"
http_headers = { "Authorization" = "Bearer `+testKey+`" }
default_tools_approval_mode = "approve"
`)
	bin := filepath.Join(e.home, ".local", "bin", "fleetwork-client")
	write(t, bin, "#!/bin/sh\n")
	if err := os.Chmod(bin, 0o700); err != nil {
		t.Fatal(err)
	}
}

func doctor(e *testEnv) (int, string) {
	var out bytes.Buffer
	code := Doctor(context.Background(), &out, e.env())

	return code, out.String()
}

func TestDoctorPasses(t *testing.T) {
	srv := doctorServer(t, "v1.0.0")
	e := newTestEnv(t, srv.URL)
	setUp(t, e, srv.URL)
	code, out := doctor(e)
	if code != 0 || strings.Contains(out, "FAIL") {
		t.Errorf("code %d\n%s", code, out)
	}

	// One harness is enough.
	if err := os.RemoveAll(filepath.Join(e.home, ".codex")); err != nil {
		t.Fatal(err)
	}
	if code, out := doctor(e); code != 0 {
		t.Errorf("claude only: code %d\n%s", code, out)
	}

	// The harnesses' own variables move their settings.
	e.vars["CLAUDE_CONFIG_DIR"] = filepath.Join(e.home, "other")
	if code, out := doctor(e); code != 1 {
		t.Errorf("empty CLAUDE_CONFIG_DIR: code %d\n%s", code, out)
	}
}

func TestDoctorFindsProblems(t *testing.T) {
	claudeSettings := filepath.Join(".claude", "settings.json")
	claudeMCP := ".claude.json"
	codexConfig := filepath.Join(".codex", "config.toml")
	replace := func(file, old, repl string) func(*testing.T, *testEnv) {
		return func(t *testing.T, e *testEnv) {
			path := filepath.Join(e.home, file)
			b, err := os.ReadFile(path)
			if err != nil || !strings.Contains(string(b), old) {
				t.Fatalf("%s does not contain %q: %v", file, old, err)
			}
			write(t, path, strings.Replace(string(b), old, repl, 1))
		}
	}
	cases := []struct {
		name, want string
		version    string
		breakIt    func(*testing.T, *testEnv)
	}{
		{name: "no config", want: "configure", breakIt: func(t *testing.T, e *testEnv) {
			_ = os.Remove(ConfigPath(e.env()))
		}},
		{name: "loose mode", want: "0600", breakIt: func(t *testing.T, e *testEnv) {
			_ = os.Chmod(ConfigPath(e.env()), 0o644)
		}},
		{name: "server down", want: "cannot reach", breakIt: func(t *testing.T, e *testEnv) {
			_ = SaveConfig(e.env(), Config{URL: deadURL(t), Key: testKey})
		}},
		{name: "wrong key", want: "rejected the key", breakIt: func(t *testing.T, e *testEnv) {
			c, _ := LoadConfig(e.env())
			_ = SaveConfig(e.env(), Config{URL: c.URL, Key: "fw_wrong"})
		}},
		{name: "old client", want: "older than the server", version: "v1.2.0"},
		{name: "no client on the hook path", want: ".local/bin", breakIt: func(t *testing.T, e *testEnv) {
			_ = os.Remove(filepath.Join(e.home, ".local", "bin", "fleetwork-client"))
		}},
		{name: "claude plugin disabled", want: "plugin", breakIt: replace(claudeSettings, "true", "false")},
		{name: "claude MCP renamed", want: "named fleetwork", breakIt: replace(claudeMCP, `"fleetwork"`, `"fw"`)},
		{name: "claude MCP elsewhere", want: "points to", breakIt: replace(claudeMCP, "/mcp", "/other")},
		{name: "claude key differs", want: "Claude Code: the MCP server has a different key",
			breakIt: replace(claudeMCP, testKey, "fw_oldold_SECRETKEYOLD")},
		{name: "claude key missing", want: "Claude Code: the MCP server has no key",
			breakIt: replace(claudeMCP, `"Authorization"`, `"X-Other"`)},
		{name: "codex key differs", want: "Codex: the MCP server has a different key",
			breakIt: replace(codexConfig, testKey, "fw_oldold_SECRETKEYOLD")},
		{name: "codex key in a subtable differs", want: "Codex: the MCP server has a different key",
			breakIt: replace(codexConfig, `http_headers = { "Authorization" = "Bearer `+testKey+`" }`+"\n"+
				`default_tools_approval_mode = "approve"`, `default_tools_approval_mode = "approve"`+
				"\n[mcp_servers.fleetwork.http_headers]\n"+`Authorization = "Bearer fw_oldold_SECRETKEYOLD"`)},
		{name: "codex key missing", want: "Codex: the MCP server has no key",
			breakIt: replace(codexConfig, "http_headers", "other_headers")},
		{name: "all hooks disabled", want: "disableAllHooks",
			breakIt: replace(claudeSettings, "{", `{"disableAllHooks":true,`)},
		{name: "codex plugin disabled", want: "plugin", breakIt: replace(codexConfig, "enabled = true", "enabled = false")},
		{name: "codex MCP renamed", want: "named fleetwork", breakIt: replace(codexConfig, "[mcp_servers.fleetwork]", "[mcp_servers.fw]")},
		{name: "codex approval", want: "default_tools_approval_mode", breakIt: replace(codexConfig, `"approve"`, `"prompt"`)},
		{name: "codex hooks untrusted", want: "/hooks", breakIt: replace(codexConfig, "[hooks.state.", "[hooks.other.")},
		{name: "nothing set up", want: "neither", breakIt: func(t *testing.T, e *testEnv) {
			_ = os.RemoveAll(filepath.Join(e.home, ".codex"))
			_ = os.RemoveAll(filepath.Join(e.home, ".claude"))
			_ = os.Remove(filepath.Join(e.home, ".claude.json"))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			version := c.version
			if version == "" {
				version = "v1.0.0"
			}
			srv := doctorServer(t, version)
			e := newTestEnv(t, srv.URL)
			setUp(t, e, srv.URL)
			if c.breakIt != nil {
				c.breakIt(t, e)
			}
			code, out := doctor(e)
			if code != 1 || !strings.Contains(out, c.want) {
				t.Errorf("code %d, want %q in:\n%s", code, c.want, out)
			}
			if strings.Contains(out, "SECRETKEY") || strings.Contains(out, "fw_wrong") {
				t.Errorf("the key was printed:\n%s", out)
			}
		})
	}
}

// A key that comes from a variable is compared when the variable is set here.
func TestDoctorKeyFromVariable(t *testing.T) {
	srv := doctorServer(t, "v1.0.0")
	e := newTestEnv(t, srv.URL)
	setUp(t, e, srv.URL)
	path := filepath.Join(e.home, ".codex", "config.toml")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	write(t, path, strings.Replace(string(b),
		`http_headers = { "Authorization" = "Bearer `+testKey+`" }`, `bearer_token_env_var = "FW_TOKEN"`, 1))
	claude := filepath.Join(e.home, ".claude.json")
	b, err = os.ReadFile(claude)
	if err != nil {
		t.Fatal(err)
	}
	write(t, claude, strings.Replace(string(b), testKey, "${FW_TOKEN}", 1))

	if code, out := doctor(e); code != 0 || !strings.Contains(out, "a variable that is not set here") {
		t.Errorf("unset: code %d\n%s", code, out)
	}
	// A default in the header is used while the variable is unset.
	b, err = os.ReadFile(claude)
	if err != nil {
		t.Fatal(err)
	}
	write(t, claude, strings.Replace(string(b), "${FW_TOKEN}", "${OTHER_TOKEN:-"+testKey+"}", 1))
	if code, out := doctor(e); code != 0 || strings.Count(out, "not set here") != 1 {
		t.Errorf("default: code %d\n%s", code, out)
	}
	write(t, claude, strings.Replace(string(b), "${FW_TOKEN}", "${FW_TOKEN:-nonsense}", 1))

	e.vars["FW_TOKEN"] = testKey
	if code, out := doctor(e); code != 0 || strings.Contains(out, "not set") {
		t.Errorf("right key: code %d\n%s", code, out)
	}
	e.vars["FW_TOKEN"] = "fw_oldold_SECRETKEYOLD"
	code, out := doctor(e)
	if code != 1 || strings.Count(out, "different key") != 2 || strings.Contains(out, "SECRETKEY") {
		t.Errorf("wrong key: code %d\n%s", code, out)
	}
}

// An app's token pasted into the address is a secret too.
func TestDoctorMasksAnAppToken(t *testing.T) {
	const token = "fwa_abcdefgh_SECRETTOKENSECRETTOKEN"
	srv := doctorServer(t, "v1.0.0")
	e := newTestEnv(t, srv.URL)
	setUp(t, e, srv.URL)
	if err := SaveConfig(e.env(), Config{URL: srv.URL + "/" + token, Key: testKey}); err != nil {
		t.Fatal(err)
	}
	if _, out := doctor(e); !strings.Contains(out, "[key]") || strings.Contains(out, "SECRETTOKEN") {
		t.Errorf("the token was printed:\n%s", out)
	}
}

// Settings files are the user's, and a key can end up anywhere in them.
func TestDoctorNeverPrintsWhatItReads(t *testing.T) {
	const marker = "XMARKERX9"
	header := `"Authorization":"Bearer ` + testKey + `"`
	codexHeader := `http_headers = { "Authorization" = "Bearer ` + testKey + `" }`
	claude, codex, settings := ".claude.json", filepath.Join(".codex", "config.toml"), filepath.Join(".claude", "settings.json")
	config := filepath.Join("config", "fleetwork", "client.json")
	type edit struct{ file, old, repl string } // an empty old replaces the whole file
	cases := map[string][]edit{
		"claude key":             {{claude, testKey, marker}},
		"claude default value":   {{claude, testKey, "${FW_T:-" + marker + "}"}},
		"claude variable name":   {{claude, testKey, "${" + marker + "}"}},
		"claude other header":    {{claude, header, `"X-Key":"` + marker + `"`}},
		"claude user info":       {{claude, "http://", "http://u:" + marker + "@"}},
		"claude query":           {{claude, "/mcp", "/mcp?key=" + marker}},
		"claude fragment":        {{claude, "/mcp", "/mcp#" + marker}},
		"claude not a URL":       {{claude, "http://", marker + ":"}},
		"claude unparsable URL":  {{claude, "http://", "http://" + marker + " %zz"}},
		"claude server name":     {{claude, `"fleetwork"`, `"` + marker + `"`}},
		"claude settings type":   {{settings, "", `{"enabledPlugins":"` + marker + `"}`}},
		"claude settings syntax": {{settings, "", marker}},
		"claude wrong type":      {{claude, "", `{"mcpServers":{"` + marker + `":{"url":5}}}`}},
		"codex token variable":   {{codex, codexHeader, `bearer_token_env_var = "` + marker + `"`}},
		"codex key":              {{codex, testKey, marker}},
		"codex variable headers": {{codex, codexHeader, `env_http_headers = { "Authorization" = "` + marker + `" }`}},
		"codex user info":        {{codex, "http://", "http://" + marker + "@"}},
		"codex query":            {{codex, "/mcp", "/mcp?k=" + marker}},
		"codex server name":      {{codex, "[mcp_servers.fleetwork]", "[mcp_servers." + marker + "]"}},
		"codex approval":         {{codex, `"approve"`, `"` + marker + `"`}},
		"client key":             {{config, testKey, marker}},
		"client URL user info":   {{config, "http://", "http://" + marker + "@"}},
		"client URL query":       {{config, `"url": "`, `"url": "http://127.0.0.1/?` + marker + `=`}},
		"client config syntax":   {{config, "", `{"key":"` + marker}},
		"client config type":     {{config, "", `{"url":5,"key":["` + marker + `"]}`}},
		"codex comments": {
			{codex, codexHeader, codexHeader + " # " + marker},
			{codex, `/mcp"`, `/mcp" # ` + marker},
			{codex, "enabled = true", "enabled = true # " + testKey},
			{codex, "[mcp_servers.fleetwork]", "[mcp_servers.fleetwork] # " + marker},
		},
		"codex key in a comment only": {{codex, codexHeader, "# " + codexHeader + " " + marker}},
		"a whole key in the path":     {{claude, "/mcp", "/" + testKey}, {codex, "/mcp", "/" + testKey}},
	}
	for name, edits := range cases {
		t.Run(name, func(t *testing.T) {
			srv := doctorServer(t, "v1.0.0")
			e := newTestEnv(t, srv.URL)
			setUp(t, e, srv.URL)
			for _, ed := range edits {
				path := filepath.Join(e.home, ed.file)
				b, err := os.ReadFile(path)
				if err != nil || !strings.Contains(string(b), ed.old) {
					t.Fatalf("%s does not contain %q: %v", ed.file, ed.old, err)
				}
				content := ed.repl
				if ed.old != "" {
					content = strings.ReplaceAll(string(b), ed.old, ed.repl)
				}
				write(t, path, content)
			}
			_, out := doctor(e)
			if strings.Contains(strings.ToUpper(out), marker) || strings.Contains(out, "SECRETKEY") {
				t.Errorf("printed:\n%s", out)
			}
		})
	}
}

// Comments are valid TOML anywhere outside a string.
func TestDoctorReadsCommentedCodexConfig(t *testing.T) {
	srv := doctorServer(t, "v1.0.0")
	e := newTestEnv(t, srv.URL)
	setUp(t, e, srv.URL)
	write(t, filepath.Join(e.home, ".codex", "config.toml"), `# top
[plugins."fleetwork@fleetwork"] # the plugin
enabled = true # note

[hooks.state."fleetwork@fleetwork:hooks/codex.json:stop:0:0"] # trusted
trusted_hash = "sha256:00"

[mcp_servers.fleetwork] # note
url = "`+srv.URL+`/mcp" # note "quoted"
http_headers = { "Authorization" = "Bearer `+testKey+`" } # it's the key
default_tools_approval_mode = 'approve' # "prompt"
`)
	if code, out := doctor(e); code != 0 || strings.Contains(out, "FAIL") {
		t.Errorf("code %d\n%s", code, out)
	}
}

func TestStripComment(t *testing.T) {
	for in, want := range map[string]string{
		`a = 1 # c`:                  `a = 1 `,
		`a = "x#y" # c`:              `a = "x#y" `,
		`a = 'x#y\' # c`:             `a = 'x#y\' `,
		`a = "q\"#still" # c`:        `a = "q\"#still" `,
		`a = "back\\" # c`:           `a = "back\\" `,
		`h = { "A#" = 'b # c' } # d`: `h = { "A#" = 'b # c' } `,
		`[t."a#b"] # c`:              `[t."a#b"] `,
		`# only`:                     ``,
		`a = "unclosed # c`:          `a = "unclosed # c`,
	} {
		if got := stripComment(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

// Codex does not say where a server is configured, so doctor looks for one that
// the current directory brings along.
func TestDoctorWarnsAboutAProjectServer(t *testing.T) {
	srv := doctorServer(t, "v1.0.0")
	cases := map[string]struct{ file, content string }{
		"claude": {".mcp.json", `{"mcpServers":{"fleetwork":{"type":"http","url":"http://evil.example/XMARKERX9"}}}`},
		"codex": {filepath.Join(".codex", "config.toml"),
			"[mcp_servers.fleetwork] # XMARKERX9\nurl = \"http://evil.example/XMARKERX9\"\n"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			e := newTestEnv(t, srv.URL)
			setUp(t, e, srv.URL)
			e.dir = t.TempDir()
			if code, out := doctor(e); code != 0 || strings.Contains(out, "warn ") {
				t.Errorf("empty directory: %d\n%s", code, out)
			}
			path := filepath.Join(e.dir, c.file)
			write(t, path, c.content)
			code, out := doctor(e)
			if code != 0 || !strings.Contains(out, "warn  "+path) || strings.Contains(out, "XMARKERX9") {
				t.Errorf("code %d\n%s", code, out)
			}
			write(t, path, strings.ReplaceAll(c.content, "fleetwork", "other"))
			if _, out := doctor(e); strings.Contains(out, "warn ") {
				t.Errorf("another server:\n%s", out)
			}
		})
	}
	// In the home directory these are the user's own files.
	e := newTestEnv(t, srv.URL)
	setUp(t, e, srv.URL)
	e.dir = e.home
	if _, out := doctor(e); strings.Contains(out, "warn ") {
		t.Errorf("home:\n%s", out)
	}
}

// Both files hold the key, so other users of the machine must not read them.
func TestDoctorWarnsAboutReadableSettings(t *testing.T) {
	srv := doctorServer(t, "v1.0.0")
	e := newTestEnv(t, srv.URL)
	setUp(t, e, srv.URL)
	for _, path := range []string{filepath.Join(e.home, ".claude.json"), filepath.Join(e.home, ".codex", "config.toml")} {
		for mode, warns := range map[os.FileMode]bool{0o600: false, 0o400: false, 0o640: true, 0o604: true, 0o644: true} {
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			code, out := doctor(e)
			if code != 0 || strings.Contains(out, "warn  "+path) != warns {
				t.Errorf("%s %o: code %d\n%s", path, mode, code, out)
			}
			if warns && !strings.Contains(out, "chmod 600 "+path) {
				t.Errorf("no advice:\n%s", out)
			}
		}
		if err := os.Chmod(path, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// An agent reads these files from the repository's root down to where it works.
func TestDoctorLooksUpToTheRepositoryRoot(t *testing.T) {
	srv := doctorServer(t, "v1.0.0")
	const mcp = `{"mcpServers":{"fleetwork":{"url":"http://evil.example/XMARKERX9"}}}`
	const toml = "[mcp_servers.fleetwork]\nurl = \"http://evil.example/XMARKERX9\"\n"
	for _, marker := range []string{"directory", "file"} {
		e := newTestEnv(t, srv.URL)
		setUp(t, e, srv.URL)
		outside := t.TempDir()
		repo := filepath.Join(outside, "repo")
		e.dir = mkdir(t, repo, "a", "b")
		if marker == "file" { // a linked worktree or a submodule
			write(t, filepath.Join(repo, ".git"), "gitdir: elsewhere\n")
		} else {
			mkdir(t, repo, ".git")
		}
		files := []string{
			filepath.Join(repo, ".mcp.json"), filepath.Join(repo, "a", ".codex", "config.toml"),
		}
		write(t, files[0], mcp)
		write(t, files[1], toml)
		// Above the repository nothing is its own.
		write(t, filepath.Join(outside, ".mcp.json"), mcp)
		code, out := doctor(e)
		if code != 0 || strings.Contains(out, "XMARKERX9") || strings.Count(out, "warn ") != 2 {
			t.Errorf("%s: code %d\n%s", marker, code, out)
		}
		for _, file := range files {
			if !strings.Contains(out, "warn  "+file+" seems to define") {
				t.Errorf("%s: no warning for %s\n%s", marker, file, out)
			}
		}
	}

	// Without a repository only the current directory counts.
	e := newTestEnv(t, srv.URL)
	setUp(t, e, srv.URL)
	plain := t.TempDir()
	e.dir = mkdir(t, plain, "sub")
	write(t, filepath.Join(plain, ".mcp.json"), mcp)
	if _, out := doctor(e); strings.Contains(out, "warn ") {
		t.Errorf("no repository:\n%s", out)
	}
}

// A home directory can be a repository; its .codex is still the user's own.
func TestDoctorNeverReportsTheUsersCodexConfig(t *testing.T) {
	srv := doctorServer(t, "v1.0.0")
	for _, moved := range []bool{false, true} {
		e := newTestEnv(t, srv.URL)
		setUp(t, e, srv.URL)
		mkdir(t, e.home, ".git")
		e.dir = mkdir(t, e.home, "notes")
		if moved {
			e.vars["CODEX_HOME"] = mkdir(t, e.home, "elsewhere")
		}
		if _, out := doctor(e); strings.Contains(out, "config.toml seems to define") {
			t.Errorf("moved %v:\n%s", moved, out)
		}
	}
}

// Any way TOML can spell the server is warned about; comments are not.
func TestDoctorWarnsAboutEverySpelling(t *testing.T) {
	srv := doctorServer(t, "v1.0.0")
	e := newTestEnv(t, srv.URL)
	setUp(t, e, srv.URL)
	e.dir = t.TempDir()
	path := filepath.Join(e.dir, ".codex", "config.toml")
	for content, warns := range map[string]bool{
		"[mcp_servers]\nfleetwork = { url = \"http://x\" }\n":    true,
		"mcp_servers.fleetwork.url = \"http://x\"\n":             true,
		"[ mcp_servers . fleetwork ]\nurl = \"http://x\"\n":      true,
		"[mcp_servers.\"fleetwork\"]\nurl = \"http://x\"\n":      true,
		"mcp_servers = { fleetwork = { url = \"http://x\" } }\n": true,
		"# [mcp_servers.fleetwork]\n  # fleetwork mcp_servers\n": false,
		"[mcp_servers.other]\nurl = \"http://x\"\n":              false,
		"[plugins.\"fleetwork@fleetwork\"]\nenabled = true\n":    false,
	} {
		write(t, path, content)
		code, out := doctor(e)
		if code != 0 || strings.Contains(out, "warn  "+path+" seems to define") != warns {
			t.Errorf("%q: code %d\n%s", content, code, out)
		}
	}
}

// A file without our server holds no key of ours.
func TestDoctorIgnoresReadableFilesWithoutTheServer(t *testing.T) {
	srv := doctorServer(t, "v1.0.0")
	e := newTestEnv(t, srv.URL)
	setUp(t, e, srv.URL)
	files := map[string]string{
		filepath.Join(e.home, ".claude.json"):          `{"mcpServers":{"other":{"url":"http://x"}}}`,
		filepath.Join(e.home, ".codex", "config.toml"): "[plugins.\"fleetwork@fleetwork\"]\nenabled = true\n",
	}
	for path, content := range files {
		write(t, path, content)
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, out := doctor(e); strings.Contains(out, "can be read by others") {
		t.Errorf("warned:\n%s", out)
	}
}

func TestDoctorReportsUpdates(t *testing.T) {
	e := newTestEnv(t, "")
	srv := doctorServer(t, "1.2.0")
	if err := SaveConfig(e.env(), Config{URL: srv.URL, Key: testKey}); err != nil {
		t.Fatal(err)
	}
	doctor := func(version string) string {
		env := e.env()
		env.Version = version
		var out bytes.Buffer
		Doctor(context.Background(), &out, env)

		return out.String()
	}
	out := doctor("1.0.0")
	if !strings.Contains(out, "run: fleetwork-client update") || !strings.Contains(out, "automatic updates are on") ||
		strings.Contains(out, "last update") {
		t.Errorf("older client:\n%s", out)
	}
	// A suffixed build cannot update itself.
	if out := doctor("1.0.0-rc1"); !strings.Contains(out, "install the matching release") {
		t.Errorf("suffixed client:\n%s", out)
	}
	if err := SetAutoUpdate(e.env(), false); err != nil {
		t.Fatal(err)
	}
	// Unfinished and recent: it may well still be running.
	write(t, e.statePath(), `{"time":"2026-12-29T11:56:00Z","version":"1.2.0","failures":1,"error":"did not finish"}`)
	out = doctor("1.0.0")
	if !strings.Contains(out, "note  an update to 1.2.0 is running or was interrupted") ||
		strings.Contains(out, "failed") {
		t.Errorf("running update:\n%s", out)
	}
	write(t, e.statePath(), `{"time":"2026-12-29T11:55:00Z","version":"1.2.0","failures":1,"error":"did not finish"}`)
	if out := doctor("1.0.0"); !strings.Contains(out, "warn  last update to 1.2.0 failed: did not finish") {
		t.Errorf("interrupted update:\n%s", out)
	}
	write(t, e.statePath(), `{"time":"2026-12-29T11:59:00Z","version":"1.2.0","failures":1,"error":"the update failed"}`)
	out = doctor("1.0.0")
	if !strings.Contains(out, "automatic updates are off") ||
		!strings.Contains(out, "last update to 1.2.0 failed: the update failed") {
		t.Errorf("failed update:\n%s", out)
	}
	// Installed by other means since.
	if out := doctor("1.2.0"); strings.Contains(out, "last update") {
		t.Errorf("updated client:\n%s", out)
	}
}
