package render

import (
	"strings"
	"testing"
)

func TestHighlightGo(t *testing.T) {
	src := "package main\n\nfunc main() {\n\tprintln(\"<hi>\")\n}\n"
	r, err := File("/x/main.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	h := string(r.HTML)
	if r.Lexer != "Go" || r.Binary {
		t.Fatalf("lexer = %q, binary = %v", r.Lexer, r.Binary)
	}
	for _, want := range []string{
		`<pre class="chroma">`,
		`<span class="kn">package</span>`,
		`<span class="kd">func</span>`,
		`&lt;hi&gt;`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("output has no %s:\n%s", want, h)
		}
	}
	// One span.line for each source line, and no inline colours or line numbers (D003).
	if n := strings.Count(h, `<span class="line">`); n != 5 {
		t.Errorf("lines = %d, want 5", n)
	}
	for _, bad := range []string{"style=", `class="ln"`, `class="lnt"`, "<script", "<a "} {
		if strings.Contains(h, bad) {
			t.Errorf("output holds %q", bad)
		}
	}
	if css := CSS(); !strings.Contains(css, ".chroma .kd") || len(css) > 8000 {
		t.Errorf("CSS is %d bytes or has no .kd class", len(css))
	}
}

func TestPHPUsesPHTMLLexer(t *testing.T) {
	src := "<html><body>\n<?php if ($a) { ?>\n<p class=\"x\">Hello</p>\n<?php } ?>\n<?= $name ?>\n</body></html>\n"
	for _, name := range []string{"/x/index.php", "/x/view.phtml", "/x/UPPER.PHP"} {
		if got := LexerFor(name, []byte(src)).Config().Name; got != "PHTML" {
			t.Errorf("LexerFor(%s) = %s, want PHTML", name, got)
		}
		r, err := File(name, []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(r.HTML), `class="err"`) {
			t.Errorf("%s: output has error tokens:\n%s", name, r.HTML)
		}
	}
}

func TestBinaryFileShowsNotice(t *testing.T) {
	src := append([]byte("\x89PNG\r\n\x1a\n"), 0, 0, 0, 13)
	r, err := File("/x/logo.png", src)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Binary || r.HTML != "" {
		t.Fatalf("binary = %v, html = %q", r.Binary, r.HTML)
	}
	// A NUL byte after the first 8000 bytes does not make the file binary.
	late := append([]byte(strings.Repeat("a", 9000)), 0)
	if IsBinary(late) {
		t.Fatal("late NUL byte: binary")
	}
}
