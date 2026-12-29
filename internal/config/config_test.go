package config

import (
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"fleetwork/internal/auth/ui"
)

func testHash(t *testing.T) string {
	t.Helper()
	h, err := ui.HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}

	return h
}

func env(t *testing.T, extra ...string) []string {
	t.Helper()

	return append([]string{
		"HOME=/root",
		"FW_PUBLIC_URL=https://fw.example.com",
		"FW_PASSWORD_HASH=" + testHash(t),
	}, extra...)
}

func TestDefaults(t *testing.T) {
	c, err := Load(env(t))
	if err != nil {
		t.Fatal(err)
	}
	if c.PublicURL != "https://fw.example.com" {
		t.Errorf("PublicURL = %q", c.PublicURL)
	}
	if !c.PasswordHash.Verify("correct horse") {
		t.Error("password hash not loaded")
	}
	if c.ListenAddr != ":8080" || c.DBPath != "/data/fleetwork.db" || len(c.TrustedProxies) != 0 {
		t.Errorf("unexpected defaults: %q %q %v", c.ListenAddr, c.DBPath, c.TrustedProxies)
	}
	if c.RetentionDays != 30 || c.IdleEnd != 4*time.Hour {
		t.Errorf("retention %d, idle end %s", c.RetentionDays, c.IdleEnd)
	}
	if c.UISessionIdle != 7*24*time.Hour || c.UISessionMax != 30*24*time.Hour {
		t.Errorf("UI session %s %s", c.UISessionIdle, c.UISessionMax)
	}
	if c.LogLevel != slog.LevelInfo || c.LogFormat != "text" {
		t.Errorf("log %v %q", c.LogLevel, c.LogFormat)
	}
}

func TestOverrides(t *testing.T) {
	c, err := Load(env(t,
		"FW_LISTEN_ADDR=127.0.0.1:9000", "FW_DB_PATH=/tmp/x.db",
		"FW_TRUSTED_PROXIES=10.0.0.0/8, 192.168.1.1,::1,::ffff:172.16.0.0/108",
		"FW_RETENTION_DAYS=5", "FW_IDLE_END_HOURS=2",
		"FW_UI_SESSION_IDLE_DAYS=1", "FW_UI_SESSION_MAX_DAYS=2",
		"FW_LOG_LEVEL=debug", "FW_LOG_FORMAT=json",
	))
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("192.168.1.1/32"),
		netip.MustParsePrefix("::1/128"),
		netip.MustParsePrefix("172.16.0.0/12"),
	}
	if !slices.Equal(c.TrustedProxies, want) {
		t.Errorf("TrustedProxies = %v", c.TrustedProxies)
	}
	if c.ListenAddr != "127.0.0.1:9000" || c.DBPath != "/tmp/x.db" || c.RetentionDays != 5 ||
		c.IdleEnd != 2*time.Hour || c.UISessionIdle != 24*time.Hour || c.UISessionMax != 48*time.Hour ||
		c.LogLevel != slog.LevelDebug || c.LogFormat != "json" {
		t.Errorf("unexpected config: %+v", c)
	}
}

func TestInvalidValuesNameTheVariableOnly(t *testing.T) {
	cases := map[string]string{
		"FW_PUBLIC_URL":           "ftp://sekrit.example",
		"FW_PASSWORD_HASH":        "sekrit-not-a-hash",
		"FW_LISTEN_ADDR":          "sekrit",
		"FW_TRUSTED_PROXIES":      "10.0.0.0/8,sekrit",
		"FW_RETENTION_DAYS":       "sekrit",
		"FW_IDLE_END_HOURS":       "-733",
		"FW_UI_SESSION_IDLE_DAYS": "0",
		"FW_UI_SESSION_MAX_DAYS":  "99999999",
		"FW_LOG_LEVEL":            "sekrit",
		"FW_LOG_FORMAT":           "sekrit",
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Load(env(t, name+"="+value))
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), name) {
				t.Errorf("error does not name the variable: %v", err)
			}
			if value != "0" && strings.Contains(err.Error(), value) {
				t.Errorf("error leaks the value: %v", err)
			}
		})
	}
}

func TestUnknownVariable(t *testing.T) {
	for _, v := range []string{"FW_X=sekrit", "FW_X="} {
		_, err := Load(env(t, v))
		if err == nil || !strings.Contains(err.Error(), "FW_X") || strings.Contains(err.Error(), "sekrit") {
			t.Errorf("Load(%q) error = %v", v, err)
		}
	}
}

func TestPasswordHashSources(t *testing.T) {
	hash := testHash(t)
	file := filepath.Join(t.TempDir(), "hash")
	if err := os.WriteFile(file, []byte(hash+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := "FW_PUBLIC_URL=https://fw.example.com"

	c, err := Load([]string{base, "FW_PASSWORD_HASH_FILE=" + file})
	if err != nil || !c.PasswordHash.Verify("correct horse") {
		t.Fatalf("hash from file: %v", err)
	}
	if _, err := Load([]string{base}); err == nil || !strings.Contains(err.Error(), "FW_PASSWORD_HASH") {
		t.Errorf("neither: %v", err)
	}
	if _, err := Load([]string{base, "FW_PASSWORD_HASH=" + hash, "FW_PASSWORD_HASH_FILE=" + file}); err == nil {
		t.Error("both: expected an error")
	}
	_, err = Load([]string{base, "FW_PASSWORD_HASH_FILE=/nonexistent/sekrit"})
	if err == nil || !strings.Contains(err.Error(), "FW_PASSWORD_HASH_FILE") || strings.Contains(err.Error(), "sekrit") {
		t.Errorf("missing file: %v", err)
	}
}

func TestPublicURL(t *testing.T) {
	ok := map[string]string{
		"http://127.0.0.1:8080":       "http://127.0.0.1:8080",
		"http://localhost":            "http://localhost",
		"http://[::1]:8080":           "http://[::1]:8080",
		"http://[0:0:0:0:0:0:0:1]":    "http://[::1]",
		"https://[2001:DB8:0::01]":    "https://[2001:db8::1]",
		"https://[::ffff:192.0.2.1]":  "https://[::ffff:c000:201]",
		"http://[::ffff:127.0.0.1]":   "http://[::ffff:7f00:1]",
		"https://FW.example.com:443/": "https://fw.example.com",
		"https://fw.example.com:0443": "https://fw.example.com",
		"https://fw.example.com:8443": "https://fw.example.com:8443",
		"https://xn--mnchen-3ya.test": "https://xn--mnchen-3ya.test",
	}
	for in, want := range ok {
		c, err := Load([]string{"FW_PUBLIC_URL=" + in, "FW_PASSWORD_HASH=" + testHash(t)})
		if err != nil || c.PublicURL != want {
			t.Errorf("%s: got %q, %v", in, c.PublicURL, err)
		}
	}
	bad := []string{
		"", "http://example.com", "http://10.0.0.1", "fw.example.com",
		"https://user:pw@fw.example.com", "https://fw.example.com/sub",
		"https://fw.example.com?q=1", "https://fw.example.com#f", "https://",
		"https://münchen.test", "https://m%C3%BCnchen.test",
		"https://[fe80::1%25eth0]", "https://fw.example.com:99999",
	}
	for _, in := range bad {
		if _, err := Load([]string{"FW_PUBLIC_URL=" + in, "FW_PASSWORD_HASH=" + testHash(t)}); err == nil {
			t.Errorf("%q: expected an error", in)
		}
	}
}

// The file may hold what `fleetwork hash-password` printed.
func TestPasswordHashFileAsPrinted(t *testing.T) {
	hash := testHash(t)
	for _, content := range []string{
		"FW_PASSWORD_HASH='" + hash + "'\n",
		"FW_PASSWORD_HASH=" + hash,
		"FW_PASSWORD_HASH=\"" + hash + "\"\r\n",
	} {
		file := filepath.Join(t.TempDir(), "hash")
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		c, err := Load([]string{"FW_PUBLIC_URL=https://fw.example.com", "FW_PASSWORD_HASH_FILE=" + file})
		if err != nil || !c.PasswordHash.Verify("correct horse") {
			t.Errorf("%.20q: %v", content, err)
		}
	}
}
