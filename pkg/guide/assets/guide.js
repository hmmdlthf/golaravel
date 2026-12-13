/* GoLaravel guide overlay: walks the user through the page, one marked
   control at a time. Loaded by the chat widget (widget.js) when the page
   mounts the guide routes. No framework, no build step, no globals.

   Map:
   - reading the page:  readPage, describe, kindOf, isCommit, labelOf,
                        choicesOf, isPrivate, usable, statusText, findControl
   - the walk:          startup, onWalk, arrive, replan, begin, getThere,
                        plan, runNext, afterPress, checkControl, mismatch,
                        stepDone, end; onLeave/onShow (page loads, bfcache)
   - performing a step: perform (the one place a step is carried out; it
                        picks a performer by mode: guideStep for "guide")
   - the overlay:       show, place, hide
   - the server:        call, send, report, flush

   Safety: a control's value is never read or sent; labels and say lines
   are inserted with textContent only; no eval, no inline handlers. */
(function () {
  "use strict";

  var chat = document.getElementById("gl-support");
  if (!chat) return;
  var endpoint = (chat.getAttribute("data-guide-endpoint") || "").replace(/\/+$/, "");
  if (!endpoint || chat.getAttribute("data-guide-ready") === "1") return;
  chat.setAttribute("data-guide-ready", "1");

  var chatEndpoint = (chat.getAttribute("data-endpoint") || "").replace(/\/+$/, "");
  var lang = chat.getAttribute("data-lang") || "en";
  var dir = lang === "ar" ? "rtl" : "ltr";
  var stateKey = "gl-guide:" + endpoint;
  var ticketKey = "gl-support-ticket:" + chatEndpoint; // where widget.js keeps its ticket ID

  var MAX_CONTROLS = 150;
  var MAX_CHOICES = 50;
  var MAX_LABEL = 80;
  var MAX_STATUS = 300;
  var MAX_REPORTS = 50; // actions per request
  var MISMATCH_WAIT = 3000; // ms a missing control may take to appear
  var PRESS_SETTLE = 1500; // ms a press may take to start a page load
  var STEP_SETTLE = 300; // ms after a press before the next step shows
  var LEAVE_GIVE_UP = 10000; // ms after beforeunload when a page load is taken as cancelled
  var KEY_RE = /^[A-Za-z0-9_.:-]{1,64}$/;
  var KIND_OVERRIDES = ["radio", "custom"]; // the only data-guide-kind values (spec section 2)
  var PRIVATE_AUTOCOMPLETE = ["current-password", "new-password", "one-time-code"];

  // English fallbacks; GET /walk sends the labels in the user's language.
  var labels = {
    step: "Step {n} of {m}", stop: "Stop", take_me: "Take me there", need: "I need a little more from you.",
    tell_me: "Tell me in the chat, then I will go on.", your_turn: "Your turn", next: "Next",
    planning: "Working out the next steps...", ended: "The walk has ended."
  };

  // state is the running walk, kept in sessionStorage so it survives page
  // loads in this tab: {id, rev, title, path, mode, steps, kinds, index,
  // done, page, expecting, there, mismatch}. See save().
  var state = null;
  var ready = false; // GET /walk answered
  var off = false; // the guide is switched off for this user
  var pending = null; // a walk announced before GET /walk answered
  var ui = null; // the overlay's elements while shown
  var stepOff = []; // removes the current step's listeners
  var timers = [];
  var reports = [];
  var planSeq = 0;
  var minimized = false;
  var leaving = false; // the page is unloading: no step or plan may start
  var warned = {};
  var uid = Math.random().toString(36).slice(2, 10); // for element ids

  // ---- small helpers ----

  function noop() {}

  function text(key, vars) {
    var s = labels[key] || key;
    for (var k in vars || {}) s = s.split("{" + k + "}").join(String(vars[k]));
    return s;
  }

  function norm(s) {
    return String(s || "").replace(/\s+/g, " ").replace(/^ | $/g, "");
  }

  function cut(s, n) {
    var chars = Array.from(s);
    return chars.length > n ? chars.slice(0, n).join("") : s;
  }

  function warnOnce(what, msg) {
    if (warned[what]) return;
    warned[what] = true;
    if (window.console && console.warn) console.warn("guide: " + msg);
  }

  function samePath(a, b) {
    var t = function (p) {
      return p.length > 1 ? p.replace(/\/+$/, "") : p;
    };
    return t(a || "") === t(b || "");
  }

  // guard wraps every entry point: an exception removes the overlay and
  // ends the walk as failed.
  function guard(fn) {
    return function () {
      try {
        return fn.apply(this, arguments);
      } catch (err) {
        fail();
      }
    };
  }

  function later(fn, ms) {
    var t = setTimeout(guard(function () {
      timers = timers.filter(function (x) {
        return x !== t;
      });
      fn();
    }), ms);
    timers.push(t);
  }

  function fail() {
    try {
      if (state) end("failed");
      else teardown();
    } catch (e) {
      /* nothing more to do */
    }
  }

  function inOwnUI(el) {
    return chat.contains(el) || (ui && ui.root.contains(el));
  }

  // ---- storage ----

  function save() {
    if (!state) return;
    try {
      sessionStorage.setItem(stateKey, JSON.stringify(state));
    } catch (e) {
      /* storage may be blocked: the walk lasts this page */
    }
  }

  function stored() {
    try {
      var s = JSON.parse(sessionStorage.getItem(stateKey) || "null");
      return s && typeof s.id === "string" ? s : null;
    } catch (e) {
      return null;
    }
  }

  function forget() {
    try {
      sessionStorage.removeItem(stateKey);
    } catch (e) {
      /* storage may be blocked */
    }
  }

  // ---- requests ----

  // The CSRF token, as widget.js finds it: the page's meta tag, else the
  // "XSRF-TOKEN" cookie pkg/middleware's CSRF sets.
  function csrfToken() {
    var meta = document.querySelector('meta[name="csrf-token"]');
    if (meta && meta.content) return meta.content;
    var prefix = "XSRF-TOKEN=";
    var parts = document.cookie ? document.cookie.split(";") : [];
    for (var i = 0; i < parts.length; i++) {
      var c = parts[i].replace(/^\s+/, "");
      if (c.indexOf(prefix) === 0) {
        try {
          return decodeURIComponent(c.slice(prefix.length));
        } catch (e) {
          return c.slice(prefix.length);
        }
      }
    }
    return "";
  }

  // call sends one request. keepalive lets a report or an end outlive a
  // page load the step itself starts.
  function call(method, path, body, keepalive) {
    var headers = { Accept: "application/json" };
    var token = csrfToken();
    if (token) headers["X-XSRF-TOKEN"] = token;
    var opts = { method: method, headers: headers, credentials: "same-origin" };
    if (body !== undefined) {
      headers["Content-Type"] = "application/json";
      opts.body = JSON.stringify(body);
    }
    if (keepalive) opts.keepalive = true;
    return fetch(endpoint + path, opts).then(function (res) {
      return res.text().then(function (raw) {
        var data = null;
        try {
          data = raw ? JSON.parse(raw) : null;
        } catch (e) {
          data = null;
        }
        return { status: res.status, ok: res.ok, data: data, retry: res.headers.get("Retry-After") };
      });
    });
  }

  // send is call with one retry after a 429, waiting Retry-After (at most
  // 10 s).
  function send(method, path, body, keepalive) {
    return call(method, path, body, keepalive).then(function (res) {
      if (res.status !== 429) return res;
      var secs = parseInt(res.retry, 10);
      if (!(secs >= 0)) secs = 1;
      // The wait is a walk timer: ending or resetting the walk cancels it,
      // and the request is then never repeated.
      return new Promise(function (resolve) {
        timers.push(setTimeout(resolve, Math.min(secs, 10) * 1000));
      }).then(function () {
        return call(method, path, body, keepalive);
      });
    });
  }

  function walkPath(id, suffix) {
    return "/walks/" + encodeURIComponent(id) + suffix;
  }

  // report queues an action: only fixed strings and a control key, never a
  // label, a value or page text.
  function report(kind, control, doVerb, by, detail) {
    reports.push({ kind: kind, control: control || "", do: doVerb || "", by: by, detail: detail || "" });
    flush();
  }

  function flush() {
    if (!state) {
      reports = [];
      return;
    }
    var id = state.id;
    while (reports.length) {
      var batch = reports.splice(0, MAX_REPORTS);
      send("POST", walkPath(id, "/actions"), { actions: batch }, true).then(
        guard(function (res) {
          if (res.status === 404) gone(id);
          else if (res.status === 429) endIf(id, "failed");
        }),
        noop
      );
    }
  }

  // ---- reading the page (spec section 2) ----

  function usable(el) {
    if (!el.isConnected || !el.getClientRects().length) return false;
    var cs = window.getComputedStyle(el);
    if (cs.visibility === "hidden" || cs.visibility === "collapse") return false;
    if (el.matches(":disabled") || el.getAttribute("aria-disabled") === "true") return false;
    return true;
  }

  function kindOf(el) {
    var override = el.getAttribute("data-guide-kind");
    if (override) {
      if (KIND_OVERRIDES.indexOf(override) >= 0) return override;
      warnOnce("kind", "ignored a data-guide-kind other than radio or custom");
    }
    var tag = el.tagName;
    if (tag === "TEXTAREA") return "textarea";
    if (tag === "SELECT") return "select";
    if (tag === "BUTTON") return "button";
    if (tag === "A" && el.hasAttribute("href")) return "link";
    if (tag !== "INPUT") return "custom";
    var t = (el.getAttribute("type") || "text").toLowerCase();
    if (t === "number" || t === "range") return "number";
    if (/^(date|datetime-local|month|week|time)$/.test(t)) return "date";
    if (t === "checkbox" || t === "radio") return "checkbox";
    if (/^(submit|button|reset|image)$/.test(t)) return "button";
    if (t === "file" || t === "color" || t === "hidden") return "custom";
    return "text";
  }

  // textOf is the text of el without what sits inside form controls or
  // editable regions (where a user's typing lives).
  function textOf(el) {
    var out = "";
    (function walk(node) {
      for (var n = node.firstChild; n; n = n.nextSibling) {
        if (n.nodeType === 3) out += n.nodeValue;
        else if (n.nodeType === 1 && !/^(INPUT|SELECT|TEXTAREA|BUTTON|SCRIPT|STYLE)$/.test(n.tagName) && !n.isContentEditable) walk(n);
      }
    })(el);
    return norm(out);
  }

  function labelOf(el, kind) {
    var own = el.getAttribute("data-guide-label");
    if (own) return norm(own);
    if (el.labels && el.labels.length) {
      var l = textOf(el.labels[0]);
      if (l) return l;
    }
    var aria = el.getAttribute("aria-label");
    if (aria) return norm(aria);
    var by = el.getAttribute("aria-labelledby");
    if (by) {
      var parts = by.split(/\s+/).map(function (id) {
        var t = document.getElementById(id);
        return t ? textOf(t) : "";
      });
      var joined = norm(parts.join(" "));
      if (joined) return joined;
    }
    if (el.tagName === "FIELDSET" && el.querySelector("legend")) return textOf(el.querySelector("legend"));
    // A button's or link's own text; never the text of an input, a custom
    // control or a wrapper, which can be what the user typed.
    if ((kind === "button" && el.tagName === "BUTTON") || (kind === "link" && el.tagName === "A")) return textOf(el);
    return el.title ? norm(el.title) : "";
  }

  function choicesOf(el, kind) {
    var out = [];
    if (kind === "select") {
      var sel = el.tagName === "SELECT" ? el : el.querySelector("select");
      if (!sel) return out;
      for (var i = 0; i < sel.options.length && out.length <= MAX_CHOICES; i++) {
        var o = sel.options[i];
        if (o.hidden || o.disabled) continue;
        var t = norm(o.text);
        if (t) out.push(cut(t, MAX_LABEL));
      }
      return out.length > MAX_CHOICES ? [] : out; // a control with more sends none
    }
    var radios = el.querySelectorAll('input[type="radio"]');
    for (var j = 0; j < radios.length && out.length <= MAX_CHOICES; j++) {
      var r = radios[j];
      if (!usable(r)) continue;
      var lt = (r.labels && r.labels.length ? textOf(r.labels[0]) : "") || norm(r.getAttribute("aria-label"));
      if (lt) out.push(cut(lt, MAX_LABEL));
    }
    return out.length > MAX_CHOICES ? [] : out;
  }

  function isPrivate(el) {
    if (el.hasAttribute("data-guide-private")) return true;
    var fields = [el].concat(Array.prototype.slice.call(el.querySelectorAll("input, select, textarea")));
    for (var i = 0; i < fields.length; i++) {
      var f = fields[i];
      var t = (f.getAttribute("type") || "").toLowerCase();
      if (f.tagName === "INPUT" && (t === "password" || t === "file")) return true;
      var tokens = (f.getAttribute("autocomplete") || "").toLowerCase().split(/\s+/);
      for (var j = 0; j < tokens.length; j++) {
        if (tokens[j].indexOf("cc-") === 0 || PRIVATE_AUTOCOMPLETE.indexOf(tokens[j]) >= 0) return true;
      }
    }
    return false;
  }

  function describe(el, key) {
    var kind = kindOf(el);
    var c = { key: key, kind: kind, label: cut(labelOf(el, kind), MAX_LABEL) };
    var priv = isPrivate(el);
    if (priv) c.private = true;
    if ((kind === "select" || kind === "radio") && !priv) {
      var choices = choicesOf(el, kind);
      if (choices.length) c.choices = choices;
    }
    if (isCommit(el)) c.commit = true;
    return c;
  }

  // isCommit reads the element, never the kind (which an override can
  // change): every button without data-guide-safe, every link with
  // data-guide-commit.
  function isCommit(el) {
    var t = (el.getAttribute("type") || "").toLowerCase();
    var button = el.tagName === "BUTTON" || (el.tagName === "INPUT" && /^(submit|button|reset|image)$/.test(t));
    if (button) return !el.hasAttribute("data-guide-safe");
    return el.tagName === "A" && el.hasAttribute("data-guide-commit");
  }

  // marked returns the usable marked elements by key, first one per key,
  // skipping keys the server would refuse.
  function marked() {
    var out = [];
    var seen = {};
    var nodes = document.querySelectorAll("[data-guide]");
    for (var i = 0; i < nodes.length && out.length < MAX_CONTROLS; i++) {
      var el = nodes[i];
      if (inOwnUI(el)) continue;
      var key = el.getAttribute("data-guide");
      if (!KEY_RE.test(key)) {
        warnOnce("key", "skipped a control whose data-guide key is not 1 to 64 of A-Z a-z 0-9 _ . : -");
        continue;
      }
      if (!usable(el)) continue;
      if (seen[key]) {
        warnOnce("dup", "skipped a second control with the key " + key);
        continue;
      }
      seen[key] = true;
      out.push({ key: key, el: el });
    }
    return out;
  }

  function findControl(key) {
    var list = marked();
    for (var i = 0; i < list.length; i++) if (list[i].key === key) return list[i].el;
    return null;
  }

  function statusText() {
    var el = document.querySelector("[data-guide-status]");
    if (!el || inOwnUI(el) || !usable(el)) return "";
    return cut(textOf(el), MAX_STATUS);
  }

  function readPage() {
    var controls = marked().map(function (m) {
      return describe(m.el, m.key);
    });
    return { path: location.pathname, controls: controls, status: statusText() };
  }

  // ---- the chat panel ----

  function minimize() {
    minimized = true;
    document.dispatchEvent(new CustomEvent("gl-support:minimize"));
  }

  function restore() {
    if (!minimized) return;
    minimized = false;
    document.dispatchEvent(new CustomEvent("gl-support:restore"));
  }

  // ---- the overlay ----

  function el(tag, cls, content) {
    var n = document.createElement(tag);
    if (cls) n.className = cls;
    if (content !== undefined) n.textContent = content;
    return n;
  }

  function blockPointer(e) {
    e.preventDefault();
    e.stopPropagation();
  }

  function build() {
    if (ui) return ui;
    var root = el("div", "gl-guide");
    var dims = [];
    for (var i = 0; i < 4; i++) {
      var d = el("div", "gl-guide-dim");
      d.hidden = true;
      d.addEventListener("mousedown", blockPointer, true);
      d.addEventListener("pointerdown", blockPointer, true);
      d.addEventListener("click", blockPointer, true);
      dims.push(d);
      root.appendChild(d);
    }
    var ring = el("div", "gl-guide-ring");
    ring.hidden = true;
    root.appendChild(ring);
    var bubble = el("div", "gl-guide-bubble");
    bubble.setAttribute("role", "dialog");
    bubble.setAttribute("aria-live", "polite");
    bubble.setAttribute("tabindex", "-1");
    bubble.setAttribute("dir", dir);
    bubble.setAttribute("lang", lang);
    bubble.addEventListener("keydown", guard(bubbleKeys));
    root.appendChild(bubble);
    document.body.appendChild(root);
    ui = { root: root, dims: dims, ring: ring, bubble: bubble, target: null, dimAll: false, tick: null };
    window.addEventListener("scroll", placeLater, true);
    window.addEventListener("resize", placeLater);
    ui.tick = setInterval(guard(place), 250);
    return ui;
  }

  function hide() {
    if (!ui) return;
    window.removeEventListener("scroll", placeLater, true);
    window.removeEventListener("resize", placeLater);
    clearInterval(ui.tick);
    if (ui.root.parentNode) ui.root.parentNode.removeChild(ui.root);
    ui = null;
  }

  var placing = false;
  function placeLater() {
    if (placing) return;
    placing = true;
    requestAnimationFrame(guard(function () {
      placing = false;
      place();
    }));
  }

  // show puts the bubble up: o.target is highlighted (the rest dimmed);
  // o.dimAll dims the whole page; o.free leaves the page's fields usable;
  // o.count, o.text, o.list and o.buttons ({text, cls, run}) fill the
  // bubble. Stop is always there.
  function show(o) {
    var u = build();
    u.target = o.target || null;
    u.dimAll = !!o.dimAll;
    u.free = !!o.free;
    var b = u.bubble;
    b.textContent = "";
    var heading = el("p", "gl-guide-count", o.count || state.title || "");
    heading.id = "gl-guide-heading-" + uid;
    b.setAttribute("aria-labelledby", heading.id);
    b.appendChild(heading);
    if (o.text) b.appendChild(el("p", "gl-guide-text", o.text));
    if (o.list && o.list.length) {
      var ul = el("ul", "gl-guide-list");
      o.list.forEach(function (item) {
        ul.appendChild(el("li", "", item));
      });
      b.appendChild(ul);
    }
    if (o.after) b.appendChild(el("p", "gl-guide-text", o.after));
    var actions = el("div", "gl-guide-actions");
    (o.buttons || []).forEach(function (btn) {
      actions.appendChild(button("gl-guide-btn gl-guide-btn-main " + btn.cls, btn.text, btn.run));
    });
    actions.appendChild(button("gl-guide-btn gl-guide-stop", text("stop"), function () {
      end("stopped");
    }));
    b.appendChild(actions);
    if (u.target) u.target.scrollIntoView({ block: "center", inline: "nearest" });
    place();
    // After the event that started this step has settled: the bubble takes
    // focus unless the user is already in the highlighted control.
    later(function () {
      if (!ui || ui.bubble !== b) return;
      var a = document.activeElement;
      if (!(ui.target && a && ui.target.contains(a))) b.focus();
    }, 0);
  }

  // button is the one place a bubble button is made. It acts only on a
  // trusted click (a person's mouse or keyboard), never on a page script's
  // el.click() or dispatched event.
  function button(cls, label, run) {
    var n = el("button", cls, label);
    n.type = "button";
    n.addEventListener("click", guard(function (e) {
      if (!e.isTrusted) return;
      run(e);
    }));
    return n;
  }

  function box(n, top, left, width, height) {
    n.hidden = width <= 0 || height <= 0;
    n.style.top = top + "px";
    n.style.left = left + "px";
    n.style.width = Math.max(0, width) + "px";
    n.style.height = Math.max(0, height) + "px";
  }

  function place() {
    if (!ui) return;
    var vw = document.documentElement.clientWidth;
    var vh = window.innerHeight;
    var r = ui.target && ui.target.isConnected ? ui.target.getBoundingClientRect() : null;
    var d = ui.dims;
    if (r) {
      var pad = 4;
      var top = Math.max(0, Math.min(vh, r.top - pad));
      var bottom = Math.max(top, Math.min(vh, r.bottom + pad));
      var left = Math.max(0, Math.min(vw, r.left - pad));
      var right = Math.max(left, Math.min(vw, r.right + pad));
      box(d[0], 0, 0, vw, top);
      box(d[1], bottom, 0, vw, vh - bottom);
      box(d[2], top, 0, left, bottom - top);
      box(d[3], top, right, vw - right, bottom - top);
      box(ui.ring, r.top - pad, r.left - pad, r.width + 2 * pad, r.height + 2 * pad);
    } else {
      box(d[0], 0, 0, ui.dimAll ? vw : 0, ui.dimAll ? vh : 0);
      for (var i = 1; i < 4; i++) d[i].hidden = true;
      ui.ring.hidden = true;
    }
    var b = ui.bubble;
    var bw = b.offsetWidth;
    var bh = b.offsetHeight;
    var gap = 12;
    var margin = 8;
    var x;
    var y;
    if (r) {
      y = r.bottom + gap;
      if (y + bh > vh - margin) y = r.top - gap - bh;
      if (y < margin) y = vh - bh - margin;
      x = dir === "rtl" ? r.right - bw : r.left;
    } else {
      x = (vw - bw) / 2;
      y = vh - bh - 3 * margin;
    }
    x = Math.max(margin, Math.min(x, vw - bw - margin));
    y = Math.max(margin, Math.min(y, vh - bh - margin));
    b.style.left = Math.round(x) + "px";
    b.style.top = Math.round(y) + "px";
  }

  function focusables(container) {
    return Array.prototype.filter.call(container.querySelectorAll("button, a[href], input, select, textarea, [tabindex]"), function (n) {
      return !n.disabled && n.tabIndex >= 0 && n.getClientRects().length;
    });
  }

  // Tab from the bubble's last button (or Shift+Tab from its first) goes to
  // the highlighted control, so it stays reachable by keyboard.
  function bubbleKeys(e) {
    if (e.key !== "Tab" || !ui || !ui.target) return;
    var list = focusables(ui.bubble);
    var first = list[0];
    var last = list[list.length - 1];
    var a = document.activeElement;
    if ((!e.shiftKey && a === last) || (e.shiftKey && (a === first || a === ui.bubble))) {
      var into = focusables(ui.target)[0] || (ui.target.tabIndex >= 0 ? ui.target : null);
      if (into) {
        e.preventDefault();
        into.focus();
      }
    }
  }

  // Only the highlighted control (if any), the bubble and the chat take
  // focus while the overlay is up; a paused walk leaves the page free.
  function guardFocus(e) {
    if (!ui || ui.free) return;
    var t = e.target;
    if (!t || t === window || t === document || ui.root.contains(t) || chat.contains(t)) return;
    if (ui.target && ui.target.contains(t)) return;
    ui.bubble.focus();
  }

  function onKey(e) {
    if (state && ui && e.key === "Escape" && e.isTrusted && !chat.contains(e.target)) {
      e.preventDefault();
      e.stopPropagation();
      end("stopped");
    }
  }

  // A form sent during a walk loads a page the walk expects, unless the
  // page's own script cancels the submit.
  function onSubmit(e) {
    if (!state || state.there || !e.target || chat.contains(e.target)) return;
    // Only an expectation set here is taken back when the page's script
    // cancels the submit: one a press set stays until afterPress decides
    // (the script may still load the next page itself).
    var ownExpectation = !state.expecting;
    state.expecting = true;
    save();
    flush();
    later(function () {
      if (ownExpectation && state && e.defaultPrevented && !leaving) {
        state.expecting = false;
        save();
      }
    }, 0);
  }

  // A page load starts: nothing new may start on this page. If the page is
  // still here much later, the load was cancelled (a download, a 204).
  var leaveTimer = null;
  function onLeave() {
    leaving = true;
    clearTimeout(leaveTimer); // one give-up timer, counted from the latest load
    leaveTimer = setTimeout(function () {
      leaving = false;
    }, LEAVE_GIVE_UP);
    timers.push(leaveTimer); // ending the walk clears it
  }

  // A page restored from the back/forward cache still holds the overlay
  // and the walk as they were when it was left: drop them and take the
  // walk up again as on a fresh load.
  function onShow(e) {
    if (!e.persisted) return;
    leaving = false;
    drop();
    minimized = false;
    ready = false;
    pending = null;
    startup();
  }

  // ---- ending ----

  function clearStep() {
    stepOff.forEach(function (fn) {
      fn();
    });
    stepOff = [];
  }

  // reset removes the overlay and forgets the walk, without telling the
  // server; teardown also gives the chat panel back.
  function drop() {
    clearStep();
    timers.forEach(clearTimeout);
    timers = [];
    hide();
    state = null;
    reports = [];
    planSeq++;
  }

  function reset() {
    drop();
    forget();
  }

  function teardown() {
    reset();
    restore();
  }

  // gone: the walk ended elsewhere (404). Quietly.
  function gone(id) {
    if (state && state.id === id) teardown();
  }

  function end(name) {
    if (!state) return;
    var id = state.id;
    flush();
    teardown();
    send("POST", walkPath(id, "/end"), { state: name }, true).catch(noop);
  }

  function endIf(id, name) {
    if (state && state.id === id) end(name);
  }

  // ---- the walk (spec section 3, items 4 to 7) ----

  function startup() {
    var ticket = "";
    try {
      ticket = sessionStorage.getItem(ticketKey) || "";
    } catch (e) {
      ticket = "";
    }
    var q = "?lang=" + encodeURIComponent(lang) + (ticket ? "&ticket=" + encodeURIComponent(ticket) : "");
    call("GET", "/walk" + q).then(
      guard(function (res) {
        ready = true;
        var data = res.ok && res.data ? res.data : null;
        if (data && data["switch"] === "off") {
          off = true;
          return;
        }
        if (data && data.labels) {
          for (var k in data.labels) labels[k] = data.labels[k];
        }
        if (pending) {
          var p = pending;
          pending = null;
          return onWalk(p);
        }
        if (!data) return;
        var w = data.walk;
        if (!w || (w.state !== "active" && w.state !== "paused")) {
          forget(); // the server's answer wins
          return;
        }
        arrive(w);
      }),
      function () {
        ready = true;
      }
    );
  }

  // onWalk handles a walk the chat announces: a new walk starts; a known
  // walk whose rev changed (continue_walk) plans again.
  function onWalk(w) {
    if (off || !w || typeof w.id !== "string" || !w.id) return;
    if (!ready) {
      pending = w;
      return;
    }
    if (w.state && w.state !== "active" && w.state !== "paused") return;
    if (state && state.id === w.id) {
      if (state.rev === w.rev) return;
      state.rev = w.rev;
      state.mode = w.mode || state.mode;
      save();
      if (w.state === "paused") return showNeed(w.need);
      return replan();
    }
    begin(w);
  }

  // arrive takes up the server's walk on a page load.
  function arrive(w) {
    var s = stored();
    if (!s || s.id !== w.id) return begin(w);
    state = s;
    state.title = w.title || state.title;
    state.path = w.path || state.path;
    state.mode = w.mode || state.mode;
    minimize();
    if (w.state === "paused") {
      state.rev = w.rev;
      save();
      return showNeed(w.need);
    }
    if (state.rev !== w.rev) {
      state.rev = w.rev;
      save();
      return replan();
    }
    if (state.expecting) return plan(); // the page load a step started
    if (state.there && samePath(location.pathname, state.path)) return plan(); // got there another way
    if (samePath(location.pathname, state.page)) return state.there ? getThere() : plan(); // a reload
    end("left"); // a page load the walk did not cause
  }

  // replan follows a new rev: still getting there, the walk keeps leading
  // to the screen; on it (or past it), it plans.
  function replan() {
    if (state.there && !samePath(location.pathname, state.path)) return getThere();
    plan();
  }

  function begin(w) {
    reset();
    leaving = false; // a walk starts on a live page; reset cleared any give-up timer
    state = {
      id: w.id, rev: w.rev, title: w.title || "", path: w.path || "", mode: w.mode || "guide",
      steps: [], kinds: {}, index: 0, done: [], page: location.pathname, expecting: false, there: false, mismatch: ""
    };
    save();
    minimize();
    if (w.state === "paused") return showNeed(w.need);
    if (samePath(location.pathname, state.path)) return plan();
    getThere();
  }

  function linkTo(path) {
    var best = null;
    var links = document.querySelectorAll("a[href]");
    for (var i = 0; i < links.length; i++) {
      var a = links[i];
      if (inOwnUI(a) || !usable(a)) continue;
      var u;
      try {
        u = new URL(a.href, location.href);
      } catch (e) {
        continue;
      }
      if (u.origin !== location.origin || !samePath(u.pathname, path)) continue;
      var key = a.getAttribute("data-guide");
      if (key && KEY_RE.test(key)) return a;
      if (!best) best = a;
    }
    return best;
  }

  // getThere leads to the walk's screen: a link to it is highlighted, or
  // the bubble offers "Take me there".
  function getThere() {
    clearStep();
    state.there = true;
    state.page = location.pathname;
    save();
    var link = linkTo(state.path);
    if (!link) {
      return show({
        count: state.title, dimAll: true,
        buttons: [{ text: text("take_me"), cls: "gl-guide-take", run: function () {
          state.expecting = true;
          save();
          location.assign(state.path);
        } }]
      });
    }
    show({ target: link, count: state.title, text: text("your_turn") });
    var key = link.getAttribute("data-guide");
    listen(document, "click", function (e) {
      if (!e.isTrusted || !link.contains(e.target)) return;
      state.expecting = true;
      if (key && KEY_RE.test(key) && state.done.indexOf(key) < 0) state.done.push(key);
      save();
      if (key && KEY_RE.test(key)) report("step", key, "press", "user", "done");
      // A click that loads no page (a script's link) leaves nothing pending.
      later(function check() {
        if (leaving) return later(check, 500);
        state.expecting = false;
        save();
      }, PRESS_SETTLE);
    }, true);
  }

  function showNeed(need) {
    clearStep();
    show({ count: text("need"), list: (need || []).map(String), after: text("tell_me"), free: true });
    restore();
  }

  function plan() {
    clearStep();
    var seq = ++planSeq;
    var id = state.id;
    state.there = false;
    if (!samePath(state.page, location.pathname)) state.mismatch = "";
    state.page = location.pathname;
    state.expecting = false; // no page load happened since: a later one is not the walk's
    save();
    show({ count: state.title, text: text("planning"), dimAll: true });
    var page = readPage();
    var kinds = {};
    page.controls.forEach(function (c) {
      kinds[c.key] = c.kind;
    });
    var body = { path: page.path, controls: page.controls, done: state.done.slice(), status: page.status };
    send("POST", walkPath(id, "/plan"), body).then(
      guard(function (res) {
        if (!state || seq !== planSeq) return; // ended or planned again meanwhile
        if (res.status === 404 || res.status === 503) return teardown();
        var p = res.data;
        if (!res.ok || !p) return end("failed");
        switch (p.result) {
          case "steps":
            state.steps = p.steps || [];
            state.kinds = kinds;
            state.index = 0;
            save();
            return runNext();
          case "done":
          case "stuck":
            return teardown(); // the server ended the walk and told the chat
          case "need": // do mode only: the labels of the controls named, read here
            return showNeed(page.controls.filter(function (c) {
              return (p.need || []).indexOf(c.key) >= 0;
            }).map(function (c) {
              return c.label || c.key;
            }));
        }
        end("failed");
      }),
      guard(function () {
        if (state && seq === planSeq) end("failed");
      })
    );
  }

  // runNext shows the next step, or plans again when the plan is used up.
  // It runs only with no page load pending, so a later load is not the
  // walk's: expecting is cleared.
  function runNext() {
    clearStep();
    state.expecting = false;
    save();
    if (state.index >= state.steps.length) return plan();
    var step = state.steps[state.index];
    checkControl(step, function (target) {
      perform(step, target);
    });
  }

  // afterPress waits to see whether a press loads a page. While the page
  // unloads nothing starts (the new page plans); if it stays, the walk goes
  // on: the next step after a beat, or a fresh plan after PRESS_SETTLE.
  function afterPress() {
    var wait = state.index < state.steps.length ? STEP_SETTLE : PRESS_SETTLE;
    later(function check() {
      if (leaving) return later(check, 500);
      runNext();
    }, wait);
  }

  // checkControl finds the step's control, visible, enabled and of the
  // kind planned, waiting up to 3 s for it.
  function checkControl(step, ok) {
    var until = Date.now() + MISMATCH_WAIT;
    var waiting = false;
    (function attempt() {
      var target = findControl(step.control);
      if (target && kindOf(target) === state.kinds[step.control]) return ok(target);
      if (Date.now() < until) {
        if (!waiting) {
          waiting = true;
          show({ count: state.title, text: text("planning") });
        }
        return later(attempt, 100);
      }
      mismatch(step, target ? "changed" : "missing");
    })();
  }

  // A second mismatch on the same page ends the walk; the first asks for a
  // fresh plan.
  function mismatch(step, detail) {
    report("mismatch", step.control, step.do, "user", detail);
    if (samePath(state.mismatch, location.pathname)) return end("mismatch");
    state.mismatch = location.pathname;
    save();
    plan();
  }

  // perform is the one place a step is carried out. Each mode has a
  // performer, which calls finish(by, outcome) once: outcome.detail is
  // "done" or "skipped", and outcome.keep adds the control to the done keys.
  var performers = { guide: guideStep };
  function perform(step, target) {
    var run = performers[state.mode] || guideStep;
    run(step, target, function (by, outcome) {
      stepDone(step, by, outcome || { detail: "done", keep: true });
    });
  }

  function listen(target, type, fn, capture) {
    var g = guard(fn);
    target.addEventListener(type, g, !!capture);
    stepOff.push(function () {
      target.removeEventListener(type, g, !!capture);
    });
  }

  // guideStep highlights the control and waits for the user to do the step:
  // a press when the control is clicked; a fill (custom controls too) when
  // the control was changed and focus leaves it, or Enter is pressed in a
  // single-line field; a choose or a check on change. Next moves on without
  // a change, reported as skipped.
  function guideStep(step, target, finish) {
    var finished = false;
    var changed = false;
    var done = function (outcome) {
      if (finished) return;
      finished = true;
      finish("user", outcome);
    };
    var buttons = [];
    if (step.do !== "press") {
      buttons.push({ text: text("next"), cls: "gl-guide-next", run: function () {
        done({ detail: "skipped", keep: changed });
      } });
    }
    show({
      target: target,
      count: text("step", { n: state.index + 1, m: state.steps.length }),
      text: step.say,
      buttons: buttons
    });
    var complete = { detail: "done", keep: true };
    if (step.do === "press") {
      listen(document, "click", function (e) {
        if (e.isTrusted && target.contains(e.target)) done(complete);
      }, true);
    } else if (step.do === "fill") {
      var touch = function (e) {
        if (e.isTrusted) changed = true;
      };
      listen(target, "input", touch);
      listen(target, "change", touch);
      listen(target, "focusout", function (e) {
        if (changed && !(e.relatedTarget && target.contains(e.relatedTarget))) done(complete);
      });
      listen(target, "keydown", function (e) {
        var t = e.target;
        if (e.isTrusted && e.key === "Enter" && changed && t.tagName === "INPUT" && !t.isContentEditable) done(complete);
      });
    } else {
      listen(target, "change", function (e) {
        if (e.isTrusted) {
          changed = true;
          done(complete);
        }
      });
    }
  }

  function stepDone(step, by, outcome) {
    clearStep();
    if (outcome.keep && state.done.indexOf(step.control) < 0) state.done.push(step.control);
    state.index++;
    report("step", step.control, step.do, by, outcome.detail);
    if (step.do === "press") {
      // A press may load a page: until that is known, a page load is the walk's.
      state.expecting = true;
      save();
      return afterPress();
    }
    save();
    runNext();
  }

  // ---- wiring ----

  document.addEventListener("gl-support:walk", guard(function (e) {
    onWalk(e.detail);
  }));
  document.addEventListener("keydown", guard(onKey), true);
  document.addEventListener("focusin", guard(guardFocus), true);
  document.addEventListener("submit", guard(onSubmit), true);
  window.addEventListener("beforeunload", onLeave);
  window.addEventListener("pagehide", onLeave);
  window.addEventListener("pageshow", guard(onShow));
  guard(startup)();
})();
