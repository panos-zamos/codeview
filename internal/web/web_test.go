package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	// Set the decoded path as it is, so that a test can send a path that a
	// client would clean or escape.
	req.URL.Path, req.URL.RawQuery, _ = strings.Cut(target, "?")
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

// TestPathListHoldsAllRepositories checks that one request returns the files
// and the directories of each repository below each root as one flat list
// (D004, D037). A directory ends with a slash and sorts above its files.
func TestPathListHoldsAllRepositories(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rootA, rootB := filepath.Join(base, "a"), filepath.Join(base, "b")
	files := []string{
		filepath.Join(rootA, "one", "main.go"),
		filepath.Join(rootA, "one", "pkg", "util.go"),
		filepath.Join(rootA, "group", "two", "README.md"),
		filepath.Join(rootB, "three", "lib.py"),
	}
	hidden := []string{
		filepath.Join(rootA, "one", ".git", "HEAD"),
		filepath.Join(rootA, "one", "debug.log"),
		filepath.Join(rootA, "loose", "note.txt"), // in no repository
		filepath.Join(rootA, "one", "build", "out.bin"),
	}
	for _, d := range []string{filepath.Join(rootA, "one", ".git"), filepath.Join(rootA, "group", "two", ".git"), filepath.Join(rootB, "three", ".git")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range append(append([]string{}, files...), hidden...) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(rootA, "one", ".gitignore"), []byte("*.log\nbuild/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	files = append(files, filepath.Join(rootA, "one", ".gitignore"))
	dirs := []string{
		filepath.Join(rootA, "one") + "/",
		filepath.Join(rootA, "one", "pkg") + "/",
		filepath.Join(rootA, "group", "two") + "/",
		filepath.Join(rootB, "three") + "/",
	}
	hidden = append(hidden,
		filepath.Join(rootA, "one", ".git")+"/",
		filepath.Join(rootA, "one", "build")+"/", // ignored
		filepath.Join(rootA, "group")+"/",        // in no repository
		filepath.Join(rootA, "loose")+"/",        // in no repository
		rootA+"/",
	)
	ix := roots.NewIndex([]string{rootA, rootB})
	if err := ix.Rescan(); err != nil {
		t.Fatal(err)
	}
	rec := do(t, New(ix, base), "GET", pathsPath)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("GET %s = %d %s", pathsPath, rec.Code, rec.Header().Get("Content-Type"))
	}
	var list pathList
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	wantRepos := []string{filepath.Join(rootA, "group", "two"), filepath.Join(rootA, "one"), filepath.Join(rootB, "three")}
	if strings.Join(list.Repos, " ") != strings.Join(wantRepos, " ") {
		t.Errorf("repos = %v, want %v", list.Repos, wantRepos)
	}
	got := map[string]bool{}
	for _, p := range list.Paths {
		got[p] = true
	}
	for _, p := range append(append([]string{}, files...), dirs...) {
		if !got[p] {
			t.Errorf("path list has no %s", p)
		}
	}
	for _, p := range hidden {
		if got[p] {
			t.Errorf("path list has %s", p)
		}
	}
	if len(list.Paths) != len(files)+len(dirs) {
		t.Errorf("path list = %v, want %d paths", list.Paths, len(files)+len(dirs))
	}
	pos := map[string]int{}
	for i, p := range list.Paths {
		pos[p] = i
	}
	if pos[dirs[1]] > pos[filepath.Join(rootA, "one", "pkg", "util.go")] {
		t.Errorf("directory %s sorts below its file: %v", dirs[1], list.Paths)
	}
}

// TestDirListingIsOneLevel checks that a directory load returns the entries
// of that directory only, and that it returns 404 outside the roots.
func TestDirListingIsOneLevel(t *testing.T) {
	s, root, repo := fixture(t)
	if err := os.MkdirAll(filepath.Join(repo, "src", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "src", "deep", "inner.go"), []byte("package deep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := do(t, s, "GET", treePath+"?path="+url.QueryEscape(filepath.Join(repo, "src")))
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET tree level = %d: %s", rec.Code, body)
	}
	for _, want := range []string{
		`href="` + urlpath.FileURL(filepath.Join(repo, "src", "main.go")) + `"`,
		`href="` + urlpath.FileURL(filepath.Join(repo, "src", "deep")) + `"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("level has no %s:\n%s", want, body)
		}
	}
	if strings.Contains(body, "inner.go") || strings.Contains(body, "<ul>") || strings.Contains(body, "<html") {
		t.Errorf("level holds more than one level:\n%s", body)
	}
	if strings.Index(body, "deep") > strings.Index(body, "main.go") {
		t.Errorf("a directory is not first:\n%s", body)
	}
	base := filepath.Dir(root)
	for _, p := range []string{filepath.Join(base, "outside"), filepath.Join(repo, "src", "main.go"), "relative", repo + "/../x", ""} {
		if rec := do(t, s, "GET", treePath+"?path="+url.QueryEscape(p)); rec.Code != http.StatusNotFound {
			t.Errorf("GET tree level %q = %d, want 404", p, rec.Code)
		}
	}
	// .git is never a row.
	if body := do(t, s, "GET", treePath+"?path="+url.QueryEscape(repo)).Body.String(); strings.Contains(body, ".git") {
		t.Errorf("level shows .git:\n%s", body)
	}
}

// treeOf returns the tree pane of a page.
func treeOf(t *testing.T, body string) string {
	t.Helper()
	i := strings.Index(body, `<nav class="tree"`)
	j := strings.Index(body, "</nav>")
	if i < 0 || j < i {
		t.Fatalf("page has no tree:\n%s", body)
	}
	return body[i:j]
}

// TestDirectoryURLRootsTree checks that a directory URL opens the tree with
// that directory at the top, and that a file URL opens the tree at its
// repository with the rows down to the file.
func TestDirectoryURLRootsTree(t *testing.T) {
	s, root, repo := fixture(t)
	src := filepath.Join(repo, "src")
	rec := do(t, s, "GET", urlpath.FileURL(src))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d", src, rec.Code)
	}
	tr := treeOf(t, rec.Body.String())
	if !strings.Contains(tr, `data-root="`+src+`"`) {
		t.Errorf("tree top is not %s:\n%s", src, tr)
	}
	if !strings.Contains(tr, `href="`+urlpath.FileURL(filepath.Join(src, "main.go"))+`"`) {
		t.Errorf("tree has no row for main.go:\n%s", tr)
	}
	if strings.Contains(tr, "loose") {
		t.Errorf("tree shows a path above its top:\n%s", tr)
	}
	if !strings.Contains(tr, `class="up" href="`+urlpath.FileURL(repo)+`"`) {
		t.Errorf("tree has no link to the parent:\n%s", tr)
	}

	// At a root, the tree has no link to the parent, because it is outside the roots.
	if tr := treeOf(t, do(t, s, "GET", urlpath.FileURL(root)).Body.String()); strings.Contains(tr, `class="up"`) {
		t.Errorf("tree at a root links to the parent:\n%s", tr)
	}

	// A file URL roots the tree at the repository and opens each directory down to the file.
	file := filepath.Join(src, "main.go")
	tr = treeOf(t, do(t, s, "GET", urlpath.FileURL(file)).Body.String())
	if !strings.Contains(tr, `data-root="`+repo+`"`) {
		t.Errorf("file tree top is not the repository:\n%s", tr)
	}
	if !strings.Contains(tr, `class="d open" data-path="`+src+`"`) || !strings.Contains(tr, `class="f cur" data-path="`+file+`"`) {
		t.Errorf("file tree does not show the file:\n%s", tr)
	}

	// A file in no repository roots the tree at its root.
	note := filepath.Join(root, "loose", "note.txt")
	if tr := treeOf(t, do(t, s, "GET", urlpath.FileURL(note)).Body.String()); !strings.Contains(tr, `data-root="`+root+`"`) {
		t.Errorf("loose file tree top is not the root:\n%s", tr)
	}
}

// TestLargeFileNotice checks D020: a file larger than 1 MiB shows a notice
// with its size and no content. A file of exactly 1 MiB shows.
func TestLargeFileNotice(t *testing.T) {
	s, _, repo := fixture(t)
	line := strings.Repeat("x", 63) + "\n"
	exact := []byte(strings.Repeat(line, MaxFileSize/len(line)))
	big := append(append([]byte{}, exact...), 'y')
	for name, src := range map[string][]byte{"exact.txt": exact, "big.txt": big} {
		if err := os.WriteFile(filepath.Join(repo, name), src, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if len(exact) != MaxFileSize {
		t.Fatalf("exact file is %d bytes", len(exact))
	}
	body := do(t, s, "GET", urlpath.FileURL(filepath.Join(repo, "exact.txt"))).Body.String()
	if !strings.Contains(body, strings.Repeat("x", 63)) || strings.Contains(body, "too large") {
		t.Error("a file of 1 MiB does not show its content")
	}
	rec := do(t, s, "GET", urlpath.FileURL(filepath.Join(repo, "big.txt")))
	body = rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, "too large") || !strings.Contains(body, "1048577 bytes") {
		t.Errorf("large file page: %d\n%.500s", rec.Code, body)
	}
	if strings.Contains(body, strings.Repeat("x", 63)) {
		t.Error("the large file page shows the content")
	}
}

// TestDirectoryShowsReadme checks D028: a directory page shows the README.md
// of that directory, the URL stays the directory URL, and the README goes
// through the same checks as a file URL.
func TestDirectoryShowsReadme(t *testing.T) {
	s, root, repo := fixture(t)
	src := filepath.Join(repo, "src")
	readme := filepath.Join(src, "readme.md")
	if err := os.WriteFile(readme, []byte("# Shown title\n\nShown text.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec := do(t, s, "GET", urlpath.FileURL(src))
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200 with no redirect", src, rec.Code)
	}
	if !strings.Contains(body, `<p class="readme-head"><a href="`+urlpath.FileURL(readme)+`">readme.md</a>`) {
		t.Errorf("directory page has no link to its README:\n%s", body)
	}
	if !strings.Contains(body, `<h1 id="shown-title">Shown title<a href="#shown-title" class="anchor"`) || !strings.Contains(body, `class="chroma"`) || !strings.Contains(body, `class="md-switch"`) {
		t.Errorf("directory page does not show the README as in the file view of a Markdown file:\n%s", body)
	}
	if tr := treeOf(t, body); !strings.Contains(tr, `class="f cur" data-path="`+readme+`"`) {
		t.Errorf("the README row is not marked:\n%s", tr)
	}
	if !strings.Contains(body, `data-root="`+src+`"`) {
		t.Error("the tree top is not the directory")
	}

	// A directory with no README.md shows only the notice.
	if body := do(t, s, "GET", urlpath.FileURL(repo)).Body.String(); strings.Contains(body, "readme-head") {
		t.Errorf("directory with no README shows one:\n%s", body)
	}

	// A README.md that links to a file outside the roots does not show.
	loose := filepath.Join(root, "loose")
	if err := os.Symlink(filepath.Join(filepath.Dir(root), "outside", "secret"), filepath.Join(loose, "README.md")); err != nil {
		t.Fatal(err)
	}
	if body := do(t, s, "GET", urlpath.FileURL(loose)).Body.String(); strings.Contains(body, "readme-head") || strings.Contains(body, "secret\n") {
		t.Errorf("directory page shows a README outside the roots:\n%s", body)
	}

	// A README.md larger than the cap of D020 shows the notice and no content.
	big := strings.Repeat("y", MaxFileSize+1)
	if err := os.WriteFile(readme, []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	body = do(t, s, "GET", urlpath.FileURL(src)).Body.String()
	if !strings.Contains(body, "too large") || strings.Contains(body, strings.Repeat("y", 100)) {
		t.Error("a large README shows its content")
	}
}

// TestTreeShowsFileSize checks D042: each file row of the tree shows the size
// of the file, a directory row shows none, and a link to a file outside the
// roots shows none.
func TestTreeShowsFileSize(t *testing.T) {
	s, root, repo := fixture(t)
	src := filepath.Join(repo, "src")
	if err := os.WriteFile(filepath.Join(src, "big.txt"), []byte(strings.Repeat("x", 1536)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(src, "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(filepath.Dir(root), "outside", "secret"), filepath.Join(src, "away")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(src, "main.go"), filepath.Join(src, "near")); err != nil {
		t.Fatal(err)
	}
	row := func(body, p string) string {
		t.Helper()
		i := strings.Index(body, `data-path="`+p+`"`)
		if i < 0 {
			t.Fatalf("no row for %s:\n%s", p, body)
		}
		j := strings.Index(body[i:], "</li>")
		return body[i : i+j]
	}
	level := do(t, s, "GET", treePath+"?path="+url.QueryEscape(src)).Body.String()
	page := treeOf(t, do(t, s, "GET", urlpath.FileURL(src)).Body.String())
	for name, body := range map[string]string{"level": level, "page": page} {
		if r := row(body, filepath.Join(src, "main.go")); !strings.Contains(r, `<span class="size" title="29 bytes">29 B</span>`) {
			t.Errorf("%s: main.go row has no size: %s", name, r)
		}
		if r := row(body, filepath.Join(src, "big.txt")); !strings.Contains(r, `>1.5 KiB</span>`) {
			t.Errorf("%s: big.txt row has no size: %s", name, r)
		}
		if r := row(body, filepath.Join(src, "near")); !strings.Contains(r, `>29 B</span>`) {
			t.Errorf("%s: a link to a file below the root has no size: %s", name, r)
		}
		if r := row(body, filepath.Join(src, "deep")); strings.Contains(r, `class="size"`) {
			t.Errorf("%s: a directory row has a size: %s", name, r)
		}
		if r := row(body, filepath.Join(src, "away")); strings.Contains(r, `class="size"`) {
			t.Errorf("%s: a link outside the roots has a size: %s", name, r)
		}
	}
}

func TestShortSize(t *testing.T) {
	for n, want := range map[int64]string{
		0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 1536: "1.5 KiB", 10 << 10: "10 KiB",
		1<<20 - 1: "1.0 MiB", 1 << 20: "1.0 MiB", 25 << 20: "25 MiB", 3 << 30: "3.0 GiB",
	} {
		if got := shortSize(n); got != want {
			t.Errorf("shortSize(%d) = %q, want %q", n, got, want)
		}
	}
}

// TestMarkdownOpensRendered checks D043: the page of a Markdown file holds
// the rendered form first, the highlighted source for the switch, and the
// switch, whose label names the source that a click opens (D047). A relative link of a README on a directory page points below
// that directory, also though the directory URL has no last slash.
func TestMarkdownOpensRendered(t *testing.T) {
	s, _, repo := fixture(t)
	src := filepath.Join(repo, "src")
	doc := filepath.Join(src, "guide.md")
	if err := os.WriteFile(doc, []byte("# Guide\n\nRead [main](main.go).\n\n<b>bold</b>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	body := do(t, s, "GET", urlpath.FileURL(doc)).Body.String()
	for _, want := range []string{
		`<div class="md" data-view="preview">`,
		`<h1 id="guide">Guide<a href="#guide" class="anchor"`,
		`href="` + urlpath.FileURL(filepath.Join(src, "main.go")) + `"`,
		`<div class="md-raw"><pre class="chroma">`,
		`<button type="button" class="md-switch" title="The rendered form shows. Click to show the Markdown source with line numbers.">Raw</button>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("Markdown page has no %s:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<b>bold</b>") || strings.Contains(body, "<input") || strings.Count(body, "<script") != 1 {
		t.Errorf("Markdown page holds HTML from the file or an input:\n%s", body)
	}
	if body := do(t, s, "GET", urlpath.FileURL(filepath.Join(src, "main.go"))).Body.String(); strings.Contains(body, "md-switch") || strings.Contains(body, `class="md"`) {
		t.Errorf("a Go file has a Markdown view:\n%s", body)
	}

	// The README of a directory page.
	if err := os.Rename(doc, filepath.Join(src, "README.md")); err != nil {
		t.Fatal(err)
	}
	body = do(t, s, "GET", urlpath.FileURL(src)).Body.String()
	if !strings.Contains(body, `<h1 id="guide">Guide<a href="#guide" class="anchor"`) || !strings.Contains(body, `href="`+urlpath.FileURL(filepath.Join(src, "main.go"))+`"`) {
		t.Errorf("directory README is not rendered, or its link is not below the directory:\n%s", body)
	}
	if !strings.Contains(body, `class="md-switch"`) || !strings.Contains(body, `<div class="md-raw"><pre class="chroma">`) {
		t.Errorf("directory README has no view switch:\n%s", body)
	}
}

// TestReadmeHeaderVersions checks D048: with no look, the README name and
// the switch of a directory page stay above the README. Version A puts them
// in the header as a link after the directory path, and version B as the
// last part of the path. In each version the README shows below the notice.
func TestReadmeHeaderVersions(t *testing.T) {
	s, _, repo := fixture(t)
	src := filepath.Join(repo, "src")
	readme := filepath.Join(src, "README.md")
	if err := os.WriteFile(readme, []byte("# Shown title\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := urlpath.FileURL(readme)
	header := func(body string) string {
		i, j := strings.Index(body, "<header>"), strings.Index(body, "</header>")
		if i < 0 || j < i {
			t.Fatalf("page has no header:\n%.400s", body)
		}
		return body[i:j]
	}
	body := do(t, s, "GET", urlpath.FileURL(src)).Body.String()
	if h := header(body); strings.Contains(h, "README.md") || strings.Contains(h, "md-switch") || strings.Contains(body, "look-") {
		t.Errorf("no look: the header has the README name or the switch:\n%s", h)
	}
	if !strings.Contains(body, `<p class="readme-head"><a href="`+link+`">README.md</a>`) {
		t.Errorf("no look: no README head above the README:\n%s", body)
	}

	for look, want := range map[string]string{
		"a": ` <a class="readme-link" href="` + link + `">README.md</a> <button type="button" class="md-switch"`,
		"b": `/<a class="readme-crumb" href="` + link + `">README.md</a> <button type="button" class="md-switch"`,
	} {
		if err := s.SetLook(look); err != nil {
			t.Fatal(err)
		}
		body := do(t, s, "GET", urlpath.FileURL(src)).Body.String()
		if h := header(body); !strings.Contains(h, want) || strings.Contains(h, `class="copy"`) {
			t.Errorf("look %s: header does not end with the README name and the switch, or has Copy path:\n%s", look, h)
		}
		if !strings.Contains(body, `<span class="look">version `+strings.ToUpper(look)+`</span>`) {
			t.Errorf("look %s: no version label", look)
		}
		if strings.Contains(body, "readme-head") || !strings.Contains(body, `<div class="readme">`) || !strings.Contains(body, `<h1 id="shown-title">`) {
			t.Errorf("look %s: the README does not show below the notice with no head:\n%s", look, body)
		}
		// A file page keeps its header.
		if h := header(do(t, s, "GET", link).Body.String()); !strings.Contains(h, `class="copy"`) || strings.Contains(h, "readme-") {
			t.Errorf("look %s: the header of a file page changed:\n%s", look, h)
		}
		// A directory with no README has no name in the header.
		if h := header(do(t, s, "GET", urlpath.FileURL(repo)).Body.String()); strings.Contains(h, "readme-") || strings.Contains(h, "md-switch") {
			t.Errorf("look %s: a directory with no README has a README name:\n%s", look, h)
		}
	}
	if err := s.SetLook("c"); err == nil {
		t.Error("look c: no error")
	}
}
