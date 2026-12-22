(function () {
  "use strict";

  // Without this script every panel is simply shown, one after another.
  var still = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
  var observes = "IntersectionObserver" in window;
  function each(selector, fn) { Array.prototype.forEach.call(document.querySelectorAll(selector), fn); }

  document.querySelectorAll("[data-tabs]").forEach(function (root) {
    var list = root.querySelector('[role="tablist"]');
    var tabs = Array.prototype.slice.call(list.querySelectorAll('[role="tab"]'));
    var panels = tabs.map(function (t) {
      return document.getElementById(t.getAttribute("aria-controls"));
    });
    if (list.classList.contains("stack")) list.setAttribute("aria-orientation", "vertical");

    // A highlight that slides to the selected tab.
    var glider = document.createElement("span");
    glider.className = "glider";
    glider.setAttribute("aria-hidden", "true");
    list.insertBefore(glider, list.firstChild);
    function place() {
      var t = tabs[current()];
      if (!t) return;
      glider.style.width = t.offsetWidth + "px";
      glider.style.height = t.offsetHeight + "px";
      glider.style.transform = "translate(" + t.offsetLeft + "px," + t.offsetTop + "px)";
      list.classList.add("glide");
    }
    // Keeps the selected tab in view when the list scrolls sideways on narrow screens.
    function follow() {
      var t = tabs[current()];
      if (list.scrollWidth > list.clientWidth) {
        list.scrollTo({ left: t.offsetLeft - (list.clientWidth - t.offsetWidth) / 2, behavior: still ? "auto" : "smooth" });
      }
    }

    function select(i) {
      tabs.forEach(function (t, j) {
        var on = i === j;
        t.setAttribute("aria-selected", String(on));
        t.tabIndex = on ? 0 : -1;
        panels[j].hidden = !on;
      });
      place();
      follow();
    }
    function current() {
      return tabs.findIndex(function (t) { return t.getAttribute("aria-selected") === "true"; });
    }

    var autoplay = root.hasAttribute("data-autoplay") && !still && observes;
    function stop() {
      autoplay = false;
      list.classList.remove("playing");
    }

    tabs.forEach(function (t, i) {
      panels[i].setAttribute("aria-label", t.textContent);
      t.addEventListener("click", function () { stop(); select(i); });
      t.addEventListener("keydown", function (e) {
        var step = { ArrowRight: 1, ArrowDown: 1, ArrowLeft: -1, ArrowUp: -1 }[e.key];
        if (!step) return;
        e.preventDefault();
        stop();
        var n = (i + step + tabs.length) % tabs.length;
        select(n);
        tabs[n].focus();
      });
    });
    select(Math.max(0, current()));
    // Transitions start after the first placement, so the highlight does not fly in.
    requestAnimationFrame(function () { requestAnimationFrame(function () { list.classList.add("moving"); }); });
    if ("ResizeObserver" in window) {
      var resized = new ResizeObserver(place);
      tabs.concat(list).forEach(function (el) { resized.observe(el); });
    }

    if (autoplay) {
      // The progress bar's animation is the timer, so pausing it pauses the tour.
      list.addEventListener("animationend", function (e) {
        if (autoplay && e.animationName === "progress") select((current() + 1) % tabs.length);
      });
      new IntersectionObserver(function (entries) {
        if (autoplay) list.classList.toggle("playing", entries[0].isIntersecting);
      }, { threshold: 0.25 }).observe(root);
      root.querySelector(".window").addEventListener("click", stop);
    }
  });

  // Navigation state, reading progress and the hero window straightening as you scroll.
  var nav = document.querySelector(".nav");
  var win = document.querySelector(".showcase .window");
  var links = Array.prototype.slice.call(document.querySelectorAll('.links a[href^="#"]'));
  var queued = false;
  function onScroll() {
    queued = false;
    var y = window.scrollY;
    var max = document.documentElement.scrollHeight - window.innerHeight;
    nav.classList.toggle("scrolled", y > 8);
    nav.style.setProperty("--read", max > 0 ? Math.min(1, y / max) : 0);
    var middle = window.innerHeight * 0.4;
    var active = null;
    links.forEach(function (a) {
      var target = document.querySelector(a.getAttribute("href"));
      if (!target) return;
      var box = target.getBoundingClientRect();
      if (box.top <= middle && box.bottom > middle) active = a;
    });
    links.forEach(function (a) { a.classList.toggle("active", a === active); });
    if (!still && win) {
      var p = Math.min(1, y / 360);
      win.style.transform = p < 1
        ? "perspective(1500px) rotateX(" + (14 * (1 - p)).toFixed(2) + "deg) scale(" + (0.94 + 0.06 * p).toFixed(4) + ")"
        : "";
    }
  }
  function queue() {
    if (!queued) { queued = true; requestAnimationFrame(onScroll); }
  }
  window.addEventListener("scroll", queue, { passive: true });
  window.addEventListener("resize", queue);
  onScroll();

  // A light that follows the pointer across the feature cards.
  each(".grid article", function (card) {
    card.addEventListener("pointermove", function (e) {
      var box = card.getBoundingClientRect();
      card.style.setProperty("--mx", e.clientX - box.left + "px");
      card.style.setProperty("--my", e.clientY - box.top + "px");
    });
  });

  if (!still && observes) {
    reveal();
    countUp();
    marquee();
    typing();
  }

  // Fades content in as it scrolls into view; siblings arrive one after another.
  function reveal() {
    var seen = new IntersectionObserver(function (entries) {
      entries.forEach(function (entry) {
        if (!entry.isIntersecting) return;
        entry.target.classList.add("in");
        seen.unobserve(entry.target);
      });
    }, { rootMargin: "0px 0px -8% 0px" });

    // [selector, delay between siblings in ms]
    [
      [".metrics .eyebrow, .metrics .note", 0],
      [".metrics dl > div", 90],
      [".block h2, .block .lede, .block .sub, .head2 p", 90],
      [".loop", 0],
      [".grid article", 80],
      [".shot", 0],
      [".points article", 90],
      [".callout, #ai .note, #admin .note", 0],
      [".table-scroll, #security .note", 0],
      ["tbody tr", 55],
      [".install .tabs, .install .panels", 100],
      ["main details", 50],
      [".final .wrap > *", 100],
      [".foot > div", 70]
    ].forEach(function (group) {
      var count = new Map();
      each(group[0], function (el) {
        var n = count.get(el.parentNode) || 0;
        count.set(el.parentNode, n + 1);
        el.style.setProperty("--d", n * group[1] + "ms");
        el.classList.add("reveal");
        // Drop the classes afterwards so hover transforms work again.
        el.addEventListener("animationend", function done(e) {
          if (e.target !== el || e.animationName !== "rise") return;
          el.classList.remove("reveal", "in");
          el.removeEventListener("animationend", done);
        });
        seen.observe(el);
      });
    });
  }

  // Counts the footprint figures up once they are visible.
  function countUp() {
    var seen = new IntersectionObserver(function (entries) {
      entries.forEach(function (entry) {
        if (!entry.isIntersecting) return;
        var el = entry.target;
        seen.unobserve(el);
        var parts = el.textContent.match(/^(\D*)([\d.]+)(.*)$/);
        if (!parts) return;
        var end = Number(parts[2]);
        var digits = (parts[2].split(".")[1] || "").length;
        var start = null;
        requestAnimationFrame(function tick(now) {
          if (start === null) start = now;
          var p = Math.min(1, (now - start) / 1400);
          el.textContent = parts[1] + (end * (1 - Math.pow(1 - p, 3))).toFixed(digits) + parts[3];
          if (p < 1) requestAnimationFrame(tick);
        });
      });
    }, { threshold: 0.6 });
    each(".metrics dd", function (el) { seen.observe(el); });
  }

  // Turns the resource list into two rows drifting in opposite directions.
  // The original list stays in the page for screen readers.
  function marquee() {
    var list = document.querySelector(".chips");
    if (!list) return;
    var items = Array.prototype.slice.call(list.children);
    var box = document.createElement("div");
    box.className = "marquee";
    box.setAttribute("aria-hidden", "true");
    var half = Math.ceil(items.length / 2);
    [items.slice(0, half), items.slice(half)].forEach(function (row) {
      var track = document.createElement("ul");
      track.className = "chips";
      // Four copies: each half of the track is wider than the page, so the loop is seamless.
      for (var i = 0; i < 4; i++) {
        row.forEach(function (li) { track.appendChild(li.cloneNode(true)); });
      }
      box.appendChild(track);
    });
    list.parentNode.insertBefore(box, list);
    list.className = "sr-only";
  }

  // Types example commands into the command bar demo while it is on screen.
  function typing() {
    each("[data-type]", function (el) {
      var words = el.getAttribute("data-type").split("|");
      var word = 0, length = words[0].length, erasing = true, timer = null;
      el.classList.add("live");
      function step() {
        var wait = erasing ? 45 : 95;
        if (erasing && length === 0) {
          erasing = false;
          word = (word + 1) % words.length;
        } else if (!erasing && length === words[word].length) {
          erasing = true;
          wait = 1600;
        } else {
          length += erasing ? -1 : 1;
        }
        el.textContent = words[word].slice(0, length);
        timer = setTimeout(step, wait);
      }
      new IntersectionObserver(function (entries) {
        clearTimeout(timer);
        if (entries[entries.length - 1].isIntersecting) timer = setTimeout(step, 1200);
      }).observe(el);
    });
  }

  // Small screens show each table row as a card, so every cell carries its column name.
  // The roles keep it a table for screen readers once CSS changes the display.
  each(".table-scroll table", function (table) {
    var heads = Array.prototype.map.call(table.querySelectorAll("thead th"), function (th) { return th.textContent.trim(); });
    if (!heads.length) return;
    table.setAttribute("role", "table");
    Array.prototype.forEach.call(table.querySelectorAll("thead, tbody"), function (g) { g.setAttribute("role", "rowgroup"); });
    Array.prototype.forEach.call(table.rows, function (tr) {
      tr.setAttribute("role", "row");
      Array.prototype.forEach.call(tr.cells, function (cell, i) {
        var head = cell.tagName === "TH";
        cell.setAttribute("role", !head ? "cell" : cell.scope === "row" ? "rowheader" : "columnheader");
        if (head) return;
        var body = document.createElement("div");
        while (cell.firstChild) body.appendChild(cell.firstChild);
        var label = document.createElement("span");
        label.className = "cell-lbl";
        label.setAttribute("aria-hidden", "true");
        label.textContent = heads[i] || "";
        cell.appendChild(label);
        cell.appendChild(body);
      });
    });
    table.classList.add("cards");
  });

  // Shell colours for the command blocks: the command, its flags, quoted strings, URLs and
  // the line continuations. Comments are already <span class="c"> in the page.
  function shellLine(line, cont) {
    var out = document.createDocumentFragment();
    var re = /('[^']*'|"[^"]*"|https?:\/\/\S+|(?:^|(?<=\s))--?[A-Za-z][\w.-]*|\\$|\S+|\s+)/g;
    var first = !cont, m;
    while ((m = re.exec(line))) {
      var t = m[0], cls = "";
      if (/^\s+$/.test(t)) { out.appendChild(document.createTextNode(t)); continue; }
      if (t === "\\") cls = "sh-op";
      else if (/^['"]/.test(t)) cls = "sh-str";
      else if (/^https?:/.test(t)) cls = "sh-url";
      else if (/^--?[A-Za-z]/.test(t)) cls = "sh-flag";
      else if (first) cls = "sh-cmd";
      first = false;
      if (!cls) { out.appendChild(document.createTextNode(t)); continue; }
      var s = document.createElement("span");
      s.className = cls;
      s.textContent = t;
      out.appendChild(s);
    }
    return out;
  }
  each(".code pre code", function (code) {
    var cont = false;
    Array.prototype.slice.call(code.childNodes).forEach(function (n) {
      if (n.nodeType !== 3) return; // comments stay as they are
      var frag = document.createDocumentFragment();
      n.nodeValue.split("\n").forEach(function (line, i) {
        if (i > 0) frag.appendChild(document.createTextNode("\n"));
        if (line.trim() === "") return void frag.appendChild(document.createTextNode(line));
        frag.appendChild(shellLine(line, cont));
        cont = /\\\s*$/.test(line);
      });
      code.replaceChild(frag, n);
    });
  });

  if (navigator.clipboard) {
    document.querySelectorAll(".code pre").forEach(function (pre) {
      var b = document.createElement("button");
      b.type = "button";
      b.className = "copy";
      b.textContent = "Copy";
      b.addEventListener("click", function () {
        // Comment lines stay out of the clipboard.
        var text = pre.textContent.split("\n").filter(function (l) { return !/^\s*#/.test(l); }).join("\n").trim();
        navigator.clipboard.writeText(text).then(function () {
          b.textContent = "Copied";
          setTimeout(function () { b.textContent = "Copy"; }, 1500);
        });
      });
      pre.parentNode.insertBefore(b, pre);
    });
  }

  // Accessible Features dropdown in the main navigation.
  each("[data-nav-dd]", function (dd) {
    var btn = dd.querySelector(".nav-dd-btn");
    var menu = dd.querySelector(".nav-dd-menu");
    if (!btn || !menu) return;
    dd.setAttribute("data-enhanced", "");
    var closeTimer = null;
    var suppressed = false;
    var pinned = false;
    var pointerDown = false;

    function setOpen(next) {
      clearTimeout(closeTimer);
      dd.classList.toggle("open", next);
      btn.setAttribute("aria-expanded", String(next));
      if (!next) pinned = false;
    }

    dd.addEventListener("pointerdown", function () {
      pointerDown = true;
      setTimeout(function () { pointerDown = false; }, 0);
    });
    dd.addEventListener("pointerenter", function (e) {
      if (e.pointerType !== "mouse") return;
      suppressed = false;
      setOpen(true);
    });
    dd.addEventListener("pointerleave", function (e) {
      if (e.pointerType !== "mouse") return;
      clearTimeout(closeTimer);
      if (!pinned) {
        closeTimer = setTimeout(function () { setOpen(false); }, 120);
      }
    });
    dd.addEventListener("focusin", function () {
      if (!suppressed && !pointerDown) setOpen(true);
    });
    dd.addEventListener("focusout", function (e) {
      if (!e.relatedTarget || !dd.contains(e.relatedTarget)) {
        suppressed = false;
        setOpen(false);
      }
    });
    btn.addEventListener("click", function (e) {
      e.stopPropagation();
      suppressed = false;
      if (pinned) {
        setOpen(false);
      } else {
        pinned = true;
        setOpen(true);
      }
    });
    document.addEventListener("keydown", function (e) {
      if (e.key !== "Escape" || !dd.classList.contains("open")) return;
      var hadFocusInside = dd.contains(document.activeElement);
      var inMenu = menu.contains(document.activeElement);
      if (hadFocusInside) suppressed = true;
      setOpen(false);
      if (inMenu) btn.focus();
    });
    document.addEventListener("pointerdown", function (e) {
      if (!dd.contains(e.target)) {
        suppressed = false;
        setOpen(false);
      }
    });
  });

  // Accessible mobile navigation drawer.
  each("[data-nav-mob]", function (mob) {
    var btn = mob.querySelector(".nav-mob-btn");
    var fallback = mob.querySelector(".nav-mob-fallback");
    var panel = mob.querySelector(".nav-mob-panel");
    if (!btn || !panel) return;

    if (fallback) {
      mob.appendChild(panel);
      fallback.remove();
    }
    panel.hidden = true;
    mob.setAttribute("data-enhanced", "");

    function isOpen() {
      return mob.classList.contains("open");
    }

    function setOpen(next, restoreFocus) {
      if (isOpen() === next) return;
      mob.classList.toggle("open", next);
      panel.hidden = !next;
      btn.setAttribute("aria-expanded", String(next));
      btn.setAttribute("aria-label", next ? "Close menu" : "Open menu");
      document.documentElement.classList.toggle("nav-lock", next);
      if (next) {
        var first = panel.querySelector("a, summary, button");
        if (first) first.focus();
      } else if (restoreFocus) {
        btn.focus();
      }
    }

    btn.addEventListener("click", function (e) {
      e.stopPropagation();
      setOpen(!isOpen(), isOpen());
    });

    panel.addEventListener("click", function (e) {
      if (e.target.closest("a")) setOpen(false, false);
    });

    document.addEventListener("keydown", function (e) {
      if (e.key === "Escape" && isOpen()) {
        e.preventDefault();
        setOpen(false, true);
      }
    });

    document.addEventListener("pointerdown", function (e) {
      if (isOpen() && !mob.contains(e.target)) {
        setOpen(false, false);
      }
    });

    window.addEventListener("resize", function () {
      if (isOpen() && window.innerWidth > 900) {
        setOpen(false, false);
      }
    });
  });

  // Keep the active feature pill visible in the horizontal mobile scroller.
  var activeFeature = document.querySelector('.feature-menu a[aria-current="page"]');
  if (activeFeature) {
    var featureList = activeFeature.closest("ul");
    if (featureList && featureList.scrollWidth > featureList.clientWidth) {
      featureList.scrollLeft = Math.max(0, activeFeature.offsetLeft - (featureList.clientWidth - activeFeature.offsetWidth) / 2);
    }
  }
})();
