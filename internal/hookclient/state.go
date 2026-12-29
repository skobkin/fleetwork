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

// pausePaths lists where the pause file may be: the state directory, and the
// runtime directory for when that one cannot be written.
func pausePaths(env Env) []string {
	var paths []string
	for _, dir := range []string{xdgDir(env, "XDG_STATE_HOME", ".local/state"), env.Getenv("XDG_RUNTIME_DIR")} {
		if filepath.IsAbs(dir) {
			paths = append(paths, filepath.Join(dir, "fleetwork", "pause-until"))
		}
	}

	return paths
}

func paused(env Env) bool {
	for _, path := range pausePaths(env) {
		b, err := os.ReadFile(path) //nolint:gosec // The client's own state file.
		if err != nil {
			continue
		}
		ns, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		if err != nil {
			continue
		}
		// More than a whole pause left means the clock was set back.
		if left := time.Unix(0, ns).Sub(env.now()); left > 0 && left <= pauseFor {
			return true
		}
	}

	return false
}

func pause(env Env) {
	until := []byte(strconv.FormatInt(env.now().Add(pauseFor).UnixNano(), 10))
	for _, path := range pausePaths(env) {
		if writeFile(path, until) == nil {
			return
		}
	}
}

func resume(env Env) {
	for _, path := range pausePaths(env) {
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
