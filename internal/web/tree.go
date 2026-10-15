package web

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"codeview/internal/urlpath"
)

// node is one row of the file tree.
type node struct {
	Name string
	// Path is the absolute path as the URL names it. Symbolic links stay.
	Path string
	URL  string
	Dir  bool
	// Size is the size of a file in a short form, and Bytes its exact size
	// (D042). Both are empty for a directory, and for a link whose target is
	// outside the roots.
	Size  string
	Bytes int64
	// Open is true when the page already holds the children of this row.
	Open     bool
	Current  bool
	Children []node
}

// tree is the left pane of D005. Its top is one directory.
type tree struct {
	Root    string
	Name    string
	URL     string
	UpURL   string
	Entries []node
}

// listDir returns the entries of the directory p, one level only (spec node
// one-level-load). Directories come first. It leaves out each .git entry.
// Each file row gets its size (D042). Real is the resolved path of p.
func (s *Server) listDir(p, real string) ([]node, error) {
	des, err := os.ReadDir(real)
	if err != nil {
		return nil, err
	}
	out := make([]node, 0, len(des))
	for _, de := range des {
		if de.Name() == ".git" {
			continue
		}
		child := filepath.Join(p, de.Name())
		n := node{Name: de.Name(), Path: child, URL: urlpath.FileURL(child), Dir: de.IsDir()}
		var fi fs.FileInfo
		if de.Type()&fs.ModeSymlink != 0 {
			// A link to a target outside the roots gets no size, so that the
			// tree tells nothing about a file outside the roots (own-roots).
			if t, err := os.Stat(filepath.Join(real, de.Name())); err == nil {
				n.Dir = t.IsDir()
				if s.below(filepath.Join(real, de.Name())) {
					fi = t
				}
			}
		} else if info, err := de.Info(); err == nil {
			fi = info
		}
		if fi != nil && fi.Mode().IsRegular() {
			n.Size, n.Bytes = shortSize(fi.Size()), fi.Size()
		}
		out = append(out, n)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Dir && !out[j].Dir })
	return out, nil
}

// shortSize gives a file size in a form that fits a tree row: bytes below
// 1 KiB, then KiB or MiB with one decimal below 10 and none above.
func shortSize(n int64) string {
	unit := func(v float64, name string) string {
		if v < 9.95 {
			return fmt.Sprintf("%.1f %s", v, name)
		}
		return fmt.Sprintf("%.0f %s", v, name)
	}
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20-1<<10/2:
		return unit(float64(n)/(1<<10), "KiB")
	case n < 1<<30:
		return unit(float64(n)/(1<<20), "MiB")
	}
	return unit(float64(n)/(1<<30), "GiB")
}

// below reports whether p, with symbolic links resolved, is below a root.
func (s *Server) below(p string) bool {
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return false
	}
	_, ok := s.index.RootFor(real)
	return ok
}

// treeTop returns the directory at the top of the tree for the file p: the
// nearest directory above p that holds a .git entry. When no such directory
// is below a root, it returns the highest directory above p that is below a
// root.
func (s *Server) treeTop(p string) string {
	top := ""
	for dir := filepath.Dir(p); ; dir = filepath.Dir(dir) {
		if !s.below(dir) {
			break
		}
		top = dir
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		if dir == "/" {
			break
		}
	}
	return top
}

// buildTree returns the tree with top at its top. When open is a path below
// top, the tree holds each directory from top down to open, so the row of
// open shows. A directory that cannot be read gives an empty level.
func (s *Server) buildTree(top, open string) tree {
	t := tree{Root: top, Name: filepath.Base(top), URL: urlpath.FileURL(top)}
	if top == "/" {
		t.Name = "/"
	}
	if parent := filepath.Dir(top); parent != top && s.below(parent) {
		t.UpURL = urlpath.FileURL(parent)
	}
	t.Entries = s.level(top, open)
	return t
}

func (s *Server) level(dir, open string) []node {
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil
	}
	nodes, err := s.listDir(dir, real)
	if err != nil {
		return nil
	}
	for i := range nodes {
		n := &nodes[i]
		switch {
		case n.Path == open:
			n.Current = true
		case n.Dir && strings.HasPrefix(open, n.Path+"/"):
			n.Open = true
			n.Children = s.level(n.Path, open)
		}
	}
	return nodes
}
