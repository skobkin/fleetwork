package hookclient

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// pauseFor is how long routine events are held back after a failure.
const pauseFor = 60 * time.Second

// The pause is the only state, shared by all hook processes through one file.
// Every failure to read or write it means "not paused".

func pausePath(env Env) string {
	dir := xdgDir(env, "XDG_STATE_HOME", ".local/state")
	if dir == "" {
		return ""
	}

	return filepath.Join(dir, "fleetwork", "pause-until")
}

func paused(env Env) bool {
	b, err := os.ReadFile(pausePath(env))
	if err != nil {
		return false
	}
	ns, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil {
		return false
	}
	left := time.Unix(0, ns).Sub(env.now())

	// More than a whole pause left means the clock was set back.
	return left > 0 && left <= pauseFor
}

func pause(env Env) {
	if path := pausePath(env); path != "" {
		_ = writeFile(path, []byte(strconv.FormatInt(env.now().Add(pauseFor).UnixNano(), 10)))
	}
}

func resume(env Env) {
	if path := pausePath(env); path != "" {
		_ = os.Remove(path)
	}
}

// writeFile replaces a file in one step, readable by its owner only.
func writeFile(path string, content []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*") // mode 0600
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }() // gone already after the rename
	_, err = f.Write(content)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}

	return os.Rename(f.Name(), path)
}

// xdgDir is an XDG base directory: the variable if it is an absolute path,
// otherwise its default below the home directory.
func xdgDir(env Env, name, fallback string) string {
	if dir := env.Getenv(name); filepath.IsAbs(dir) {
		return dir
	}
	if home := env.Getenv("HOME"); filepath.IsAbs(home) {
		return filepath.Join(home, fallback)
	}

	return ""
}
