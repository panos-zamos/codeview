package web

// The tests in this file drive a headless Chrome with chromedp (D012). They
// check the behaviour that runs in the browser: the finder, the tree, Copy
// path, and back and forward.
//
// The browser starts at the first browser test, not in TestMain. Thus a
// machine with no Chrome fails only the browser tests. A browser test skips
// when it finds no Chrome, and kerf counts a skip as a failure.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"

	"codeview/internal/roots"
	"codeview/internal/urlpath"
)

// browserTimeout is the time limit of one browser test.
const browserTimeout = 20 * time.Second

var browser struct {
	once   sync.Once
	ctx    context.Context
	cancel func()
	err    error
}

// chromePath returns the path of a Chrome or Chromium binary. The variable
// CODEVIEW_CHROME overrides the search.
func chromePath() string {
	if p := os.Getenv("CODEVIEW_CHROME"); p != "" {
		return p
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "chrome"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

func startBrowser() {
	path := chromePath()
	if path == "" {
		browser.err = errors.New("no Chrome or Chromium binary on PATH. Set CODEVIEW_CHROME to its path")
		return
	}
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.ExecPath(path),
		chromedp.WindowSize(1280, 800),
	)
	actx, acancel := chromedp.NewExecAllocator(context.Background(), opts...)
	bctx, bcancel := chromedp.NewContext(actx)
	// The first Run starts Chrome, and Chrome lives as long as the context of
	// that Run. So this Run gets bctx and not a context with a time limit.
	timer := time.AfterFunc(browserTimeout, bcancel)
	err := chromedp.Run(bctx)
	timer.Stop()
	if err != nil {
		bcancel()
		acancel()
		browser.err = err
		return
	}
	browser.ctx = bctx
	browser.cancel = func() { bcancel(); acancel() }
}

func TestMain(m *testing.M) {
	code := m.Run()
	if browser.cancel != nil {
		browser.cancel()
	}
	os.Exit(code)
}

// tab starts the browser if it does not run yet and returns a new tab with a
// time limit. It also serves s on a loopback port and returns its base URL.
func tab(t *testing.T, s *Server) (context.Context, string) {
	t.Helper()
	browser.once.Do(startBrowser)
	if browser.err != nil {
		t.Skipf("no browser: %v", browser.err)
	}
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	tctx, tcancel := chromedp.NewContext(browser.ctx)
	ctx, cancel := context.WithTimeout(tctx, browserTimeout)
	t.Cleanup(func() { cancel(); tcancel() })
	return ctx, srv.URL
}

// browserFixture makes a root with one repository "app" for the browser
// tests and returns the server, the root and the repository path.
func browserFixture(t *testing.T) (*Server, string, string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "root")
	repo := filepath.Join(root, "app")
	files := map[string]string{
		"src/main.go":       "package main\n\nfunc main() {\n\tprintln(\"main\")\n}\n",
		"src/root.go":       "package main\n",
		"word.txt":          "word\n",
		"we-got-result.dat": "data\n",
		"a b;c+d.go":        "package odd\n",
	}
	var long strings.Builder
	for i := 1; i <= 3000; i++ {
		fmt.Fprintf(&long, "var v%d = %d\n", i, i)
	}
	files["src/long.go"] = "package main\n\n" + long.String()
	for i := 0; i < 60; i++ {
		files[fmt.Sprintf("zz/f%02d.go", i)] = "package zz\n"
	}
	for i := 0; i < 120; i++ {
		files[fmt.Sprintf("many/f%03d.txt", i)] = fmt.Sprintf("file %d\n", i)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		p := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ix := roots.NewIndex([]string{root})
	if err := ix.Rescan(); err != nil {
		t.Fatal(err)
	}
	return New(ix, base), root, repo
}

// eval runs a JavaScript expression and stores its JSON result in res.
func eval(expr string, res any) chromedp.Action {
	return chromedp.Evaluate(expr, res, func(p *runtime.EvaluateParams) *runtime.EvaluateParams {
		return p.WithAwaitPromise(true)
	})
}

// waitFor waits until a JavaScript expression is true.
func waitFor(expr string) chromedp.Action {
	return chromedp.ActionFunc(func(ctx context.Context) error {
		if err := chromedp.Poll(expr, nil, chromedp.WithPollingInterval(20*time.Millisecond), chromedp.WithPollingTimeout(5*time.Second)).Do(ctx); err != nil {
			return fmt.Errorf("wait for %s: %w", expr, err)
		}
		return nil
	})
}

// open loads url and marks the window, so that a test can see a full page
// load: after a full load window.__mark is gone.
func open(url string) chromedp.Action {
	return chromedp.Tasks{
		chromedp.Navigate(url),
		waitFor(`document.readyState === "complete"`),
		eval(`window.__mark = 1`, nil),
	}
}

func run(t *testing.T, ctx context.Context, actions ...chromedp.Action) {
	t.Helper()
	if err := chromedp.Run(ctx, actions...); err != nil {
		t.Fatal(err)
	}
}

// finderRows types q in the finder and returns the text and the href of each
// result row.
func finderRows(t *testing.T, ctx context.Context, q string) (texts, hrefs []string) {
	t.Helper()
	run(t, ctx,
		eval(`(() => { const i = document.querySelector(".finder-input"); i.value = `+jsString(q)+`; i.dispatchEvent(new Event("input")); })()`, nil),
		waitFor(`document.querySelectorAll(".finder-list a").length > 0`),
		eval(`Array.from(document.querySelectorAll(".finder-list a"), a => a.textContent)`, &texts),
		eval(`Array.from(document.querySelectorAll(".finder-list a"), a => a.getAttribute("href"))`, &hrefs),
	)
	return texts, hrefs
}

// pressT sends one key press of t to the page, as a keyDown event that holds
// the text, the same as a real key press. chromedp.KeyEvent sends the text
// in a separate char event, and Chrome then types the t into the finder input
// that the keydown handler focused.
func pressT() chromedp.Action {
	return chromedp.ActionFunc(func(ctx context.Context) error {
		down := input.DispatchKeyEvent(input.KeyDown).WithKey("t").WithText("t").WithCode("KeyT").WithWindowsVirtualKeyCode(84)
		if err := down.Do(ctx); err != nil {
			return err
		}
		return input.DispatchKeyEvent(input.KeyUp).WithKey("t").WithCode("KeyT").WithWindowsVirtualKeyCode(84).Do(ctx)
	})
}

// rowLink gives a JavaScript expression for the link of the tree row of p.
func rowLink(p string) string {
	return `document.querySelector('nav.tree li[data-path="' + CSS.escape(` + jsString(p) + `) + '"] > a.n')`
}

func jsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// TestFinderRanksByRunLength checks the rank of D004: the sum of the squares
// of the matched run lengths, at most 50 rows, and a match on the part of the
// path below the root only (D022).
func TestFinderRanksByRunLength(t *testing.T) {
	s, _, repo := browserFixture(t)
	ctx, base := tab(t, s)
	run(t, ctx,
		open(base+urlpath.FileURL(filepath.Join(repo, "src", "main.go"))),
		pressT(),
		waitFor(`document.querySelector(".finder-foot") && /files/.test(document.querySelector(".finder-foot").textContent)`),
	)

	texts, _ := finderRows(t, ctx, "word")
	if len(texts) != 2 || texts[0] != "app/word.txt" || texts[1] != "app/we-got-result.dat" {
		t.Errorf("rows for word = %q, want word.txt above we-got-result.dat", texts)
	}

	// Each path below the root holds "root" only in src/root.go. The
	// absolute path holds it in each path.
	if texts, _ := finderRows(t, ctx, "root"); len(texts) != 1 || texts[0] != "app/src/root.go" {
		t.Errorf("rows for root = %q, want only app/src/root.go", texts)
	}

	if texts, _ := finderRows(t, ctx, "zz/f"); len(texts) != 50 {
		t.Errorf("rows for zz/f = %d, want 50", len(texts))
	}

	// The browser escapes a path the same way as the server.
	_, hrefs := finderRows(t, ctx, "b;c+")
	want := urlpath.FileURL(filepath.Join(repo, "a b;c+d.go"))
	if len(hrefs) != 1 || hrefs[0] != want {
		t.Errorf("href = %q, want %q", hrefs, want)
	}
}

// TestFinderOverlayOpensAndCloses checks that t opens the finder over the
// file, that Escape closes it with the file unchanged, and that Enter opens
// the file in place.
func TestFinderOverlayOpensAndCloses(t *testing.T) {
	s, _, repo := browserFixture(t)
	ctx, base := tab(t, s)
	mainGo := filepath.Join(repo, "src", "main.go")
	start := base + urlpath.FileURL(mainGo)
	var shown, focused bool
	run(t, ctx,
		open(start),
		pressT(),
		eval(`!document.querySelector(".finder").hidden`, &shown),
		eval(`document.activeElement === document.querySelector(".finder-input")`, &focused),
	)
	if !shown || !focused {
		t.Fatalf("after t: finder shown = %v, input focused = %v", shown, focused)
	}

	var state struct {
		Hidden bool   `json:"hidden"`
		Href   string `json:"href"`
		Mark   int    `json:"mark"`
		Path   string `json:"path"`
		Code   bool   `json:"code"`
	}
	const read = `({hidden: document.querySelector(".finder").hidden, href: location.href, mark: window.__mark || 0,
		path: document.querySelector("main").dataset.path, code: !!document.querySelector("main pre.chroma")})`
	run(t, ctx,
		chromedp.SendKeys(".finder-input", "word"),
		waitFor(`document.querySelectorAll(".finder-list a").length > 0`),
		chromedp.KeyEvent(kb.Escape),
		eval(read, &state),
	)
	if !state.Hidden || state.Href != start || state.Mark != 1 || state.Path != mainGo || !state.Code {
		t.Errorf("after Escape: %+v", state)
	}

	word := filepath.Join(repo, "word.txt")
	// The finder opens again with the last query, and Enter opens the first row.
	run(t, ctx,
		pressT(),
		waitFor(`!document.querySelector(".finder").hidden && document.querySelector(".finder-input").value === "word" && document.querySelectorAll(".finder-list a").length > 0`),
		chromedp.KeyEvent(kb.Enter),
		waitFor(`document.querySelector("main").dataset.path === `+jsString(word)),
		eval(read, &state),
	)
	if !state.Hidden || state.Href != base+urlpath.FileURL(word) || state.Mark != 1 || !state.Code {
		t.Errorf("after Enter: %+v", state)
	}
}

// TestFinderFindsDirectory checks that a directory is a row of the finder
// (F004, D037). The directory many holds 120 files, more than the limit of
// 50 rows, so the directory must rank above its own files. Enter opens the
// directory page in place, with a URL that has no last slash.
func TestFinderFindsDirectory(t *testing.T) {
	s, _, repo := browserFixture(t)
	ctx, base := tab(t, s)
	run(t, ctx,
		open(base+urlpath.FileURL(filepath.Join(repo, "src", "main.go"))),
		pressT(),
		waitFor(`document.querySelector(".finder-foot") && /directories/.test(document.querySelector(".finder-foot").textContent)`),
	)
	many := filepath.Join(repo, "many")
	texts, hrefs := finderRows(t, ctx, "many")
	if len(texts) == 0 || texts[0] != "app/many/" || hrefs[0] != urlpath.FileURL(many) {
		t.Fatalf("first row for many = %q %q, want app/many/ with href %s", texts, hrefs, urlpath.FileURL(many))
	}
	if texts, _ := finderRows(t, ctx, "app"); len(texts) == 0 || texts[0] != "app/" {
		t.Errorf("first row for app = %q, want the repository app/", texts)
	}

	var state struct {
		Hidden bool   `json:"hidden"`
		Href   string `json:"href"`
		Mark   int    `json:"mark"`
	}
	finderRows(t, ctx, "many")
	run(t, ctx,
		chromedp.KeyEvent(kb.Enter),
		waitFor(`document.querySelector("main").dataset.path === `+jsString(many)),
		eval(`({hidden: document.querySelector(".finder").hidden, href: location.href, mark: window.__mark || 0})`, &state),
	)
	if !state.Hidden || state.Href != base+urlpath.FileURL(many) || state.Mark != 1 {
		t.Errorf("after Enter on app/many/: %+v", state)
	}
}

// TestTreeKeepsScrollOnFileOpen checks that a file opens in place: the page
// does not load again, and the tree keeps its scroll position.
func TestTreeKeepsScrollOnFileOpen(t *testing.T) {
	s, _, repo := browserFixture(t)
	ctx, base := tab(t, s)
	first := filepath.Join(repo, "many", "f000.txt")
	next := filepath.Join(repo, "many", "f100.txt")
	var before, after float64
	run(t, ctx,
		open(base+urlpath.FileURL(first)),
		eval(`(() => { const t = document.querySelector("nav.tree"); t.scrollTop = 1500; return t.scrollTop; })()`, &before),
	)
	if before < 1000 {
		t.Fatalf("the tree does not scroll: scrollTop = %v", before)
	}
	var mark int
	var cur, text string
	run(t, ctx,
		eval(rowLink(next)+`.click()`, nil),
		waitFor(`document.querySelector("main").dataset.path === `+jsString(next)),
		eval(`document.querySelector("nav.tree").scrollTop`, &after),
		eval(`window.__mark || 0`, &mark),
		eval(`document.querySelector("nav.tree li.cur").dataset.path`, &cur),
		eval(`document.querySelector("main").textContent`, &text),
	)
	if after != before {
		t.Errorf("tree scrollTop = %v after the file opened, want %v", after, before)
	}
	if mark != 1 {
		t.Error("the page loaded again")
	}
	if cur != next || !strings.Contains(text, "file 100") {
		t.Errorf("current row = %s, main text = %q", cur, text)
	}
}

// TestCopyPathAddsLine checks that Copy path copies the file path, with
// :line when a line is selected. A click on a line number selects the line.
func TestCopyPathAddsLine(t *testing.T) {
	s, _, repo := browserFixture(t)
	ctx, base := tab(t, s)
	file := filepath.Join(repo, "src", "main.go")
	const stub = `(() => { window.__copied = [];
		Object.defineProperty(navigator.clipboard, "writeText", {configurable: true, value: (s) => { window.__copied.push(s); return Promise.resolve(); }}); })()`
	copyText := func() string {
		var got string
		run(t, ctx,
			eval(`window.__copied = []; document.querySelector("button.copy").click()`, nil),
			waitFor(`window.__copied.length > 0`),
			eval(`window.__copied[0]`, &got),
		)
		return got
	}
	run(t, ctx, open(base+urlpath.FileURL(file)), eval(stub, nil))
	if got := copyText(); got != file {
		t.Errorf("no line: copied %q, want %q", got, file)
	}

	run(t, ctx, open(base+urlpath.LineURL(file, 2)), eval(stub, nil))
	if got := copyText(); got != file+":2" {
		t.Errorf("#L2: copied %q, want %q", got, file+":2")
	}

	// A click on the number of line 4, then a click with Shift on line 3.
	numberAt := func(n int) (float64, float64) {
		var xy []float64
		run(t, ctx, eval(fmt.Sprintf(`(() => { const r = document.querySelectorAll("pre.chroma .line")[%d].getBoundingClientRect(); return [r.left + 8, r.top + r.height / 2]; })()`, n-1), &xy))
		return xy[0], xy[1]
	}
	var hash string
	x, y := numberAt(4)
	run(t, ctx, chromedp.MouseClickXY(x, y), eval(`location.hash`, &hash))
	if hash != "#L4" {
		t.Errorf("after a click on line 4: hash = %q", hash)
	}
	if got := copyText(); got != file+":4" {
		t.Errorf("#L4: copied %q, want %q", got, file+":4")
	}
	x, y = numberAt(3)
	run(t, ctx, chromedp.MouseClickXY(x, y, chromedp.ButtonModifiers(input.ModifierShift)), eval(`location.hash`, &hash))
	if hash != "#L3-L4" {
		t.Errorf("after a click with Shift on line 3: hash = %q", hash)
	}
	if got := copyText(); got != file+":3" {
		t.Errorf("#L3-L4: copied %q, want %q", got, file+":3")
	}
}

// TestSecondClickClearsLine checks D027: a second click on the number of the
// one selected line clears the selection and the line part of the URL. Copy
// path then copies the path with no line.
func TestSecondClickClearsLine(t *testing.T) {
	s, _, repo := browserFixture(t)
	ctx, base := tab(t, s)
	file := filepath.Join(repo, "src", "main.go")
	run(t, ctx, open(base+urlpath.FileURL(file)), eval(`window.__copied = [];
		Object.defineProperty(navigator.clipboard, "writeText", {configurable: true, value: (s) => { window.__copied.push(s); return Promise.resolve(); }})`, nil))
	click := func(n int, mods ...chromedp.MouseOption) (hash string, marked int) {
		var xy []float64
		run(t, ctx, eval(fmt.Sprintf(`(() => { const r = document.querySelectorAll("pre.chroma .line")[%d].getBoundingClientRect(); return [r.left + 8, r.top + r.height / 2]; })()`, n-1), &xy))
		run(t, ctx,
			chromedp.MouseClickXY(xy[0], xy[1], mods...),
			eval(`location.hash`, &hash),
			eval(`document.querySelectorAll("pre.chroma .line.hl").length`, &marked),
		)
		return hash, marked
	}
	if h, m := click(2); h != "#L2" || m != 1 {
		t.Fatalf("first click on line 2: hash %q, %d marked", h, m)
	}
	if h, m := click(2); h != "" || m != 0 {
		t.Errorf("second click on line 2: hash %q, %d marked, want no line", h, m)
	}
	var href, copied string
	run(t, ctx,
		eval(`location.href`, &href),
		eval(`document.querySelector("button.copy").click()`, nil),
		waitFor(`window.__copied.length > 0`),
		eval(`window.__copied[0]`, &copied),
	)
	if strings.Contains(href, "#") {
		t.Errorf("URL after the second click: %q", href)
	}
	if copied != file {
		t.Errorf("copied %q, want %q", copied, file)
	}

	// In a range, a click on one of its numbers selects that line. A second
	// click clears it.
	click(2)
	if h, _ := click(4, chromedp.ButtonModifiers(input.ModifierShift)); h != "#L2-L4" {
		t.Fatalf("range: hash %q", h)
	}
	if h, m := click(4); h != "#L4" || m != 1 {
		t.Errorf("click on line 4 of the range: hash %q, %d marked", h, m)
	}
	if h, _ := click(4); h != "" {
		t.Errorf("second click on line 4: hash %q", h)
	}
}

// TestBackRestoresFileAndScroll checks that back and forward return to the
// earlier file at its earlier scroll position, with no full page load.
func TestBackRestoresFileAndScroll(t *testing.T) {
	s, _, repo := browserFixture(t)
	ctx, base := tab(t, s)
	long := filepath.Join(repo, "src", "long.go")
	short := filepath.Join(repo, "src", "main.go")
	const offset = 30000
	var top float64
	run(t, ctx,
		open(base+urlpath.FileURL(long)),
		eval(fmt.Sprintf(`document.querySelector("main").scrollTop = %d`, offset), nil),
		eval(rowLink(short)+`.click()`, nil),
		waitFor(`document.querySelector("main").dataset.path === `+jsString(short)),
		eval(`document.querySelector("main").scrollTop`, &top),
	)
	if top != 0 {
		t.Errorf("new file opens at scrollTop %v, want 0", top)
	}

	var mark int
	run(t, ctx,
		eval(`history.back()`, nil),
		waitFor(`document.querySelector("main").dataset.path === `+jsString(long)),
		waitFor(fmt.Sprintf(`Math.abs(document.querySelector("main").scrollTop - %d) <= 1`, offset)),
		eval(`window.__mark || 0`, &mark),
	)
	if mark != 1 {
		t.Error("back loaded the page again")
	}

	run(t, ctx,
		eval(`history.forward()`, nil),
		waitFor(`document.querySelector("main").dataset.path === `+jsString(short)),
		eval(`document.querySelector("main").scrollTop`, &top),
		eval(`window.__mark || 0`, &mark),
	)
	if top != 0 || mark != 1 {
		t.Errorf("after forward: scrollTop = %v, mark = %d", top, mark)
	}
}

// writeFile writes body to the file name below repo and returns its path.
func writeFile(t *testing.T, repo, name, body string) string {
	t.Helper()
	p := filepath.Join(repo, filepath.FromSlash(name))
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// lineAtTop gives a JavaScript expression for the number of the line at the
// top edge of the code pane.
const lineAtTop = `(() => {
	const pre = document.querySelector("pre.chroma");
	const top = document.querySelector("main").getBoundingClientRect().top;
	const el = document.elementFromPoint(pre.getBoundingClientRect().left + 120, top + 2);
	const line = el && el.closest(".line");
	return line ? Array.from(document.querySelectorAll("pre.chroma .line")).indexOf(line) + 1 : 0;
})()`

// TestLongLineEndShows checks read-file for a long line in a file of more
// than 500 lines: the end of the line shows in the code pane. The 500-line
// blocks of D010 cut a line that was wider than the block (Q005, D040).
func TestLongLineEndShows(t *testing.T) {
	s, _, repo := browserFixture(t)
	ctx, base := tab(t, s)
	var b strings.Builder
	b.WriteString("package main\n\n")
	for i := 3; i <= 600; i++ {
		if i == 520 {
			b.WriteString("// " + strings.Repeat("wide ", 80) + "END\n")
			continue
		}
		fmt.Fprintf(&b, "var v%d = %d\n", i, i)
	}
	wide := writeFile(t, repo, "src/wide.go", b.String())
	var res struct {
		Right, PaneRight float64
		Hit              bool
	}
	run(t, ctx,
		open(base+urlpath.FileURL(wide)+"#L520"),
		waitFor(`document.querySelectorAll("pre.chroma .line.hl").length === 1`),
		eval(`(() => {
			const line = document.querySelector("pre.chroma .line.hl");
			const walk = document.createTreeWalker(line, NodeFilter.SHOW_TEXT);
			let node;
			while ((node = walk.nextNode()) && !node.data.includes("END")) {}
			const r = document.createRange();
			const at = node.data.indexOf("END");
			r.setStart(node, at);
			r.setEnd(node, at + 3);
			r.startContainer.parentElement.scrollIntoView({ block: "center" });
			const box = r.getBoundingClientRect();
			const hit = document.elementFromPoint(box.left + box.width / 2, box.top + box.height / 2);
			return { Right: box.right, PaneRight: document.querySelector("main").getBoundingClientRect().right, Hit: !!hit && line.contains(hit) };
		})()`, &res),
	)
	if res.Right > res.PaneRight || !res.Hit {
		t.Errorf("end of the long line does not show: its right edge is at %vpx, the pane ends at %vpx, hit test on it: %v", res.Right, res.PaneRight, res.Hit)
	}
}

// TestBackRestoresWrappedLines checks back-forward for a long file whose
// lines wrap: back shows the same line at the top of the code pane, not only
// the same scroll offset (D010, D041).
func TestBackRestoresWrappedLines(t *testing.T) {
	s, _, repo := browserFixture(t)
	ctx, base := tab(t, s)
	var b strings.Builder
	for i := 1; i <= 3000; i++ {
		fmt.Fprintf(&b, "// line %d %s\n", i, strings.Repeat("wrap ", 25+i%30))
	}
	wrapped := writeFile(t, repo, "src/wrapped.go", b.String())
	short := filepath.Join(repo, "src", "main.go")
	var before, after int
	run(t, ctx,
		open(base+urlpath.FileURL(wrapped)),
		eval(`document.querySelectorAll("pre.chroma .line")[1999].scrollIntoView({ block: "start" })`, nil),
		eval(lineAtTop, &before),
		eval(rowLink(short)+`.click()`, nil),
		waitFor(`document.querySelector("main").dataset.path === `+jsString(short)),
		eval(`history.back()`, nil),
		waitFor(`document.querySelector("main").dataset.path === `+jsString(wrapped)),
		waitFor(`new Promise(r => requestAnimationFrame(() => requestAnimationFrame(() => requestAnimationFrame(() => r(true)))))`),
		eval(lineAtTop, &after),
	)
	if before < 1990 || before > 2000 {
		t.Fatalf("line at the top before: %d, want about 2000", before)
	}
	if after != before {
		t.Errorf("back shows line %d at the top, want %d", after, before)
	}
}

// mdFixture writes a Markdown file with a heading far down and returns its
// path.
func mdFixture(t *testing.T, repo string) string {
	t.Helper()
	var b strings.Builder
	b.WriteString("# Guide\n\nRead [main](main.go) or the [last part](#last-part).\n\n")
	for i := 1; i <= 200; i++ {
		fmt.Fprintf(&b, "Paragraph %d of the guide.\n\n", i)
	}
	b.WriteString("## Last part\n\n")
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&b, "Last paragraph %d.\n\n", i)
	}
	return writeFile(t, repo, "src/guide.md", b.String())
}

// shown gives a JavaScript expression that is true when the element of the
// selector takes space in the page.
func shown(sel string) string {
	return `(() => { const el = document.querySelector(` + jsString(sel) + `); return !!el && el.getClientRects().length > 0; })()`
}

// TestMarkdownRawSwitch checks D043: a Markdown file opens rendered, the
// switch shows the source with line numbers, and back returns to the same
// view at the same scroll position. The label of the switch names the view
// that a click opens (D047).
func TestMarkdownRawSwitch(t *testing.T) {
	s, _, repo := browserFixture(t)
	ctx, base := tab(t, s)
	doc := mdFixture(t, repo)
	short := filepath.Join(repo, "src", "main.go")
	const label = `document.querySelector("button.md-switch").textContent`
	var preview, raw bool
	var text string
	run(t, ctx,
		open(base+urlpath.FileURL(doc)),
		eval(shown(".md-preview h1"), &preview),
		eval(shown(".md-raw pre.chroma"), &raw),
		eval(label, &text),
	)
	if !preview || raw || text != "Raw" {
		t.Fatalf("at open: rendered form shows %v, source shows %v, label %q", preview, raw, text)
	}
	run(t, ctx,
		eval(`document.querySelector("button.md-switch").click()`, nil),
		eval(shown(".md-preview h1"), &preview),
		eval(shown(".md-raw pre.chroma"), &raw),
		eval(label, &text),
	)
	if preview || !raw || text != "Preview" {
		t.Fatalf("after the switch: rendered form shows %v, source shows %v, label %q", preview, raw, text)
	}

	const offset = 1500
	var top float64
	var mark int
	run(t, ctx,
		eval(fmt.Sprintf(`document.querySelector("main").scrollTop = %d`, offset), nil),
		eval(rowLink(short)+`.click()`, nil),
		waitFor(`document.querySelector("main").dataset.path === `+jsString(short)),
		eval(`history.back()`, nil),
		waitFor(`document.querySelector("main").dataset.path === `+jsString(doc)),
		waitFor(fmt.Sprintf(`Math.abs(document.querySelector("main").scrollTop - %d) <= 1`, offset)),
		eval(shown(".md-raw pre.chroma"), &raw),
		eval(`document.querySelector("main").scrollTop`, &top),
		eval(`window.__mark || 0`, &mark),
		eval(label, &text),
	)
	if !raw || mark != 1 || text != "Preview" {
		t.Errorf("after back: source shows %v, mark %d, label %q, want the source with no page load", raw, mark, text)
	}

	// A new history entry opens the rendered form again.
	run(t, ctx,
		eval(rowLink(short)+`.click()`, nil),
		waitFor(`document.querySelector("main").dataset.path === `+jsString(short)),
		eval(rowLink(doc)+`.click()`, nil),
		waitFor(`document.querySelector("main").dataset.path === `+jsString(doc)),
		eval(shown(".md-preview h1"), &preview),
		eval(label, &text),
	)
	if !preview || text != "Raw" {
		t.Errorf("a new visit: rendered form shows %v, label %q", preview, text)
	}
}

// TestMarkdownLineOpensRaw checks D043 with the line links of D007: a line in
// the URL of a Markdown file shows the source at that line. A switch to the
// rendered form removes the line from the URL. A link to a heading scrolls
// to it.
func TestMarkdownLineOpensRaw(t *testing.T) {
	s, _, repo := browserFixture(t)
	ctx, base := tab(t, s)
	doc := mdFixture(t, repo)
	var raw, preview bool
	var marked int
	var hash, text string
	run(t, ctx,
		open(base+urlpath.LineURL(doc, 300)),
		waitFor(`document.querySelectorAll("pre.chroma .line.hl").length === 1`),
		eval(shown(".md-raw pre.chroma"), &raw),
		eval(`Array.from(document.querySelectorAll("pre.chroma .line")).indexOf(document.querySelector("pre.chroma .line.hl")) + 1`, &marked),
		eval(`document.querySelector("button.md-switch").textContent`, &text),
	)
	if !raw || marked != 300 || text != "Preview" {
		t.Fatalf("#L300: source shows %v, marked line %d, label %q", raw, marked, text)
	}
	run(t, ctx,
		eval(`document.querySelector("button.md-switch").click()`, nil),
		eval(shown(".md-preview h1"), &preview),
		eval(`location.hash`, &hash),
		eval(`document.querySelector("button.md-switch").textContent`, &text),
	)
	if !preview || hash != "" || text != "Raw" {
		t.Errorf("after the switch: rendered form shows %v, hash %q, label %q", preview, hash, text)
	}

	var gap float64
	run(t, ctx,
		eval(`document.querySelector("main").scrollTop = 0`, nil),
		eval(`document.querySelector('.md-preview a[href="#last-part"]').click()`, nil),
		waitFor(`location.hash === "#last-part"`),
		waitFor(`new Promise(r => requestAnimationFrame(() => requestAnimationFrame(() => r(true))))`),
		eval(`Math.abs(document.getElementById("last-part").getBoundingClientRect().top - document.querySelector("main").getBoundingClientRect().top)`, &gap),
	)
	if gap > 30 {
		t.Errorf("the heading is %vpx from the top of the pane after a click on its link", gap)
	}

	// A link from another file to the heading opens the file in place at
	// the heading.
	index := writeFile(t, repo, "src/index.md", "# Index\n\nGo to [the last part](guide.md#last-part).\n")
	run(t, ctx,
		open(base+urlpath.FileURL(index)),
		eval(`document.querySelector('.md-preview a[href$="#last-part"]').click()`, nil),
		waitFor(`document.querySelector("main").dataset.path === `+jsString(doc)),
		waitFor(`new Promise(r => requestAnimationFrame(() => requestAnimationFrame(() => r(true))))`),
		eval(`Math.abs(document.getElementById("last-part").getBoundingClientRect().top - document.querySelector("main").getBoundingClientRect().top)`, &gap),
	)
	if gap > 30 {
		t.Errorf("the heading is %vpx from the top of the pane after a link from another file", gap)
	}
}

// TestHeadingLinkMarksHeading checks D045: the link after a heading puts the
// id of the heading in the URL, in place, with no history entry. The id of a
// heading named L42 is l42, so it is no line, and the rendered form stays.
// Back returns to the heading, and a new visit of its URL opens at the
// heading.
func TestHeadingLinkMarksHeading(t *testing.T) {
	s, _, repo := browserFixture(t)
	ctx, base := tab(t, s)
	var b strings.Builder
	b.WriteString("# Guide\n\n")
	for i := 1; i <= 200; i++ {
		fmt.Fprintf(&b, "Paragraph %d of the guide.\n\n", i)
	}
	b.WriteString("## L42\n\n")
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&b, "Last paragraph %d.\n\n", i)
	}
	doc := writeFile(t, repo, "src/guide.md", b.String())
	short := filepath.Join(repo, "src", "main.go")
	const gapToTop = `Math.abs(document.getElementById("l42").getBoundingClientRect().top - document.querySelector("main").getBoundingClientRect().top)`
	var before, after int
	var hash string
	var preview bool
	var marked int
	var gap float64
	run(t, ctx,
		open(base+urlpath.FileURL(doc)),
		eval(`document.getElementById("l42").scrollIntoView({ block: "center" })`, nil),
		eval(`history.length`, &before),
		eval(`document.querySelector('h2#l42 > a.anchor[href="#l42"]').click()`, nil),
		eval(`history.length`, &after),
		eval(`location.hash`, &hash),
		eval(shown(".md-preview h1"), &preview),
		eval(`document.querySelectorAll("pre.chroma .line.hl").length`, &marked),
		eval(gapToTop, &gap),
	)
	if hash != "#l42" || after != before {
		t.Fatalf("after a click on the heading link: hash %q, history length %d, want #l42 and %d", hash, after, before)
	}
	if !preview || marked != 0 {
		t.Errorf("after a click on the heading link: rendered form shows %v, %d marked lines", preview, marked)
	}
	if gap > 30 {
		t.Errorf("the heading is %vpx from the top of the pane after a click on its link", gap)
	}

	// Back from another file returns to the heading, in the rendered form.
	run(t, ctx,
		eval(rowLink(short)+`.click()`, nil),
		waitFor(`document.querySelector("main").dataset.path === `+jsString(short)),
		eval(`history.back()`, nil),
		waitFor(`document.querySelector("main").dataset.path === `+jsString(doc)),
		waitFor(`new Promise(r => requestAnimationFrame(() => requestAnimationFrame(() => requestAnimationFrame(() => r(true)))))`),
		eval(`location.hash`, &hash),
		eval(shown(".md-preview h1"), &preview),
		eval(gapToTop, &gap),
	)
	if hash != "#l42" || !preview || gap > 30 {
		t.Errorf("after back: hash %q, rendered form shows %v, heading %vpx from the top", hash, preview, gap)
	}

	// A new visit of the URL with the heading opens at the heading.
	run(t, ctx,
		open(base+urlpath.FileURL(doc)+"#l42"),
		waitFor(`new Promise(r => requestAnimationFrame(() => requestAnimationFrame(() => r(true))))`),
		eval(shown(".md-preview h1"), &preview),
		eval(gapToTop, &gap),
	)
	if !preview || gap > 30 {
		t.Errorf("a new visit of #l42: rendered form shows %v, heading %vpx from the top", preview, gap)
	}
}

// TestReadmeHeaderSwitch checks D048 and D049: the switch in the header of a
// directory page shows the source of the README, and a second click shows the
// rendered form again. The switch also works after the directory page opens
// in place (D024), and after back and forward.
func TestReadmeHeaderSwitch(t *testing.T) {
	s, _, repo := browserFixture(t)
	writeFile(t, repo, "src/README.md", "# Shown title\n\nShown text.\n")
	src := filepath.Join(repo, "src")
	file := filepath.Join(src, "main.go")
	ctx, base := tab(t, s)
	const label = `document.querySelector("header button.md-switch").textContent`
	const click = `document.querySelector("header button.md-switch").click()`
	var preview, raw bool
	var text string
	run(t, ctx,
		open(base+urlpath.FileURL(src)),
		eval(click, nil),
		eval(shown("main .md-preview h1"), &preview),
		eval(shown("main .md-raw pre.chroma"), &raw),
		eval(label, &text),
	)
	if preview || !raw || text != "Preview" {
		t.Errorf("after a click: rendered form shows %v, source shows %v, label %q", preview, raw, text)
	}
	run(t, ctx,
		eval(click, nil),
		eval(shown("main .md-preview h1"), &preview),
	)
	if !preview {
		t.Errorf("after a second click: the rendered form does not show")
	}

	// The directory page opens in place from the path in the header of a file.
	var mark int
	run(t, ctx,
		open(base+urlpath.FileURL(file)),
		eval(`document.querySelector('header a[href="' + `+jsString(urlpath.FileURL(src))+` + '"]').click()`, nil),
		waitFor(`document.querySelector("main").dataset.path === `+jsString(src)),
		eval(`window.__mark || 0`, &mark),
		eval(click, nil),
		eval(shown("main .md-raw pre.chroma"), &raw),
		eval(label, &text),
	)
	if mark != 1 || !raw || text != "Preview" {
		t.Errorf("in place: no full load %v, source shows %v after a click, label %q", mark == 1, raw, text)
	}

	// Back to the file and forward to the directory: the switch still works.
	var before, after string
	run(t, ctx,
		eval(`history.back()`, nil),
		waitFor(`document.querySelector("main").dataset.path === `+jsString(file)),
		eval(`history.forward()`, nil),
		waitFor(`document.querySelector("main").dataset.path === `+jsString(src)),
		eval(label, &before),
		eval(click, nil),
		eval(label, &after),
		eval(`window.__mark || 0`, &mark),
	)
	if before == after || mark != 1 {
		t.Errorf("after back and forward: label %q, then %q after a click, no full load %v", before, after, mark == 1)
	}
}
