package hookclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	doctorTimeout = 10 * time.Second
	serverName    = "fleetwork"
	pluginPrefix  = "fleetwork@"
)

// report prints one line per check and remembers whether any failed.
type report struct {
	out    io.Writer
	failed bool
}

func (r *report) line(mark, format string, args ...any) {
	_, _ = fmt.Fprintf(r.out, "%-5s %s\n", mark, fmt.Sprintf(format, args...))
}

func (r *report) ok(format string, args ...any)   { r.line("ok", format, args...) }
func (r *report) note(format string, args ...any) { r.line("note", format, args...) }

func (r *report) fail(format string, args ...any) {
	r.failed = true
	r.line("FAIL", format, args...)
}

// Doctor checks the configuration, the server and the harnesses' setup. It
// returns 1 if it found a problem and never prints the key.
func Doctor(ctx context.Context, stdout io.Writer, env Env) int {
	ctx, cancel := context.WithTimeout(ctx, doctorTimeout)
	defer cancel()
	r := &report{out: stdout}

	cfg, ok := checkConfig(r, env)
	if ok {
		checkServer(ctx, r, env, cfg)
	}
	checkClientPath(r, env)

	claude := checkClaude(r, env, cfg)
	codex := checkCodex(r, env, cfg)
	if !claude && !codex {
		r.fail("neither Claude Code nor Codex is set up; follow the commands on the key page")
	}

	if r.failed {
		return 1
	}

	return 0
}

func checkConfig(r *report, env Env) (Config, bool) {
	path := ConfigPath(env)
	cfg, err := LoadConfig(env)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		r.fail("no configuration at %s; run: fleetwork-client configure --url <server> --key -", path)

		return Config{}, false
	case err != nil:
		r.fail("configuration %s: %v; run fleetwork-client configure again", path, err)

		return Config{}, false
	}
	if info, err := os.Stat(path); err == nil && info.Mode().Perm()&0o077 != 0 {
		r.fail("%s can be read by others; run: chmod 0600 %s", path, path)
	} else {
		r.ok("configuration %s", path)
	}

	return cfg, true
}

// checkServer tests the connection, then the key and version with the MCP
// handshake, which changes nothing on the server.
func checkServer(ctx context.Context, r *report, env Env, cfg Config) {
	resp, err := request(ctx, http.MethodGet, cfg, "/healthz", nil)
	if err != nil {
		r.fail("cannot reach %s: %v", cfg.URL, err)

		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		r.fail("cannot reach Fleetwork at %s: /healthz answered %d", cfg.URL, resp.StatusCode)

		return
	}
	r.ok("connected to %s", cfg.URL)

	version, status, err := handshake(ctx, env, cfg)
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		r.fail("the server rejected the key; create or replace it on the Machines page")
	case err != nil:
		r.fail("the MCP endpoint does not work: %v", err)
	default:
		r.ok("the key is accepted")
		checkVersions(r, env.Version, version)
	}
}

func handshake(ctx context.Context, env Env, cfg Config) (version string, status int, err error) {
	body, err := encode(map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-06-18",
			"capabilities":    map[string]any{},
			"clientInfo":      map[string]any{"name": "fleetwork-client", "version": env.Version},
		},
	})
	if err != nil {
		return "", 0, err
	}
	resp, err := request(ctx, http.MethodPost, cfg, "/mcp", bytes.NewReader(body))
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	var answer struct {
		Result struct {
			ServerInfo struct {
				Version string `json:"version"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	err = decodeReply(resp, &answer)

	return clip(answer.Result.ServerInfo.Version), resp.StatusCode, err
}

func checkVersions(r *report, client, server string) {
	c, cok := semver(client)
	s, sok := semver(server)
	switch {
	case !cok || !sok:
		r.note("client %s, server %s: cannot compare these versions", client, server)
	case older(c, s):
		r.fail("client %s is older than the server %s; install the matching release", client, server)
	default:
		r.ok("client %s, server %s", client, server)
	}
}

func semver(v string) (parts [3]int, ok bool) {
	v, _, _ = strings.Cut(strings.TrimPrefix(v, "v"), "-")
	fields := strings.Split(v, ".")
	if len(fields) != len(parts) {
		return parts, false
	}
	for i, f := range fields {
		n, err := strconv.Atoi(f)
		if err != nil {
			return parts, false
		}
		parts[i] = n
	}

	return parts, true
}

func older(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}

	return false
}

// checkClientPath looks for the client where the hook command does.
func checkClientPath(r *report, env Env) {
	local := filepath.Join(env.Getenv("HOME"), ".local", "bin", "fleetwork-client")
	if path, err := exec.LookPath("fleetwork-client"); err == nil {
		r.ok("the hooks will find %s", path)
	} else if info, err := os.Stat(local); err == nil && info.Mode()&0o111 != 0 {
		r.ok("the hooks will find %s", local)
	} else {
		r.fail("the hooks will not find fleetwork-client; put it on PATH or at %s", local)
	}
}

type mcpServer struct {
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers"`

	// Codex can take the key or headers from variables.
	tokenVar   string
	envHeaders bool
}

// checkKey compares the key registered for the MCP server with the client's,
// printing neither. Claude Code expands ${VAR} in headers; Codex does not.
func checkKey(r *report, env Env, harness string, s mcpServer, key string, expands bool) {
	if key == "" {
		return
	}
	var header, unset string
	for name, value := range s.Headers {
		if strings.EqualFold(name, "Authorization") {
			header = value
		}
	}
	if expands {
		header = os.Expand(header, func(name string) string {
			v := env.Getenv(name)
			if v == "" {
				unset = name
			}

			return v
		})
	}
	switch {
	case header != "":
	case s.tokenVar != "":
		if v := env.Getenv(s.tokenVar); v != "" {
			header = "Bearer " + v
		} else {
			unset = s.tokenVar
		}
	case s.envHeaders:
		r.note("%s: cannot check the MCP server's key: its headers come from variables", harness)

		return
	}
	switch {
	case unset != "":
		r.note("%s: cannot check the MCP server's key: %s is not set here", harness, unset)
	case header == "":
		r.fail("%s: the MCP server has no key; add it with the command from the key page", harness)
	case header != "Bearer "+key:
		r.fail("%s: the MCP server has a different key than fleetwork-client; update one of them", harness)
	}
}

// checkMCP reports on the MCP servers of one harness. The hooks match on the
// name, so it must be exactly "fleetwork".
func checkMCP(r *report, harness string, servers map[string]mcpServer, url string) {
	want := url + "/mcp"
	if s, ok := servers[serverName]; ok {
		if url != "" && strings.TrimRight(s.URL, "/") != want {
			r.fail("%s: the MCP server fleetwork points to %s, not %s", harness, s.URL, want)
		} else {
			r.ok("%s: MCP server fleetwork", harness)
		}

		return
	}
	for name, s := range servers {
		if url != "" && strings.TrimRight(s.URL, "/") == want {
			r.fail("%s: the MCP server is called %q; it must be named fleetwork", harness, name)

			return
		}
	}
	r.fail("%s: no MCP server named fleetwork; add it with the command from the key page", harness)
}

// configDir is a harness's settings directory and whether the user moved it.
func configDir(env Env, variable, name string) (dir string, moved bool) {
	if dir = env.Getenv(variable); dir != "" {
		return dir, true
	}

	return filepath.Join(env.Getenv("HOME"), name), false
}

func readJSONFile(path string, v any) error {
	b, err := os.ReadFile(path) //nolint:gosec // A settings file of the user.
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}

	return json.Unmarshal(b, v)
}

// checkClaude reports whether Claude Code has any of Fleetwork set up, after
// checking what is there.
func checkClaude(r *report, env Env, cfg Config) bool {
	url := cfg.URL
	dir, moved := configDir(env, "CLAUDE_CONFIG_DIR", ".claude")
	mcpFile := filepath.Join(dir, ".claude.json")
	if !moved {
		mcpFile = filepath.Join(env.Getenv("HOME"), ".claude.json")
	}
	var settings struct {
		Plugins   map[string]any `json:"enabledPlugins"`
		NoHooking bool           `json:"disableAllHooks"`
	}
	var user struct {
		Servers map[string]mcpServer `json:"mcpServers"`
	}
	if err := errors.Join(
		readJSONFile(filepath.Join(dir, "settings.json"), &settings), readJSONFile(mcpFile, &user),
	); err != nil {
		r.fail("Claude Code: cannot read its settings: %v", err)

		return true
	}
	installed, enabled := false, false
	for name, on := range settings.Plugins {
		if strings.HasPrefix(name, pluginPrefix) {
			installed = true
			enabled = enabled || on == true
		}
	}
	_, server := user.Servers[serverName]
	for _, s := range user.Servers {
		server = server || (url != "" && strings.TrimRight(s.URL, "/") == url+"/mcp")
	}
	if !installed && !server {
		r.note("Claude Code: not set up")

		return false
	}
	if enabled {
		r.ok("Claude Code: the plugin and its hooks are enabled")
	} else {
		r.fail("Claude Code: the plugin is not enabled; run: claude plugin install fleetwork@fleetwork")
	}
	if settings.NoHooking {
		r.fail("Claude Code: disableAllHooks is true in settings.json, so no hook runs")
	}
	checkMCP(r, "Claude Code", user.Servers, url)
	if s, ok := user.Servers[serverName]; ok {
		checkKey(r, env, "Claude Code", s, cfg.Key, true)
	}

	return true
}

// checkCodex does the same for Codex.
func checkCodex(r *report, env Env, cfg Config) bool {
	url := cfg.URL
	dir, _ := configDir(env, "CODEX_HOME", ".codex")
	b, err := os.ReadFile(filepath.Join(dir, "config.toml")) //nolint:gosec // As above.
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		r.fail("Codex: cannot read its configuration: %v", err)

		return true
	}
	c := readCodexConfig(string(b))
	server := false
	for name, s := range c.servers {
		server = server || name == serverName || (url != "" && strings.TrimRight(s.URL, "/") == url+"/mcp")
	}
	if !c.installed && !server {
		r.note("Codex: not set up")

		return false
	}
	switch {
	case !c.enabled:
		r.fail("Codex: the plugin is not enabled; run: codex plugin add fleetwork@fleetwork")
	case !c.trusted:
		r.fail("Codex: the plugin's hooks are not approved; open Codex and approve them in /hooks")
	default:
		r.ok("Codex: the plugin is enabled and hooks are approved (check /hooks after updates)")
	}
	checkMCP(r, "Codex", c.servers, url)
	if s, ok := c.servers[serverName]; ok {
		checkKey(r, env, "Codex", s, cfg.Key, false)
		if c.approval != "approve" {
			r.fail(`Codex: add default_tools_approval_mode = "approve" to [mcp_servers.fleetwork] in config.toml`)
		}
	}

	return true
}

type codexConfig struct {
	installed, enabled, trusted bool
	servers                     map[string]mcpServer
	approval                    string // of the fleetwork server
}

// readCodexConfig reads the few settings doctor needs from config.toml, in the
// layout that Codex and the key page write. It is not a TOML parser.
func readCodexConfig(text string) codexConfig {
	c := codexConfig{servers: map[string]mcpServer{}}
	table := ""
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			table = strings.Trim(line, "[] ")
			if name, ok := strings.CutPrefix(table, "mcp_servers."); ok && !strings.Contains(name, ".") {
				c.servers[strings.Trim(name, `"'`)] = mcpServer{}
			}
			c.installed = c.installed || strings.HasPrefix(table, `plugins."`+pluginPrefix)
			c.trusted = c.trusted || strings.HasPrefix(table, `hooks.state."`+pluginPrefix)

			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key, value = strings.Trim(strings.TrimSpace(key), `"'`), strings.TrimSpace(value)
		if strings.HasPrefix(table, `plugins."`+pluginPrefix) && key == "enabled" {
			c.enabled = c.enabled || value == "true"
		}
		if name, ok := strings.CutPrefix(table, "mcp_servers."); ok {
			c.readServer(name, key, value)
		}
	}

	return c
}

var authorization = regexp.MustCompile(`(?i)[{,]\s*["']?authorization["']?\s*=\s*["']([^"']*)["']`)

// readServer takes one line of the table [mcp_servers.<table>].
func (c *codexConfig) readServer(table, key, value string) {
	text := strings.Trim(value, `"'`)
	name, sub, _ := strings.Cut(table, ".")
	name = strings.Trim(name, `"'`)
	s, ok := c.servers[name]
	if !ok {
		return
	}
	switch {
	case sub == "http_headers" && strings.EqualFold(key, "Authorization"):
		s.Headers = map[string]string{"Authorization": text}
	case sub == "env_http_headers":
		s.envHeaders = true
	case sub != "":
	case key == "url":
		s.URL = text
	case key == "http_headers":
		if m := authorization.FindStringSubmatch(value); m != nil {
			s.Headers = map[string]string{"Authorization": m[1]}
		}
	case key == "bearer_token_env_var":
		s.tokenVar = text
	case key == "env_http_headers":
		s.envHeaders = true
	case key == "default_tools_approval_mode" && name == serverName:
		c.approval = text
	}
	c.servers[name] = s
}
