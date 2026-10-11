package roots

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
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

// TestWalkSkipsIgnoredPaths checks the path list of one repository: no .git
// entry, and no path that a .gitignore file or .git/info/exclude ignores.
func TestWalkSkipsIgnoredPaths(t *testing.T) {
	repo := resolved(t, t.TempDir())
	mkdir(t, repo, ".git", "info")
	write(t, filepath.Join(repo, ".git", "HEAD"), "ref: refs/heads/main\n")
	write(t, filepath.Join(repo, ".git", "info", "exclude"), "local.txt\n")
	files := map[string]bool{
		".gitignore":          true,
		"main.go":             true,
		"app.log":             false, // *.log
		"keep.log":            true,  // !keep.log
		"local.txt":           false, // .git/info/exclude
		"bin/tool":            false, // /bin/ is anchored to the root
		"cmd/bin/tool.go":     true,  // so cmd/bin stays
		"src/build/out.o":     false, // build/ matches at any depth
		"src/build.go":        true,  // build/ matches a directory only
		"docs/draft.md":       false, // ** matches zero directories
		"docs/a/b/draft.md":   false, // and more than one
		"docs/a/final.md":     true,
		"secret1.txt":         false,
		"secret10.txt":        true,
		"web/.gitignore":      true,
		"web/node_modules/x":  false, // web/.gitignore
		"web/dist/app.js":     false, // web/.gitignore, anchored to web
		"web/src/dist/app.js": true,
		"web/debug.log":       true, // web/.gitignore re-includes it
		"vendor/lib/.git":     false,
		"vendor/lib/lib.go":   true, // a nested repository shows as part of this one
	}
	for p := range files {
		full := filepath.Join(repo, filepath.FromSlash(p))
		mkdir(t, filepath.Dir(full))
		write(t, full, "x\n")
	}
	write(t, filepath.Join(repo, ".gitignore"), "# build output\n*.log\n!keep.log\n/bin/\nbuild/\ndocs/**/draft.md\nsecret?.txt\n")
	write(t, filepath.Join(repo, "web", ".gitignore"), "node_modules/\n/dist/\n!*.log\n")
	if err := os.Symlink(filepath.Join(repo, "src"), filepath.Join(repo, "srclink")); err != nil {
		t.Fatal(err)
	}

	got, err := Files(repo)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, p := range got {
		seen[p] = true
		if want, ok := files[p]; ok && !want {
			t.Errorf("ignored path %s is in the list", p)
		}
		if strings.HasPrefix(p, ".git/") || strings.Contains(p, "/.git/") || strings.HasPrefix(p, "srclink") {
			t.Errorf("path %s is in the list", p)
		}
	}
	for p, want := range files {
		if want && !seen[p] {
			t.Errorf("path %s is missing from the list", p)
		}
	}
	if !sort.StringsAreSorted(got) {
		t.Errorf("list is not sorted: %v", got)
	}
}
