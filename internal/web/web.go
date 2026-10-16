// Package web serves the codeview pages.
//
// The handler parses each URL path itself and does not use http.ServeMux,
// because ServeMux cleans paths with its own redirects. Every route answers
// GET and HEAD only, and codeview never writes to the files that it shows.
package web

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"codeview/internal/render"
	"codeview/internal/roots"
	"codeview/internal/urlpath"
)

//go:embed assets
var assets embed.FS

// Server is the codeview HTTP handler.
type Server struct {
	index *roots.Index
	home  string
	css   []byte
	js    []byte
	// look is "a" or "b", the version of the place of the README name in the
	// header of a directory page, for the owner's sign-off (D048). It is
	// empty when no version is selected.
	look string
}

// New returns a handler that serves the repositories in index. Home is the
// home directory for /file:~/ paths.
func New(index *roots.Index, home string) *Server {
	css, _ := fs.ReadFile(assets, "assets/codeview.css")
	js, _ := fs.ReadFile(assets, "assets/view.js")
	return &Server{
		index: index,
		home:  home,
		css:   append([]byte(render.CSS()+"\n"), css...),
		js:    js,
	}
}

const (
	cssPath   = "/assets/codeview.css"
	jsPath    = "/assets/view.js"
	pathsPath = "/api/paths"
	treePath  = "/api/tree"
)

// SetLook selects version "a" or "b" of the place of the README name in the
// header of a directory page (D048). An empty look keeps the look of today,
// with no label.
func (s *Server) SetLook(look string) error {
	look = strings.ToLower(look)
	switch look {
	case "", "a", "b":
		s.look = look
		return nil
	}
	return fmt.Errorf("unknown look %q: use a or b", look)
}

// MaxFileSize is the largest file that codeview shows (D020). A larger file
// shows a notice with its size.
const MaxFileSize = 1 << 20

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	if !loopbackHost(r.Host) {
		http.Error(w, "codeview answers only requests to a loopback host.", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.Set("Allow", "GET, HEAD")
		http.Error(w, "codeview is read-only. Use GET or HEAD.", http.StatusMethodNotAllowed)
		return
	}
	res := urlpath.Parse(r.URL.Path, s.home)
	switch res.Kind {
	case urlpath.Redirect:
		// 302 and not 301: a browser keeps a 301 for ever, so a change to the grammar could not be undone.
		http.Redirect(w, r, res.Location, http.StatusFound)
	case urlpath.File:
		s.serveFile(w, res.Path)
	case urlpath.Invalid:
		notFound(w)
	default:
		s.servePage(w, r)
	}
}

func (s *Server) servePage(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/":
		s.serveHome(w)
	case cssPath:
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(s.css)
	case jsPath:
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(s.js)
	case pathsPath:
		s.servePaths(w)
	case treePath:
		s.serveTreeLevel(w, r.URL.Query().Get("path"))
	default:
		notFound(w)
	}
}

func notFound(w http.ResponseWriter) {
	http.Error(w, "Not found. The path is not below a configured root.", http.StatusNotFound)
}

// loopbackHost reports whether the Host header names a loopback address or
// localhost. This blocks a DNS rebinding page that tries to read files.
func loopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// resolve returns the target of p with symbolic links resolved, and the
// root that holds it. It returns false when the target is outside every root.
// D014: each path below a root is served, also outside a repository.
func (s *Server) resolve(p string) (string, string, os.FileInfo, bool) {
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", "", nil, false
	}
	root, ok := s.index.RootFor(real)
	if !ok {
		return "", "", nil, false
	}
	fi, err := os.Stat(real)
	if err != nil {
		return "", "", nil, false
	}
	return real, root, fi, true
}

func (s *Server) serveFile(w http.ResponseWriter, p string) {
	real, root, fi, ok := s.resolve(p)
	if !ok {
		notFound(w)
		return
	}
	if fi.IsDir() {
		s.serveDir(w, p, real, root)
		return
	}
	if !fi.Mode().IsRegular() {
		notFound(w)
		return
	}
	pg := page{
		Title:  filepath.Base(p),
		Path:   p,
		Crumbs: crumbs(p, root),
		File:   true,
	}
	if top := s.treeTop(p); top != "" {
		t := s.buildTree(top, p)
		pg.Tree = &t
	}
	c, err := readContent(p, real, fi)
	if errors.Is(err, errRender) {
		log.Printf("render %s: %v", p, err)
		http.Error(w, "codeview cannot highlight this file.", http.StatusInternalServerError)
		return
	}
	if err != nil {
		notFound(w)
		return
	}
	pg.Content = c
	s.write(w, pg)
}

// content is the part of a page that shows one file: the highlighted code,
// or a notice for a binary or a large file. A Markdown file also has its
// rendered form in Preview, and the page shows it first (D043).
type content struct {
	Code     template.HTML
	Preview  template.HTML
	Binary   bool
	Large    bool
	Size     int64
	SizeText string
}

var errRender = errors.New("cannot highlight")

// readContent reads and highlights the file p. Real is the resolved path of
// p, and fi is its file info.
func readContent(p, real string, fi os.FileInfo) (content, error) {
	c := content{Size: fi.Size()}
	// D020: do not read or highlight a large file.
	if fi.Size() > MaxFileSize {
		c.Large = true
		c.SizeText = sizeText(fi.Size())
		return c, nil
	}
	// D008: read the file from disk at each request.
	src, err := os.ReadFile(real)
	if err != nil {
		return c, err
	}
	out, err := render.File(p, src)
	if err != nil {
		return c, fmt.Errorf("%w: %v", errRender, err)
	}
	c.Code = out.HTML
	c.Binary = out.Binary
	if !out.Binary && render.IsMarkdown(p) {
		if c.Preview, err = render.Markdown(p, src, urlpath.FileURL); err != nil {
			return c, fmt.Errorf("%w: %v", errRender, err)
		}
	}
	c.Size = int64(len(src))
	return c, nil
}

// sizeText gives a file size in MiB or KiB, with the exact byte count.
func sizeText(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB, %d bytes", float64(n)/(1<<20), n)
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KiB, %d bytes", float64(n)/(1<<10), n)
	}
	return fmt.Sprintf("%d bytes", n)
}

type entry struct {
	Name string
	URL  string
	Dir  bool
}

// serveDir writes the shell with the tree re-rooted at the directory p
// (spec node directory-url-roots). The tree shows one level of p.
func (s *Server) serveDir(w http.ResponseWriter, p, real, root string) {
	entries, err := s.listDir(p, real)
	if err != nil {
		notFound(w)
		return
	}
	t := s.buildTree(p, "")
	t.Entries = entries
	pg := page{
		Title:  filepath.Base(p) + "/",
		Path:   p,
		Crumbs: crumbs(p, root),
		Dir:    true,
		Count:  len(entries),
		Tree:   &t,
	}
	for i, e := range entries {
		if e.Dir || !strings.EqualFold(e.Name, "README.md") {
			continue
		}
		if rm := s.readme(e); rm != nil {
			pg.Readme = rm
			entries[i].Current = true
		}
		break
	}
	s.write(w, pg)
}

// readme is a README.md that a directory page shows (D028).
type readme struct {
	Name    string
	URL     string
	Content content
}

// readme reads the README.md of the tree row e. It applies the same checks
// as a file URL. It returns nil when the file cannot be shown.
func (s *Server) readme(e node) *readme {
	real, _, fi, ok := s.resolve(e.Path)
	if !ok || !fi.Mode().IsRegular() {
		return nil
	}
	c, err := readContent(e.Path, real, fi)
	if err != nil {
		log.Printf("readme %s: %v", e.Path, err)
		return nil
	}
	return &readme{Name: e.Name, URL: e.URL, Content: c}
}

// serveTreeLevel writes the rows of one directory as an HTML fragment, for
// the tree to load when you open a directory (spec node one-level-load).
func (s *Server) serveTreeLevel(w http.ResponseWriter, p string) {
	if !strings.HasPrefix(p, "/") || filepath.Clean(p) != p {
		notFound(w)
		return
	}
	real, _, fi, ok := s.resolve(p)
	if !ok || !fi.IsDir() {
		notFound(w)
		return
	}
	nodes, err := s.listDir(p, real)
	if err != nil {
		notFound(w)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	if err := pageTmpl.ExecuteTemplate(w, "rows", nodes); err != nil {
		log.Printf("write tree level %s: %v", p, err)
	}
}

// pathList is the body of /api/paths: the files and the directories of all
// repositories as one flat list (spec node one-path-list, D004, D037).
type pathList struct {
	// Repos are the repository paths. The finder matches the part of each
	// path from the name of its repository on (D022).
	Repos []string `json:"repos"`
	// Paths are absolute paths, with symbolic links of the roots resolved,
	// sorted. A directory path ends with a slash, and each repository is in
	// the list as a directory. So a directory sorts above the files in it.
	Paths []string `json:"paths"`
}

func (s *Server) servePaths(w http.ResponseWriter) {
	list := pathList{Repos: []string{}, Paths: []string{}}
	for _, r := range s.index.Repos() {
		list.Repos = append(list.Repos, r.Path)
		files, dirs, err := roots.Entries(r.Path)
		if err != nil {
			log.Printf("list files of %s: %v", r.Path, err)
		}
		paths := make([]string, 0, 1+len(dirs)+len(files))
		paths = append(paths, r.Path+"/")
		for _, d := range dirs {
			paths = append(paths, r.Path+"/"+d+"/")
		}
		for _, f := range files {
			paths = append(paths, r.Path+"/"+f)
		}
		sort.Strings(paths)
		list.Paths = append(list.Paths, paths...)
	}
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-cache")
	if err := json.NewEncoder(w).Encode(list); err != nil {
		log.Printf("write path list: %v", err)
	}
}

type repoGroup struct {
	Root    string
	RootURL string
	Repos   []entry
}

func (s *Server) serveHome(w http.ResponseWriter) {
	var groups []repoGroup
	for _, r := range s.index.Repos() {
		if len(groups) == 0 || groups[len(groups)-1].Root != r.Root {
			groups = append(groups, repoGroup{Root: r.Root, RootURL: urlpath.FileURL(r.Root)})
		}
		g := &groups[len(groups)-1]
		name := strings.TrimPrefix(strings.TrimPrefix(r.Path, r.Root), "/")
		if name == "" {
			name = filepath.Base(r.Path)
		}
		g.Repos = append(g.Repos, entry{Name: name, URL: urlpath.FileURL(r.Path), Dir: true})
	}
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].Root < groups[j].Root })
	s.write(w, page{Title: "codeview", Groups: groups, Home: true})
}

type crumb struct {
	Name string
	URL  string
}

// crumbs splits an absolute path into its parts. A part below the root, or
// the root itself, gets a link. A part above the root gets none, because its
// URL would return 404.
func crumbs(p, root string) []crumb {
	parts := strings.Split(strings.TrimPrefix(p, "/"), "/")
	out := make([]crumb, 0, len(parts))
	acc := ""
	for _, part := range parts {
		acc += "/" + part
		c := crumb{Name: part}
		if roots.Within(acc, root) {
			c.URL = urlpath.FileURL(acc)
		}
		out = append(out, c)
	}
	return out
}

type page struct {
	Title string
	// Path is the absolute path of the file or directory, as the URL names it.
	Path    string
	Crumbs  []crumb
	Tree    *tree
	Content content
	File    bool
	Dir     bool
	Count   int
	Readme  *readme
	Groups  []repoGroup
	Home    bool
	// Look is the version of the look, "a" or "b", or empty (D048).
	Look string
}

func (s *Server) write(w http.ResponseWriter, p page) {
	p.Look = s.look
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	// D008: a reload must show the version on disk now.
	h.Set("Cache-Control", "no-cache")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; connect-src 'self'")
	if err := pageTmpl.Execute(w, p); err != nil {
		log.Printf("write page %s: %v", p.Title, err)
	}
}

var pageTmpl = template.Must(template.New("page").Funcs(template.FuncMap{"label": strings.ToUpper}).Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{with .Look}}{{label .}} · {{end}}{{.Title}}</title>
<link rel="stylesheet" href="` + cssPath + `">
</head>
<body class="{{if .Tree}}shell{{else}}plain{{end}}{{with .Look}} look-{{.}}{{end}}">
<header>{{template "header" .}}</header>
{{- if .Tree}}
<nav class="tree" data-root="{{.Tree.Root}}" aria-label="Files">
<div class="tree-head">{{if .Tree.UpURL}}<a class="up" href="{{.Tree.UpURL}}" title="Scope the tree to the parent folder">..</a> {{end}}<a class="top" href="{{.Tree.URL}}">{{.Tree.Name}}</a></div>
<ul class="rows">{{template "rows" .Tree.Entries}}</ul>
</nav>
{{- end}}
<main data-path="{{.Path}}"{{if .File}} data-kind="file"{{else if .Dir}} data-kind="dir"{{end}}>
{{- if .File}}
<div class="col">{{template "content" .Content}}</div>
{{- else if .Dir}}
<div class="col">
<p class="notice">{{.Count}} entries. Open a file in the tree, or press t to find a file.</p>
{{- with .Readme}}
{{- if $.Look}}
<div class="readme">{{template "content" .Content}}</div>
{{- else}}
<p class="readme-head"><a href="{{.URL}}">{{.Name}}</a>{{if .Content.Preview}} {{template "switch"}}{{end}}</p>
{{template "content" .Content}}
{{- end}}
{{- end}}
</div>
{{- else if .Home}}
{{- range .Groups}}
<h2><a href="{{.RootURL}}">{{.Root}}</a></h2>
<ul class="entries">{{range .Repos}}
<li class="dir"><a href="{{.URL}}">{{.Name}}</a></li>{{end}}
</ul>
{{- else}}
<p class="notice">No repositories found below the configured roots.</p>
{{- end}}
{{- end}}
</main>
<script src="` + jsPath + `"></script>
</body>
</html>
{{define "header"}}{{with .Look}}<span class="look">version {{label .}}</span>{{end}}<a href="/">codeview</a> {{range .Crumbs}}/{{if .URL}}<a href="{{.URL}}">{{.Name}}</a>{{else}}{{.Name}}{{end}}{{end}}{{if .File}} <button type="button" class="copy" data-path="{{.Path}}" title="Copy the file path, with :line when a line is selected">Copy path</button>{{if .Content.Preview}} {{template "switch"}}{{end}}{{else if and .Look .Readme}}{{template "readme-link" .}}{{if .Readme.Content.Preview}} {{template "switch"}}{{end}}{{end}}{{end}}
{{define "readme-link"}}{{if eq .Look "b"}}/<a class="readme-crumb" href="{{.Readme.URL}}">{{.Readme.Name}}</a>{{else}} <a class="readme-link" href="{{.Readme.URL}}">{{.Readme.Name}}</a>{{end}}{{end}}
{{define "switch"}}<button type="button" class="md-switch" title="The rendered form shows. Click to show the Markdown source with line numbers.">Raw</button>{{end}}
{{define "content"}}
{{- if .Large}}
<p class="notice">This file is too large to show ({{.SizeText}}). codeview shows files up to 1 MiB.</p>
{{- else if .Binary}}
<p class="notice">This is a binary file ({{.Size}} bytes). codeview does not show its content.</p>
{{- else if .Preview}}
<div class="md" data-view="preview">
<div class="md-preview">{{.Preview}}</div>
<div class="md-raw">{{.Code}}</div>
</div>
{{- else}}
{{.Code}}
{{- end}}
{{- end}}
{{define "rows"}}{{range .}}<li class="{{if .Dir}}d{{else}}f{{end}}{{if .Open}} open{{end}}{{if .Current}} cur{{end}}" data-path="{{.Path}}"><a class="n" href="{{.URL}}">{{.Name}}</a>{{if .Size}}<span class="size" title="{{.Bytes}} bytes">{{.Size}}</span>{{end}}{{if .Dir}}<a class="scope" href="{{.URL}}" title="Scope the tree to this folder">&#8594;</a>{{end}}{{if .Open}}<ul>{{template "rows" .Children}}</ul>{{end}}</li>
{{end}}{{end}}`))
