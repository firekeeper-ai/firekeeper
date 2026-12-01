// Docs search. No build step and no index file: on first open it fetches
// the pages linked from the /docs/ sidebar, splits each into sections at its
// h2 headings, and searches those in the browser. Results are built with
// textContent only, so page text is never parsed as HTML.
(function () {
  "use strict";

  var header = document.querySelector(".header-inner");
  if (!header || !window.fetch || !window.DOMParser) return;

  var isMac = /Mac|iPhone|iPad/.test(navigator.platform || navigator.userAgent);
  var sections = null;
  var loading = null;
  var results = [];
  var active = 0;

  // Header button.
  var button = document.createElement("button");
  button.type = "button";
  button.className = "search-btn";
  button.setAttribute("aria-label", "Search docs");
  button.innerHTML =
    '<svg viewBox="0 0 24 24" width="18" height="18" aria-hidden="true"><circle cx="11" cy="11" r="7" fill="none" stroke="currentColor" stroke-width="2"/><path d="m20 20-4-4" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg>' +
    '<span class="search-label">Search docs</span><kbd>' + (isMac ? "&#8984;K" : "Ctrl K") + "</kbd>";
  header.insertBefore(button, header.querySelector(".menu-btn, .header-links"));

  // Dialog.
  var dialog = document.createElement("dialog");
  dialog.className = "search-dialog";
  dialog.setAttribute("aria-label", "Search docs");
  dialog.innerHTML =
    '<div class="search-box">' +
    '<svg viewBox="0 0 24 24" width="18" height="18" aria-hidden="true"><circle cx="11" cy="11" r="7" fill="none" stroke="currentColor" stroke-width="2"/><path d="m20 20-4-4" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg>' +
    '<input type="search" placeholder="Search docs" autocomplete="off" spellcheck="false" role="combobox" aria-expanded="true" aria-controls="search-results" aria-autocomplete="list">' +
    '<button type="button" class="search-close" aria-label="Close search">Esc</button>' +
    "</div>" +
    '<ul id="search-results" class="search-results" role="listbox"></ul>' +
    '<p class="search-status" aria-live="polite"></p>';
  document.body.appendChild(dialog);

  var input = dialog.querySelector("input");
  var list = dialog.querySelector(".search-results");
  var status = dialog.querySelector(".search-status");

  function open() {
    if (dialog.open) return;
    dialog.showModal();
    input.select();
    load().then(run);
  }

  function close() {
    dialog.close();
  }

  // Index.
  function load() {
    if (loading) return loading;
    status.textContent = "Loading…";
    loading = fetchDoc("/docs/")
      .then(function (home) {
        var urls = ["/docs/"];
        home.querySelectorAll('.sidebar a[href^="/docs/"]').forEach(function (a) {
          var url = a.getAttribute("href").split("#")[0];
          if (urls.indexOf(url) < 0) urls.push(url);
        });
        urls.push("/download/");
        return Promise.all(urls.map(function (url) {
          return (url === "/docs/" ? Promise.resolve(home) : fetchDoc(url))
            .then(function (doc) { return split(url, doc); })
            .catch(function () { return []; });
        }));
      })
      .then(function (pages) {
        sections = [].concat.apply([], pages);
        status.textContent = "";
      })
      .catch(function () {
        loading = null;
        status.textContent = "Search could not load the docs. Try again.";
      });
    return loading;
  }

  function fetchDoc(url) {
    return fetch(url, { credentials: "same-origin" }).then(function (res) {
      if (!res.ok) throw new Error(res.status);
      return res.text();
    }).then(function (html) {
      return new DOMParser().parseFromString(html, "text/html");
    });
  }

  // One entry for the page intro, then one per h2 with the text up to the
  // next h2.
  function split(url, doc) {
    var main = doc.querySelector("main");
    if (!main) return [];
    main.querySelectorAll(".breadcrumbs, .page-nav, .page-footer, .on-page, script, style").forEach(function (el) { el.remove(); });
    // textContent joins adjacent blocks with no space between them.
    main.querySelectorAll("p, li, h3, h4, td, th, pre, figcaption, div, section, strong, span").forEach(function (el) {
      el.appendChild(doc.createTextNode(" "));
    });
    var h1 = main.querySelector("h1");
    var title = clean(h1 ? h1.textContent : doc.title);
    var out = [{ url: url, page: title, heading: title, text: "" }];
    Array.prototype.forEach.call(main.children, function (el) {
      if (el.tagName === "H2" && el.id) {
        out.push({ url: url + "#" + el.id, page: title, heading: clean(el.textContent), text: "" });
      } else if (el !== h1) {
        out[out.length - 1].text += " " + el.textContent;
      }
    });
    out.forEach(function (s) {
      s.text = clean(s.text);
      s.hay = (s.page + " " + s.heading + " " + s.text).toLowerCase();
    });
    return out;
  }

  function clean(s) {
    return s.replace(/\s+/g, " ").trim();
  }

  // Every term must appear. Heading and title matches rank above body text.
  function search(query) {
    var terms = query.toLowerCase().split(/\s+/).filter(Boolean);
    if (!terms.length) return [];
    var scored = [];
    sections.forEach(function (s) {
      var score = 0;
      var heading = s.heading.toLowerCase();
      var page = s.page.toLowerCase();
      for (var i = 0; i < terms.length; i++) {
        var t = terms[i];
        if (s.hay.indexOf(t) < 0) return;
        if (heading.indexOf(t) >= 0) score += 10;
        if (page.indexOf(t) >= 0) score += 4;
        if (s.text.toLowerCase().indexOf(t) >= 0) score += 1;
      }
      scored.push({ s: s, score: score });
    });
    scored.sort(function (a, b) { return b.score - a.score; });
    return scored.slice(0, 12).map(function (r) { return r.s; });
  }

  function run() {
    if (!sections) return;
    var query = input.value.trim();
    results = search(query);
    active = 0;
    list.textContent = "";
    var terms = query.toLowerCase().split(/\s+/).filter(Boolean);
    results.forEach(function (s, i) {
      var li = document.createElement("li");
      li.id = "search-result-" + i;
      li.setAttribute("role", "option");
      var a = document.createElement("a");
      a.href = s.url;
      var where = document.createElement("span");
      where.className = "search-where";
      where.textContent = s.heading === s.page ? s.page : s.page + " › ";
      var strong = document.createElement("strong");
      if (s.heading !== s.page) {
        strong.appendChild(highlight(s.heading, terms));
      }
      var snippet = document.createElement("span");
      snippet.className = "search-snippet";
      snippet.appendChild(highlight(excerpt(s.text, terms), terms));
      a.appendChild(where);
      a.appendChild(strong);
      if (s.text) a.appendChild(snippet);
      a.addEventListener("click", close);
      li.appendChild(a);
      list.appendChild(li);
    });
    status.textContent = query && !results.length ? "No results for “" + query + "”." : "";
    mark();
  }

  function excerpt(text, terms) {
    var lower = text.toLowerCase();
    var at = -1;
    for (var i = 0; i < terms.length && at < 0; i++) at = lower.indexOf(terms[i]);
    var start = Math.max(0, at - 50);
    var out = text.slice(start, start + 160);
    return (start > 0 ? "…" : "") + out + (start + 160 < text.length ? "…" : "");
  }

  function highlight(text, terms) {
    var frag = document.createDocumentFragment();
    var lower = text.toLowerCase();
    var i = 0;
    while (i < text.length) {
      var next = -1, len = 0;
      terms.forEach(function (t) {
        var at = lower.indexOf(t, i);
        if (at >= 0 && (next < 0 || at < next)) { next = at; len = t.length; }
      });
      if (next < 0) break;
      frag.appendChild(document.createTextNode(text.slice(i, next)));
      var m = document.createElement("mark");
      m.textContent = text.slice(next, next + len);
      frag.appendChild(m);
      i = next + len;
    }
    frag.appendChild(document.createTextNode(text.slice(i)));
    return frag;
  }

  function mark() {
    Array.prototype.forEach.call(list.children, function (li, i) {
      li.setAttribute("aria-selected", i === active ? "true" : "false");
    });
    if (results.length) {
      input.setAttribute("aria-activedescendant", "search-result-" + active);
      list.children[active].scrollIntoView({ block: "nearest" });
    } else {
      input.removeAttribute("aria-activedescendant");
    }
  }

  // Events.
  button.addEventListener("click", open);
  dialog.querySelector(".search-close").addEventListener("click", close);
  dialog.addEventListener("click", function (e) {
    if (e.target === dialog) close();
  });
  input.addEventListener("input", run);
  input.addEventListener("keydown", function (e) {
    if (e.key === "ArrowDown" && results.length) {
      active = (active + 1) % results.length;
      mark();
      e.preventDefault();
    } else if (e.key === "ArrowUp" && results.length) {
      active = (active - 1 + results.length) % results.length;
      mark();
      e.preventDefault();
    } else if (e.key === "Enter" && results.length) {
      e.preventDefault();
      close();
      location.href = results[active].url;
    }
  });
  document.addEventListener("keydown", function (e) {
    var typing = /^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName) || e.target.isContentEditable;
    if ((e.key === "k" || e.key === "K") && (e.metaKey || e.ctrlKey)) {
      e.preventDefault();
      dialog.open ? close() : open();
    } else if (e.key === "/" && !typing && !dialog.open) {
      e.preventDefault();
      open();
    }
  });
})();
