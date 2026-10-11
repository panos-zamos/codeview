package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"codeview/internal/roots"
	"codeview/internal/urlpath"
)

// fixture makes a root with one repository and returns the server, the root
// and the repository path. All paths have symbolic links resolved.
func fixture(t *testing.T) (*Server, string, string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "root")
	repo := filepath.Join(root, "app")
	for _, d := range []string{filepath.Join(repo, ".git"), filepath.Join(repo, "src"), filepath.Join(root, "loose"), filepath.Join(base, "outside")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		filepath.Join(repo, "src", "main.go"):    "package main\n\nfunc main() {}\n",
		filepath.Join(root, "loose", "note.txt"): "not in a repository\n",
		filepath.Join(base, "outside", "secret"): "secret\n",
	}
	for p, s := range files {
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ix := roots.NewIndex([]string{root})
	if err := ix.Rescan(); err != nil {
		t.Fatal(err)
	}
	return New(ix, base), root, repo
}

func do(t *testing.T, s http.Handler, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://127.0.0.1:7810/", nil)
	req.URL.Path = target
	req.Host = "127.0.0.1:7810"
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

func TestOnlyGetAndHead(t *testing.T) {
	s, _, repo := fixture(t)
	file := filepath.Join(repo, "src", "main.go")
	targets := []string{
		"/",
		cssPath,
		urlpath.FileURL(file),
		urlpath.FileURL(repo),
		urlpath.FileURL(file) + ":2",
		"/no/such/page",
	}
	for _, target := range targets {
		for _, m := range []string{"POST", "PUT", "PATCH", "DELETE", "OPTIONS", "PROPFIND"} {
			rec := do(t, s, m, target)
			if rec.Code != http.StatusMethodNotAllowed {
				t.Errorf("%s %s = %d, want 405", m, target, rec.Code)
			}
			if got := rec.Header().Get("Allow"); got != "GET, HEAD" {
				t.Errorf("%s %s: Allow = %q", m, target, got)
			}
		}
		for _, m := range []string{"GET", "HEAD"} {
			if rec := do(t, s, m, target); rec.Code == http.StatusMethodNotAllowed {
				t.Errorf("%s %s = 405", m, target)
			}
		}
	}
	b, _ := os.ReadFile(file)
	if string(b) != "package main\n\nfunc main() {}\n" {
		t.Fatal("a request changed the file")
	}
}

func TestPathOutsideRootsIs404(t *testing.T) {
	s, root, repo := fixture(t)
	base := filepath.Dir(root)
	notFound := []string{
		urlpath.FileURL("/etc/passwd"),
		urlpath.FileURL(filepath.Join(base, "outside", "secret")),
		urlpath.FileURL(filepath.Dir(root)),
		urlpath.FileURL(root + "2"),
		urlpath.FileURL(repo + "2"),
		urlpath.FileURL(filepath.Join(repo, "src", "nothing.go")),
		"/file:etc/passwd",
		"/file://otherhost/etc/passwd",
	}
	for _, target := range notFound {
		if rec := do(t, s, "GET", target); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", target, rec.Code)
		}
	}
	// A path with .. segments redirects to the clean path, and the clean path is 404.
	climb := urlpath.Prefix + repo + "/../../outside/secret"
	rec := do(t, s, "GET", climb)
	if rec.Code != http.StatusFound {
		t.Fatalf("GET %s = %d, want 302", climb, rec.Code)
	}
	loc := rec.Header().Get("Location")
	if loc != urlpath.FileURL(filepath.Join(base, "outside", "secret")) {
		t.Fatalf("Location = %q", loc)
	}
	if rec := do(t, s, "GET", loc); rec.Code != http.StatusNotFound {
		t.Errorf("GET %s = %d, want 404", loc, rec.Code)
	}
}

// TestPathBelowRootIsServed checks D014: each path below a root is served,
// also outside a repository, and also through a link that stays below the root.
func TestPathBelowRootIsServed(t *testing.T) {
	s, root, repo := fixture(t)
	links := map[string]string{
		filepath.Join(repo, "inside"): filepath.Join(repo, "src", "main.go"),
		filepath.Join(repo, "loose"):  filepath.Join(root, "loose", "note.txt"),
	}
	for link, target := range links {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{
		filepath.Join(repo, "src", "main.go"),
		filepath.Join(root, "loose", "note.txt"),
		filepath.Join(root, "loose"),
		root,
		filepath.Join(repo, "inside"),
		filepath.Join(repo, "loose"),
	} {
		if rec := do(t, s, "GET", urlpath.FileURL(p)); rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", p, rec.Code)
		}
	}
}

func TestSymlinkOutOfRootIs404(t *testing.T) {
	s, root, repo := fixture(t)
	base := filepath.Dir(root)
	links := map[string]string{
		filepath.Join(repo, "leak"):    filepath.Join(base, "outside", "secret"),
		filepath.Join(repo, "leakdir"): filepath.Join(base, "outside"),
		filepath.Join(root, "up"):      base,
	}
	for link, target := range links {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	for _, target := range []string{
		urlpath.FileURL(filepath.Join(repo, "leak")),
		urlpath.FileURL(filepath.Join(repo, "leakdir")),
		urlpath.FileURL(filepath.Join(repo, "leakdir", "secret")),
		urlpath.FileURL(filepath.Join(root, "up")),
		urlpath.FileURL(filepath.Join(root, "up", "outside", "secret")),
	} {
		rec := do(t, s, "GET", target)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", target, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "secret") && !strings.Contains(target, "secret") {
			t.Errorf("GET %s shows the target", target)
		}
	}
}

func TestReloadShowsNewContent(t *testing.T) {
	s, _, repo := fixture(t)
	file := filepath.Join(repo, "src", "main.go")
	target := urlpath.FileURL(file)
	for _, word := range []string{"firstVersion", "secondVersion"} {
		if err := os.WriteFile(file, []byte("package main\n\nvar "+word+" = 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		rec := do(t, s, "GET", target)
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.Contains(body, word) {
			t.Fatalf("GET after write of %s: %d\n%s", word, rec.Code, body)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
			t.Errorf("Cache-Control = %q, want no-cache", got)
		}
	}
	if body := do(t, s, "GET", target).Body.String(); strings.Contains(body, "firstVersion") {
		t.Error("the page shows the old content")
	}
}

func TestFilePageHasNoEditorAndAbsoluteLinks(t *testing.T) {
	s, _, repo := fixture(t)
	body := do(t, s, "GET", urlpath.FileURL(filepath.Join(repo, "src", "main.go"))).Body.String()
	if !strings.Contains(body, `<span class="kd">func</span>`) {
		t.Errorf("no highlighted code:\n%s", body)
	}
	if n := strings.Count(body, "<script"); n != 1 || !strings.Contains(body, `<script src="`+jsPath+`">`) {
		t.Errorf("scripts: want only %s:\n%s", jsPath, body)
	}
	if strings.Contains(body, "ZgotmplZ") || strings.Contains(body, `href="file:`) {
		t.Errorf("a link is broken or relative:\n%s", body)
	}
	if !strings.Contains(body, `href="`+urlpath.FileURL(filepath.Join(repo, "src"))+`"`) {
		t.Errorf("no link to the parent directory:\n%s", body)
	}
	home := do(t, s, "GET", "/").Body.String()
	if !strings.Contains(home, `href="`+urlpath.FileURL(repo)+`"`) {
		t.Errorf("home page has no link to the repository:\n%s", home)
	}
}

func TestBinaryFilePage(t *testing.T) {
	s, _, repo := fixture(t)
	file := filepath.Join(repo, "logo.png")
	if err := os.WriteFile(file, []byte{0x89, 'P', 'N', 'G', 0, 0, 0, 13}, 0o644); err != nil {
		t.Fatal(err)
	}
	rec := do(t, s, "GET", urlpath.FileURL(file))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "binary file") || strings.Contains(rec.Body.String(), "PNG") {
		t.Errorf("binary page: %d\n%s", rec.Code, rec.Body.String())
	}
}

func TestRedirectsUse302(t *testing.T) {
	s, _, repo := fixture(t)
	file := filepath.Join(repo, "src", "main.go")
	cases := map[string]string{
		urlpath.FileURL(file) + ":3:1:": urlpath.LineURL(file, 3),
		urlpath.Prefix + "//" + file:    urlpath.FileURL(file),
		"/file:~/" + strings.TrimPrefix(file, filepath.Dir(filepath.Dir(repo))+"/"): urlpath.FileURL(file),
	}
	for target, want := range cases {
		rec := do(t, s, "GET", target)
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != want {
			t.Errorf("GET %s = %d to %q, want 302 to %q", target, rec.Code, rec.Header().Get("Location"), want)
		}
	}
}

func TestRejectsForeignHost(t *testing.T) {
	s, _, repo := fixture(t)
	for host, want := range map[string]int{
		"127.0.0.1:7810": http.StatusOK,
		"localhost:7810": http.StatusOK,
		"[::1]:7810":     http.StatusOK,
		"evil.example":   http.StatusForbidden,
		"10.0.0.1:7810":  http.StatusForbidden,
	} {
		req := httptest.NewRequest("GET", "http://127.0.0.1:7810/", nil)
		req.URL.Path = urlpath.FileURL(filepath.Join(repo, "src", "main.go"))
		req.Host = host
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, req)
		if rec.Code != want {
			b, _ := io.ReadAll(rec.Body)
			t.Errorf("Host %s = %d, want %d: %s", host, rec.Code, want, b)
		}
	}
}
