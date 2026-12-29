package hookclient

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

// Config is what `fleetwork-client configure` saves.
type Config struct {
	URL string `json:"url"`
	Key string `json:"key"`
	// AutoUpdate is kept as written: a bad value must not break reporting.
	AutoUpdate json.RawMessage `json:"auto_update,omitempty"`
}

// AutoUpdates reports whether the client updates itself: it does if the choice
// was never saved, and does not for any saved value but true.
func (c Config) AutoUpdates() bool {
	return len(c.AutoUpdate) == 0 || string(c.AutoUpdate) == "true"
}

// ConfigPath is where the configuration lives, or "" without a home directory.
func ConfigPath(env Env) string {
	dir := xdgDir(env, "XDG_CONFIG_HOME", ".config")
	if dir == "" {
		return ""
	}

	return filepath.Join(dir, "fleetwork", "client.json")
}

// LoadConfig reads and checks the configuration.
func LoadConfig(env Env) (Config, error) {
	b, err := os.ReadFile(ConfigPath(env))
	if err != nil {
		return Config{}, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, errors.New("the file is not valid JSON")
	}

	return c, c.check()
}

// SaveConfig writes the configuration with mode 0600.
func SaveConfig(env Env, c Config) error {
	path := ConfigPath(env)
	if path == "" {
		return errors.New("neither XDG_CONFIG_HOME nor HOME is set")
	}
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}

	return writeFile(path, append(b, '\n'))
}

// Configure saves the server address and key; the key "-" is read from stdin.
// The saved choice about automatic updates stays.
func Configure(env Env, serverURL, key string, stdin io.Reader) error {
	if key == "-" {
		line, err := bufio.NewReader(stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return fmt.Errorf("read the key: %w", err)
		}
		key = strings.TrimSpace(line)
	}
	c := Config{URL: strings.TrimRight(serverURL, "/"), Key: key}
	if err := c.check(); err != nil {
		return err
	}
	// Without a readable file there is no choice to keep.
	old, _ := LoadConfig(env)
	c.AutoUpdate = old.AutoUpdate

	return SaveConfig(env, c)
}

// SetAutoUpdate switches automatic updates in the saved configuration.
func SetAutoUpdate(env Env, on bool) error {
	c, err := LoadConfig(env)
	if err != nil {
		return errors.New("there is no valid configuration yet; run configure with --url and --key")
	}
	c.AutoUpdate = json.RawMessage(strconv.FormatBool(on))

	return SaveConfig(env, c)
}

// check never puts the key or the address's password into an error.
func (c Config) check() error {
	u, err := url.Parse(c.URL)
	switch {
	case c.URL == "":
		return errors.New("the server address is missing (--url)")
	case err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return errors.New("--url must be a plain server address, such as https://fleetwork.example.com")
	case u.Host == "" || (u.Scheme != "https" && (u.Scheme != "http" || !loopback(u.Hostname()))):
		return errors.New("--url must start with https:// (http:// only for this machine)")
	case c.Key == "":
		return errors.New("the machine key is missing (--key)")
	case strings.ContainsFunc(c.Key, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }):
		return errors.New("the machine key contains spaces or control characters")
	}

	return nil
}

func loopback(host string) bool {
	ip := net.ParseIP(host)

	return host == "localhost" || (ip != nil && ip.IsLoopback())
}
