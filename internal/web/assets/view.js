// Mark and show the lines that the URL fragment names: #L42 or #L42-L60 (D007).
// The server writes no id on each line (D003), so this script finds the line by its number.
(function () {
  function mark() {
    var old = document.querySelectorAll("pre.chroma .line.hl");
    for (var i = 0; i < old.length; i++) old[i].classList.remove("hl");
    var m = /^#L(\d+)(?:-L(\d+))?$/.exec(location.hash);
    if (!m) return;
    var lines = document.querySelectorAll("pre.chroma .line");
    var from = parseInt(m[1], 10), to = m[2] ? parseInt(m[2], 10) : from;
    if (to < from) { var t = from; from = to; to = t; }
    for (var n = from; n <= to && n <= lines.length; n++) lines[n - 1].classList.add("hl");
    if (lines[from - 1]) lines[from - 1].scrollIntoView({ block: "center" });
  }
  window.addEventListener("hashchange", mark);
  mark();
})();
