// codeview browser code. The server renders each page (D001). This script
// adds what a static page cannot do: it opens a file with history.pushState
// so the tree stays (D005), it keeps the scroll position on each history
// entry (D010), and it adds the path finder (D004), the tree loads, the line
// marks (D017), Copy path (D007), and the view switch and the heading links
// of a Markdown file (D043, D045).
//
// It never writes text into the page as HTML, except the rows that the
// server renders for the tree.
(function () {
  "use strict";

  const main = document.querySelector("main");
  if (!main) return;

  // ---- URLs -------------------------------------------------------------

  // The bytes that a /file: URL keeps as they are: the RFC 3986 pchar set
  // and "/". This is the same set as urlpath.escape on the server (D016).
  const KEEP = /^[A-Za-z0-9\-._~/:@!$&'()*+,;=]$/;

  function fileURL(abs) {
    const bytes = new TextEncoder().encode(abs);
    let out = "/file:";
    for (const b of bytes) {
      const ch = String.fromCharCode(b);
      if (b < 128 && KEEP.test(ch)) {
        out += ch;
      } else {
        out += "%" + (b < 16 ? "0" : "") + b.toString(16).toUpperCase();
      }
    }
    return out;
  }

  // ---- Line marks (D017) -------------------------------------------------

  function codeLines() {
    return main.querySelectorAll("pre.chroma .line");
  }

  // selection reads #L42 or #L42-L60 and returns [from, to], or null.
  function selection() {
    const m = /^#L(\d+)(?:-L(\d+))?$/.exec(location.hash);
    if (!m) return null;
    let from = parseInt(m[1], 10);
    let to = m[2] ? parseInt(m[2], 10) : from;
    if (to < from) [from, to] = [to, from];
    return [from, to];
  }

  // mark marks the selected lines and returns the first one. Only a file
  // page has selected lines. A directory URL names no file (D027).
  function mark() {
    for (const el of main.querySelectorAll("pre.chroma .line.hl")) el.classList.remove("hl");
    if (main.dataset.kind !== "file") return null;
    const sel = selection();
    if (!sel) return null;
    const lines = codeLines();
    for (let n = sel[0]; n <= sel[1] && n <= lines.length; n++) lines[n - 1].classList.add("hl");
    return lines[sel[0] - 1] || null;
  }

  // ---- Markdown view (D043) ----------------------------------------------

  // A Markdown file shows its rendered form first. The switch shows the
  // highlighted source with line numbers. The view of a history entry is in
  // history.state, so back and forward show the same view. A line in the URL
  // needs the line numbers, so it shows the source.
  function mdBox() {
    return main.querySelector(".md");
  }

  function wantedView() {
    if (main.dataset.kind === "file" && selection()) return "raw";
    return history.state && history.state.view === "raw" ? "raw" : "preview";
  }

  // The label of the switch names the view that a click opens (D047).
  const LABELS = {
    preview: ["Raw", "The rendered form shows. Click to show the Markdown source with line numbers."],
    raw: ["Preview", "The Markdown source shows. Click to show the rendered form."],
  };

  function setView(view) {
    const box = mdBox();
    if (!box) return;
    box.dataset.view = view;
    for (const b of document.querySelectorAll("button.md-switch")) {
      b.textContent = LABELS[view][0];
      b.title = LABELS[view][1];
    }
  }

  // flip changes the view. It keeps the same part of the file in view, as a
  // fraction of the height. A line selection goes from the URL when the
  // rendered form shows, because that form has no line numbers.
  function flip() {
    const box = mdBox();
    if (!box) return;
    const view = box.dataset.view === "raw" ? "preview" : "raw";
    const range = main.scrollHeight - main.clientHeight;
    const ratio = range > 0 ? main.scrollTop / range : 0;
    const hash = view === "preview" && selection() ? "" : location.hash;
    history.replaceState(Object.assign({}, history.state, { view: view }), "", location.pathname + location.search + hash);
    setView(view);
    mark();
    main.scrollTop = Math.round(ratio * (main.scrollHeight - main.clientHeight));
    stamp();
  }

  // anchor returns the element that a fragment such as #usage names, for a
  // link to a heading of a Markdown file. A line fragment is not an anchor.
  function anchor() {
    if (location.hash.length < 2 || selection()) return null;
    let id = location.hash.slice(1);
    try {
      id = decodeURIComponent(id);
    } catch (err) {
      return null;
    }
    return main.querySelector('[id="' + CSS.escape(id) + '"]');
  }

  // markHeading puts the fragment of a heading in the URL, for example
  // #usage (D045). It changes the URL in place, as a click on a line number
  // does (D024 item 1), so the mark is no history entry. The heading then
  // goes to the top of the pane, where a reload or a link shows it.
  function markHeading(hash) {
    history.replaceState(history.state, "", location.pathname + location.search + hash);
    const target = anchor();
    if (target) target.scrollIntoView({ block: "start" });
    stamp();
  }

  // ---- History and scroll (D010) -----------------------------------------

  history.scrollRestoration = "manual";
  let shownPath = location.pathname;
  let stampTimer = 0;

  // stamp writes the scroll offset of the code pane into the current history
  // entry. Main is the element that scrolls, not a wrapper.
  function stamp() {
    clearTimeout(stampTimer);
    stampTimer = 0;
    history.replaceState(Object.assign({}, history.state, { scroll: main.scrollTop }), "");
  }

  // busy is true while a new page loads. A stamp then would write the offset
  // of the old page into the new history entry.
  let busy = false;

  main.addEventListener("scroll", () => {
    if (busy) return;
    clearTimeout(stampTimer);
    stampTimer = setTimeout(stamp, 250);
  }, { passive: true });
  window.addEventListener("pagehide", stamp);

  // show puts the view at the saved offset of the history entry. If the entry
  // has none, it shows the selected line, or the top.
  function show() {
    setView(wantedView());
    const first = mark();
    const target = first ? null : anchor();
    const saved = history.state && history.state.scroll;
    if (typeof saved === "number") {
      main.scrollTop = saved;
      // The layout can still change in the next frames. Apply the offset
      // again on the next two frames.
      let frames = 2;
      const again = () => {
        if (Math.abs(main.scrollTop - saved) > 1) main.scrollTop = saved;
        if (--frames > 0) requestAnimationFrame(again);
      };
      requestAnimationFrame(again);
    } else if (first) {
      first.scrollIntoView({ block: "center" });
    } else if (target) {
      target.scrollIntoView({ block: "start" });
    } else {
      main.scrollTop = 0;
    }
  }

  let loadSeq = 0;

  // go opens url in place. With push, it adds a history entry. Without push,
  // it shows the entry that back or forward selected.
  async function go(url, push) {
    const target = new URL(url, location.href);
    if (push) stamp();
    clearTimeout(stampTimer);
    busy = true;
    const seq = ++loadSeq;
    try {
      await load(target, push, seq);
    } finally {
      if (seq === loadSeq) busy = false;
    }
  }

  async function load(target, push, seq) {
    let res;
    try {
      res = await fetch(target.pathname + target.search, { headers: { Accept: "text/html" } });
    } catch (err) {
      location.assign(target.href);
      return;
    }
    if (!res.ok || !(res.headers.get("Content-Type") || "").startsWith("text/html")) {
      location.assign(target.href);
      return;
    }
    const html = await res.text();
    if (seq !== loadSeq) return;
    const doc = new DOMParser().parseFromString(html, "text/html");
    if (push) {
      const final = new URL(res.url);
      history.pushState({ scroll: null }, "", final.pathname + final.search + target.hash);
    }
    swap(doc);
    show();
  }

  // swap puts the parts of doc in the page. The tree stays when the new file
  // is below its top (spec node tree-stays, D023).
  function swap(doc) {
    const next = doc.querySelector("main");
    document.title = doc.title;
    document.body.className = doc.body.className;
    document.querySelector("header").replaceChildren(...adopt(doc.querySelector("header")));
    main.replaceChildren(...adopt(next));
    for (const name of ["data-path", "data-kind"]) {
      if (next.hasAttribute(name)) main.setAttribute(name, next.getAttribute(name));
      else main.removeAttribute(name);
    }
    shownPath = location.pathname;

    const tree = document.querySelector("nav.tree");
    const nextTree = doc.querySelector("nav.tree");
    const path = main.dataset.path || "";
    const keep = tree && nextTree && main.dataset.kind === "file" &&
      path.startsWith(tree.dataset.root.replace(/\/$/, "") + "/");
    if (keep) {
      for (const el of tree.querySelectorAll("li.cur")) el.classList.remove("cur");
      const row = tree.querySelector('li[data-path="' + CSS.escape(path) + '"]');
      if (row) row.classList.add("cur");
    } else if (nextTree) {
      const fresh = document.adoptNode(nextTree);
      if (tree) tree.replaceWith(fresh);
      else main.before(fresh);
      const cur = fresh.querySelector("li.cur");
      if (cur) cur.scrollIntoView({ block: "center" });
    } else if (tree) {
      tree.remove();
    }
  }

  function adopt(el) {
    // Copy the list first: each adoptNode removes a node from el.childNodes.
    return Array.from(el.childNodes).map((n) => document.adoptNode(n));
  }

  window.addEventListener("popstate", () => {
    clearTimeout(stampTimer);
    if (location.pathname === shownPath) {
      show();
      return;
    }
    go(location.href, false);
  });

  // ---- Clicks: links, the tree, Copy path, line numbers ----------------

  document.addEventListener("click", (e) => {
    if (e.defaultPrevented || e.button !== 0) return;

    // A click on a line number selects the line. The number is drawn by the
    // ::before box of the line, so the target is the line itself.
    const line = e.target.closest("main pre.chroma .line");
    if (line) {
      const cl = line.querySelector(".cl");
      if (main.dataset.kind === "file" && e.target === line && cl && e.clientX < cl.getBoundingClientRect().left) selectLine(line, e.shiftKey);
      return;
    }
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;

    const copy = e.target.closest("button.copy");
    if (copy) {
      copyPath(copy);
      return;
    }
    if (e.target.closest("button.md-switch")) {
      flip();
      return;
    }
    const hlink = e.target.closest("main .md-preview a.anchor");
    if (hlink) {
      e.preventDefault();
      markHeading(hlink.getAttribute("href"));
      return;
    }

    const a = e.target.closest("a[href]");
    if (!a) return;
    const href = a.getAttribute("href");
    if (!(href === "/" || href.startsWith("/file:"))) return;
    e.preventDefault();
    // The name of a directory row opens or closes it. Its arrow re-roots.
    const row = a.parentElement;
    if (a.classList.contains("n") && row.matches("nav.tree li.d")) {
      toggle(row);
      return;
    }
    finder.close();
    go(href, true);
  });

  // toggle opens or closes a directory row. The first open loads one level.
  async function toggle(row) {
    if (row.classList.contains("open")) {
      row.classList.remove("open");
      return;
    }
    if (!row.querySelector(":scope > ul")) {
      const res = await fetch("/api/tree?path=" + encodeURIComponent(row.dataset.path));
      if (!res.ok) return;
      const ul = document.createElement("ul");
      // The server renders and escapes these rows, the same as in the page.
      ul.innerHTML = await res.text();
      row.append(ul);
    }
    row.classList.add("open");
  }

  // selectLine selects a line from a click on its number. A click with Shift
  // selects the range from the first selected line. A second click on the one
  // selected line clears the selection (D027). The URL changes in place, so a
  // line is not a history entry.
  function selectLine(line, extend) {
    const n = Array.prototype.indexOf.call(codeLines(), line) + 1;
    if (n < 1) return;
    let hash = "#L" + n;
    const sel = selection();
    if (!extend && sel && sel[0] === n && sel[1] === n) {
      hash = "";
    } else if (extend && sel && sel[0] !== n) {
      hash = "#L" + Math.min(sel[0], n) + "-L" + Math.max(sel[0], n);
    }
    history.replaceState(history.state, "", location.pathname + location.search + hash);
    mark();
  }

  // copyPath copies the file path, with :line when a line is selected. For a
  // range it adds the first line, because terminal tools read path:line.
  async function copyPath(button) {
    const sel = selection();
    const text = button.dataset.path + (sel ? ":" + sel[0] : "");
    const label = button.textContent;
    try {
      await navigator.clipboard.writeText(text);
      button.textContent = "Copied";
    } catch (err) {
      button.textContent = "Copy failed";
    }
    setTimeout(() => { button.textContent = label; }, 1500);
  }

  // ---- Finder (D004) ----------------------------------------------------

  const LIMIT = 50;

  // subMatch matches the characters of q in order in s, with no case. It
  // returns the parts of s: unmatched, matched, unmatched, and so on. It
  // returns null when q is not a subsequence of s.
  function subMatch(s, q) {
    const parts = [""];
    const sl = s.toLowerCase();
    const ql = q.toLowerCase();
    let i = 0;
    let j = 0;
    for (; i < s.length && j < q.length; i++) {
      const hit = sl[i] === ql[j];
      if (hit) j++;
      // A matched run has an odd index, an unmatched run an even index.
      if ((parts.length % 2 === 0) !== hit) parts.push("");
      parts[parts.length - 1] += s[i];
    }
    if (j < q.length) return null;
    if (i < s.length) {
      if (parts.length % 2 === 0) parts.push("");
      parts[parts.length - 1] += s.slice(i);
    }
    return parts;
  }

  // weigh gives the rank of a match: the sum of the squares of the lengths
  // of the matched runs.
  function weigh(parts) {
    let w = 0;
    for (let i = 1; i < parts.length; i += 2) w += parts[i].length * parts[i].length;
    return w;
  }

  // rank returns at most LIMIT matches, best first. For equal weights the
  // order of the list stays.
  function rank(items, q) {
    const out = [];
    for (const it of items) {
      const parts = subMatch(it.rel, q);
      if (parts) out.push({ item: it, parts: parts, weight: weigh(parts) });
    }
    out.sort((a, b) => b.weight - a.weight);
    return out.slice(0, LIMIT);
  }

  const finder = (() => {
    let box = null;
    let input = null;
    let list = null;
    let foot = null;
    let items = [];
    let dirCount = 0;
    let rows = [];
    let selected = 0;
    let back = null;

    function build() {
      box = document.createElement("div");
      box.className = "finder";
      box.hidden = true;
      const panel = document.createElement("div");
      panel.className = "finder-box";
      panel.setAttribute("role", "dialog");
      panel.setAttribute("aria-label", "Find a file");
      input = document.createElement("input");
      input.type = "text";
      input.className = "finder-input";
      input.spellcheck = false;
      input.autocomplete = "off";
      input.placeholder = "Type part of a path";
      input.setAttribute("aria-label", "Path");
      list = document.createElement("ul");
      list.className = "finder-list";
      list.setAttribute("role", "listbox");
      foot = document.createElement("div");
      foot.className = "finder-foot";
      panel.append(input, list, foot);
      box.append(panel);
      document.body.append(box);

      input.addEventListener("input", () => { selected = 0; render(); });
      input.addEventListener("keydown", onKey);
      box.addEventListener("mousedown", (e) => { if (e.target === box) close(); });
    }

    function onKey(e) {
      if (e.key === "Escape") {
        e.preventDefault();
        close();
      } else if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        if (rows.length) {
          selected = (selected + (e.key === "ArrowDown" ? 1 : -1) + rows.length) % rows.length;
          paintSelection();
        }
      } else if (e.key === "Enter") {
        e.preventDefault();
        const row = rows[selected];
        if (row) {
          close();
          go(fileURL(row.item.abs), true);
        }
      }
    }

    async function load() {
      try {
        const res = await fetch("/api/paths", { headers: { Accept: "application/json" } });
        if (!res.ok) throw new Error(res.status + " " + res.statusText);
        const data = await res.json();
        // The finder matches the path from the repository name on, for
        // example codeview/internal/web/web.go (D022).
        const repos = data.repos.slice().sort((a, b) => b.length - a.length);
        // A directory path ends with a slash (D037). The row keeps the
        // slash, and the link has none, as D016 wants.
        items = data.paths.map((p) => {
          const dir = p.endsWith("/");
          const abs = dir ? p.slice(0, -1) : p;
          const repo = repos.find((r) => p.startsWith(r + "/"));
          const from = repo ? repo.lastIndexOf("/") + 1 : 0;
          return { abs: abs, rel: p.slice(from), dir: dir };
        });
        dirCount = items.filter((it) => it.dir).length;
      } catch (err) {
        foot.textContent = "The path list did not load: " + err.message;
        return;
      }
      render();
    }

    function render() {
      const q = input.value.trim();
      rows = q ? rank(items, q) : [];
      if (selected >= rows.length) selected = 0;
      const frag = document.createDocumentFragment();
      rows.forEach((r, i) => {
        const li = document.createElement("li");
        li.setAttribute("role", "option");
        const a = document.createElement("a");
        a.href = fileURL(r.item.abs);
        r.parts.forEach((part, k) => {
          if (!part) return;
          if (k % 2 === 1) {
            const m = document.createElement("b");
            m.textContent = part;
            a.append(m);
          } else {
            a.append(part);
          }
        });
        li.append(a);
        li.addEventListener("mousemove", () => {
          if (selected !== i) { selected = i; paintSelection(); }
        });
        frag.append(li);
      });
      list.replaceChildren(frag);
      paintSelection();
      const all = (items.length - dirCount) + " files and " + dirCount + " directories";
      foot.textContent = q
        ? rows.length + (rows.length === LIMIT ? " best" : "") + " of " + all
        : all + ". Up and Down select, Enter opens, Escape closes.";
    }

    function paintSelection() {
      Array.from(list.children).forEach((li, i) => {
        li.setAttribute("aria-selected", i === selected ? "true" : "false");
        if (i === selected) li.scrollIntoView({ block: "nearest" });
      });
    }

    function open() {
      if (!box) build();
      back = document.activeElement;
      box.hidden = false;
      input.focus();
      input.select();
      render();
      load();
    }

    function close() {
      if (!box || box.hidden) return;
      // Blur first. A hidden input can keep the focus until the next style
      // update, and the key handler ignores each key on an input.
      input.blur();
      box.hidden = true;
      if (back && back.isConnected && back.focus) back.focus();
      back = null;
    }

    return { open: open, close: close, isOpen: () => !!box && !box.hidden };
  })();

  // ---- Keys (D006) ------------------------------------------------------

  document.addEventListener("keydown", (e) => {
    if (e.defaultPrevented || e.isComposing) return;
    const t = e.target;
    if (t && (t.isContentEditable || t.tagName === "INPUT" || t.tagName === "TEXTAREA" || t.tagName === "SELECT")) return;
    const ctrl = e.ctrlKey || e.metaKey;
    if ((e.key === "t" && !ctrl && !e.altKey) || (e.key === "p" && ctrl && !e.altKey && !e.shiftKey)) {
      e.preventDefault();
      finder.open();
    }
  });

  // ---- Start --------------------------------------------------------------

  show();
  if (!history.state) history.replaceState({ scroll: null }, "");
})();
