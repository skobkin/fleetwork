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
