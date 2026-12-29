package hookclient

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// gitTimeout bounds all Git calls of one hook together.
const gitTimeout = 500 * time.Millisecond

// describe names the project and branch of a working directory. The project is
// the main checkout's name, so worktrees group with their repository; without a
// repository it is the directory's name. Both are empty if Git did not answer in
// time: the server then keeps what it knows, instead of moving the session to
// another project whenever the machine is busy.
func describe(ctx context.Context, cwd string) (project, branch string) {
	project = filepath.Base(cwd)
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()

	out, ok := gitOutput(ctx, cwd, "rev-parse", "--path-format=absolute",
		"--git-common-dir", "--show-toplevel", "--git-dir")
	dirs := strings.Split(out, "\n")
	if ctx.Err() != nil {
		return "", ""
	}
	if !ok || len(dirs) != 3 {
		return clip(project), ""
	}
	project = projectName(ctx, dirs[0], dirs[1], dirs[2])
	// Fails for a detached HEAD.
	branch, _ = gitOutput(ctx, cwd, "symbolic-ref", "--quiet", "--short", "HEAD")
	if ctx.Err() != nil {
		return "", ""
	}

	return clip(project), clip(branch)
}

// projectName is the name of the main checkout that top belongs to, as far as
// Git can tell.
func projectName(ctx context.Context, common, top, gitDir string) string {
	name := filepath.Base(common)
	switch {
	case name == ".git":
		return filepath.Base(filepath.Dir(common))
	case gitDir == common: // the main checkout, with its Git directory elsewhere
		return filepath.Base(top)
	}
	// A submodule, or anything else with core.worktree set, names its checkout.
	if main, ok := gitOutput(ctx, common, "rev-parse", "--path-format=absolute", "--show-toplevel"); ok {
		return filepath.Base(main)
	}
	switch {
	case strings.HasPrefix(name, "."): // a bare repository such as project/.bare
		return filepath.Base(filepath.Dir(common))
	case strings.HasSuffix(name, ".git"): // a bare repository with worktrees
		return strings.TrimSuffix(name, ".git")
	default: // Git does not record where the main checkout is
		return filepath.Base(top)
	}
}

func gitOutput(ctx context.Context, cwd string, args ...string) (string, bool) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", cwd}, args...)...) //nolint:gosec // No shell is involved.
	// These would make Git look somewhere else than cwd.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")

		return name == "GIT_DIR" || name == "GIT_WORK_TREE" || name == "GIT_COMMON_DIR"
	})
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0")
	// Don't wait for a child of git that keeps the pipe open.
	cmd.WaitDelay = 50 * time.Millisecond
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}

	return strings.TrimRight(string(out), "\n"), true
}
