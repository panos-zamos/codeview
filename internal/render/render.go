// Package render turns the bytes of a file into highlighted HTML on the
// server (D001). The page needs only a small style sheet, and no editor or
// highlighter code runs in the browser.
package render

import (
	"bytes"
	"html/template"
	"path/filepath"
	"strings"

	"github.com/alecthomas/chroma/v2"
	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/alecthomas/chroma/v2/styles"
)

// sniffLen is the number of leading bytes that the binary check reads. Git
// uses the same rule: a NUL byte in the first 8000 bytes marks a binary file.
const sniffLen = 8000

// StyleName is the Chroma style for the token colours.
const StyleName = "github"

// Result is a rendered file.
type Result struct {
	// HTML is a <pre class="chroma"> element with one span.line for each line.
	// It is empty for a binary file.
	HTML template.HTML
	// Lexer is the name of the Chroma lexer, or "" for a binary file.
	Lexer string
	// Binary is true when the file holds a NUL byte near its start.
	Binary bool
}

var formatter = chromahtml.New(
	chromahtml.WithClasses(true),
	chromahtml.TabWidth(4),
)

// IsBinary reports whether src looks like a binary file.
func IsBinary(src []byte) bool {
	if len(src) > sniffLen {
		src = src[:sniffLen]
	}
	return bytes.IndexByte(src, 0) >= 0
}

// LexerFor returns the lexer for a file name. A .php or .phtml file always
// uses PHTML (D002), because the PHP lexer makes one large error token after
// the first ?> in a file that mixes HTML and PHP.
func LexerFor(name string, src []byte) chroma.Lexer {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".php", ".phtml":
		if l := lexers.Get("PHTML"); l != nil {
			return l
		}
	}
	if l := lexers.Match(filepath.Base(name)); l != nil {
		return l
	}
	if l := lexers.Analyse(string(src)); l != nil {
		return l
	}
	return lexers.Fallback
}

// File renders src, the content of the file name.
func File(name string, src []byte) (Result, error) {
	if IsBinary(src) {
		return Result{Binary: true}, nil
	}
	lexer := chroma.Coalesce(LexerFor(name, src))
	it, err := lexer.Tokenise(nil, string(src))
	if err != nil {
		return Result{}, err
	}
	style := styles.Get(StyleName)
	var buf bytes.Buffer
	if err := formatter.Format(&buf, style, it); err != nil {
		return Result{}, err
	}
	return Result{HTML: template.HTML(buf.String()), Lexer: lexer.Config().Name}, nil
}

// CSS returns the style sheet for the token classes.
func CSS() string {
	var buf bytes.Buffer
	_ = formatter.WriteCSS(&buf, styles.Get(StyleName))
	return buf.String()
}
