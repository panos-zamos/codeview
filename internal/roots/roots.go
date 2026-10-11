// Package roots finds the git repositories below the configured root
// directories.
//
// A directory is a repository when it holds an entry named .git. The entry can
// be a directory or a file (a worktree or a submodule). The package runs no git
// command and never writes to disk.
package roots

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Repo is one git repository below a root.
type Repo struct {
	// Path is the absolute path of the repository, with symbolic links resolved.
	Path string
	// Root is the resolved root directory that holds the repository.
	Root string
}

// Discover walks each root and returns the repositories below it, sorted by
// path. It does not go into a repository, a hidden directory, a node_modules
// directory or a symbolic link. A root that cannot be read gives an error,
// but the other roots are still walked.
func Discover(roots []string) ([]Repo, error) {
	var repos []Repo
	var errs []error
	seen := map[string]bool{}
	for _, r := range roots {
		root, err := filepath.EvalSymlinks(r)
		if err != nil {
			errs = append(errs, fmt.Errorf("root %s: %w", r, err))
			continue
		}
		root, _ = filepath.Abs(root)
		walk(root, root, func(p string) {
			if !seen[p] {
				seen[p] = true
				repos = append(repos, Repo{Path: p, Root: root})
			}
		}, &errs)
	}
	sort.Slice(repos, func(i, j int) bool { return repos[i].Path < repos[j].Path })
	return repos, errors.Join(errs...)
}

func walk(root, dir string, found func(string), errs *[]error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if dir == root {
			*errs = append(*errs, fmt.Errorf("root %s: %w", root, err))
		}
		return
	}
	for _, e := range entries {
		if e.Name() == ".git" {
			found(dir)
			return
		}
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || strings.HasPrefix(name, ".") || name == "node_modules" {
			continue
		}
		walk(root, filepath.Join(dir, name), found, errs)
	}
}

// Within reports whether path is dir or a path below dir. Both must be clean
// absolute paths.
func Within(path, dir string) bool {
	if path == dir {
		return true
	}
	if !strings.HasSuffix(dir, string(filepath.Separator)) {
		dir += string(filepath.Separator)
	}
	return strings.HasPrefix(path, dir)
}

// Resolve returns each root that exists as a clean absolute path, with
// symbolic links resolved. It leaves out a root that cannot be resolved.
func Resolve(roots []string) []string {
	var out []string
	for _, r := range roots {
		p, err := filepath.EvalSymlinks(r)
		if err != nil {
			continue
		}
		if p, err = filepath.Abs(p); err == nil {
			out = append(out, p)
		}
	}
	return out
}

// Index keeps the list of repositories and scans the roots again when the
// list is old, so a new repository appears with no restart.
type Index struct {
	roots []string
	// MissInterval is the shortest time between two scans that a lookup miss starts.
	MissInterval time.Duration

	mu       sync.Mutex
	repos    []Repo
	resolved []string
	scanned  time.Time
	lastErr  error
}

// NewIndex returns an index for roots. Call Rescan or Run to fill it.
func NewIndex(roots []string) *Index {
	return &Index{roots: roots, MissInterval: 2 * time.Second}
}

// Rescan walks the roots now and replaces the list of repositories.
func (ix *Index) Rescan() error {
	repos, err := Discover(ix.roots)
	resolved := Resolve(ix.roots)
	ix.mu.Lock()
	ix.repos = repos
	ix.resolved = resolved
	ix.scanned = time.Now()
	ix.lastErr = err
	ix.mu.Unlock()
	return err
}

// Run scans the roots each interval until stop is closed.
func (ix *Index) Run(interval time.Duration, stop <-chan struct{}) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			_ = ix.Rescan()
		}
	}
}

// Repos returns the current list of repositories.
func (ix *Index) Repos() []Repo {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	return append([]Repo(nil), ix.repos...)
}

// Roots returns the roots that exist, resolved, in the order of the config.
func (ix *Index) Roots() []string {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	return append([]string(nil), ix.resolved...)
}

// RootFor returns the resolved root that holds path. Path must be absolute,
// clean and resolved. When two roots hold path, the deeper root wins.
func (ix *Index) RootFor(path string) (string, bool) {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	best := ""
	for _, r := range ix.resolved {
		if Within(path, r) && len(r) > len(best) {
			best = r
		}
	}
	return best, best != ""
}

// RepoFor returns the repository that holds path. Path must be absolute,
// clean and resolved. If no known repository holds path and the last scan is
// older than MissInterval, RepoFor scans again before it answers.
func (ix *Index) RepoFor(path string) (Repo, bool) {
	if r, ok := find(ix.Repos(), path); ok {
		return r, true
	}
	ix.mu.Lock()
	stale := time.Since(ix.scanned) >= ix.MissInterval
	ix.mu.Unlock()
	if !stale {
		return Repo{}, false
	}
	_ = ix.Rescan()
	return find(ix.Repos(), path)
}

func find(repos []Repo, path string) (Repo, bool) {
	best := -1
	for i, r := range repos {
		if Within(path, r.Path) && (best < 0 || len(r.Path) > len(repos[best].Path)) {
			best = i
		}
	}
	if best < 0 {
		return Repo{}, false
	}
	return repos[best], true
}
