package hookclient

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func mkdir(t *testing.T, parts ...string) string {
	t.Helper()
	dir := filepath.Join(parts...)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	return dir
}

func TestProjectAndBranch(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", root)
	main := mkdir(t, root, "main repo ü 'q'")
	git(t, main, "init", "-q", "-b", "main")
	unborn := mkdir(t, root, "unborn")
	git(t, unborn, "init", "-q", "-b", "trunk")
	git(t, main, "commit", "-q", "--allow-empty", "-m", "x")
	linked := filepath.Join(root, "linked tree")
	git(t, main, "worktree", "add", "-q", "-b", "feat/ünï", linked)
	detached := filepath.Join(root, "detached")
	git(t, main, "worktree", "add", "-q", "--detach", detached)
	bare := filepath.Join(root, "tool.git")
	git(t, root, "clone", "-q", "--bare", main, bare)
	bareTree := filepath.Join(root, "bare-tree")
	git(t, bare, "worktree", "add", "-q", "-b", "side", bareTree)
	sub := mkdir(t, main, "deep", "er")

	// The bare repository hidden inside the project's directory.
	hidden := mkdir(t, root, "proj")
	git(t, root, "clone", "-q", "--bare", main, filepath.Join(hidden, ".bare"))
	git(t, filepath.Join(hidden, ".bare"), "worktree", "add", "-q", "-b", "one", filepath.Join(hidden, "one-tree"))

	// A Git directory kept elsewhere: Git cannot tell the main checkout from a
	// linked worktree unless core.worktree says so.
	mkdir(t, root, "store")
	apart := filepath.Join(root, "apart")
	git(t, root, "init", "-q", "-b", "main", "--separate-git-dir", filepath.Join(root, "store", "data"), apart)
	git(t, apart, "commit", "-q", "--allow-empty", "-m", "x")
	apartTree := filepath.Join(root, "apart-tree")
	git(t, apart, "worktree", "add", "-q", "-b", "two", apartTree)

	super := mkdir(t, root, "super")
	git(t, super, "init", "-q", "-b", "main")
	git(t, super, "-c", "protocol.file.allow=always", "submodule", "--quiet", "add", main, "vendor/mod")
	module := filepath.Join(super, "vendor", "mod")
	moduleTree := filepath.Join(root, "module-tree")
	git(t, module, "worktree", "add", "-q", "-b", "three", moduleTree)
	plain := mkdir(t, root, `no repo "ü" $(x)`)

	// A hook may run with these set; the working directory still decides.
	t.Setenv("GIT_DIR", filepath.Join(unborn, ".git"))

	cases := []struct{ name, cwd, project, branch string }{
		{"main checkout", main, "main repo ü 'q'", "main"},
		{"subdirectory", sub, "main repo ü 'q'", "main"},
		{"linked worktree", linked, "main repo ü 'q'", "feat/ünï"},
		{"detached", detached, "main repo ü 'q'", ""},
		{"bare repository's worktree", bareTree, "tool", "side"},
		{"hidden bare repository's worktree", filepath.Join(hidden, "one-tree"), "proj", "one"},
		{"separate Git directory", apart, "apart", "main"},
		{"its worktree, main checkout unknown", apartTree, "apart-tree", "two"},
		{"submodule", module, "mod", "main"},
		{"submodule's worktree", moduleTree, "mod", "three"},
		{"no commit yet", unborn, "unborn", "trunk"},
		{"no repository", plain, `no repo "ü" $(x)`, ""},
		{"deleted directory", filepath.Join(root, "gone away"), "gone away", ""},
		{"root", "/", "/", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			project, branch := describe(context.Background(), c.cwd)
			if project != c.project || branch != c.branch {
				t.Errorf("got %q %q, want %q %q", project, branch, c.project, c.branch)
			}
		})
	}
}

// Review Focus 5: an odd directory still produces an event.
func TestEventFromOddDirectories(t *testing.T) {
	srv := newFakeServer(t)
	env := newTestEnv(t, srv.URL)
	for _, cwd := range []string{"/nowhere/with space/'quote' \"ü\"", t.TempDir()} {
		env.run(t, "claude", false, payload(t, map[string]any{"cwd": cwd}))
		if e := srv.last(t); e.CWD != cwd || e.Project != filepath.Base(cwd) || e.Validate() != nil {
			t.Errorf("event: %+v", e)
		}
	}
}

func TestSlowGitIsCutOff(t *testing.T) {
	bin := t.TempDir()
	// The child keeps the output pipe open after git itself is killed.
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nsleep 5 &\nwait\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	start := time.Now()
	project, branch := describe(context.Background(), "/srv/slow")
	if d := time.Since(start); d > 900*time.Millisecond {
		t.Errorf("took %s", d)
	}
	// Not a guess: it would move the session to another project.
	if project != "" || branch != "" {
		t.Errorf("got %q %q", project, branch)
	}
}
