package roots

import (
	"os"
	"path/filepath"
	"testing"
)

func mkdir(t *testing.T, parts ...string) string {
	t.Helper()
	p := filepath.Join(parts...)
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func resolved(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestDiscoverFindsGitEntries(t *testing.T) {
	root := resolved(t, t.TempDir())
	mkdir(t, root, "a", ".git")                                           // a normal repository
	mkdir(t, root, "group", "b", ".git")                                  // a repository one level down
	write(t, filepath.Join(mkdir(t, root, "wt"), ".git"), "gitdir: /x\n") // a worktree: .git is a file
	mkdir(t, root, "a", "nested", ".git")                                 // inside a repository: not walked
	mkdir(t, root, ".hidden", "c", ".git")                                // hidden directory: not walked
	mkdir(t, root, "node_modules", "d", ".git")                           // node_modules: not walked
	mkdir(t, root, "plain", "src")                                        // no .git entry
	if err := os.Symlink(filepath.Join(root, "a"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}

	repos, err := Discover([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range repos {
		got = append(got, r.Path)
		if r.Root != root {
			t.Errorf("repo %s: root = %s, want %s", r.Path, r.Root, root)
		}
	}
	want := []string{
		filepath.Join(root, "a"),
		filepath.Join(root, "group", "b"),
		filepath.Join(root, "wt"),
	}
	if len(got) != len(want) {
		t.Fatalf("repos = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("repos = %v, want %v", got, want)
		}
	}
}

func TestDiscoverKeepsOtherRootsWhenOneIsMissing(t *testing.T) {
	root := resolved(t, t.TempDir())
	mkdir(t, root, "a", ".git")
	repos, err := Discover([]string{filepath.Join(root, "missing"), root})
	if err == nil {
		t.Fatal("missing root: no error")
	}
	if len(repos) != 1 {
		t.Fatalf("repos = %v, want one", repos)
	}
}

func TestRescanFindsNewRepository(t *testing.T) {
	root := resolved(t, t.TempDir())
	mkdir(t, root, "old", ".git")
	ix := NewIndex([]string{root})
	if err := ix.Rescan(); err != nil {
		t.Fatal(err)
	}
	if n := len(ix.Repos()); n != 1 {
		t.Fatalf("repos before = %d, want 1", n)
	}

	mkdir(t, root, "new", ".git")
	file := filepath.Join(mkdir(t, root, "new", "src"), "main.go")
	write(t, file, "package main\n")

	// A lookup miss scans again when the last scan is old enough.
	ix.MissInterval = 0
	r, ok := ix.RepoFor(file)
	if !ok || r.Path != filepath.Join(root, "new") {
		t.Fatalf("RepoFor(new file) = %v, %v", r, ok)
	}
	if n := len(ix.Repos()); n != 2 {
		t.Fatalf("repos after = %d, want 2", n)
	}
}

func TestRepoForNeedsSeparatorBoundary(t *testing.T) {
	root := resolved(t, t.TempDir())
	mkdir(t, root, "app", ".git")
	file := filepath.Join(mkdir(t, root, "app2"), "x.go")
	write(t, file, "x")
	ix := NewIndex([]string{root})
	ix.MissInterval = 0
	if _, ok := ix.RepoFor(file); ok {
		t.Fatal("app2/x.go matched repository app")
	}
	if !Within("/a/b", "/") || Within("/ab", "/a") || !Within("/a", "/a") {
		t.Fatal("Within is wrong")
	}
}
