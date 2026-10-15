package render

import (
	"bytes"
	"html/template"
	"net/url"
	"path"
	"path/filepath"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// IsMarkdown reports whether the file name is a Markdown file: the extension
// is .md or .markdown, with any case (D043).
func IsMarkdown(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".markdown":
		return true
	}
	return false
}

// markdown renders CommonMark with the GitHub tables, strikethrough and
// autolinks. It has no task list, because a task list item is an input
// element (spec node no-editor). It has no unsafe option, so the HTML in a
// file never goes into the page: goldmark writes a comment in its place,
// and it removes a javascript:, vbscript:, file: or data: link (D019, D043).
var markdown = goldmark.New(
	goldmark.WithExtensions(extension.Table, extension.Strikethrough, extension.Linkify),
	goldmark.WithParserOptions(parser.WithAutoHeadingID()),
)

// Markdown renders the Markdown file name as HTML (D043). Link gives the URL
// of an absolute file path. A relative link or image in the file then points
// to the codeview URL of its target, also on a directory page, whose URL has
// no last slash. An image shows as a link with its alt text, because the
// CSP of D019 and the file view of codeview cannot show an image. Each
// heading ends with a link to its own id, so a click puts the heading in the
// URL (D045).
func Markdown(name string, src []byte, link func(abs string) string) (template.HTML, error) {
	doc := markdown.Parser().Parse(text.NewReader(src))
	dir := filepath.Dir(name)
	var images []*ast.Image
	var headings []*ast.Heading
	err := ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch v := n.(type) {
		case *ast.Link:
			v.Destination = []byte(resolveLink(dir, string(v.Destination), link))
		case *ast.Image:
			images = append(images, v)
		case *ast.Heading:
			headings = append(headings, v)
		}
		return ast.WalkContinue, nil
	})
	if err != nil {
		return "", err
	}
	for _, img := range images {
		a := ast.NewLink()
		a.Destination = []byte(resolveLink(dir, string(img.Destination), link))
		a.Title = img.Title
		for c := img.FirstChild(); c != nil; {
			next := c.NextSibling()
			a.AppendChild(a, c)
			c = next
		}
		if a.ChildCount() == 0 {
			a.AppendChild(a, ast.NewString(img.Destination))
		}
		img.Parent().ReplaceChild(img.Parent(), img, a)
	}
	// The parser gives each heading its id. The link goes in after the walk,
	// so the id and the links of the file stay as they are.
	for _, h := range headings {
		id, ok := h.AttributeString("id")
		b, isBytes := id.([]byte)
		if !ok || !isBytes || len(b) == 0 {
			continue
		}
		a := ast.NewLink()
		a.Destination = append([]byte("#"), b...)
		a.SetAttributeString("class", []byte("anchor"))
		a.SetAttributeString("title", []byte("Put this heading in the URL"))
		a.AppendChild(a, ast.NewString([]byte("#")))
		h.AppendChild(h, a)
	}
	var buf bytes.Buffer
	if err := markdown.Renderer().Render(&buf, src, doc); err != nil {
		return "", err
	}
	return template.HTML(buf.String()), nil
}

// resolveLink returns the URL for the link dest in a Markdown file in the
// directory dir. A relative path becomes the codeview URL of the file that
// it names, with its fragment. A URL with a scheme, a path that starts with
// a slash and a fragment alone stay as they are.
func resolveLink(dir, dest string, link func(abs string) string) string {
	if dest == "" || strings.HasPrefix(dest, "#") || strings.HasPrefix(dest, "/") {
		return dest
	}
	u, err := url.Parse(dest)
	if err != nil || u.Scheme != "" || u.Host != "" || u.Path == "" {
		return dest
	}
	out := link(filepath.Join(dir, filepath.FromSlash(path.Clean(u.Path))))
	if u.Fragment != "" {
		out += "#" + u.EscapedFragment()
	}
	return out
}
