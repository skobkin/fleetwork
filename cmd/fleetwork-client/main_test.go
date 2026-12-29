package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommands(t *testing.T) {
	home := t.TempDir()
	vars := map[string]string{"HOME": home, "XDG_STATE_HOME": filepath.Join(home, "state")}
	exec := func(stdin string, args ...string) (int, string, string) {
		var out, errOut bytes.Buffer
		code := run(args, strings.NewReader(stdin), &out, &errOut, func(k string) string { return vars[k] })

		return code, out.String(), errOut.String()
	}

	if strings.Contains(usage, "--background") {
		t.Error("the hooks' own form is in the usage text")
	}
	// hook is silent and succeeds whatever it is given.
	for _, args := range [][]string{{"hook"}, {"hook", "claude"}, {"hook", "nope"}, {"hook", "codex", "plan", "x"}} {
		if code, out, errOut := exec("garbage", args...); code != 0 || out != "" || errOut != "" {
			t.Errorf("%v: %d %q %q", args, code, out, errOut)
		}
	}
	for _, args := range [][]string{{}, {"frobnicate"}, {"configure", "--nope"}, {"configure"}, {"doctor", "x"}} {
		if code, _, errOut := exec("", args...); code != 1 || errOut == "" {
			t.Errorf("%v: %d %q", args, code, errOut)
		}
	}
	if code, out, _ := exec("", "doctor"); code != 1 || !strings.Contains(out, "configure") {
		t.Errorf("doctor without config: %d %q", code, out)
	}
	code, out, errOut := exec("fw_key\n", "configure", "--url", "https://fw.example.test", "--key", "-")
	if code != 0 || !strings.Contains(out, "Automatic updates are on") || !strings.Contains(out, "client.json") || strings.Contains(out+errOut, "fw_key") {
		t.Errorf("configure: %d %q %q", code, out, errOut)
	}
	if code, out, errOut := exec("", "version"); code != 0 || out != "dev\n" || errOut != "" {
		t.Errorf("version: %d %q %q", code, out, errOut)
	}
	if code, out, _ := exec("", "configure", "--auto-update", "off"); code != 0 || !strings.Contains(out, "off") {
		t.Errorf("auto-update off: %d %q", code, out)
	}
	if code, out, _ := exec("", "configure", "--url", "https://fw.example.test", "--key", "fw_key",
		"--auto-update", "on"); code != 0 || !strings.Contains(out, "on") {
		t.Errorf("auto-update on: %d %q", code, out)
	}
	// Every configure says what was saved: the choice stays with a readable
	// file, and is lost with a broken one.
	again := []string{"configure", "--url", "https://fw.example.test", "--key", "fw_key"}
	exec("", "configure", "--auto-update", "off")
	if code, out, _ := exec("", again...); code != 0 || !strings.Contains(out, "Automatic updates are off") {
		t.Errorf("kept off: %d %q", code, out)
	}
	path := filepath.Join(home, ".config", "fleetwork", "client.json")
	if err := os.WriteFile(path, []byte(`{"auto_update": false,`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := exec("", again...); code != 0 || !strings.Contains(out, "Automatic updates are on") {
		t.Errorf("broken file: %d %q", code, out)
	}
	for _, args := range [][]string{
		{"configure", "--auto-update", "maybe"},
		{"configure", "--auto-update", ""},
		{"configure", "--auto-update", "off", "--url", "https://fw.example.test"},
		{"version", "x"},
		{"update", "x"},
		{"update", "--background"},
	} {
		if code, _, errOut := exec("", args...); code != 1 || errOut == "" {
			t.Errorf("%v: %d %q", args, code, errOut)
		}
	}
	// The hooks' own form says nothing, whatever it is given.
	if code, out, errOut := exec("", "update", "--background", "nonsense"); code != 0 || out != "" || errOut != "" {
		t.Errorf("update --background: %d %q %q", code, out, errOut)
	}
	// No server is here to ask.
	exec("", "configure", "--url", "http://127.0.0.1:1", "--key", "fw_key")
	if code, _, errOut := exec("", "update"); code != 1 || strings.Count(errOut, "\n") != 1 {
		t.Errorf("update: %d %q", code, errOut)
	}
}
