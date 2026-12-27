/* GoLaravel support chat widget. No framework, no build step. */
(function () {
  "use strict";

  var root = document.getElementById("gl-support");
  if (!root || root.getAttribute("data-ready") === "1") return;
  root.setAttribute("data-ready", "1");

  var endpoint = (root.getAttribute("data-endpoint") || "").replace(/\/+$/, "");
  var lang = root.getAttribute("data-lang") || "en";
  var visitor = root.getAttribute("data-visitor") === "1"; // nobody signed in: see MountVisitors
  var labels = {};
  try {
    labels = JSON.parse(root.getAttribute("data-labels") || "{}");
  } catch (e) {
    labels = {};
  }

  var storageKey = "gl-support-ticket:" + endpoint;
  var bigKey = "gl-support-big:" + endpoint;
  var RESUME_WITHIN = 12 * 3600 * 1000; // an older chat is not reopened by itself
  var AWAIT_REPLY = 2 * 60 * 1000; // how long a reply another page started is waited for
  var NEAR_END = 60; // px from the end that still count as reading the newest
  var maxRecordingSeconds = 120;
  var maxMessageLen = 0; // 0: unknown, the server decides

  function q(sel) {
    return root.querySelector(sel);
  }
  var launcher = q(".gl-support-launcher");
  var panel = q(".gl-support-panel");
  var list = q(".gl-support-messages");
  var hello = q(".gl-support-hello");
  var jump = q(".gl-support-jump");
  var earlier = q(".gl-support-earlier");
  var form = q(".gl-support-form");
  var input = q(".gl-support-input");
  var sendBtn = q(".gl-support-send");
  var micBtn = q(".gl-support-mic") || make("button"); // visitors have none
  var humanBtn = q(".gl-support-human");
  var newBtn = q(".gl-support-new");
  var earlierBtn = q(".gl-support-earlier-open");
  var bigBtn = q(".gl-support-bigger");
  var closeBtn = q(".gl-support-close");
  var spoken = q(".gl-support-spoken");

  var ticketId = "";
  var mode = "ai"; // "live" once a person answers
  var shown = {};
  var ready = null; // the promise of the first load
  var view = 0; // counts the conversations shown, so late answers are dropped
  var turn = null; // the message being answered; see startTurn
  var halted = null; // a stopped turn whose reply may still arrive
  var openQuestions = null; // the questions waiting for an answer
  var lastText = ""; // the user's newest message
  var quiet = false; // showing history: nothing is new
  var stick = true; // the newest message stays in view
  var source = null;
  var recorder = null;
  var recStream = null;
  var recChunks = [];
  var recStart = 0;
  var recTimer = null;
  var discardRecording = false;
  var errorLine = null;
  var contactForm = null; // the form for a visitor's contact details

  // Ticks: how far each of the user's messages got. receipts stays null when
  // the server keeps none, and then no ticks show.
  var receipts = null;
  var mine = []; // {at, el} per message of the user
  var answeredAt = 0; // when the newest answer was written
  var staffMsg = null; // the newest message of a person
  var acked = ""; // the last receipt sent

  function label(key, values) {
    var text = labels[key] || key;
    Object.keys(values || {}).forEach(function (k) {
      text = text.split("{" + k + "}").join(values[k]);
    });
    return text;
  }

  // --- elements ---

  function make(tag, cls, text) {
    var el = document.createElement(tag);
    if (cls) el.className = cls;
    if (text !== undefined) el.textContent = text;
    if (tag === "button") el.type = "button";
    return el;
  }

  function remove(el) {
    if (el && el.parentNode) el.parentNode.removeChild(el);
  }

  var ICONS = {
    done: "M5 12.5l4.5 4.5L19 7.5",
    more: "M9 6l6 6-6 6",
    copy: "M11 9h7a2 2 0 0 1 2 2v7a2 2 0 0 1-2 2h-7a2 2 0 0 1-2-2v-7a2 2 0 0 1 2-2zM5 15V6a2 2 0 0 1 2-2h8",
    again: "M20 12a8 8 0 1 1-2.5-5.8L20 8.5M20 4v4.5h-4.5",
  };

  function icon(name) {
    var ns = "http://www.w3.org/2000/svg";
    var svg = document.createElementNS(ns, "svg");
    svg.setAttribute("viewBox", "0 0 24 24");
    svg.setAttribute("aria-hidden", "true");
    svg.setAttribute("class", "gl-support-icon");
    var path = document.createElementNS(ns, "path");
    path.setAttribute("d", ICONS[name]);
    svg.appendChild(path);
    return svg;
  }

  function iconButton(cls, name, text, onClick) {
    var b = make("button", "gl-support-iconbtn " + cls);
    b.setAttribute("aria-label", text);
    b.title = text;
    b.appendChild(icon(name));
    b.addEventListener("click", onClick);
    return b;
  }

  // --- requests ---

  // The CSRF token, for pkg/middleware's CSRF: the page's meta tag when it
  // has one, else the "XSRF-TOKEN" cookie that middleware sets.
  function csrfToken() {
    var meta = document.querySelector('meta[name="csrf-token"]');
    if (meta && meta.content) return meta.content;
    var cookieName = "XSRF-TOKEN";
    var prefix = cookieName + "=";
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

  function send(method, path, body, accept, signal) {
    var headers = { Accept: accept };
    var token = csrfToken();
    if (token) headers["X-XSRF-TOKEN"] = token;
    var opts = { method: method, headers: headers, credentials: "same-origin" };
    if (signal) opts.signal = signal;
    if (body instanceof FormData) {
      opts.body = body;
    } else if (body !== undefined) {
      headers["Content-Type"] = "application/json";
      opts.body = JSON.stringify(body);
    }
    return fetch(endpoint + path, opts);
  }

  function readJSON(res) {
    return res.text().then(function (text) {
      var data = null;
      try {
        data = text ? JSON.parse(text) : null;
      } catch (e) {
        data = null;
      }
      return { status: res.status, ok: res.ok, data: data, retryAfter: res.headers.get("Retry-After") };
    });
  }

  function request(method, path, body) {
    return send(method, path, body, "application/json").then(readJSON);
  }

  // requestLive is request for the routes that make the assistant answer:
  // onEvent gets what it does and writes meanwhile. The result is the same,
  // with the data null when the stream broke off.
  function requestLive(path, body, signal, onEvent) {
    var canRead = typeof TextDecoder !== "undefined" && typeof ReadableStream !== "undefined";
    return send("POST", path, body, canRead ? "text/event-stream, application/json" : "application/json", signal).then(function (res) {
      var type = res.headers.get("Content-Type") || "";
      if (type.indexOf("text/event-stream") !== 0 || !res.body) return readJSON(res);
      var reader = res.body.getReader();
      var decoder = new TextDecoder();
      var rest = "";
      var result = null;
      function read() {
        return reader.read().then(function (chunk) {
          rest += decoder.decode(chunk.value || new Uint8Array(0), { stream: !chunk.done });
          var blocks = rest.split("\n\n");
          rest = blocks.pop();
          blocks.forEach(function (block) {
            var name = "";
            var data = "";
            block.split("\n").forEach(function (line) {
              if (line.indexOf("event: ") === 0) name = line.slice(7);
              else if (line.indexOf("data: ") === 0) data += line.slice(6);
            });
            if (!name || !data) return;
            data = JSON.parse(data);
            if (name === "done") result = { status: 200, ok: true, data: data };
            else if (name === "error") result = { status: 500, ok: false, data: data };
            else onEvent(name, data);
          });
          if (result) return result;
          if (chunk.done) return { status: 0, ok: false, data: null };
          return read();
        });
      }
      return read();
    });
  }

  // --- scrolling ---

  list.addEventListener("scroll", function () {
    stick = list.scrollHeight - list.scrollTop - list.clientHeight < NEAR_END;
    jump.hidden = stick;
  });

  // follow keeps the newest in view, unless the user scrolled up to read.
  function follow() {
    if (stick) list.scrollTop = list.scrollHeight;
    else jump.hidden = false;
  }

  function scrollDown() {
    stick = true;
    jump.hidden = true;
    list.scrollTop = list.scrollHeight;
  }

  jump.addEventListener("click", function () {
    scrollDown();
    focusInput();
  });

  // --- rendering ---

  function typeClass(m) {
    switch (m.sender_type) {
      case "ai":
      case "agent":
      case "system":
        return m.sender_type;
      default:
        return "user";
    }
  }

  function whoLabel(m) {
    switch (typeClass(m)) {
      case "ai":
        return label("ai");
      case "agent":
        return m.sender_name ? label("staff") + " (" + m.sender_name + ")" : label("staff");
      case "system":
        return label("system");
      default:
        return label("you");
    }
  }

  // say tells screen readers what arrived, once and whole.
  function say(text) {
    if (!quiet) spoken.textContent = text;
  }

  function clearError() {
    remove(errorLine);
    errorLine = null;
  }

  // The assistant marks bold words with two stars. They become <strong>
  // elements; everything else stays plain text, never markup.
  function paintAnswer(el, text) {
    var parts = text.split(/\*\*([^\s*](?:[^*\n]*[^\s*])?)\*\*/);
    for (var i = 0; i < parts.length; i++) {
      if (!parts[i]) continue;
      var into = el;
      if (i % 2 === 1) {
        into = document.createElement("strong");
        el.appendChild(into);
      }
      if (visitor) paintLinks(into, parts[i]);
      else into.appendChild(document.createTextNode(parts[i]));
    }
  }

  // paintLinks makes links of [name](address) and plain addresses, for
  // visitors. Only of pages of this website: what a visitor or a product text
  // says can end up in an answer, and must not lead people elsewhere.
  function paintLinks(el, text) {
    var pattern = /\[([^\]\n]+)\]\(([^\s()]+)\)|https?:\/\/[^\s<>()]*[^\s<>().,!?:;'"]/g;
    var at = 0;
    var found;
    while ((found = pattern.exec(text))) {
      var page;
      try {
        page = new URL(found[2] || found[0], location.href);
      } catch (e) {
        continue;
      }
      if (page.origin !== location.origin) continue;
      if (found.index > at) el.appendChild(document.createTextNode(text.slice(at, found.index)));
      var link = document.createElement("a");
      link.href = page.href;
      link.appendChild(document.createTextNode(found[1] || found[0]));
      el.appendChild(link);
      at = pattern.lastIndex;
    }
    if (at < text.length) el.appendChild(document.createTextNode(text.slice(at)));
  }

  function addLine(kind, who, text) {
    var el = make("div", "gl-support-msg gl-support-msg-" + kind);
    el.appendChild(make("div", kind === "agent" ? "gl-support-who" : "gl-support-who gl-support-sr", who));
    var t = make("div", "gl-support-text");
    t.dir = "auto"; // an answer may be in another language than the chat
    if (kind === "ai") paintBlocks(t, text);
    else t.textContent = text;
    el.appendChild(t);
    remove(hello);
    list.appendChild(el);
    follow();
    return el;
  }

  // paintBlocks shows an answer as paragraphs and lists. Everything the
  // assistant wrote stays text; see paintAnswer.
  function paintBlocks(el, text) {
    el.textContent = "";
    var block = null; // the open <p>, <ul> or <ol>
    var gap = false; // a blank line came after it
    text.split("\n").forEach(function (line) {
      if (!line.trim()) {
        gap = true;
        return;
      }
      var item = /^\s*(?:[-*\u2022]|(\d{1,3})[.)])\s+(.*)$/.exec(line);
      var heading = /^#{1,6}\s+(.*)$/.exec(line);
      var tag = item ? (item[1] ? "OL" : "UL") : "P";
      if (item) {
        if (!block || block.tagName !== tag) {
          block = el.appendChild(make(tag.toLowerCase()));
          if (item[1]) block.start = +item[1];
        }
        paintAnswer(block.appendChild(make("li")), item[2]);
      } else if (block && !gap && !heading) {
        var into = block.tagName === "P" ? block : block.lastChild;
        into.appendChild(document.createTextNode("\n"));
        paintAnswer(into, block.tagName === "P" ? line : line.trim());
      } else {
        block = el.appendChild(make("p"));
        paintAnswer(block, heading ? "**" + heading[1].replace(/\*\*/g, "") + "**" : line);
        if (heading) block = null;
      }
      gap = false;
    });
  }

  function addActions(el, text) {
    var bar = make("div", "gl-support-actions");
    if (navigator.clipboard && navigator.clipboard.writeText) {
      var copy = iconButton("gl-support-copy", "copy", label("copy"), function () {
        navigator.clipboard.writeText(text.replace(/\*\*([^*\n]+)\*\*/g, "$1")).then(function () {
          copy.replaceChild(icon("done"), copy.firstChild);
          copy.title = label("copied");
          spoken.textContent = label("copied");
          setTimeout(function () {
            copy.replaceChild(icon("copy"), copy.firstChild);
            copy.title = label("copy");
          }, 2000);
        }, function () { /* the browser said no */ });
      });
      bar.appendChild(copy);
    }
    if (lastText) {
      var again = lastText;
      bar.appendChild(iconButton("gl-support-again", "again", label("again"), function () {
        ask(again);
      }));
    }
    if (bar.firstChild) el.appendChild(bar);
  }

  // paintReply fills an answer's element with a stored message of the
  // assistant: its text, or its questions with answers to press.
  function paintReply(el, m) {
    var text = el.querySelector(".gl-support-text");
    if (m.questions && m.questions.length) {
      paintBlocks(text, m.intro || "");
      addQuestions(el, m.questions);
      say([m.intro || ""].concat(m.questions.map(function (qn) { return qn.text; })).join("\n"));
    } else {
      paintBlocks(text, m.content || "");
      addActions(el, m.content || "");
      say(text.textContent);
    }
  }

  function appendMessage(m) {
    if (!m || m.id === undefined || m.id === null || shown[m.id]) return;
    var kind = typeClass(m);
    var at = Date.parse(m.created_at || "") || 0;
    var el = null;
    shown[m.id] = true;
    if (kind === "user") {
      closeQuestions(m.content || "");
      root.querySelectorAll(".gl-support-again").forEach(remove);
      lastText = m.recording_id ? "" : m.content || "";
      if (turn && !turn.userId && (!turn.text || turn.text === m.content)) {
        turn.userId = m.id;
        turn.storedAt = m.created_at;
        el = turn.bubble;
      }
      if (!el) {
        el = addLine(kind, whoLabel(m), m.content || "");
        // A spoken message is known only now: the steps go below it.
        if (turn && turn.userId === m.id) {
          turn.bubble = el;
          list.insertBefore(el, turn.work);
        }
      }
      addTick(el, at);
    } else if (kind === "ai") {
      clearError();
      if (halted) {
        drop(halted);
        halted = null;
      }
      if (turn && !turn.answered) {
        settle(turn, m);
      } else {
        el = addLine(kind, whoLabel(m), "");
        paintReply(el, m);
      }
    } else {
      el = addLine(kind, whoLabel(m), m.content || "");
      say(whoLabel(m) + ": " + (m.content || ""));
    }
    if (m.recording_id && el) {
      // Built from the endpoint, so it works however the routes are mounted.
      var audio = document.createElement("audio");
      audio.controls = true;
      audio.preload = "none";
      audio.src = endpoint + "/recordings/" + encodeURIComponent(m.recording_id);
      el.appendChild(audio);
    }
    if (kind === "ai" || kind === "agent") {
      answeredAt = Math.max(answeredAt, at);
      if (kind === "agent" && (!staffMsg || at >= staffMsg.at)) staffMsg = { id: m.id, at: at };
      if (!quiet && panel.hidden) launcher.classList.add("gl-support-unread");
    }
    follow();
    paintTicks();
    acknowledge();
  }

  // --- questions with answers to press ---

  // addQuestions shows what the assistant asks. One question with one answer
  // is sent when pressed; else the answers go out together. The user can
  // always type an answer of their own instead.
  function addQuestions(el, questions) {
    var single = questions.length === 1;
    var box = make("div", "gl-support-questions");
    var state = questions.map(function (qn) {
      var one = { text: qn.text, chosen: {}, own: null, buttons: [] };
      var part = make("div", "gl-support-question");
      part.setAttribute("role", "group");
      part.setAttribute("aria-label", qn.text);
      part.appendChild(make("p", "gl-support-asked", qn.text));
      if (qn.multiple) part.appendChild(make("p", "gl-support-hint", label("choose_several")));
      (qn.options || []).forEach(function (option) {
        var b = make("button", "gl-support-option", option);
        b.addEventListener("click", function () {
          if (single && !qn.multiple) return ask(option);
          var on = !one.chosen[option];
          if (!qn.multiple) one.chosen = {};
          if (on) one.chosen[option] = true;
          else delete one.chosen[option];
          paint();
        });
        if (!single || qn.multiple) b.setAttribute("aria-pressed", "false");
        one.buttons.push(b);
        part.appendChild(b);
      });
      if (!single) {
        one.own = make("input", "gl-support-own");
        one.own.type = "text";
        one.own.placeholder = label("own_answer");
        one.own.setAttribute("aria-label", qn.text + " " + label("own_answer"));
        one.own.addEventListener("input", paint);
        part.appendChild(one.own);
      }
      box.appendChild(part);
      return one;
    });

    function answerTo(one) {
      var parts = one.buttons.map(function (b) { return b.textContent; }).filter(function (o) { return one.chosen[o]; });
      if (one.own && one.own.value.trim()) parts.push(one.own.value.trim());
      return parts.join(", ");
    }

    var submit = null;
    if (!single || questions[0].multiple) {
      submit = make("button", "gl-support-primary", label("send"));
      submit.addEventListener("click", function () {
        ask(single ? answerTo(state[0]) : state.map(function (one) {
          return one.text + "\n" + (answerTo(one) || label("no_answer"));
        }).join("\n\n"));
      });
      box.appendChild(submit);
    }

    function paint() {
      state.forEach(function (one) {
        one.buttons.forEach(function (b) {
          var on = !!one.chosen[b.textContent];
          b.classList.toggle("gl-support-chosen", on);
          if (b.hasAttribute("aria-pressed")) b.setAttribute("aria-pressed", on ? "true" : "false");
        });
      });
      if (submit) submit.disabled = !state.some(function (one) { return answerTo(one); });
    }
    paint();

    el.appendChild(box);
    // Once answered, the card shows what was chosen and takes no more.
    openQuestions = function (text) {
      state.forEach(function (one) {
        var said = text;
        if (!single) {
          var from = text.indexOf(one.text + "\n");
          said = from < 0 ? "" : text.slice(from + one.text.length + 1).split("\n")[0];
        }
        one.chosen = {};
        one.buttons.forEach(function (b) {
          if ((", " + said + ", ").indexOf(", " + b.textContent + ", ") >= 0) one.chosen[b.textContent] = true;
        });
      });
      paint();
      box.querySelectorAll("button, input").forEach(function (c) { c.disabled = true; });
      remove(submit);
      state.forEach(function (one) {
        remove(one.own);
      });
    };
  }

  function closeQuestions(text) {
    if (openQuestions) openQuestions(text);
    openQuestions = null;
  }

  // --- ticks ---

  function addTick(el, at) {
    var tick = make("div", "gl-support-tick");
    tick.hidden = true;
    el.appendChild(tick);
    mine.push({ at: at, el: tick });
  }

  function receiptTime(key) {
    return (receipts && Date.parse(receipts[key] || "")) || 0;
  }

  function applyReceipts(r) {
    if (!r) return;
    receipts = receipts || {};
    // Receipts never move back, in whatever order they arrive.
    Object.keys(r).forEach(function (key) {
      if ((Date.parse(r[key]) || 0) >= receiptTime(key)) receipts[key] = r[key];
    });
    paintTicks();
    acknowledge();
  }

  function paintTicks() {
    // The assistant reads at once: only a person's reading says something.
    if (!receipts || (mode !== "live" && !staffMsg)) return;
    var read = Math.max(receiptTime("staff_read_at"), answeredAt);
    var delivered = receiptTime("staff_delivered_at");
    mine.forEach(function (m) {
      var state = read >= m.at ? "read" : delivered >= m.at ? "delivered" : "sent";
      m.el.hidden = false;
      m.el.className = "gl-support-tick gl-support-tick-" + state;
      m.el.textContent = state === "sent" ? "\u2713" : "\u2713\u2713";
      m.el.title = label("tick_" + state);
      m.el.setAttribute("role", "img");
      m.el.setAttribute("aria-label", label("tick_" + state));
    });
  }

  // acknowledge tells the server that a person's newest message arrived, or
  // was seen: the panel is open in a visible page.
  function acknowledge() {
    if (!receipts || !staffMsg || !ticketId) return;
    var read = !panel.hidden && document.visibilityState !== "hidden";
    if (receiptTime(read ? "user_read_at" : "user_delivered_at") >= staffMsg.at) return;
    var key = staffMsg.id + (read ? ":read" : "");
    if (acked === key || acked === staffMsg.id + ":read") return;
    acked = key;
    request("POST", "/tickets/" + encodeURIComponent(ticketId) + "/receipt", { message_id: staffMsg.id, read: read })
      .then(function (res) {
        if (!res.ok && acked === key) acked = "";
      })
      .catch(function () {
        if (acked === key) acked = "";
      });
  }

  function clearTicks() {
    receipts = null;
    mine = [];
    answeredAt = 0;
    staffMsg = null;
    acked = "";
  }

  document.addEventListener("visibilitychange", acknowledge);

  // --- a turn: the user's message until its answer ---

  // startTurn shows the message at once, and that the assistant is at work.
  // text is "" when it is not known yet: a spoken message, or a turn another
  // page started.
  function startTurn(text) {
    var t = {
      text: text,
      bubble: null, // the user's message
      userId: null, // its ID, once it is stored
      storedAt: "",
      work: make("div", "gl-support-work"),
      steps: [],
      out: null, // the answer
      raw: "",
      painting: 0,
      startedAt: Date.now(),
      answered: false, // the stored answer is shown
      stopping: false,
      abort: typeof AbortController === "undefined" ? null : new AbortController(),
      timer: null,
    };
    turn = t;
    if (text) t.bubble = addLine("user", label("you"), text);
    remove(hello);
    list.appendChild(t.work);
    if (mode !== "live") addStep(t, { kind: "thinking", label: label("thinking") });
    paintSend();
    scrollDown();
    return t;
  }

  function addStep(t, step) {
    var last = t.steps[t.steps.length - 1];
    if (last && last.kind === step.kind && last.label === step.label) return;
    t.steps.push(step);
    paintSteps(t);
  }

  function stepList(t, working) {
    var ol = make("ol", "gl-support-steps");
    t.steps.forEach(function (step, i) {
      var now = working && i === t.steps.length - 1;
      var li = make("li", now ? "gl-support-now" : "");
      li.appendChild(now ? make("span", "gl-support-dot") : icon("done"));
      li.appendChild(make("span", "", step.label));
      ol.appendChild(li);
    });
    return ol;
  }

  function paintSteps(t) {
    t.work.textContent = "";
    if (t.steps.length) t.work.appendChild(stepList(t, true));
    follow();
  }

  function count(key, n) {
    return label(key + (n === 1 ? "_one" : "_other"), { n: n });
  }

  // foldSteps leaves one line that opens to what the assistant did.
  function foldSteps(t) {
    t.work.textContent = "";
    if (!t.steps.length) return;
    var details = make("details");
    var seconds = Math.max(1, Math.round((Date.now() - t.startedAt) / 1000));
    var summary = make("summary", "", label("worked", { time: count("second", seconds), steps: count("step", t.steps.length) }));
    summary.appendChild(icon("more"));
    details.appendChild(summary);
    details.appendChild(stepList(t, false));
    t.work.appendChild(details);
  }

  function outOf(t) {
    if (!t.out) {
      foldSteps(t);
      t.out = addLine("ai", label("ai"), "");
      list.insertBefore(t.out, t.work.nextSibling);
    }
    return t.out;
  }

  function paintText(t) {
    if (t.painting) return;
    t.painting = requestAnimationFrame(function () {
      t.painting = 0;
      if (t.answered || !t.raw) return;
      var text = outOf(t).querySelector(".gl-support-text");
      // A bold word still being written shows without its stars.
      var lines = t.raw.split("\n");
      var last = lines.pop().replace(/([^*])\*$/, "$1");
      if (last.split("**").length % 2 === 0) last = last.replace(/\*\*([^*]*)$/, "$1");
      paintBlocks(text, lines.concat(last).join("\n"));
      var end = text.lastElementChild || text;
      if (/^[OU]L$/.test(end.tagName) && end.lastElementChild) end = end.lastElementChild;
      end.appendChild(make("span", "gl-support-caret"));
      follow();
    });
  }

  function onLive(t, name, data) {
    if (name === "message") {
      if (data.ticket && data.ticket.id && !ticketId) remember(data.ticket.id);
      applyTicket(data.ticket);
      appendMessage(data.message);
      if (t.stopping) stopTurn();
    } else if (t.answered) {
      return; // the stored answer came over the other connection
    } else if (name === "step") {
      addStep(t, data);
    } else if (name === "text") {
      t.raw += data.text;
      paintText(t);
    } else if (name === "clear") {
      t.raw = "";
      remove(t.out);
      t.out = null;
      paintSteps(t);
    }
  }

  // settle puts the stored answer in the place of the live one.
  function settle(t, m) {
    t.answered = true;
    paintReply(outOf(t), m);
  }

  function drop(t) {
    remove(t.work);
    remove(t.out);
  }

  function endTurn(t) {
    clearTimeout(t.timer);
    if (turn !== t) return false;
    turn = null;
    if (!t.answered) drop(t); // a person answers, or a notice says why not
    paintSend();
    follow();
    return true;
  }

  function takeResult(data) {
    if (!data) return;
    // POST /tickets returns the whole ticket; message and voice replies
    // return only its mode and status.
    if (data.ticket && data.ticket.id) adopt(data.ticket);
    else if (data.ticket) applyTicket(data.ticket);
    appendMessage(data.message);
    appendMessage(data.reply);
    appendMessage(data.notice);
  }

  // run sends what starts a turn and shows how it goes. retry sends it again.
  function run(path, body, text, retry) {
    clearError();
    halted = null;
    var t = startTurn(text);
    return requestLive(path, body, t.abort && t.abort.signal, function (name, data) {
      if (turn === t) onLive(t, name, data);
    })
      .then(function (res) {
        if (turn !== t) return;
        if (!res.ok) return failTurn(t, res, retry);
        takeResult(res.data);
        endTurn(t);
        // A notice instead of an answer: a person can still help.
        if (visitor && !t.stopping && res.data && res.data.reply && res.data.reply.sender_type === "system") showContact();
        if (res.data && res.data.walk) {
          document.dispatchEvent(new CustomEvent("gl-support:walk", { detail: res.data.walk }));
        }
        return true;
      })
      .catch(function () {
        if (turn === t) failTurn(t, { status: 0, data: null }, retry);
      });
  }

  // failTurn says why there is no answer, and loses nothing the user wrote.
  function failTurn(t, res, retry) {
    var code = (res.data && res.data.error) || "";
    var stored = t.userId;
    endTurn(t);
    if (t.answered) return;
    if (code === "voice_unavailable") {
      addLine("system", label("system"), (res.data && res.data.notice) || label("error"));
      micBtn.hidden = true;
      return;
    }
    if (!stored && res.status >= 400 && res.status < 500) {
      // Refused: the text goes back where it can be changed.
      remove(t.bubble);
      if (t.text && !input.value.trim()) {
        input.value = t.text;
        fit();
      }
      if (code === "message_too_long") {
        showError(maxMessageLen ? label("too_long", { max: maxMessageLen }) : label("error"));
      } else if (code === "chat_limit") {
        showContact(false, label("chat_limit"));
      } else if (res.status === 429) {
        showError(label("rate_limited", { seconds: Math.max(1, parseInt(res.retryAfter, 10) || 60) }));
      } else {
        showError(label("error"));
      }
      return;
    }
    var again = function () {
      remove(t.bubble);
      retry();
    };
    var fail = function () {
      showError(res.status === 0 ? label("offline") : label("error"), stored ? recover : again);
    };
    // The server finishes an answer whose connection broke: look for it
    // before the question is asked once more.
    var recover = function () {
      var id = ticketId;
      return resync().then(function (state) {
        if (turn || id !== ticketId || state === "answered") return;
        if (state === "gone") {
          ticketId = "";
          again();
        } else if (state === "waiting" && res.status === 0 && !t.awaited) {
          t.awaited = true;
          awaitReply({ id: stored, created_at: t.storedAt }, fail);
        } else if (state === "waiting") {
          again();
        } else {
          fail();
        }
      });
    };
    if (!stored) return fail();
    if (!source) connect();
    if (res.status === 0) recover();
    else fail();
  }

  // showError puts a card where the answer would be. With retry it has a
  // button to try again.
  function showError(text, retry) {
    clearError();
    remove(hello);
    var card = make("div", "gl-support-msg gl-support-msg-error");
    if (retry) card.appendChild(make("strong", "", label("no_reply")));
    card.appendChild(make("p", "gl-support-text", text));
    if (retry) {
      var b = make("button", "gl-support-primary gl-support-retry", label("retry"));
      b.addEventListener("click", function () {
        if (turn) return;
        clearError();
        retry();
        focusInput();
      });
      card.appendChild(b);
    }
    list.appendChild(card);
    errorLine = card;
    say(card.firstChild.textContent + " " + text);
    follow();
  }

  // stopTurn asks the server to stop. The message must be stored first: the
  // click is remembered until then.
  function stopTurn() {
    var t = turn;
    if (!t) return;
    t.stopping = true;
    paintSend();
    if (!ticketId || (!t.userId && t.text)) return;
    request("POST", "/tickets/" + encodeURIComponent(ticketId) + "/stop")
      .then(function (res) {
        return !!(res.ok && res.data && res.data.stopped);
      })
      .catch(function () {
        return false;
      })
      .then(function (stopped) {
        if (stopped || turn !== t || t.answered) return;
        // Nothing to stop here: another process writes it, or it just ended.
        if (t.abort) t.abort.abort();
        var said = t.raw;
        t.answered = !!said; // keeps what is there
        if (said) paintBlocks(outOf(t).querySelector(".gl-support-text"), said);
        endTurn(t);
        halted = t;
        addLine("system", label("system"), label("stopped"));
      });
  }

  // awaitReply shows that the assistant is at work on the stored message m,
  // whose turn another page started or whose connection broke. The answer
  // comes with the live updates; giveUp is called when it does not.
  function awaitReply(m, giveUp) {
    if (turn || mode === "live") return;
    var age = Math.max(0, Date.now() - (Date.parse(m.created_at || "") || 0));
    if (age > AWAIT_REPLY) return giveUp();
    var t = startTurn("");
    t.userId = m.id;
    t.startedAt -= age;
    t.timer = setTimeout(function () {
      if (!endTurn(t)) return;
      resync().then(function (state) {
        if (!turn && state !== "answered") giveUp();
      });
    }, AWAIT_REPLY - age);
  }

  // leaveTurn lets the server finish a turn nobody watches here any more.
  function leaveTurn() {
    var t = turn;
    turn = null;
    halted = null;
    if (!t) return;
    clearTimeout(t.timer);
    if (t.abort) t.abort.abort();
    paintSend();
  }

  // --- composer ---

  function paintSend() {
    var busy = !!turn;
    sendBtn.classList.toggle("gl-support-stop", busy);
    sendBtn.disabled = busy ? turn.stopping : !input.value.trim();
    var text = label(busy ? "stop_reply" : "send");
    sendBtn.setAttribute("aria-label", text);
    sendBtn.title = text;
    micBtn.disabled = busy || !ticketId;
    humanBtn.disabled = busy;
  }

  // fit grows the field with its text, up to the height the stylesheet sets.
  function fit() {
    input.style.height = "auto";
    if (input.scrollHeight) input.style.height = input.scrollHeight + "px";
    paintSend();
  }

  function focusInput() {
    // On a touch screen the keyboard would cover the answer.
    if (window.matchMedia && matchMedia("(pointer: coarse)").matches) return;
    input.focus();
  }

  function tooLong(text) {
    if (!maxMessageLen || Array.from(text).length <= maxMessageLen) return false;
    showError(label("too_long", { max: maxMessageLen }));
    return true;
  }

  function ask(text) {
    text = (text || "").trim();
    if (!text || turn || recorder || tooLong(text)) return Promise.resolve(false);
    showEarlier(false);
    focusInput();
    var again = function () {
      return ticketId
        ? run("/tickets/" + encodeURIComponent(ticketId) + "/messages", { message: text }, text, again)
        : run("/tickets", { message: text, language: lang }, text, again);
    };
    return again();
  }

  function submit() {
    var text = input.value.trim();
    if (!text) return;
    var typed = input.value;
    (ready || Promise.resolve()).then(function () {
      if (turn || recorder || input.value !== typed || tooLong(text)) return;
      input.value = "";
      fit();
      ask(text);
    });
  }

  form.addEventListener("submit", function (e) {
    e.preventDefault();
    if (turn) stopTurn();
    else submit();
  });
  input.addEventListener("input", fit);
  input.addEventListener("keydown", function (e) {
    // While a word is being composed, Enter belongs to the input method.
    if (e.key !== "Enter" || e.shiftKey || e.isComposing || e.keyCode === 229) return;
    e.preventDefault();
    if (!turn) submit(); // the text waits while the assistant answers
  });
  form.addEventListener("click", function (e) {
    if (e.target === form) input.focus();
  });

  function toHuman() {
    clearError();
    return request("POST", "/tickets/" + encodeURIComponent(ticketId) + "/human")
      .then(function (res) {
        if (!res.ok) throw new Error("human");
        if (res.data && res.data.ticket) {
          (res.data.ticket.messages || []).forEach(appendMessage);
          applyTicket(res.data.ticket);
        }
      })
      .catch(function () {
        showError(label("error"));
      });
  }

  // showContact asks a visitor how a person can reach them. Nobody may be
  // there to take over the chat, and this works without the assistant too.
  // why replaces the line that says what happens with the details.
  function showContact(focus, why) {
    remove(contactForm);
    var box = make("form", "gl-support-contact");
    box.noValidate = true; // the server checks, and says it in the chat's language
    box.appendChild(make("strong", "", label("contact")));
    box.appendChild(make("p", "gl-support-hint", why || label("contact_intro")));
    var fields = {};
    [["name", "text", "name"], ["phone", "tel", "tel"], ["email", "email", "email"], ["note", "text", "off"]].forEach(function (f) {
      var field = make("label", "", label("contact_" + f[0]));
      var el = make("input", "gl-support-own");
      el.type = f[1];
      el.name = f[0];
      el.autocomplete = f[2];
      el.dir = "auto";
      field.appendChild(el);
      box.appendChild(field);
      fields[f[0]] = el;
    });
    var problem = make("p", "gl-support-problem");
    problem.setAttribute("role", "alert");
    problem.hidden = true;
    box.appendChild(problem);
    var submitBtn = make("button", "gl-support-primary", label("contact_send"));
    submitBtn.type = "submit";
    box.appendChild(submitBtn);
    box.addEventListener("submit", function (e) {
      e.preventDefault();
      if (submitBtn.disabled) return;
      var body = { language: lang };
      Object.keys(fields).forEach(function (k) { body[k] = fields[k].value.trim(); });
      submitBtn.disabled = true;
      problem.hidden = true;
      var viewNow = view;
      var path = ticketId ? "/tickets/" + encodeURIComponent(ticketId) + "/contact" : "/contact";
      request("POST", path, body)
        .catch(function () { return { ok: false, data: null }; })
        .then(function (res) {
          submitBtn.disabled = false;
          if (view !== viewNow) return;
          if (res.ok && res.data && res.data.ticket) {
            remove(box);
            if (contactForm === box) contactForm = null;
            clearError();
            adopt(res.data.ticket);
            scrollDown();
            return;
          }
          var code = (res.data && res.data.error) || "";
          problem.textContent = code === "bad_contact" ? label("contact_bad")
            : res.status === 429 ? label("rate_limited", { seconds: Math.max(1, parseInt(res.retryAfter, 10) || 60) }) : label("error");
          problem.hidden = false;
          follow();
        });
    });
    remove(hello);
    list.appendChild(box);
    contactForm = box;
    if (why) say(why);
    scrollDown();
    if (focus) fields.name.focus();
  }

  humanBtn.addEventListener("click", function () {
    (ready || Promise.resolve()).then(function () {
      if (turn) return;
      if (visitor) return showContact(true);
      if (ticketId) return toHuman();
      // A conversation starts with a message, so this one says it.
      return ask(label("human")).then(function (ok) {
        if (ok && ticketId && mode !== "live") return toHuman();
      });
    });
  });

  // --- conversations ---

  function applyTicket(t) {
    if (!t) return;
    if (t.mode) mode = t.status === "closed" || t.status === "resolved" ? "ai" : t.mode;
    humanBtn.hidden = mode === "live";
    applyReceipts(t.receipts);
  }

  function connect() {
    if (source) {
      source.close();
      source = null;
    }
    if (!ticketId || typeof EventSource === "undefined") return;
    var channel = "private-support.ticket." + ticketId;
    var es = new EventSource(endpoint + "/events?channel=" + encodeURIComponent(channel));
    var dropped = false;
    source = es;
    // After the stream drops and comes back, fetch what was missed.
    es.addEventListener("error", function () {
      dropped = true;
    });
    es.addEventListener("open", function () {
      if (!dropped || source !== es) return;
      dropped = false;
      resync();
    });
    function on(name, take) {
      es.addEventListener(name, function (e) {
        if (source !== es) return;
        try {
          take(JSON.parse(e.data));
        } catch (err) {
          /* ignore a malformed event */
        }
      });
    }
    on("message", function (m) {
      appendMessage(m);
      // An awaited answer has no request that ends its turn.
      if (turn && turn.timer && typeClass(m) !== "user") endTurn(turn);
    });
    on("receipts", applyReceipts);
    on("ticket", applyTicket);
  }

  // resync shows messages missed while the event stream was down. Messages
  // already shown are skipped by appendMessage. It resolves to "answered"
  // when the user's newest message has an answer, "waiting" when not, "gone"
  // when there is no such conversation, and "" when that is not known.
  function resync() {
    var id = ticketId;
    if (!id) return Promise.resolve("");
    return request("GET", "/tickets/" + encodeURIComponent(id))
      .then(function (res) {
        if (id !== ticketId) return "";
        if (res.status === 404) return "gone";
        if (!res.ok || !res.data || !res.data.ticket) return "";
        var messages = res.data.ticket.messages || [];
        messages.forEach(appendMessage);
        applyTicket(res.data.ticket);
        var last = messages[messages.length - 1];
        return last && typeClass(last) !== "user" ? "answered" : "waiting";
      })
      .catch(function () {
        return ""; // the next reconnect tries again
      });
  }

  function remember(id) {
    ticketId = id;
    try {
      sessionStorage.setItem(storageKey, id);
    } catch (e) {
      /* storage may be blocked */
    }
  }

  function adopt(ticket) {
    var same = ticketId === ticket.id && source;
    remember(ticket.id);
    (ticket.messages || []).forEach(appendMessage);
    applyTicket(ticket);
    paintSend();
    if (!same) connect();
  }

  function stamp(t) {
    var n = Date.parse(t.updated_at || t.created_at || "");
    return isNaN(n) ? 0 : n;
  }

  function newestFirst(a, b) {
    return stamp(b) - stamp(a);
  }

  // blank empties the panel for another conversation.
  function blank() {
    view++;
    dropRecording();
    leaveTurn();
    if (source) source.close();
    source = null;
    ticketId = "";
    mode = "ai";
    shown = {};
    openQuestions = null;
    lastText = "";
    errorLine = null;
    contactForm = null;
    clearTicks();
    list.textContent = "";
    humanBtn.hidden = false;
    paintSend();
    scrollDown();
  }

  function startNew() {
    blank();
    try {
      sessionStorage.removeItem(storageKey);
    } catch (e) {
      /* storage may be blocked */
    }
    list.appendChild(hello);
    showEarlier(false);
    list.scrollTop = 0;
  }

  // openTicket shows a conversation from the server.
  function openTicket(id) {
    blank();
    showEarlier(false);
    var mineNow = view;
    list.setAttribute("aria-busy", "true");
    return request("GET", "/tickets/" + encodeURIComponent(id))
      .then(function (res) {
        if (view !== mineNow) return;
        if (!res.ok || !res.data || !res.data.ticket) throw new Error("ticket");
        quiet = true;
        try {
          adopt(res.data.ticket);
        } finally {
          quiet = false;
        }
        var last = (res.data.ticket.messages || []).slice(-1)[0];
        if (last && typeClass(last) === "user") awaitReply(last, function () {});
        scrollDown();
      })
      .catch(function () {
        if (view === mineNow) showError(label("error"));
      })
      .then(function () {
        list.removeAttribute("aria-busy");
      });
  }

  // load picks up the conversation of this browser tab, else one that is
  // recent or with a person; else it offers a new one.
  function load() {
    var stored = "";
    try {
      stored = sessionStorage.getItem(storageKey) || "";
    } catch (e) {
      stored = "";
    }
    request("GET", "/config")
      .then(function (res) {
        if (!res.ok || !res.data) return;
        maxMessageLen = res.data.max_message_len || 0;
        maxRecordingSeconds = res.data.max_recording_seconds || maxRecordingSeconds;
        if (res.data.voice === false) micBtn.hidden = true;
      })
      .catch(function () {
        /* the server still checks every message */
      });
    var mineNow = view;
    return request("GET", "/tickets")
      .then(function (res) {
        if (view !== mineNow) return; // the user chose already
        if (!res.ok || !res.data) throw new Error("list");
        var open = (res.data.tickets || []).filter(function (t) {
          return t.status !== "closed";
        });
        var pick =
          open.filter(function (t) {
            return t.id === stored;
          })[0] ||
          open.sort(newestFirst).filter(function (t) {
            return Date.now() - stamp(t) < RESUME_WITHIN || (t.mode === "live" && t.status !== "resolved");
          })[0];
        if (pick) return openTicket(pick.id);
        startNew();
      })
      .catch(function () {
        ready = null;
        showError(label("error"));
      });
  }

  // --- earlier chats ---

  function showEarlier(on) {
    earlier.hidden = !on;
    list.hidden = on;
    form.hidden = on;
    if (on) jump.hidden = true;
    earlierBtn.setAttribute("aria-expanded", on ? "true" : "false");
  }

  function when(t) {
    try {
      return new Intl.DateTimeFormat(lang, { dateStyle: "medium", timeStyle: "short" }).format(new Date(stamp(t)));
    } catch (e) {
      return new Date(stamp(t)).toLocaleString();
    }
  }

  function listEarlier() {
    showEarlier(true);
    earlier.textContent = "";
    earlier.appendChild(make("h3", "", label("conversations")));
    request("GET", "/tickets")
      .then(function (res) {
        if (!res.ok || !res.data) throw new Error("list");
        var tickets = (res.data.tickets || []).sort(newestFirst);
        if (!tickets.length) earlier.appendChild(make("p", "gl-support-hint", label("no_conversations")));
        tickets.forEach(function (t) {
          var b = make("button", "gl-support-row");
          b.appendChild(make("span", "gl-support-subject", t.subject || label("title")));
          b.appendChild(make("span", "gl-support-hint", when(t)));
          if (t.id === ticketId) b.setAttribute("aria-current", "true");
          b.addEventListener("click", function () {
            if (t.id === ticketId) showEarlier(false);
            else openTicket(t.id);
            focusInput();
          });
          earlier.appendChild(b);
        });
      })
      .catch(function () {
        earlier.appendChild(make("p", "gl-support-hint", label("error")));
      });
  }

  earlierBtn.addEventListener("click", function () {
    if (earlier.hidden) listEarlier();
    else showEarlier(false);
  });
  newBtn.addEventListener("click", function () {
    startNew();
    focusInput();
  });
  hello.querySelectorAll(".gl-support-suggestion").forEach(function (b) {
    b.addEventListener("click", function () {
      ask(b.textContent);
    });
  });

  // --- voice ---

  function stopTracks() {
    if (recStream) {
      recStream.getTracks().forEach(function (t) {
        t.stop();
      });
    }
    recStream = null;
  }

  function setRecording(on) {
    micBtn.classList.toggle("gl-support-recording", on);
    micBtn.setAttribute("aria-pressed", on ? "true" : "false");
    var text = on ? label("stop") : label("record");
    micBtn.setAttribute("aria-label", text);
    micBtn.title = text;
  }

  function dropRecording() {
    if (!recorder) return;
    discardRecording = true;
    finishRecording();
  }

  function uploadVoice(blob, seconds) {
    var path = "/tickets/" + encodeURIComponent(ticketId) + "/voice";
    var again = function () {
      var fd = new FormData();
      fd.append("audio", blob, "voice." + (/ogg/.test(blob.type) ? "ogg" : /mp4/.test(blob.type) ? "m4a" : "webm"));
      fd.append("duration", String(Math.round(seconds * 10) / 10));
      fd.append("language", lang);
      return run(path, fd, "", again);
    };
    return again();
  }

  function finishRecording() {
    if (!recorder) return;
    var r = recorder;
    if (r.state !== "inactive") r.stop();
  }

  function startRecording() {
    if (!ticketId || turn) return;
    navigator.mediaDevices
      .getUserMedia({ audio: true })
      .then(function (stream) {
        recStream = stream;
        if (!ticketId) {
          // The chat was closed while the browser asked for the microphone.
          stopTracks();
          return;
        }
        recChunks = [];
        recorder = new MediaRecorder(stream);
        recorder.addEventListener("dataavailable", function (e) {
          if (e.data && e.data.size > 0) recChunks.push(e.data);
        });
        recorder.addEventListener("stop", function () {
          clearTimeout(recTimer);
          var seconds = (Date.now() - recStart) / 1000;
          var type = (recorder && recorder.mimeType) || "audio/webm";
          var blob = new Blob(recChunks, { type: type.indexOf("audio/") === 0 ? type : "audio/webm" });
          var discard = discardRecording || !ticketId;
          discardRecording = false;
          recorder = null;
          recChunks = [];
          stopTracks();
          setRecording(false);
          if (discard) {
            // The chat was closed while recording: drop the audio.
            return;
          }
          if (blob.size > 0) uploadVoice(blob, Math.min(seconds, maxRecordingSeconds));
        });
        recStart = Date.now();
        recorder.start();
        setRecording(true);
        recTimer = setTimeout(finishRecording, maxRecordingSeconds * 1000);
      })
      .catch(function () {
        stopTracks();
        recorder = null;
        micBtn.hidden = true;
      });
  }

  if (!window.MediaRecorder || !navigator.mediaDevices || !navigator.mediaDevices.getUserMedia) {
    micBtn.hidden = true;
  } else {
    micBtn.disabled = true;
    micBtn.addEventListener("click", function () {
      if (recorder) finishRecording();
      else startRecording();
    });
  }

  // --- panel ---

  function openPanel() {
    panel.hidden = false;
    launcher.setAttribute("aria-expanded", "true");
    launcher.classList.remove("gl-support-unread");
    root.classList.add("gl-support-open");
    if (!ready) ready = load();
    acknowledge();
    fit();
    follow();
    if (window.matchMedia && matchMedia("(pointer: coarse)").matches) panel.focus();
    else input.focus();
  }

  function hidePanel() {
    panel.hidden = true;
    launcher.setAttribute("aria-expanded", "false");
    root.classList.remove("gl-support-open");
  }

  function closePanel() {
    dropRecording();
    hidePanel();
    launcher.focus();
  }

  function makeBig(on) {
    root.classList.toggle("gl-support-big", on);
    var text = label(on ? "smaller" : "bigger");
    bigBtn.setAttribute("aria-label", text);
    bigBtn.title = text;
    try {
      sessionStorage.setItem(bigKey, on ? "1" : "");
    } catch (e) {
      /* storage may be blocked */
    }
  }

  launcher.addEventListener("click", function () {
    if (panel.hidden) openPanel();
    else hidePanel();
  });
  closeBtn.addEventListener("click", closePanel);
  bigBtn.addEventListener("click", function () {
    makeBig(!root.classList.contains("gl-support-big"));
    follow();
  });
  panel.addEventListener("keydown", function (e) {
    if (e.key !== "Escape" || e.isComposing) return;
    e.stopPropagation();
    if (!earlier.hidden) showEarlier(false);
    else closePanel();
  });
  try {
    if (sessionStorage.getItem(bigKey)) makeBig(true);
  } catch (e) {
    /* storage may be blocked */
  }

  // On a phone the panel fills what the keyboard leaves free.
  if (window.visualViewport) {
    var fill = function () {
      root.style.setProperty("--gl-support-height", window.visualViewport.height + "px");
      root.style.setProperty("--gl-support-top", window.visualViewport.offsetTop + "px");
      if (!panel.hidden) follow();
    };
    window.visualViewport.addEventListener("resize", fill);
    window.visualViewport.addEventListener("scroll", fill);
    fill();
  }

  remove(hello);
  hello.hidden = false;
  paintSend();

  // --- guide ---

  // The guide overlay lives in its own script and stylesheet, loaded once
  // when the page mounts the guide routes. It talks to the chat through
  // document events: the chat sends "gl-support:walk", the overlay sends
  // "gl-support:minimize" and "gl-support:restore".
  document.addEventListener("gl-support:minimize", hidePanel);
  document.addEventListener("gl-support:restore", openPanel);

  var guideEndpoint = (root.getAttribute("data-guide-endpoint") || "").replace(/\/+$/, "");
  if (guideEndpoint && root.getAttribute("data-guide-loaded") !== "1") {
    root.setAttribute("data-guide-loaded", "1");
    var guideCSS = document.createElement("link");
    guideCSS.rel = "stylesheet";
    guideCSS.href = guideEndpoint + "/guide.css";
    document.head.appendChild(guideCSS);
    var guideJS = document.createElement("script");
    guideJS.src = guideEndpoint + "/guide.js";
    guideJS.defer = true;
    document.head.appendChild(guideJS);
  }
})();
