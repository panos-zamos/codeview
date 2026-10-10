package urlpath

import (
	"net/url"
	"testing"
)

const home = "/home/u"

func TestFileURLIsAbsolutePath(t *testing.T) {
	cases := []struct{ abs, want string }{
		{"/home/u/code/app/go.mod", "/file:/home/u/code/app/go.mod"},
		{"/home/u/a b/c#d?e%f.go", "/file:/home/u/a%20b/c%23d%3Fe%25f.go"},
		{"/home/u/x:y/über.go", "/file:/home/u/x:y/%C3%BCber.go"},
	}
	for _, c := range cases {
		if got := FileURL(c.abs); got != c.want {
			t.Errorf("FileURL(%q) = %q, want %q", c.abs, got, c.want)
		}
		// The URL decodes back to the same path, and Parse serves it with no redirect.
		u, err := url.Parse("http://127.0.0.1:7810" + c.want)
		if err != nil {
			t.Fatal(err)
		}
		r := Parse(u.Path, home)
		if r.Kind != File || r.Path != c.abs {
			t.Errorf("Parse(%q) = %+v, want File %q", u.Path, r, c.abs)
		}
	}
	if got := LineURL("/home/u/a.go", 42); got != "/file:/home/u/a.go#L42" {
		t.Errorf("LineURL = %q", got)
	}
	if got := RangeURL("/home/u/a.go", 42, 60); got != "/file:/home/u/a.go#L42-L60" {
		t.Errorf("RangeURL = %q", got)
	}
	if got := LineURL("/home/u/a.go", 0); got != "/file:/home/u/a.go" {
		t.Errorf("LineURL line 0 = %q", got)
	}
}

func TestLineSuffixRedirects(t *testing.T) {
	cases := []string{
		"/file:/home/u/app/main.go:42",
		"/file:/home/u/app/main.go:42:",
		"/file:/home/u/app/main.go:42:7",
		"/file:/home/u/app/main.go:42:7:",
	}
	for _, in := range cases {
		r := Parse(in, home)
		if r.Kind != Redirect || r.Location != "/file:/home/u/app/main.go#L42" || r.Line != 42 {
			t.Errorf("Parse(%q) = %+v, want a redirect to line 42", in, r)
		}
	}
	// A colon that is not a line suffix stays in the path.
	if r := Parse("/file:/home/u/x:y/main.go", home); r.Kind != File {
		t.Errorf("colon in a directory name: %+v", r)
	}
	if r := Parse("/file:/home/u/main.go:0", home); r.Kind != File {
		t.Errorf("line 0: %+v, want File", r)
	}
}

func TestTildeRedirects(t *testing.T) {
	r := Parse("/file:~/code/app/main.go", home)
	if r.Kind != Redirect || r.Location != "/file:/home/u/code/app/main.go" {
		t.Errorf("tilde: %+v", r)
	}
	r = Parse("/file:~/code/app/main.go:9:", home)
	if r.Kind != Redirect || r.Location != "/file:/home/u/code/app/main.go#L9" {
		t.Errorf("tilde with line: %+v", r)
	}
	if r := Parse("/file:~/x", ""); r.Kind != Invalid {
		t.Errorf("tilde with no home: %+v, want Invalid", r)
	}
	if r := Parse("/file:~other/x", home); r.Kind != Invalid {
		t.Errorf("~user form: %+v, want Invalid", r)
	}
}

func TestFilePrefixSeparatesFiles(t *testing.T) {
	for _, p := range []string{"/", "/assets/code.css", "/home/u/app/main.go", "/files/x", "/file"} {
		if r := Parse(p, home); r.Kind != NotFile {
			t.Errorf("Parse(%q) = %+v, want NotFile", p, r)
		}
	}
	if r := Parse("/file:/home/u/app", home); r.Kind != File || r.Path != "/home/u/app" {
		t.Errorf("directory: %+v", r)
	}
	if r := Parse("/file:/", home); r.Kind != File || r.Path != "/" {
		t.Errorf("filesystem root: %+v", r)
	}
	for _, p := range []string{"/file:", "/file:home/u/a.go", "/file:relative"} {
		if r := Parse(p, home); r.Kind != Invalid {
			t.Errorf("Parse(%q) = %+v, want Invalid", p, r)
		}
	}
	// Dot segments and a last slash redirect to the clean path.
	r := Parse("/file:/home/u/app/../lib/", home)
	if r.Kind != Redirect || r.Location != "/file:/home/u/lib" {
		t.Errorf("dot segments: %+v", r)
	}
}

func TestFileURIRedirects(t *testing.T) {
	cases := map[string]string{
		"/file:///home/u/app/main.go":          "/file:/home/u/app/main.go",
		"/file://localhost/home/u/app/main.go": "/file:/home/u/app/main.go",
		"/file:///home/u/app/main.go:42:7:":    "/file:/home/u/app/main.go#L42",
		"/file:///home/u/a b.go":               "/file:/home/u/a%20b.go",
	}
	for in, want := range cases {
		r := Parse(in, home)
		if r.Kind != Redirect || r.Location != want {
			t.Errorf("Parse(%q) = %+v, want a redirect to %q", in, r, want)
		}
	}
	// A percent-encoded file URI decodes before Parse sees it.
	u, _ := url.Parse("http://127.0.0.1:7810/file:///home/u/a%20b.go")
	if r := Parse(u.Path, home); r.Kind != Redirect || r.Path != "/home/u/a b.go" {
		t.Errorf("encoded URI: %+v", r)
	}
	if r := Parse("/file://otherhost/home/u/a.go", home); r.Kind != Invalid {
		t.Errorf("remote host: %+v, want Invalid", r)
	}
}
