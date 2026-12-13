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
                        picks a performer by mode: guideStep for "guide",
                        doStep for "do")
   - do-it mode:        doStep, act, write, confirmPress, filledPairs,
                        handOver, takeOver/onTouch, doItForMe, postMode
   - the overlay:       show, place, hide
   - the server:        call, send, report, flush

   Safety: a control's value is never sent or stored; the one place a value
   is read is filledPairs, for the "Press it" bubble only. Labels and say
   lines are inserted with textContent only; no eval, no inline handlers.
   In do mode the overlay decides from the element, at the moment it acts,
   whether a control is a commit, private or custom; never from the plan.
   Only a trusted click on "Press it" lets it press a commit. */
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
  var DO_BEAT = 350; // ms the overlay shows a do-it step before it acts
  var KEY_RE = /^[A-Za-z0-9_.:-]{1,64}$/;
  var KIND_OVERRIDES = ["radio", "custom"]; // the only data-guide-kind values (spec section 2)
  var PRIVATE_AUTOCOMPLETE = ["current-password", "new-password", "one-time-code"];

  // English fallbacks; GET /walk sends the labels in the user's language.
  var labels = {
    step: "Step {n} of {m}", stop: "Stop", take_me: "Take me there", need: "I need a little more from you.",
    tell_me: "Tell me in the chat, then I will go on.", your_turn: "Your turn", next: "Next",
    planning: "Working out the next steps...", ended: "The walk has ended.", do_it: "Do it for me",
    press_it: "Press it", myself: "I will do it myself", about_to_press: "About to press: {label}", close: "Close"
  };

  // state is the running walk, kept in sessionStorage so it survives page
  // loads in this tab: {id, rev, title, path, mode, server, local, steps,
  // kinds, userOnly, index, done, page, expecting, there, mismatch}. See
  // save(). server is the last mode the server gave this tab for the walk.
  // local "guide" means this tab runs the walk as guide whatever the
  // server's mode, until the user presses "Do it for me" here or a chat
  // turn switches the server from guide to do (see onWalk). In do mode
  // the steps hold the values the user gave in the chat (the plan's step
  // values); nothing read from the page is ever stored.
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
  var sw = "guide"; // the switch GET /walk gave: "all" offers "Do it for me"
  var doing = null; // the do-it step the overlay is about to act on: {step, target, finish}
  var userTurn = false; // a do-it step was handed to the user
  var switching = false; // a "Do it for me" request is on its way
  var touched = false; // the user touched the page while that request was on its way
  var planEls = {}; // key -> the element reported in the request of the current plan
  var filled = []; // keys the overlay filled on this page, for the "Press it" list
  var showSeq = 0;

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
    return t;
  }

  // fail ends the walk as failed. Whatever throws on the way, the overlay
  // is gone afterwards: the page is never left dimmed.
  function fail() {
    try {
      if (state) end("failed");
    } catch (e) {
      /* the teardown below still runs */
    } finally {
      try {
        teardown();
      } catch (e2) {
        /* nothing more to do */
      }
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
    var list = reports;
    reports = [];
    post(state.id, list);
  }

  // post sends the queued reports of walk id, 50 to a request.
  function post(id, list) {
    while (list.length) {
      var batch = list.splice(0, MAX_REPORTS);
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

  // isPrivate: the control, a wrapper around it or a field inside it says
  // so (spec section 2).
  function isPrivate(el) {
    if (el.closest("[data-guide-private]") || el.querySelector("[data-guide-private]")) return true;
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
  // data-guide-commit. A <button> in a form that submits it without saying
  // so (no type="submit" of its own: the type is missing or not valid) is
  // a commit even when marked safe.
  function isCommit(el) {
    var t = (el.getAttribute("type") || "").toLowerCase();
    var button = el.tagName === "BUTTON" || (el.tagName === "INPUT" && /^(submit|button|reset|image)$/.test(t));
    if (!button) return el.tagName === "A" && el.hasAttribute("data-guide-commit");
    if (!el.hasAttribute("data-guide-safe")) return true;
    if (el.tagName === "BUTTON" && t !== "submit" && el.type === "submit" && el.form) {
      warnOnce("implicit", "a data-guide-safe button in a form has no type=\"button\": it submits the form, so it is a commit");
      return true;
    }
    return false;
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

  function readPage(list) {
    var controls = (list || marked()).map(function (m) {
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
  // bubble. Stop is always there, or Close (o.close) once the walk has
  // ended. o.noFocus leaves focus off the bubble
  // (a do-it step: a key the user presses then lands on the page).
  function show(o) {
    var u = build();
    var seq = ++showSeq;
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
    if (o.close) {
      actions.appendChild(button("gl-guide-btn gl-guide-close", text("close"), teardown));
    } else {
      actions.appendChild(button("gl-guide-btn gl-guide-stop", text("stop"), function () {
        end("stopped");
      }));
    }
    b.appendChild(actions);
    if (u.target) u.target.scrollIntoView({ block: "center", inline: "nearest" });
    place();
    if (o.noFocus) {
      if (b.contains(document.activeElement)) document.activeElement.blur();
      return;
    }
    // After the event that started this step has settled: the bubble takes
    // focus unless the user is already in the highlighted control.
    later(function () {
      if (!ui || ui.bubble !== b || seq !== showSeq) return;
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
    } else if (ui.free) {
      // The walk waits on the chat: the bubble goes to the top, away from
      // the chat's side, so it never covers the chat's input.
      var c = chat.getBoundingClientRect();
      x = c.width && c.left + c.width / 2 > vw / 2 ? margin : vw - bw - margin;
      y = margin;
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
    if (ui && e.key === "Escape" && e.isTrusted && !chat.contains(e.target)) {
      e.preventDefault();
      e.stopPropagation();
      if (state) end("stopped");
      else teardown(); // the closing bubble of an ended walk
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
    doing = null; // a do-it beat still pending finds itself cancelled
    userTurn = false;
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
    filled = []; // nothing of one walk is shown in the next
    planEls = {};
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

  // end tears the overlay down first, then tells the server: a request
  // that throws cannot leave the page dimmed.
  function end(name) {
    if (!state) return;
    var id = state.id;
    var list = reports;
    reports = [];
    teardown();
    try {
      post(id, list);
    } finally {
      send("POST", walkPath(id, "/end"), { state: name }, true).catch(noop);
    }
  }

  // closing shows the stuck plan's say line in a last bubble after the walk
  // has ended here (the server ended it and told the chat). Nothing is
  // dimmed and the page is free; Close, or Esc, removes the bubble.
  function closing(say) {
    var title = state ? state.title : "";
    reset();
    say = cut(norm(say), 200);
    if (!say) return restore();
    show({ count: title || text("ended"), text: say, free: true, close: true });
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
        if (data && (data["switch"] === "all" || data["switch"] === "guide")) sw = data["switch"];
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
      // A chat turn that switched the server from guide to do is the
      // user's own request for do-it: it lifts this tab's guide override.
      // A server do this tab already saw (a new tab, a takeover whose
      // POST failed) keeps it.
      if (state.local === "guide" && state.server === "guide" && w.mode === "do" && w.rev > state.rev) state.local = "";
      state.rev = w.rev;
      if (w.mode) state.server = w.mode;
      state.mode = modeOf(w.mode || state.mode, state.local);
      save();
      if (w.state === "paused") return showNeed(w.need);
      minimize(); // the chat had the walk's need; the page has it again
      return replan();
    }
    begin(w);
  }

  // arrive takes up the server's walk on a page load.
  function arrive(w) {
    var s = stored();
    if (!s || s.id !== w.id) return begin(w, true);
    state = s;
    state.title = w.title || state.title;
    state.path = w.path || state.path;
    if (w.mode) state.server = w.mode;
    state.mode = modeOf(w.mode || state.mode, state.local);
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

  // begin starts a walk in this tab. adopted: the tab takes up a walk it
  // holds no state for (a new tab); a do walk then runs as guide here
  // until the user asks for do-it in this tab.
  function begin(w, adopted) {
    reset();
    leaving = false; // a walk starts on a live page; reset cleared any give-up timer
    var local = adopted && w.mode === "do" ? "guide" : "";
    state = {
      id: w.id, rev: w.rev, title: w.title || "", path: w.path || "", mode: modeOf(w.mode, local), server: w.mode || "", local: local,
      steps: [], kinds: {}, userOnly: [], index: 0, done: [], page: location.pathname, expecting: false, there: false, mismatch: ""
    };
    save();
    minimize();
    if (w.state === "paused") return showNeed(w.need);
    if (samePath(location.pathname, state.path)) return plan();
    getThere();
  }

  // modeOf is the mode the overlay runs a walk in: "do" only when the
  // server says so, the switch allows it here too, and this tab has no
  // local guide override.
  function modeOf(m, local) {
    return m === "do" && sw === "all" && local !== "guide" ? "do" : "guide";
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
    if (!samePath(state.page, location.pathname)) {
      state.mismatch = "";
      filled = [];
    }
    state.page = location.pathname;
    state.expecting = false; // no page load happened since: a later one is not the walk's
    save();
    show({ count: state.title, text: text("planning"), dimAll: true });
    var list = marked();
    var page = readPage(list);
    var kinds = {};
    var els = {};
    var userOnly = [];
    page.controls.forEach(function (c) {
      kinds[c.key] = c.kind;
      if (c.private || c.kind === "custom") userOnly.push(c.key);
    });
    list.forEach(function (m) {
      els[m.key] = m.el;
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
            // A value for a control reported private or custom is dropped
            // (the server refuses one; this is belt and braces).
            state.steps = (p.steps || []).map(function (st) {
              if (userOnly.indexOf(st.control) >= 0) st.value = "";
              return st;
            });
            state.kinds = kinds;
            state.userOnly = userOnly;
            planEls = els;
            state.index = 0;
            save();
            return runNext();
          case "done":
            return teardown(); // the server ended the walk and told the chat
          case "stuck": // the server ended the walk and told the chat; the say line is shown here too
            return closing(String(p.say || ""));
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
  // kind planned, waiting up to 3 s for it. In do mode it must also be the
  // very element the plan was made for, not a new one with its key.
  function checkControl(step, ok) {
    var until = Date.now() + MISMATCH_WAIT;
    var waiting = false;
    (function attempt() {
      var target = findControl(step.control);
      if (target && sameControl(step, target)) return ok(target);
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
  function sameControl(step, target) {
    if (kindOf(target) !== state.kinds[step.control]) return false;
    return state.mode !== "do" || planEls[step.control] === target;
  }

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
  var performers = { guide: guideStep, "do": doStep };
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
    if (state.mode === "guide" && sw === "all") {
      buttons.push({ text: text("do_it"), cls: "gl-guide-doit", run: doItForMe });
    }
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
    report(outcome.kind || "step", step.control, step.do, by, outcome.detail);
    if (step.do === "press") {
      // A press may load a page: until that is known, a page load is the walk's.
      state.expecting = true;
      save();
      return afterPress();
    }
    save();
    runNext();
  }

  // ---- do-it mode (spec section 4, "Do-it" and "Switching mode") ----

  function stepCount() {
    return text("step", { n: state.index + 1, m: state.steps.length });
  }

  function isButtonEl(el) {
    var t = (el.getAttribute("type") || "").toLowerCase();
    return el.tagName === "BUTTON" || (el.tagName === "INPUT" && /^(submit|button|reset|image)$/.test(t));
  }

  function isLink(el) {
    return el.tagName === "A" && el.hasAttribute("href");
  }

  // followable: a link the overlay may follow itself, read from the element
  // now: same origin, http(s), opening in this tab, not a download.
  function followable(a) {
    var u;
    try {
      u = new URL(a.href); // resolved by the browser: honours <base href>
    } catch (e) {
      return false;
    }
    var target = (a.getAttribute("target") || "").toLowerCase();
    return (u.protocol === "http:" || u.protocol === "https:") && u.origin === location.origin &&
      (target === "" || target === "_self") && !a.hasAttribute("download");
  }

  // userOnly: the step is left to the user, whatever the plan says. Decided
  // from the element now: a private or custom control; a fill or choose
  // with no value (the overlay never invents one); a press on anything but
  // a button or a link the overlay may follow.
  function userOnly(step, target) {
    if (isPrivate(target) || kindOf(target) === "custom") return true;
    if (step.do === "fill" || step.do === "choose") return !step.value;
    if (step.do === "press") return !(isButtonEl(target) || (isLink(target) && followable(target)));
    return false;
  }

  // recheck re-reads the page just before the overlay acts: "" when the
  // step's control is still the element planned, visible, enabled and of
  // the kind planned.
  function recheck(step, target) {
    var now = findControl(step.control);
    if (!now) return "missing";
    return now === target && sameControl(step, now) ? "" : "changed";
  }

  // doStep is the do-mode performer. It never presses a commit itself.
  function doStep(step, target, finish) {
    if (userOnly(step, target)) return handOver(step, target, finish);
    if (step.do === "press" && isCommit(target)) return confirmPress(step, target, finish);
    act(step, target, finish);
  }

  // handOver turns the step into a guiding step; do-it goes on after the
  // user has done it. A value the plan gave is dropped, never shown.
  function handOver(step, target, finish) {
    if (step.value) {
      step.value = "";
      save();
    }
    guideStep(step, target, finish);
    userTurn = true;
  }

  // act highlights the control, waits a beat, re-reads the page and does
  // the step. The user touching the page in the meantime (takeOver) or the
  // walk moving on cancels it: doing is no longer this step.
  function act(step, target, finish) {
    show({ target: target, count: stepCount(), text: step.say, noFocus: true });
    var d = { step: step, target: target, finish: finish };
    doing = d;
    later(function () {
      if (doing !== d || !state || state.mode !== "do") return;
      doing = null;
      if (recheck(step, target)) return runNext(); // waits for the control; a mismatch otherwise
      if (userOnly(step, target)) return handOver(step, target, finish);
      if (step.do === "press") {
        if (isCommit(target)) return confirmPress(step, target, finish);
        finish("ai"); // first: a press may start a page load (stepDone sets expecting)
        target.click();
        return;
      }
      var why = write(step, target);
      if (why === "refused") report("step", step.control, step.do, "ai", "refused");
      if (why) return handOver(step, target, finish);
      if (filled.indexOf(step.control) < 0) filled.push(step.control);
      finish("ai");
    }, DO_BEAT);
  }

  // setNative sets a property through the element's own prototype setter,
  // so script-driven pages see the change as a person's.
  function setNative(el, prop, value) {
    var proto = Object.getPrototypeOf(el);
    var desc = null;
    while (proto && !(desc = Object.getOwnPropertyDescriptor(proto, prop))) proto = Object.getPrototypeOf(proto);
    if (desc && desc.set) desc.set.call(el, value);
    else el[prop] = value;
  }

  function fire(el) {
    el.dispatchEvent(new Event("input", { bubbles: true }));
    el.dispatchEvent(new Event("change", { bubbles: true }));
  }

  function radioLabel(r) {
    return cut((r.labels && r.labels.length ? textOf(r.labels[0]) : "") || norm(r.getAttribute("aria-label")), MAX_LABEL);
  }

  // VERB_KINDS: the kinds of live element each verb may be written to,
  // whatever the plan says.
  var VERB_KINDS = {
    fill: ["text", "number", "date", "textarea"], choose: ["select", "radio"],
    check: ["checkbox"], uncheck: ["checkbox"]
  };

  // write does a fill, choose, check or uncheck on the marked control
  // itself (or, for a radio group, one radio inside it), with the plan's
  // value only. It answers "" when done; "user" when it cannot (nothing was
  // written); "refused" when the browser did not take the value (it is put
  // back as it was, without events).
  function write(step, target) {
    var kind = kindOf(target);
    var tag = target.tagName;
    if ((VERB_KINDS[step.do] || []).indexOf(kind) < 0) return "user";
    if (step.do === "fill") {
      if (!(tag === "INPUT" || tag === "TEXTAREA") || target.readOnly) return "user";
      var max = target.maxLength;
      if (max >= 0 && step.value.length > max) return "refused"; // never cut a value (maxlength counts UTF-16 units)
      var old = target.value;
      setNative(target, "value", step.value);
      if (target.value !== step.value) {
        setNative(target, "value", old);
        return "refused"; // a number or date the browser did not take
      }
      fire(target);
      return "";
    }
    if (step.do === "choose" && kind === "select") {
      if (tag !== "SELECT") return "user";
      var hit = -1;
      for (var i = 0; i < target.options.length; i++) {
        var o = target.options[i];
        if (!o.hidden && !o.disabled && cut(norm(o.text), MAX_LABEL) === step.value) {
          if (hit >= 0) return "user"; // two options read the same: the user picks
          hit = i;
        }
      }
      if (hit < 0) return "user";
      setNative(target, "selectedIndex", hit);
      if (target.selectedIndex !== hit) return "refused";
      fire(target);
      return "";
    }
    if (step.do === "choose") { // a radio group
      var radios = target.querySelectorAll('input[type="radio"]');
      var match = null;
      for (var j = 0; j < radios.length; j++) {
        if (usable(radios[j]) && radioLabel(radios[j]) === step.value) {
          if (match) return "user";
          match = radios[j];
        }
      }
      if (!match) return "user";
      if (!match.checked) {
        setNative(match, "checked", true);
        if (!match.checked) return "refused";
        fire(match);
      }
      return "";
    }
    if (tag !== "INPUT" || !/^(checkbox|radio)$/.test((target.type || "").toLowerCase())) return "user";
    var want = step.do === "check";
    if (target.checked !== want) {
      setNative(target, "checked", want);
      if (target.checked !== want) return "refused";
      fire(target);
    }
    return "";
  }

  // filledPairs lists what the overlay filled on this page as "label:
  // value", read from the page now. Shown in the bubble only; never sent
  // or stored. Private and custom controls are left out entirely.
  function filledPairs() {
    var out = [];
    filled.forEach(function (key) {
      var el = findControl(key);
      if (!el || isPrivate(el)) return;
      var kind = kindOf(el);
      if (kind === "custom") return;
      var value = "";
      if (kind === "select") {
        var o = el.options[el.selectedIndex];
        value = o ? norm(o.text) : "";
      } else if (kind === "radio") {
        var r = el.querySelector('input[type="radio"]:checked');
        value = r ? radioLabel(r) : "";
      } else if (kind === "checkbox") {
        value = el.checked ? "✓" : "✗";
      } else {
        value = norm(el.value);
      }
      out.push((cut(labelOf(el, kind), MAX_LABEL) || key) + ": " + cut(value, MAX_LABEL));
    });
    return out;
  }

  // confirmPress stops before a commit: the bubble names the control and
  // what was filled. Only a trusted click on "Press it" (see button) lets
  // the overlay click it, after the page is re-read.
  function confirmPress(step, target, finish) {
    var d = { step: step, target: target, finish: finish };
    show({
      target: target,
      count: text("about_to_press", { label: cut(labelOf(target, kindOf(target)), MAX_LABEL) || step.control }),
      list: filledPairs(),
      buttons: [
        { text: text("press_it"), cls: "gl-guide-press", run: function () {
          if (doing !== d || !state || state.mode !== "do") return;
          doing = null;
          if (recheck(step, target) || !isCommit(target) || userOnly(step, target)) return runNext();
          finish("ai", { detail: "done", keep: true, kind: "press" });
          target.click();
        } },
        { text: text("myself"), cls: "gl-guide-myself", run: function () {
          if (doing === d) takeOver();
        } }
      ]
    });
    doing = d;
  }

  // postMode tells the server the walk's mode; it records the change as
  // the user's. A 404 means the walk ended elsewhere. The mode the server
  // answers is the server mode this tab has seen.
  function postMode(mode, keepalive) {
    var id = state.id;
    return send("POST", walkPath(id, "/mode"), { mode: mode }, keepalive).then(guard(function (res) {
      if (res.status === 404) gone(id);
      else if (res.ok && res.data && state && state.id === id && (res.data.mode === "guide" || res.data.mode === "do")) {
        state.server = res.data.mode;
        save();
      }
      return res;
    }));
  }

  // takeOver gives the walk back to the user at once: guide mode at the
  // current step. Nothing scripted runs after it: the pending beat finds
  // doing cleared, and every do-it action re-checks the mode first.
  function takeOver() {
    if (!state || state.mode !== "do") return;
    state.mode = "guide";
    state.local = "guide"; // stored before the POST: a lost POST cannot bring do-it back
    save();
    postMode("guide", true).catch(noop);
    var d = doing;
    if (!d) return; // planning, between steps or waiting on the chat: what comes next is guiding
    clearStep();
    guideStep(d.step, d.target, d.finish);
  }

  function within(box, t) {
    return !!(box && t && t.nodeType && box.contains(t));
  }

  // onTouch: a key press or a pointer press by the user, not on the
  // bubble. During do-it it takes the walk back (not while a step is the
  // user's own; while the walk waits on the chat, not in the chat). While
  // "Do it for me" is on its way it is noted, and do-it is not started.
  function onTouch(e) {
    if (!e.isTrusted || !state) return;
    if (e.type === "keydown" && e.key === "Escape") return; // ends the walk (onKey)
    var t = e.target;
    if (ui && within(ui.bubble, t)) return;
    if (switching) {
      touched = true;
      return;
    }
    if (state.mode !== "do" || userTurn) return;
    if (ui && ui.free && within(chat, t)) return; // the user answers the need in the chat
    takeOver();
  }

  // reusable: every remaining fill and choose step has a value, or is one
  // the user does anyway.
  function reusable() {
    return state.steps.slice(state.index).every(function (st) {
      return (st.do !== "fill" && st.do !== "choose") || !!st.value || (state.userOnly || []).indexOf(st.control) >= 0;
    });
  }

  // doItForMe switches the walk to do mode: the current plan goes on when
  // it has every value, otherwise a fresh do-mode plan is asked for (it may
  // answer need). 422 means this app allows guiding only.
  function doItForMe() {
    if (switching || !state || state.mode !== "guide" || sw !== "all") return;
    switching = true;
    touched = false;
    var id = state.id;
    postMode("do", false).then(guard(function (res) {
      switching = false;
      if (!state || state.id !== id || leaving) return;
      if (touched) {
        // The user went on by hand meanwhile: the walk stays theirs.
        touched = false;
        state.local = "guide";
        save();
        if (res.ok) postMode("guide", true).catch(noop);
        return;
      }
      if (res.status === 422) {
        sw = "guide";
        return runNext();
      }
      if (!res.ok || state.mode !== "guide") return;
      state.mode = "do";
      state.local = "";
      save();
      if (reusable()) return runNext();
      plan();
    }), function () {
      switching = false;
    });
  }

  // ---- wiring ----

  document.addEventListener("gl-support:walk", guard(function (e) {
    onWalk(e.detail);
  }));
  window.addEventListener("keydown", guard(onTouch), true);
  window.addEventListener("pointerdown", guard(onTouch), true);
  document.addEventListener("keydown", guard(onKey), true);
  document.addEventListener("focusin", guard(guardFocus), true);
  document.addEventListener("submit", guard(onSubmit), true);
  window.addEventListener("beforeunload", onLeave);
  window.addEventListener("pagehide", onLeave);
  window.addEventListener("pageshow", guard(onShow));
  guard(startup)();
})();
