// Package web serves the codeview pages.
//
// The handler parses each URL path itself and does not use http.ServeMux,
// because ServeMux cleans paths with its own redirects. Every route answers
// GET and HEAD only, and codeview never writes to the files that it shows.
package web

import (
	"embed"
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
	cssPath = "/assets/codeview.css"
	jsPath  = "/assets/view.js"
)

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
	// D008: read the file from disk at each request.
	src, err := os.ReadFile(real)
	if err != nil {
		notFound(w)
		return
	}
	out, err := render.File(p, src)
	if err != nil {
		log.Printf("render %s: %v", p, err)
		http.Error(w, "codeview cannot highlight this file.", http.StatusInternalServerError)
		return
	}
	s.write(w, page{
		Title:  filepath.Base(p),
		Crumbs: crumbs(p, root),
		Code:   out.HTML,
		Binary: out.Binary,
		Size:   len(src),
		File:   true,
	})
}

type entry struct {
	Name string
	URL  string
	Dir  bool
}

// serveDir writes a plain list of the entries of one directory. This page is
// a stopgap for step 3 of the plan. The tree of D005 replaces it in step 4.
func (s *Server) serveDir(w http.ResponseWriter, p, real, root string) {
	des, err := os.ReadDir(real)
	if err != nil {
		notFound(w)
		return
	}
	var list []entry
	for _, de := range des {
		if de.Name() == ".git" {
			continue
		}
		child := filepath.Join(p, de.Name())
		isDir := de.IsDir()
		if de.Type()&fs.ModeSymlink != 0 {
			if fi, err := os.Stat(child); err == nil {
				isDir = fi.IsDir()
			}
		}
		list = append(list, entry{Name: de.Name(), URL: urlpath.FileURL(child), Dir: isDir})
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Dir && !list[j].Dir })
	s.write(w, page{Title: filepath.Base(p) + "/", Crumbs: crumbs(p, root), Entries: list})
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
	Title   string
	Crumbs  []crumb
	Code    template.HTML
	Binary  bool
	Size    int
	File    bool
	Entries []entry
	Groups  []repoGroup
	Home    bool
}

func (s *Server) write(w http.ResponseWriter, p page) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	// D008: a reload must show the version on disk now.
	h.Set("Cache-Control", "no-cache")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; script-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'")
	if err := pageTmpl.Execute(w, p); err != nil {
		log.Printf("write page %s: %v", p.Title, err)
	}
}

var pageTmpl = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
<link rel="stylesheet" href="` + cssPath + `">
</head>
<body>
<header>{{if .Home}}<a href="/">codeview</a>{{else}}<a href="/">codeview</a> {{range .Crumbs}}/{{if .URL}}<a href="{{.URL}}">{{.Name}}</a>{{else}}{{.Name}}{{end}}{{end}}{{end}}</header>
<main>
{{- if .File}}
{{- if .Binary}}
<p class="notice">This is a binary file ({{.Size}} bytes). codeview does not show its content.</p>
{{- else}}
{{.Code}}
{{- end}}
{{- else if .Home}}
{{- range .Groups}}
<h2><a href="{{.RootURL}}">{{.Root}}</a></h2>
<ul class="entries">{{range .Repos}}
<li class="dir"><a href="{{.URL}}">{{.Name}}</a></li>{{end}}
</ul>
{{- else}}
<p class="notice">No repositories found below the configured roots.</p>
{{- end}}
{{- else}}
<ul class="entries">{{range .Entries}}
<li{{if .Dir}} class="dir"{{end}}><a href="{{.URL}}">{{.Name}}{{if .Dir}}/{{end}}</a></li>{{end}}
</ul>
{{- end}}
</main>
{{- if .File}}
<script src="` + jsPath + `"></script>
{{- end}}
</body>
</html>
`))
