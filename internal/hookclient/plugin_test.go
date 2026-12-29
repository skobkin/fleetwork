package hookclient

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"fleetwork/internal/hookproto"
)

type hookFile struct {
	Hooks map[string][]struct {
		Matcher string `json:"matcher"`
		Hooks   []struct {
			Type    string `json:"type"`
			Command string `json:"command"`
			Timeout int    `json:"timeout"`
			Async   bool   `json:"async"`
		} `json:"hooks"`
	} `json:"hooks"`
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", path))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

func command(harness, extra string) string {
	return `exec /bin/sh -c 'exec 2>/dev/null; trap "exit 0" EXIT; ` +
		`set -f; IFS=:; c="$HOME/.local/bin/fleetwork-client"; for d in $PATH; do ` +
		`case $d in /*) if [ -f "$d/fleetwork-client" ] && [ -x "$d/fleetwork-client" ]; then ` +
		`c="$d/fleetwork-client"; break; fi ;; esac; done; ` +
		`case $c in /*) [ -x "$c" ] && "$c" hook ` + harness + extra + ` ;; esac; exit 0'`
}

// forEachShell runs a test with the hook command as a harness starts it, and
// with its script run by each other shell that /bin/sh may be.
func forEachShell(t *testing.T, test func(t *testing.T, hook func(harness, extra string) *exec.Cmd)) {
	t.Helper()
	t.Run("system", func(t *testing.T) {
		test(t, func(harness, extra string) *exec.Cmd {
			return exec.Command("sh", "-c", command(harness, extra))
		})
	})
	for _, shell := range []string{"bash", "busybox"} {
		t.Run(shell, func(t *testing.T) {
			binary, err := exec.LookPath(shell)
			if err != nil {
				t.Skip("not installed")
			}
			// Run as "sh", which is how these shells know to behave like it.
			sh := filepath.Join(t.TempDir(), "sh")
			if err := os.Symlink(binary, sh); err != nil {
				t.Fatal(err)
			}
			test(t, func(harness, extra string) *exec.Cmd {
				script, ok := strings.CutPrefix(command(harness, extra), "exec /bin/sh -c '")
				if !ok {
					t.Fatal("unexpected command")
				}

				return exec.Command(sh, "-c", strings.TrimSuffix(script, "'"))
			})
		})
	}
}

func TestPluginHooks(t *testing.T) {
	common := []string{
		"SessionStart", "SessionEnd", "UserPromptSubmit", "PreToolUse", "PostToolUse", "PermissionRequest",
		"Stop", "Interrupt", "SubagentStart", "SubagentStop",
	}
	events := map[string][]string{
		"claude": append(slices.Clone(common),
			"PostToolUseFailure", "PermissionDenied", "Notification", "StopFailure", "UserPromptExpansion"),
		"codex": common,
	}
	for harness, want := range events {
		var f hookFile
		readJSON(t, "plugin/hooks/"+harness+".json", &f)
		got := slices.Sorted(maps.Keys(f.Hooks))
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s events: %v", harness, got)
		}
		for event, groups := range f.Hooks {
			if event != "PreToolUse" && len(groups) != 1 {
				t.Errorf("%s %s: %d entries would send duplicates", harness, event, len(groups))
			}
			for _, g := range groups {
				h := g.Hooks[0]
				plan := event == "PreToolUse" && g.Matcher != ""
				extra := ""
				if plan {
					extra = " plan"
				}
				if len(g.Hooks) != 1 || h.Type != "command" || h.Command != command(harness, extra) {
					t.Errorf("%s %s: command %q", harness, event, h.Command)
				}
				if h.Async != (event == "PreToolUse" && !plan || event == "UserPromptExpansion") {
					t.Errorf("%s %s: async %v", harness, event, h.Async)
				}
				// Codex allows 3 s at most for these two; the client needs up to 2.5 s.
				short := event == "SessionEnd" || event == "Interrupt"
				if h.Timeout < 3 || (short && h.Timeout != 3) {
					t.Errorf("%s %s: timeout %d", harness, event, h.Timeout)
				}
			}
		}
		pre := f.Hooks["PreToolUse"]
		if len(pre) != 2 || pre[1].Matcher != "" {
			t.Fatalf("%s PreToolUse: %+v", harness, pre)
		}
		re := regexp.MustCompile(pre[0].Matcher)
		for tool, match := range map[string]bool{
			hookproto.ToolPlanSet: true, hookproto.ToolPlanUpdate: true,
			"Bash": false, "mcp__other__plan_set": false, "mcp__fleetwork__plan_settings": false,
		} {
			if re.MatchString(tool) != match {
				t.Errorf("%s matcher on %s", harness, tool)
			}
		}
	}
}

// Each of these puts a question to the user, which the server shows as waiting.
func TestPluginReportsQuestions(t *testing.T) {
	var f hookFile
	readJSON(t, "plugin/hooks/claude.json", &f)
	got := strings.Split(f.Hooks[hookproto.EventNotification][0].Matcher, "|")
	want := []string{"permission_prompt", "elicitation_dialog", "elicitation_url_dialog", "agent_needs_input"}
	if !slices.Equal(got, want) {
		t.Errorf("notifications: %v", got)
	}
}

func TestPluginManifests(t *testing.T) {
	// Both harnesses load hooks/hooks.json by default, which would add to these.
	if _, err := os.Stat("../../plugin/hooks/hooks.json"); err == nil {
		t.Error("plugin/hooks/hooks.json would be loaded by both harnesses")
	}
	var claude, codex struct {
		Name, Version, Hooks, Skills, License string
	}
	readJSON(t, "plugin/.claude-plugin/plugin.json", &claude)
	readJSON(t, "plugin/.codex-plugin/plugin.json", &codex)
	if claude.Name != "fleetwork" || claude.Hooks != "./hooks/claude.json" || claude.License != "MIT" {
		t.Errorf("claude: %+v", claude)
	}
	if codex.Name != "fleetwork" || codex.Hooks != "./hooks/codex.json" || codex.Skills != "./skills/" {
		t.Errorf("codex: %+v", codex)
	}
	var market struct {
		Name    string
		Plugins []struct{ Name, Source, Version string }
	}
	readJSON(t, ".claude-plugin/marketplace.json", &market)
	if market.Name != "fleetwork" || len(market.Plugins) != 1 || market.Plugins[0].Source != "./plugin" {
		t.Fatalf("marketplace: %+v", market)
	}
	// With a version, Claude Code ignores plugin changes until it is raised.
	if claude.Version != "" || codex.Version != "" || market.Plugins[0].Version != "" {
		t.Errorf("versions %q %q %q, want none", claude.Version, codex.Version, market.Plugins[0].Version)
	}
	skill, err := os.ReadFile("../../plugin/skills/fleetwork/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(skill), "\n"); n >= 60 {
		t.Errorf("skill has %d lines", n)
	}
}

func TestHookCommandWithoutClient(t *testing.T) {
	forEachShell(t, func(t *testing.T, hook func(string, string) *exec.Cmd) {
		home := t.TempDir()
		cmd := hook("claude", "")
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		if err != nil || len(out) != 0 {
			t.Errorf("%v %q", err, out)
		}
		// Installed outside PATH, it is still found.
		bin := filepath.Join(home, ".local", "bin", "fleetwork-client")
		write(t, bin, "#!/bin/sh\necho \"$@\"\n")
		if err := os.Chmod(bin, 0o700); err != nil {
			t.Fatal(err)
		}
		cmd = hook("codex", " plan")
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
		out, err = cmd.CombinedOutput()
		if err != nil || string(out) != "hook codex plan\n" {
			t.Errorf("%v %q", err, out)
		}
	})
}

// Both harnesses read exit code 2 as "block", so no way for the client to die
// may reach them.
func TestHookCommandSurvivesACrashingClient(t *testing.T) {
	forEachShell(t, func(t *testing.T, hook func(string, string) *exec.Cmd) {
		for name, script := range map[string]string{
			"exit 2":        "echo crash >&2; exit 2",
			"killed":        "echo crash >&2; kill -KILL $$",
			"segfault":      "kill -SEGV $$",
			"aborted":       "kill -ABRT $$",
			"not a program": "",
		} {
			t.Run(name, func(t *testing.T) {
				home := t.TempDir()
				bin := filepath.Join(home, ".local", "bin", "fleetwork-client")
				content := "#!/bin/sh\n" + script + "\n"
				if script == "" {
					content = "#!/does/not/exist\n"
				}
				write(t, bin, content)
				if err := os.Chmod(bin, 0o700); err != nil {
					t.Fatal(err)
				}
				cmd := hook("claude", "")
				cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
				var stdout, stderr bytes.Buffer
				cmd.Stdout, cmd.Stderr = &stdout, &stderr
				if err := cmd.Run(); err != nil || stdout.Len() != 0 || stderr.Len() != 0 {
					t.Errorf("%v, stdout %q, stderr %q", err, stdout.String(), stderr.String())
				}
			})
		}
	})
}

// The shells that /bin/sh may be.
var shells = map[string]string{"dash": "dash", "bash": "bash", "busybox": "busybox"}

// A relative PATH entry would run a file of the repository the agent works in.
func TestHookCommandRunsOnlyAbsoluteClients(t *testing.T) {
	forEachShell(t, func(t *testing.T, hook func(string, string) *exec.Cmd) {
		home, repo, tools := t.TempDir(), t.TempDir(), t.TempDir()
		client := func(path, says string) {
			write(t, path, "#!/bin/sh\necho "+says+"\n")
			if err := os.Chmod(path, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		client(filepath.Join(repo, "bin", "fleetwork-client"), "planted")
		client(filepath.Join(repo, "fleetwork-client"), "planted")
		run := func(path string) string {
			cmd := hook("claude", "")
			cmd.Dir = repo
			cmd.Env = []string{"HOME=" + home, "PATH=" + path}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Errorf("PATH=%s: %v %q", path, err, out)
			}

			return string(out)
		}
		relative := []string{"bin:" + tools, ".:" + tools, ":" + tools, tools + ":", "./bin:" + tools}
		for _, path := range relative {
			if out := run(path); out != "" {
				t.Errorf("PATH=%s without an installed client: %q", path, out)
			}
		}
		client(filepath.Join(home, ".local", "bin", "fleetwork-client"), "installed")
		for _, path := range append(relative, tools) {
			if out := run(path); out != "installed\n" {
				t.Errorf("PATH=%s: %q", path, out)
			}
		}
		onPath := t.TempDir()
		client(filepath.Join(onPath, "fleetwork-client"), "on-path")
		if out := run(onPath + ":" + tools); out != "on-path\n" {
			t.Errorf("absolute PATH entry: %q", out)
		}
	})
}

// The harness's shell must not look "sh" up in PATH, or a relative entry would
// run the repository's.
func TestHookCommandDoesNotUseAShellFromPath(t *testing.T) {
	for shell := range shells {
		t.Run(shell, func(t *testing.T) {
			binary, err := exec.LookPath(shells[shell])
			if err != nil {
				t.Skip("not installed")
			}
			// Some shells choose their personality by the name they run as.
			outer := filepath.Join(t.TempDir(), "sh")
			if err := os.Symlink(binary, outer); err != nil {
				t.Fatal(err)
			}
			home, repo := t.TempDir(), t.TempDir()
			for _, path := range []string{filepath.Join(repo, "bin", "sh"), filepath.Join(repo, "sh")} {
				write(t, path, "#!/bin/sh\necho planted\n")
				if err := os.Chmod(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			for _, path := range []string{"bin:/usr/bin:/bin", ".:/usr/bin:/bin", ":/usr/bin", "./bin"} {
				cmd := exec.Command(outer, "-c", command("claude", ""))
				cmd.Dir = repo
				cmd.Env = []string{"HOME=" + home, "PATH=" + path}
				if out, err := cmd.CombinedOutput(); err != nil || len(out) != 0 {
					t.Errorf("PATH=%s: %v %q", path, err, out)
				}
			}
		})
	}
}

// With a relative HOME the fallback path lies in the repository.
func TestHookCommandIgnoresARelativeHome(t *testing.T) {
	forEachShell(t, func(t *testing.T, hook func(string, string) *exec.Cmd) {
		repo := t.TempDir()
		for _, dir := range []string{"rel", "."} {
			bin := filepath.Join(repo, dir, ".local", "bin", "fleetwork-client")
			write(t, bin, "#!/bin/sh\necho planted\n")
			if err := os.Chmod(bin, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		for _, home := range []string{"rel", ".", ""} {
			cmd := hook("claude", "")
			cmd.Dir = repo
			cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin"}
			if out, err := cmd.CombinedOutput(); err != nil || len(out) != 0 {
				t.Errorf("HOME=%q: %v %q", home, err, out)
			}
		}
	})
}
