/* GoLaravel requests page. No framework, no build step. */
(function () {
  "use strict";

  var root = document.getElementById("gl-requests");
  if (!root || root.getAttribute("data-ready") === "1") return;
  root.setAttribute("data-ready", "1");

  var prefix = (root.getAttribute("data-prefix") || "").replace(/\/+$/, "");
  var labels = {};
  try {
    labels = JSON.parse(root.getAttribute("data-labels") || "{}");
  } catch (e) {
    labels = {};
  }

  var tabs = root.querySelectorAll(".gl-requests-tab");
  var message = root.querySelector(".gl-requests-message");
  var body = root.querySelector(".gl-requests-body");

  var current = "waiting"; // the open tab
  var devState = "with_developer"; // the developer tab's state filter
  var generation = 0; // a late answer for an older view is dropped

  function label(key) {
    return labels[key] || key;
  }

  // --- requests ---

  // The CSRF token, for pkg/middleware's CSRF: the page's meta tag when it
  // has one, else the "XSRF-TOKEN" cookie that middleware sets.
  function csrfToken() {
    var meta = document.querySelector('meta[name="csrf-token"]');
    if (meta && meta.content) return meta.content;
    var cookieName = "XSRF-TOKEN";
    var cookiePrefix = cookieName + "=";
    var parts = document.cookie ? document.cookie.split(";") : [];
    for (var i = 0; i < parts.length; i++) {
      var c = parts[i].replace(/^\s+/, "");
      if (c.indexOf(cookiePrefix) === 0) {
        try {
          return decodeURIComponent(c.slice(cookiePrefix.length));
        } catch (e) {
          return c.slice(cookiePrefix.length);
        }
      }
    }
    return "";
  }

  function request(method, path, payload) {
    var headers = { Accept: "application/json" };
    var token = csrfToken();
    if (token) headers["X-XSRF-TOKEN"] = token;
    var opts = { method: method, headers: headers, credentials: "same-origin" };
    if (payload !== undefined) {
      headers["Content-Type"] = "application/json";
      opts.body = JSON.stringify(payload);
    }
    return fetch(prefix + path, opts).then(function (res) {
      return res.text().then(function (text) {
        var data = null;
        try {
          data = text ? JSON.parse(text) : null;
        } catch (e) {
          data = null;
        }
        return { status: res.status, ok: res.ok, data: data };
      });
    });
  }

  // The text for a failed answer.
  function errorText(res) {
    var code = res.data && res.data.error;
    if (res.status === 409 && code === "tracker_decides") return label("tracker_decides");
    if (res.status === 409) return label("conflict");
    if (res.status === 404) return label("not_found");
    if (res.status === 429) return label("too_many");
    if (res.status === 422) {
      if (code === "invalid_move") return label("invalid_move");
      if (code === "reason_required") return label("reason_required");
      return label("invalid");
    }
    return label("error");
  }

  // --- small builders; all text goes in with textContent ---

  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text !== undefined && text !== null) e.textContent = text;
    return e;
  }

  function button(text, cls, onClick) {
    var b = el("button", cls, text);
    b.type = "button";
    b.addEventListener("click", onClick);
    return b;
  }

  function clear(node) {
    while (node.firstChild) node.removeChild(node.firstChild);
  }

  function setMessage(text, isError) {
    message.textContent = text || "";
    message.hidden = !text;
    message.className = "gl-requests-message" + (isError ? " gl-requests-error" : "");
    message.setAttribute("role", isError ? "alert" : "status");
  }

  function show(node) {
    clear(body);
    body.appendChild(node);
  }

  function formatTime(v) {
    var d = new Date(v);
    return isNaN(d.getTime()) ? "" : d.toLocaleString();
  }

  function stateText(s) {
    return labels["state_" + s] || s;
  }

  function kindText(k) {
    return k === "feature" ? label("feature") : k === "bug" ? label("bug") : k || "";
  }

  // An issue link is made only from an address that starts with https://.
  function issueLink(url) {
    if (typeof url !== "string" || url.indexOf("https://") !== 0) return null;
    var a = el("a", "gl-requests-issue", label("issue"));
    a.href = url;
    a.target = "_blank";
    a.rel = "noopener noreferrer";
    return a;
  }

  // Class names come from fixed lists, never from the server's text.
  var KINDS = { bug: 1, feature: 1 };
  var STATES = { pending: 1, with_developer: 1, accepted: 1, quoted: 1, agreed: 1, in_progress: 1, done: 1, rejected: 1, merged: 1 };
  function kindClass(k) {
    return "gl-requests-kind-" + (KINDS[k] === 1 ? k : "other");
  }
  function stateClass(s) {
    return "gl-requests-state-" + (STATES[s] === 1 ? s : "other");
  }

  function badge(text, cls) {
    return el("span", "gl-requests-badge" + (cls ? " " + cls : ""), text);
  }

  function field(name, node) {
    var wrap = el("div", "gl-requests-field");
    wrap.appendChild(el("div", "gl-requests-field-name", name));
    wrap.appendChild(node);
    return wrap;
  }

  // Runs fn while the buttons inside scope are disabled.
  function withLock(scope, fn) {
    var all = scope.querySelectorAll("button, input, textarea, select");
    var before = [];
    for (var i = 0; i < all.length; i++) {
      before.push(all[i].disabled);
      all[i].disabled = true;
    }
    scope.setAttribute("aria-busy", "true");
    var unlock = function () {
      scope.removeAttribute("aria-busy");
      for (var j = 0; j < all.length; j++) all[j].disabled = before[j];
    };
    return fn(unlock);
  }

  // --- tabs ---

  function selectTab(name) {
    current = name;
    for (var i = 0; i < tabs.length; i++) {
      tabs[i].setAttribute("aria-selected", tabs[i].getAttribute("data-tab") === name ? "true" : "false");
    }
    setMessage("");
    loadTab();
  }

  function loadTab() {
    var mine = ++generation;
    clear(body);
    body.appendChild(el("p", "gl-requests-empty", label("loading")));
    var done = function (build) {
      return function (res) {
        if (mine !== generation) return;
        if (!res.ok) {
          clear(body);
          setMessage(errorText(res), true);
          return;
        }
        build(res.data || {});
      };
    };
    switch (current) {
      case "waiting":
        request("GET", "/items?view=waiting").then(done(function (d) { showList(d.items, "empty_waiting"); }), failure(mine));
        break;
      case "decided":
        request("GET", "/items?view=decided").then(done(function (d) { showList(d.items, "empty_decided"); }), failure(mine));
        break;
      case "developer":
        request("GET", "/items?view=developer&state=" + encodeURIComponent(devState)).then(done(function (d) { showDeveloperList(d.items); }), failure(mine));
        break;
      case "refusals":
        request("GET", "/refusals").then(done(showRefusals), failure(mine));
        break;
      case "rules":
        request("GET", "/boundaries").then(done(showRules), failure(mine));
        break;
      case "failed":
        request("GET", "/outbox").then(done(showFailed), failure(mine));
        break;
    }
  }

  // A network failure.
  function failure(mine) {
    return function () {
      if (mine !== generation) return;
      clear(body);
      setMessage(label("error"), true);
    };
  }

  // --- lists ---

  function listOf(items, emptyKey) {
    var wrap = el("div", "gl-requests-list-wrap");
    if (!items || !items.length) {
      wrap.appendChild(el("p", "gl-requests-empty", label(emptyKey)));
      return wrap;
    }
    var ul = el("ul", "gl-requests-list");
    for (var i = 0; i < items.length; i++) ul.appendChild(listRow(items[i]));
    wrap.appendChild(ul);
    return wrap;
  }

  function listRow(item) {
    var li = el("li", "gl-requests-row");
    var open = button("", "gl-requests-open", function () {
      openItem(item.id);
    });
    var meta = el("span", "gl-requests-meta");
    meta.appendChild(badge(kindText(item.kind), kindClass(item.kind)));
    if (item.level) meta.appendChild(badge(item.level));
    meta.appendChild(badge(stateText(item.state), stateClass(item.state)));
    if (typeof item.count === "number") meta.appendChild(badge(label("count") + ": " + item.count));
    open.appendChild(meta);
    open.appendChild(el("span", "gl-requests-summary", item.summary));
    li.appendChild(open);
    var link = issueLink(item.issue_url);
    if (link) li.appendChild(link);
    return li;
  }

  function showList(items, emptyKey) {
    show(listOf(items, emptyKey));
  }

  function showDeveloperList(items) {
    var wrap = el("div", "gl-requests-developer");
    var select = el("select", "gl-requests-filter");
    select.setAttribute("aria-label", label("filter"));
    var states = ["with_developer", "accepted", "quoted", "agreed", "in_progress", "done", "rejected", "merged"];
    for (var i = 0; i < states.length; i++) {
      var o = el("option", "", stateText(states[i]));
      o.value = states[i];
      if (states[i] === devState) o.selected = true;
      select.appendChild(o);
    }
    select.addEventListener("change", function () {
      devState = select.value;
      loadTab();
    });
    wrap.appendChild(field(label("filter"), select));
    wrap.appendChild(listOf(items, "empty_developer"));
    show(wrap);
  }

  function showRefusals(d) {
    var rows = d.refusals || [];
    var wrap = el("div", "gl-requests-list-wrap");
    if (!rows.length) {
      wrap.appendChild(el("p", "gl-requests-empty", label("empty_refusals")));
      show(wrap);
      return;
    }
    var ul = el("ul", "gl-requests-list");
    for (var i = 0; i < rows.length; i++) {
      var li = el("li", "gl-requests-row gl-requests-plain");
      li.appendChild(el("div", "gl-requests-summary", rows[i].summary));
      li.appendChild(el("div", "gl-requests-reason", rows[i].reason));
      var info = [];
      if (rows[i].tenant_id) info.push(label("tenant") + ": " + rows[i].tenant_id);
      var when = formatTime(rows[i].created_at);
      if (when) info.push(when);
      if (info.length) li.appendChild(el("div", "gl-requests-muted", info.join(" - ")));
      ul.appendChild(li);
    }
    wrap.appendChild(ul);
    show(wrap);
  }

  // --- the rules editor ---

  function lines(text) {
    var out = [];
    var parts = text.split(/\r?\n/);
    for (var i = 0; i < parts.length; i++) {
      var t = parts[i].replace(/^\s+|\s+$/g, "");
      if (t) out.push(t);
    }
    return out;
  }

  function showRules(d) {
    var b = d.boundaries || {};
    var form = el("form", "gl-requests-rules");
    var allowed = el("textarea", "gl-requests-textarea");
    allowed.rows = 6;
    allowed.value = (b.allowed || []).join("\n");
    var refused = el("textarea", "gl-requests-textarea");
    refused.rows = 6;
    refused.value = (b.refused || []).join("\n");
    var notes = el("textarea", "gl-requests-textarea");
    notes.rows = 4;
    notes.value = b.notes || "";
    form.appendChild(labelled(label("allowed"), allowed));
    form.appendChild(labelled(label("refused"), refused));
    form.appendChild(labelled(label("notes"), notes));
    var save = el("button", "gl-requests-btn gl-requests-primary", label("save"));
    save.type = "submit";
    form.appendChild(save);
    form.addEventListener("submit", function (ev) {
      ev.preventDefault();
      withLock(form, function (unlock) {
        request("PUT", "/boundaries", { allowed: lines(allowed.value), refused: lines(refused.value), notes: notes.value }).then(
          function (res) {
            unlock();
            if (!res.ok) {
              setMessage(errorText(res), true);
              return;
            }
            var saved = (res.data && res.data.boundaries) || {};
            allowed.value = (saved.allowed || []).join("\n");
            refused.value = (saved.refused || []).join("\n");
            notes.value = saved.notes || "";
            setMessage(label("saved"), false);
          },
          function () {
            unlock();
            setMessage(label("error"), true);
          }
        );
      });
    });
    show(form);
  }

  function labelled(text, control) {
    var l = el("label", "gl-requests-label");
    l.appendChild(el("span", "gl-requests-field-name", text));
    l.appendChild(control);
    return l;
  }

  // --- failed jobs ---

  function showFailed(d) {
    var jobs = d.jobs || [];
    var wrap = el("div", "gl-requests-list-wrap");
    if (!jobs.length) {
      wrap.appendChild(el("p", "gl-requests-empty", label("empty_failed")));
      show(wrap);
      return;
    }
    var ul = el("ul", "gl-requests-list");
    jobs.forEach(function (job) {
      var li = el("li", "gl-requests-row gl-requests-plain");
      var head = el("div", "gl-requests-meta");
      head.appendChild(badge(job.kind));
      if (job.item_id) head.appendChild(el("span", "gl-requests-muted", job.item_id));
      head.appendChild(el("span", "gl-requests-muted", job.tries + " " + label("tries")));
      li.appendChild(head);
      if (job.last_error) li.appendChild(el("div", "gl-requests-reason", label("last_error") + ": " + job.last_error));
      var retry = button(label("retry"), "gl-requests-btn", function () {
        withLock(li, function (unlock) {
          request("POST", "/outbox/" + encodeURIComponent(job.id) + "/retry", {}).then(
            function (res) {
              unlock();
              if (!res.ok) {
                setMessage(errorText(res), true);
                if (res.status === 404 || res.status === 409) loadTab();
                return;
              }
              setMessage("");
              loadTab();
            },
            function () {
              unlock();
              setMessage(label("error"), true);
            }
          );
        });
      });
      li.appendChild(retry);
      ul.appendChild(li);
    });
    wrap.appendChild(ul);
    show(wrap);
  }

  // --- one request ---

  function openItem(id) {
    var mine = ++generation;
    clear(body);
    body.appendChild(el("p", "gl-requests-empty", label("loading")));
    setMessage("");
    request("GET", "/items/" + encodeURIComponent(id)).then(
      function (res) {
        if (mine !== generation) return;
        if (!res.ok || !res.data || !res.data.item) {
          clear(body);
          setMessage(errorText(res), true);
          body.appendChild(backButton());
          return;
        }
        showItem(res.data);
      },
      function () {
        if (mine !== generation) return;
        clear(body);
        setMessage(label("error"), true);
        body.appendChild(backButton());
      }
    );
  }

  function backButton() {
    return button(label("back"), "gl-requests-btn gl-requests-back", function () {
      setMessage("");
      loadTab();
    });
  }

  function showItem(d) {
    var item = d.item;
    var wrap = el("article", "gl-requests-item");
    wrap.appendChild(backButton());
    wrap.appendChild(el("h3", "gl-requests-item-title", item.summary));

    var meta = el("div", "gl-requests-meta");
    meta.appendChild(badge(kindText(item.kind), kindClass(item.kind)));
    if (item.level) meta.appendChild(badge(item.level));
    meta.appendChild(badge(stateText(item.state), stateClass(item.state)));
    if (item.stage) meta.appendChild(el("span", "gl-requests-muted", label("stage") + ": " + item.stage));
    meta.appendChild(el("span", "gl-requests-muted", label("count") + ": " + (d.count || 0)));
    if (item.app_name) meta.appendChild(el("span", "gl-requests-muted", label("app") + ": " + item.app_name + (item.app_version ? " " + item.app_version : "")));
    wrap.appendChild(meta);

    var link = issueLink(item.issue_url);
    if (link) wrap.appendChild(link);
    if (item.details) wrap.appendChild(field(label("details"), el("p", "gl-requests-text", item.details)));
    if (item.state === "rejected" && item.reject_reason) wrap.appendChild(field(label("rejected_because"), el("p", "gl-requests-text", item.reject_reason)));
    if (item.state === "merged" && item.merged_into) wrap.appendChild(field(label("merged_into"), el("p", "gl-requests-text", item.merged_into)));

    wrap.appendChild(sourcesBlock(item, d.sources || []));
    wrap.appendChild(historyBlock(d.history || []));

    var actions = actionsBlock(item, !!d.can_act);
    if (actions) wrap.appendChild(actions);
    show(wrap);
  }

  function sourcesBlock(item, sources) {
    var box = el("section", "gl-requests-sources");
    box.appendChild(el("h4", "", label("words")));
    var shown = 0;
    sources.forEach(function (s) {
      if (!s.original && !s.has_recording) return;
      shown++;
      var row = el("div", "gl-requests-source");
      if (s.original) row.appendChild(el("blockquote", "gl-requests-words", s.original));
      if (s.has_recording) {
        var audio = el("audio", "gl-requests-audio");
        audio.controls = true;
        audio.preload = "none";
        audio.setAttribute("aria-label", label("recording"));
        audio.src = prefix + "/items/" + encodeURIComponent(item.id) + "/sources/" + encodeURIComponent(s.id) + "/recording";
        row.appendChild(audio);
      }
      box.appendChild(row);
    });
    if (!shown) box.appendChild(el("p", "gl-requests-muted", label("no_words")));
    return box;
  }

  function historyBlock(history) {
    var box = el("section", "gl-requests-history");
    box.appendChild(el("h4", "", label("history")));
    var ul = el("ul", "gl-requests-history-list");
    history.forEach(function (h) {
      var text = h.from ? stateText(h.from) + " > " + stateText(h.to) : stateText(h.to);
      var extra = [];
      if (h.stage) extra.push(h.stage);
      if (h.by) extra.push(h.by);
      var when = formatTime(h.at);
      if (when) extra.push(when);
      var li = el("li", "", text + (extra.length ? " (" + extra.join(", ") + ")" : ""));
      if (h.reason) li.appendChild(el("div", "gl-requests-muted", h.reason));
      ul.appendChild(li);
    });
    box.appendChild(ul);
    return box;
  }

  // The buttons the viewer may use for this item. The server decides again on
  // every call; this only decides what is shown.
  function actionsBlock(item, canAct) {
    var isDev = root.getAttribute("data-developer") === "1";
    var dev = isDev && !canAct && item.state !== "pending" && item.state !== "merged";
    var canMerge = (canAct || isDev) && (item.state === "pending" || item.state === "with_developer" || item.state === "accepted" || item.state === "in_progress");
    if (!canAct && !dev && !canMerge) return null;

    var box = el("section", "gl-requests-actions");
    var row = el("div", "gl-requests-action-row");
    var rejectWrap = null;

    function afterError(res) {
      if (res.status === 409 && res.data && res.data.error === "tracker_decides") {
        // The tracker decides: no buttons to try again, only where to look.
        clear(box);
        box.appendChild(el("p", "gl-requests-notice", label("tracker_decides")));
        var l = issueLink(item.issue_url);
        if (l) box.appendChild(l);
        setMessage("");
        return;
      }
      setMessage(errorText(res), true);
      if (res.status === 409 || res.status === 404) {
        // Someone else already decided: show what is there now.
        loadTab();
      }
    }

    function run(path, payload) {
      return withLock(box, function (unlock) {
        request("POST", "/items/" + encodeURIComponent(item.id) + path, payload).then(
          function (res) {
            unlock();
            if (!res.ok) {
              afterError(res);
              return;
            }
            setMessage("");
            loadTab();
          },
          function () {
            unlock();
            setMessage(label("error"), true);
          }
        );
      });
    }

    function actionButton(key, path, cls) {
      return button(label(key), "gl-requests-btn " + (cls || ""), function () {
        run(path, {});
      });
    }

    if (canAct) row.appendChild(actionButton("approve", "/approve", "gl-requests-primary"));
    if (dev) {
      if (item.state === "with_developer") row.appendChild(actionButton("accept", "/accept", "gl-requests-primary"));
      if (item.state === "with_developer" || item.state === "accepted" || item.state === "agreed") row.appendChild(actionButton("start", "/start"));
      if (item.state === "with_developer" || item.state === "accepted" || item.state === "quoted" || item.state === "agreed" || item.state === "in_progress") row.appendChild(actionButton("done", "/done"));
      // Reopen succeeds only for a finished item or one the developer rejected.
      if (item.state === "done" || (item.state === "rejected" && item.rejected_by === "developer")) row.appendChild(actionButton("reopen", "/reopen"));
    }
    if (row.childNodes.length) box.appendChild(row);

    var devMayReject = dev && (item.state === "with_developer" || item.state === "accepted" || item.state === "quoted" || item.state === "agreed" || item.state === "in_progress");
    if (canAct || devMayReject) {
      rejectWrap = el("div", "gl-requests-reject");
      var reason = el("input", "gl-requests-input");
      reason.type = "text";
      reason.autocomplete = "off";
      reason.placeholder = label("reason_hint");
      reason.setAttribute("aria-label", label("reason"));
      var rejectBtn = button(label("reject"), "gl-requests-btn gl-requests-danger", function () {
        var text = reason.value.replace(/^\s+|\s+$/g, "");
        if (!text) return;
        run("/reject", { reason: text });
      });
      rejectBtn.disabled = true;
      reason.addEventListener("input", function () {
        rejectBtn.disabled = !reason.value.replace(/^\s+|\s+$/g, "");
      });
      rejectWrap.appendChild(reason);
      rejectWrap.appendChild(rejectBtn);
      box.appendChild(rejectWrap);
    }

    if (canMerge) {
      var mergeWrap = el("div", "gl-requests-merge");
      var other = el("input", "gl-requests-input");
      other.type = "text";
      other.autocomplete = "off";
      other.placeholder = label("merge_hint");
      other.setAttribute("aria-label", label("merge_help"));
      var mergeBtn = button(label("merge"), "gl-requests-btn", function () {
        var into = other.value.replace(/^\s+|\s+$/g, "");
        if (!into) return;
        run("/merge", { into: into });
      });
      mergeBtn.disabled = true;
      other.addEventListener("input", function () {
        mergeBtn.disabled = !other.value.replace(/^\s+|\s+$/g, "");
      });
      mergeWrap.appendChild(other);
      mergeWrap.appendChild(mergeBtn);
      box.appendChild(mergeWrap);
    }
    return box;
  }

  // --- start ---

  for (var i = 0; i < tabs.length; i++) {
    (function (tab) {
      tab.addEventListener("click", function () {
        selectTab(tab.getAttribute("data-tab"));
      });
    })(tabs[i]);
  }
  selectTab("waiting");
})();
