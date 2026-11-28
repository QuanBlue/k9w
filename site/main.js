(function () {
  "use strict";

  // Hide figures whose image is missing.
  document.querySelectorAll("[data-img] img").forEach(function (img) {
    function miss() { img.closest("[data-img]").classList.add("missing"); }
    if (img.complete && img.naturalWidth === 0) miss();
    img.addEventListener("error", miss);
  });
  var shots = document.querySelector(".shots");
  function hideDemoIfEmpty() {
    var demo = document.getElementById("demo");
    if (demo && !demo.querySelector("[data-img]:not(.missing)")) demo.classList.add("demo-hidden");
  }
  window.addEventListener("load", hideDemoIfEmpty);
  if (shots) setTimeout(hideDemoIfEmpty, 4000);

  // Copy button.
  document.querySelectorAll(".copy").forEach(function (btn) {
    if (!navigator.clipboard) return;
    btn.hidden = false;
    btn.addEventListener("click", function () {
      var el = document.querySelector(btn.dataset.copy);
      navigator.clipboard.writeText(el.innerText.trim() + "\n").then(function () {
        btn.textContent = "Copied";
        setTimeout(function () { btn.textContent = "Copy"; }, 1500);
      });
    });
  });

  // Fake terminal: scripted keystrokes.
  var rows = Array.prototype.slice.call(document.querySelectorAll("#fake-rows tr"));
  var promptEl = document.getElementById("fake-prompt");
  var inputEl = document.getElementById("fake-input");
  var keysEl = document.getElementById("fake-keys");
  var countEl = document.getElementById("fake-count");
  if (!rows.length || !promptEl) return;

  var sel = 0;
  function render(filter) {
    var inv = filter.charAt(0) === "!";
    var q = (inv ? filter.slice(1) : filter).toLowerCase();
    var shown = 0, first = null;
    rows.forEach(function (r) {
      var m = !q || (r.dataset.n.toLowerCase().indexOf(q) !== -1) !== inv;
      r.classList.toggle("hide", !m);
      if (m) { shown++; if (!first) first = r; }
    });
    countEl.textContent = "[" + shown + "]";
    return first;
  }
  function select(i) {
    var vis = rows.filter(function (r) { return !r.classList.contains("hide"); });
    if (!vis.length) return;
    sel = Math.max(0, Math.min(vis.length - 1, i));
    rows.forEach(function (r) { r.classList.remove("sel"); });
    vis[sel].classList.add("sel");
  }
  function keys(list) {
    keysEl.innerHTML = list.map(function (k) { return "<kbd>" + k + "</kbd>"; }).join(" ");
  }

  var reduced = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  if (reduced) {
    promptEl.textContent = "/";
    inputEl.textContent = "api";
    render("api"); select(0); keys(["/", "a", "p", "i"]);
    return;
  }

  var steps = [
    { k: ["j"], f: function () { select(sel + 1); } },
    { k: ["j"], f: function () { select(sel + 1); } },
    { k: ["g"], f: function () { select(0); } },
    { k: ["/"], f: function () { promptEl.textContent = "/"; } },
    { type: "api" },
    { k: ["Esc"], f: function () { promptEl.textContent = ""; inputEl.textContent = ""; render(""); select(0); } },
    { k: [":"], f: function () { promptEl.textContent = ":"; } },
    { type: "ns" },
    { k: ["Esc"], f: function () { promptEl.textContent = ""; inputEl.textContent = ""; } },
    { k: ["G"], f: function () { select(rows.length - 1); } }
  ];
  var si = 0, timer;
  function later(fn, ms) { timer = setTimeout(fn, ms); }
  function step() {
    var s = steps[si];
    if (s.type) {
      var i = 0;
      (function typeNext() {
        if (i < s.type.length) {
          inputEl.textContent = s.type.slice(0, ++i);
          if (promptEl.textContent === "/") { render(inputEl.textContent); select(0); }
          keys([s.type.charAt(i - 1)]);
          later(typeNext, 220);
        } else { advance(900); }
      })();
      return;
    }
    keys(s.k); s.f(); advance(800);
  }
  function advance(ms) {
    si = (si + 1) % steps.length;
    later(step, si === 0 ? 2200 : ms);
  }
  select(0);
  // Pause when off-screen or tab hidden.
  var running = false;
  function start() { if (!running) { running = true; step(); } }
  function stop() { running = false; clearTimeout(timer); }
  if ("IntersectionObserver" in window) {
    new IntersectionObserver(function (e) { e[0].isIntersecting ? start() : stop(); }).observe(document.getElementById("fake"));
  } else { start(); }
})();
