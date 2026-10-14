package roots

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// rule is one pattern line of a .gitignore file.
type rule struct {
	re      *regexp.Regexp
	negate  bool
	dirOnly bool
}

// ruleSet holds the rules of one ignore file. Base is the directory of the
// file, relative to the repository root, or "" for the root.
type ruleSet struct {
	base  string
	rules []rule
}

// readRules reads an ignore file. A file that does not exist gives no rules.
func readRules(file, base string) *ruleSet {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	rs := &ruleSet{base: base}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if r, ok := parseRule(sc.Text()); ok {
			rs.rules = append(rs.rules, r)
		}
	}
	if len(rs.rules) == 0 {
		return nil
	}
	return rs
}

// parseRule turns one line of a .gitignore file into a rule. It follows the
// pattern format in the gitignore manual page.
func parseRule(line string) (rule, bool) {
	line = strings.TrimSuffix(line, "\r")
	line = trimTrailingSpaces(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return rule{}, false
	}
	var r rule
	switch {
	case strings.HasPrefix(line, "!"):
		r.negate = true
		line = line[1:]
	case strings.HasPrefix(line, `\!`), strings.HasPrefix(line, `\#`):
		line = line[1:]
	}
	if strings.HasSuffix(line, "/") {
		r.dirOnly = true
		line = strings.TrimRight(line, "/")
	}
	if line == "" {
		return rule{}, false
	}
	// A slash at the start or in the middle anchors the pattern to the
	// directory of the ignore file. With no slash, the pattern matches a name
	// at any depth.
	anchored := strings.Contains(line, "/")
	line = strings.TrimPrefix(line, "/")
	expr := globToRegexp(line)
	if anchored {
		expr = "^" + expr + "$"
	} else {
		expr = "^(?:.*/)?" + expr + "$"
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return rule{}, false
	}
	r.re = re
	return r, true
}

// trimTrailingSpaces removes the spaces at the end of line, except a space
// that a backslash escapes.
func trimTrailingSpaces(line string) string {
	for strings.HasSuffix(line, " ") && !strings.HasSuffix(line, `\ `) {
		line = line[:len(line)-1]
	}
	return line
}

// globToRegexp translates a gitignore glob to a regular expression. A "*"
// and a "?" do not match a slash. A "**" between slashes matches zero or more
// directories.
func globToRegexp(g string) string {
	var b strings.Builder
	for i := 0; i < len(g); i++ {
		c := g[i]
		switch {
		case c == '*' && strings.HasPrefix(g[i:], "**"):
			atStart := i == 0 || g[i-1] == '/'
			rest := g[i+2:]
			switch {
			case atStart && strings.HasPrefix(rest, "/"):
				// "**/" matches zero or more directories.
				b.WriteString("(?:.*/)?")
				i += 2
			case atStart && rest == "":
				// A last "/**" matches everything inside.
				b.WriteString(".*")
				i++
			default:
				b.WriteString("[^/]*")
				i++
			}
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		case c == '[':
			end := strings.IndexByte(g[i+1:], ']')
			if end < 0 {
				b.WriteString(`\[`)
				continue
			}
			class := g[i+1 : i+1+end]
			if strings.HasPrefix(class, "!") {
				class = "^" + class[1:]
			}
			b.WriteString("[" + strings.ReplaceAll(class, `\`, `\\`) + "]")
			i += end + 1
		case c == '\\' && i+1 < len(g):
			i++
			b.WriteString(regexp.QuoteMeta(string(g[i])))
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return b.String()
}

// ignored reports whether the path rel, relative to the repository root, is
// ignored. Sets are in order from the lowest to the highest precedence. The
// last rule that matches decides.
func ignored(sets []*ruleSet, rel string, isDir bool) bool {
	result := false
	for _, rs := range sets {
		p := rel
		if rs.base != "" {
			if !strings.HasPrefix(rel, rs.base+"/") {
				continue
			}
			p = rel[len(rs.base)+1:]
		}
		for _, r := range rs.rules {
			if r.dirOnly && !isDir {
				continue
			}
			if r.re.MatchString(p) {
				result = !r.negate
			}
		}
	}
	return result
}

// Files returns the paths of the files in the repository repo, relative to
// repo and sorted. It leaves out each .git entry and each path that a
// .gitignore file or .git/info/exclude ignores. It does not follow a symbolic
// link to a directory. It runs no git command.
func Files(repo string) ([]string, error) {
	files, _, err := Entries(repo)
	return files, err
}

// Entries returns the files and the directories of the repository repo, with
// the same rules as Files. Both lists are relative to repo and sorted. The
// directory list does not hold repo itself.
func Entries(repo string) (files, dirs []string, err error) {
	var sets []*ruleSet
	if rs := readRules(filepath.Join(repo, ".git", "info", "exclude"), ""); rs != nil {
		sets = append(sets, rs)
	}
	err = walkFiles(repo, "", sets, &files, &dirs)
	sort.Strings(files)
	sort.Strings(dirs)
	return files, dirs, err
}

func walkFiles(repo, rel string, sets []*ruleSet, out, dirs *[]string) error {
	dir := filepath.Join(repo, filepath.FromSlash(rel))
	entries, err := os.ReadDir(dir)
	if err != nil {
		if rel == "" {
			return err
		}
		return nil
	}
	if rs := readRules(filepath.Join(dir, ".gitignore"), rel); rs != nil {
		// Copy the slice, so that a sibling directory does not see these rules.
		sets = append(sets[:len(sets):len(sets)], rs)
	}
	for _, e := range entries {
		name := e.Name()
		if name == ".git" {
			continue
		}
		child := name
		if rel != "" {
			child = rel + "/" + name
		}
		isDir := e.IsDir()
		if ignored(sets, child, isDir) {
			continue
		}
		if isDir {
			*dirs = append(*dirs, child)
			_ = walkFiles(repo, child, sets, out, dirs)
			continue
		}
		if e.Type()&os.ModeSymlink != 0 {
			fi, err := os.Stat(filepath.Join(dir, name))
			if err != nil || fi.IsDir() {
				continue
			}
		} else if !e.Type().IsRegular() {
			continue
		}
		*out = append(*out, child)
	}
	return nil
}
