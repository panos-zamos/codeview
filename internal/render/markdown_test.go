package render

import (
	"strings"
	"testing"
)

// TestMarkdownRendersSafely checks D043: a Markdown file renders as HTML with
// its tables and heading ids. A relative link or image points to the
// codeview URL of its target. HTML in the file, a javascript: link and a
// task list box do not go into the page. Each heading ends with a link to
// its own id (D045).
func TestMarkdownRendersSafely(t *testing.T) {
	src := "# Usage notes\n\n" +
		"See [the code](../src/main.go#L3), [a part](#usage-notes) and [the web](https://example.com/x).\n\n" +
		"![logo](img/logo.png)\n\n" +
		"| a | b |\n|---|---|\n| 1 | 2 |\n\n" +
		"<script>alert(1)</script>\n\n" +
		"[bad](javascript:alert(1))\n\n" +
		"- [ ] open task\n"
	link := func(abs string) string { return "/file:" + abs }
	out, err := Markdown("/r/app/docs/guide.md", []byte(src), link)
	if err != nil {
		t.Fatal(err)
	}
	html := string(out)
	for _, want := range []string{
		`<h1 id="usage-notes">Usage notes<a href="#usage-notes" class="anchor" title="Put this heading in the URL">#</a></h1>`,
		`href="/file:/r/app/src/main.go#L3"`,
		`href="#usage-notes"`,
		`href="https://example.com/x"`,
		`<a href="/file:/r/app/docs/img/logo.png">logo</a>`,
		`<table>`,
		`[ ] open task`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("no %s in:\n%s", want, html)
		}
	}
	for _, bad := range []string{"<script", "<img", "<input", "javascript:"} {
		if strings.Contains(html, bad) {
			t.Errorf("%s in:\n%s", bad, html)
		}
	}
}

func TestIsMarkdown(t *testing.T) {
	for name, want := range map[string]bool{"a.md": true, "README.MD": true, "x.markdown": true, "a.mdx": false, "md": false, "a.go": false} {
		if got := IsMarkdown(name); got != want {
			t.Errorf("IsMarkdown(%q) = %v", name, got)
		}
	}
}
