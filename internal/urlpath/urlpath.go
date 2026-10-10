// Package urlpath maps between file paths and codeview URLs (D007).
//
// The URL path of a file is /file: and then its absolute path, for example
// /file:/home/u/code/app/main.go. A line is the fragment #L42, and a range is
// #L42-L60. The browser keeps the fragment, so the server never sees it.
//
// Parse also accepts three pasted forms and gives a redirect for each: a
// :line or :line:column suffix, a path that starts with ~/, and a file:// URI.
package urlpath

import (
	"path"
	"regexp"
	"strconv"
	"strings"
)

// Prefix starts the URL path of each file and directory.
const Prefix = "/file:"

// Kind tells what a URL path names.
type Kind int

const (
	// NotFile is a URL path that does not start with Prefix: a page or an asset of codeview.
	NotFile Kind = iota
	// File is a clean absolute file or directory path. Serve it.
	File
	// Redirect is a pasted form. Send the client to Location.
	Redirect
	// Invalid starts with Prefix but names no absolute path. Answer 404.
	Invalid
)

// Result is the outcome of Parse.
type Result struct {
	Kind Kind
	// Path is the clean absolute path, for File and Redirect.
	Path string
	// Line is the line from a :line suffix, or 0.
	Line int
	// Location is the URL to redirect to, for Redirect.
	Location string
}

var lineSuffix = regexp.MustCompile(`^(.*?):([0-9]+)(?::[0-9]+)?:?$`)

// Parse reads a decoded URL path. Home is the home directory for ~/ paths.
func Parse(urlPath, home string) Result {
	if !strings.HasPrefix(urlPath, Prefix) {
		return Result{Kind: NotFile}
	}
	p := strings.TrimPrefix(urlPath, Prefix)
	changed := false

	// A pasted file:// URI: /file:///abs or /file://localhost/abs.
	if strings.HasPrefix(p, "//") {
		rest := strings.TrimPrefix(p, "//")
		host, abs, ok := strings.Cut(rest, "/")
		if !ok || (host != "" && host != "localhost") {
			return Result{Kind: Invalid}
		}
		p = "/" + abs
		changed = true
	}

	if p == "~" || strings.HasPrefix(p, "~/") {
		if home == "" {
			return Result{Kind: Invalid}
		}
		p = strings.TrimSuffix(home, "/") + strings.TrimPrefix(p, "~")
		changed = true
	}

	line := 0
	if m := lineSuffix.FindStringSubmatch(p); m != nil {
		n, err := strconv.Atoi(m[2])
		if err == nil && n > 0 {
			p, line = m[1], n
			changed = true
		}
	}

	if !strings.HasPrefix(p, "/") {
		return Result{Kind: Invalid}
	}
	if clean := path.Clean(p); clean != p {
		p = clean
		changed = true
	}
	if changed {
		return Result{Kind: Redirect, Path: p, Line: line, Location: LineURL(p, line)}
	}
	return Result{Kind: File, Path: p}
}

// FileURL returns the URL path of the absolute path abs. It escapes each byte
// that is not valid in a URL path, and keeps / and : as they are.
func FileURL(abs string) string {
	return Prefix + escape(abs)
}

// LineURL returns FileURL(abs) with the fragment #L<line>. If line is 0 or
// less, it returns FileURL(abs).
func LineURL(abs string, line int) string {
	if line <= 0 {
		return FileURL(abs)
	}
	return FileURL(abs) + "#L" + strconv.Itoa(line)
}

// RangeURL returns FileURL(abs) with the fragment #L<from>-L<to>.
func RangeURL(abs string, from, to int) string {
	if to <= from {
		return LineURL(abs, from)
	}
	return FileURL(abs) + "#L" + strconv.Itoa(from) + "-L" + strconv.Itoa(to)
}

const hex = "0123456789ABCDEF"

// escape keeps the RFC 3986 pchar set and "/", and escapes all other bytes.
func escape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if keep(c) {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

func keep(c byte) bool {
	switch {
	case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		return true
	}
	return strings.IndexByte("-._~/:@!$&'()*+,;=", c) >= 0
}
