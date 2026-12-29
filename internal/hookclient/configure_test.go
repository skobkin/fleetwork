package hookclient

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigure(t *testing.T) {
	e := newTestEnv(t, "")
	path := filepath.Join(e.home, "config", "fleetwork", "client.json")
	if got := ConfigPath(e.env()); got != path {
		t.Fatalf("path %q", got)
	}
	// An older file with loose permissions is replaced.
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Configure(e.env(), "https://fw.example.test/", "-", strings.NewReader(testKey+"\n")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v %v", info.Mode(), err)
	}
	c, err := LoadConfig(e.env())
	if err != nil || c.URL != "https://fw.example.test" || c.Key != testKey {
		t.Errorf("config %+v %v", c, err)
	}

	delete(e.vars, "XDG_CONFIG_HOME")
	if got := ConfigPath(e.env()); got != filepath.Join(e.home, ".config", "fleetwork", "client.json") {
		t.Errorf("default path %q", got)
	}
}

func TestConfigureRejects(t *testing.T) {
	e := newTestEnv(t, "")
	for _, c := range []struct{ url, key, want string }{
		{"", testKey, "--url"},
		{"fw.example.test", testKey, "https"},
		{"http://fw.example.test", testKey, "https"},
		{"https://user:pw@fw.example.test", testKey, "--url"},
		{"https://fw.example.test/?a=1", testKey, "--url"},
		{"https://fw.example.test", "", "--key"},
		{"https://fw.example.test", "has space " + testKey, "key"},
	} {
		err := Configure(e.env(), c.url, c.key, strings.NewReader(""))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q %q: %v", c.url, c.key, err)
		}
		if err != nil && strings.Contains(err.Error(), "SECRETKEY") {
			t.Errorf("the key is in the error: %v", err)
		}
	}
	for _, url := range []string{"http://127.0.0.1:8080", "http://localhost:8080", "http://[::1]:8080"} {
		if err := Configure(e.env(), url, testKey, nil); err != nil {
			t.Errorf("%s: %v", url, err)
		}
	}
}

func TestConfigureAutoUpdate(t *testing.T) {
	e := newTestEnv(t, "")
	if err := SetAutoUpdate(e.env(), false); err == nil || !strings.Contains(err.Error(), "--url") {
		t.Fatalf("without a configuration: %v", err)
	}
	configure := func() {
		t.Helper()
		if err := Configure(e.env(), "https://fw.example.test", testKey, nil); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(want bool) {
		t.Helper()
		c, err := LoadConfig(e.env())
		if err != nil || c.AutoUpdates() != want || c.Key != testKey {
			t.Errorf("auto-update %v, %v, want %v", c.AutoUpdates(), err, want)
		}
	}
	configure()
	expect(true)
	for _, on := range []bool{false, true, false} {
		if err := SetAutoUpdate(e.env(), on); err != nil {
			t.Fatal(err)
		}
		expect(on)
		configure() // a new key keeps the choice
		expect(on)
	}
}

// A hand-edited switch must not stop the reports.
func TestInvalidAutoUpdate(t *testing.T) {
	for value, want := range map[string]bool{
		`true`: true, `false`: false, `"off"`: false, `"true"`: false, `0`: false, `null`: false, `{}`: false,
	} {
		srv := newFakeServer(t)
		e := newTestEnv(t, "")
		write(t, ConfigPath(e.env()), `{"url":"`+srv.URL+`","key":"`+testKey+`","auto_update":`+value+`}`)
		c, err := LoadConfig(e.env())
		if err != nil || c.AutoUpdates() != want {
			t.Errorf("%s: %v %v", value, c.AutoUpdates(), err)
		}
		e.run(t, "claude", false, payload(t, map[string]any{"hook_event_name": "Stop"}))
		if srv.count() != 1 {
			t.Errorf("%s: nothing was reported", value)
		}
	}
}
