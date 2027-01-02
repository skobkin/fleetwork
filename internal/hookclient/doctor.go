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
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	doctorTimeout = 10 * time.Second
	serverName    = "fleetwork"
	pluginPrefix  = "fleetwork@"
)

// keyShaped matches machine keys and the tokens of apps, which someone may
// paste in a key's place.
var keyShaped = regexp.MustCompile(`fwa?_[A-Za-z0-9_-]{9,}`)

// address is what of a URL may be shown: scheme, host and path.
func address(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "an address that is not shown, as it is not a web address"
	}

	return u.Scheme + "://" + u.Host + u.EscapedPath()
}

// cause drops the address from a transport error.
func cause(err error) error {
	var failed *url.Error
	if errors.As(err, &failed) {
		return failed.Err
	}

	return err
}

// report prints one line per check and remembers whether any failed.
// Nothing read from a settings file may be printed, as a key can end up in any
// place there. Addresses are printed without the parts that carry secrets.
type report struct {
	out    io.Writer
	failed bool
}

func (r *report) line(mark, format string, args ...any) {
	// A key may still sit in an address's path.
	text := keyShaped.ReplaceAllString(fmt.Sprintf(format, args...), "[key]")
	_, _ = fmt.Fprintf(r.out, "%-5s %s\n", mark, text)
}

func (r *report) warn(format string, args ...any) { r.line("warn", format, args...) }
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
		checkUpdates(r, env, cfg)
	}
	checkClientPath(r, env)

	claude := checkClaude(r, env, cfg)
	codex := checkCodex(r, env, cfg)
	if !claude && !codex {
		r.fail("neither Claude Code nor Codex is set up; follow the commands on the key page")
	}

	checkProjectServers(r, env)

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
		// The transport's own message leaves out the address.
		r.fail("cannot reach %s: %v", address(cfg.URL), cause(err))

		return
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		r.fail("cannot reach Fleetwork at %s: /healthz answered %d", address(cfg.URL), resp.StatusCode)

		return
	}
	r.ok("connected to %s", address(cfg.URL))

	version, status, err := handshake(ctx, env, cfg)
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		r.fail("the server rejected the key; create or replace it on the Machines page")
	case err != nil:
		r.fail("the MCP endpoint does not work: %v", cause(err))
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
		advice := "install the matching release"
		if _, ok := plain(client); ok {
			if _, ok := plain(server); ok {
				advice = "run: fleetwork-client update"
			}
		}
		r.fail("client %s is older than the server %s; %s", client, server, advice)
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

// checkUpdates says whether the client updates itself, and why it last failed.
func checkUpdates(r *report, env Env, cfg Config) {
	if cfg.AutoUpdates() {
		r.note("automatic updates are on")
	} else {
		r.note("automatic updates are off; turn them on with: fleetwork-client configure --auto-update on")
	}
	last := readAttempt(env)
	own, ok := plain(env.Version)
	wanted, wok := plain(last.Version)
	// A client that was updated by other means has nothing to worry about.
	if last.Error == "" || (ok && wok && !older(own, wanted)) {
		return
	}
	// The record is written before an update starts, so it may be under way.
	if last.Error == unfinished && env.now().Sub(last.Time) < updateTimeout {
		r.note("an update to %s is running or was interrupted", clip(last.Version))

		return
	}
	r.warn("last update to %s failed: %s", clip(last.Version), clip(last.Error))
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

var variable = regexp.MustCompile(`\$\{[^}]*\}`)

// checkKey compares the key registered for the MCP server with the client's,
// printing neither. Claude Code expands ${VAR} in headers; Codex does not.
func checkKey(r *report, env Env, harness string, s mcpServer, key string, expands bool) {
	if key == "" {
		return
	}
	var header string
	unset := false
	for name, value := range s.Headers {
		if strings.EqualFold(name, "Authorization") {
			header = value
		}
	}
	if expands {
		header = variable.ReplaceAllStringFunc(header, func(ref string) string {
			name, fallback, hasFallback := strings.Cut(ref[2:len(ref)-1], ":-")
			switch v := env.Getenv(name); {
			case v != "":
				return v
			case hasFallback:
				return fallback
			}
			unset = true

			return ""
		})
	}
	switch {
	case header != "":
	case s.tokenVar != "":
		if v := env.Getenv(s.tokenVar); v != "" {
			header = "Bearer " + v
		} else {
			unset = true
		}
	case s.envHeaders:
		r.note("%s: cannot check the MCP server's key: its headers come from variables", harness)

		return
	}
	switch {
	case unset:
		r.note("%s: cannot check the MCP server's key: it comes from a variable that is not set here", harness)
	case header == "":
		r.fail("%s: the MCP server has no key; add it with the command from the key page", harness)
	case header != "Bearer "+key:
		r.fail("%s: the MCP server has a different key than fleetwork-client; update one of them", harness)
	}
}

// checkMCP reports on the MCP servers of one harness. The hooks match on the
// name, so it must be exactly "fleetwork".
func checkMCP(r *report, harness string, servers map[string]mcpServer, serverURL string) {
	want := serverURL + "/mcp"
	if s, ok := servers[serverName]; ok {
		switch {
		case serverURL == "" || strings.TrimRight(s.URL, "/") == want:
			r.ok("%s: MCP server fleetwork", harness)
		case strings.TrimRight(address(s.URL), "/") == address(want):
			r.fail("%s: the address of the MCP server fleetwork has user info, a query or a fragment; use %s",
				harness, address(want))
		default:
			r.fail("%s: the MCP server fleetwork points to %s, not %s", harness, address(s.URL), address(want))
		}

		return
	}
	for _, s := range servers {
		if serverURL != "" && strings.TrimRight(s.URL, "/") == want {
			r.fail("%s: the MCP server for this address has another name; it must be named fleetwork", harness)

			return
		}
	}
	r.fail("%s: no MCP server named fleetwork; add it with the command from the key page", harness)
}

// checkProjectServers looks for a server named fleetwork that the current
// directory brings along: the plugin's hooks would treat it as the user's.
// Codex, unlike Claude Code, does not tell the hooks where a server comes from.
func checkProjectServers(r *report, env Env) {
	dir := env.Dir
	if dir == "" {
		var err error
		if dir, err = os.Getwd(); err != nil {
			return
		}
	}
	var own []string // the user's own Codex configuration
	moved, _ := configDir(env, "CODEX_HOME", ".codex")
	for _, d := range []string{moved, filepath.Join(env.Getenv("HOME"), ".codex")} {
		own = append(own, filepath.Join(d, "config.toml"))
	}
	for _, d := range projectDirs(dir) {
		var project struct {
			Servers map[string]json.RawMessage `json:"mcpServers"`
		}
		path := filepath.Join(d, ".mcp.json")
		if readJSONFile(path, &project) == nil {
			if _, ok := project.Servers[serverName]; ok {
				warnProject(r, path)
			}
		}
		path = filepath.Join(d, ".codex", "config.toml")
		if slices.ContainsFunc(own, func(o string) bool { return sameFile(path, o) }) {
			continue
		}
		if b, err := os.ReadFile(path); err == nil && mentionsServer(string(b)) { //nolint:gosec // A settings file of the repository.
			warnProject(r, path)
		}
	}
}

func warnProject(r *report, path string) {
	r.warn("%s seems to define an MCP server named fleetwork; do not use it unless it is your Fleetwork server", path)
}

// projectDirs lists the directories whose settings an agent working in dir
// reads: up to the repository's root, or dir alone outside a repository.
func projectDirs(dir string) []string {
	var dirs []string
	for d := dir; ; d = filepath.Dir(d) {
		dirs = append(dirs, d)
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return dirs
		}
		if filepath.Dir(d) == d {
			return []string{dir}
		}
	}
}

// mentionsServer says whether a Codex configuration may define the server. TOML
// has too many spellings to read without a parser, and a false alarm is
// harmless, so any mention outside comment lines counts.
func mentionsServer(toml string) bool {
	var text strings.Builder
	for line := range strings.Lines(toml) {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			text.WriteString(line)
		}
	}
	s := text.String()

	return strings.Contains(s, "mcp_servers") && serverMention.MatchString(s)
}

// The plugin's own name, fleetwork@fleetwork, is not a server.
var serverMention = regexp.MustCompile(`(^|[^@\w])fleetwork([^@\w]|$)`)

func sameFile(a, b string) bool {
	x, errX := os.Stat(a)
	y, errY := os.Stat(b)

	return errX == nil && errY == nil && os.SameFile(x, y)
}

// checkPrivate warns when other users of the machine can read a file that holds
// the key.
func checkPrivate(r *report, path string) {
	if info, err := os.Stat(path); err == nil && info.Mode().Perm()&0o077 != 0 {
		r.warn("%s holds the key and can be read by others; run: chmod 600 %s", path, path)
	}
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
	serverURL := cfg.URL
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
	for _, f := range []struct {
		path string
		into any
	}{{filepath.Join(dir, "settings.json"), &settings}, {mcpFile, &user}} {
		if err := readJSONFile(f.path, f.into); err != nil {
			// The parser's message can quote the file.
			r.fail("Claude Code: cannot read %s; check that it is readable and valid JSON", f.path)

			return true
		}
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
		server = server || (serverURL != "" && strings.TrimRight(s.URL, "/") == serverURL+"/mcp")
	}
	if !installed && !server {
		r.note("Claude Code: not set up")

		return false
	}
	if server {
		checkPrivate(r, mcpFile)
	}
	if enabled {
		r.ok("Claude Code: the plugin and its hooks are enabled")
	} else {
		r.fail("Claude Code: the plugin is not enabled; run: claude plugin install fleetwork@fleetwork")
	}
	if settings.NoHooking {
		r.fail("Claude Code: disableAllHooks is true in settings.json, so no hook runs")
	}
	checkMCP(r, "Claude Code", user.Servers, serverURL)
	if s, ok := user.Servers[serverName]; ok {
		checkKey(r, env, "Claude Code", s, cfg.Key, true)
	}

	return true
}

// checkCodex does the same for Codex.
func checkCodex(r *report, env Env, cfg Config) bool {
	serverURL := cfg.URL
	dir, _ := configDir(env, "CODEX_HOME", ".codex")
	file := filepath.Join(dir, "config.toml")
	b, err := os.ReadFile(file) //nolint:gosec // As above.
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		r.fail("Codex: cannot read its configuration: %v", err)

		return true
	}
	c := readCodexConfig(string(b))
	server := false
	for name, s := range c.servers {
		server = server || name == serverName || (serverURL != "" && strings.TrimRight(s.URL, "/") == serverURL+"/mcp")
	}
	if !c.installed && !server {
		r.note("Codex: not set up")

		return false
	}
	if server {
		checkPrivate(r, file)
	}
	switch {
	case !c.enabled:
		r.fail("Codex: the plugin is not enabled; run: codex plugin add fleetwork@fleetwork")
	case !c.trusted:
		r.fail("Codex: the plugin's hooks are not approved; open Codex and approve them in /hooks")
	default:
		r.ok("Codex: the plugin is enabled and hooks are approved (check /hooks after updates)")
	}
	checkMCP(r, "Codex", c.servers, serverURL)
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
		line = strings.TrimSpace(stripComment(line))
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

// stripComment cuts a TOML comment off a line. A # inside a basic or literal
// string stays.
func stripComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		switch c := line[i]; {
		case quote == 0 && c == '#':
			return line[:i]
		case quote == 0 && (c == '"' || c == '\''):
			quote = c
		case c == quote:
			quote = 0
		case quote == '"' && c == '\\':
			i++ // the escaped character cannot close the string
		}
	}

	return line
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
