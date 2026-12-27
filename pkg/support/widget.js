/* GoLaravel support chat widget. No framework, no build step. */
(function () {
  "use strict";

  var root = document.getElementById("gl-support");
  if (!root || root.getAttribute("data-ready") === "1") return;
  root.setAttribute("data-ready", "1");

  var endpoint = (root.getAttribute("data-endpoint") || "").replace(/\/+$/, "");
  var lang = root.getAttribute("data-lang") || "en";
  var labels = {};
  try {
    labels = JSON.parse(root.getAttribute("data-labels") || "{}");
  } catch (e) {
    labels = {};
  }

  var MAX_RECORDING_SECONDS = 120;
  var storageKey = "gl-support-ticket:" + endpoint;

  function q(sel) {
    return root.querySelector(sel);
  }
  var launcher = q(".gl-support-launcher");
  var panel = q(".gl-support-panel");
  var list = q(".gl-support-messages");
  var typing = q(".gl-support-typing");
  var form = q(".gl-support-form");
  var input = q(".gl-support-input");
  var sendBtn = q(".gl-support-send");
  var micBtn = q(".gl-support-mic");
  var humanBtn = q(".gl-support-human");
  var minimizeBtn = q(".gl-support-minimize");
  var closeBtn = q(".gl-support-close");

  var ticketId = "";
  var shown = {};
  var busy = false;
  var loaded = false;
  var source = null;
  var recorder = null;
  var recStream = null;
  var recChunks = [];
  var recStart = 0;
  var recTimer = null;
  var discardRecording = false;
  var errorLine = null;

  // Ticks: how far each of the user's messages got. receipts stays null when
  // the server keeps none, and then no ticks show.
  var receipts = null;
  var mine = []; // {at, el} per message of the user
  var answeredAt = 0; // when the newest answer was written
  var staffMsg = null; // the newest message of a person
  var acked = ""; // the last receipt sent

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

  function request(method, path, body) {
    var headers = { Accept: "application/json" };
    var token = csrfToken();
    if (token) headers["X-XSRF-TOKEN"] = token;
    var opts = { method: method, headers: headers, credentials: "same-origin" };
    if (body instanceof FormData) {
      opts.body = body;
    } else if (body !== undefined) {
      headers["Content-Type"] = "application/json";
      opts.body = JSON.stringify(body);
    }
    return fetch(endpoint + path, opts).then(function (res) {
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

  // --- rendering ---

  function whoLabel(m) {
    switch (m.sender_type) {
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

  function scrollDown() {
    list.scrollTop = list.scrollHeight;
  }

  function clearError() {
    if (errorLine && errorLine.parentNode) errorLine.parentNode.removeChild(errorLine);
    errorLine = null;
  }

  // The assistant marks bold words with two stars. They become <strong>
  // elements; everything else stays plain text, never markup.
  function paintAnswer(el, text) {
    var parts = text.split(/\*\*([^\s*](?:[^*\n]*[^\s*])?)\*\*/);
    for (var i = 0; i < parts.length; i++) {
      if (!parts[i]) continue;
      var node = document.createTextNode(parts[i]);
      if (i % 2 === 1) {
        var strong = document.createElement("strong");
        strong.appendChild(node);
        node = strong;
      }
      el.appendChild(node);
    }
  }

  function addLine(kind, who, text) {
    var el = document.createElement("div");
    el.className = "gl-support-msg gl-support-msg-" + kind;
    var w = document.createElement("div");
    w.className = "gl-support-who";
    w.textContent = who;
    var t = document.createElement("div");
    t.className = "gl-support-text";
    if (kind === "ai") paintAnswer(t, text);
    else t.textContent = text;
    el.appendChild(w);
    el.appendChild(t);
    list.appendChild(el);
    scrollDown();
    return el;
  }

  function showError(text) {
    clearError();
    errorLine = addLine("error", label("system"), text || label("error"));
  }

  function appendMessage(m) {
    if (!m || m.id === undefined || m.id === null || shown[m.id]) return;
    shown[m.id] = true;
    var el = addLine(typeClass(m), whoLabel(m), m.content || "");
    if (m.recording_id) {
      // Built from the endpoint, so it works however the routes are mounted.
      var audio = document.createElement("audio");
      audio.controls = true;
      audio.preload = "none";
      audio.src = endpoint + "/recordings/" + encodeURIComponent(m.recording_id);
      el.appendChild(audio);
    }
    var at = Date.parse(m.created_at || "") || 0;
    var kind = typeClass(m);
    if (kind === "user") {
      var tick = document.createElement("div");
      tick.className = "gl-support-tick";
      tick.hidden = true;
      el.appendChild(tick);
      mine.push({ at: at, el: tick });
    } else if (kind === "ai" || kind === "agent") {
      answeredAt = Math.max(answeredAt, at);
      if (kind === "agent" && (!staffMsg || at >= staffMsg.at)) staffMsg = { id: m.id, at: at };
    }
    paintTicks();
    acknowledge();
  }

  // --- ticks ---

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
    if (!receipts) return;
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

  function setBusy(on) {
    busy = on;
    input.disabled = on;
    sendBtn.disabled = on;
    micBtn.disabled = on || !ticketId;
    typing.hidden = !on;
    if (on) scrollDown();
  }

  function applyTicket(t) {
    if (!t) return;
    humanBtn.hidden = t.mode === "live" || t.status === "closed" || t.status === "resolved";
    applyReceipts(t.receipts);
  }

  // --- ticket loading and live updates ---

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
    es.addEventListener("message", function (e) {
      try {
        appendMessage(JSON.parse(e.data));
      } catch (err) {
        /* ignore a malformed event */
      }
    });
    es.addEventListener("receipts", function (e) {
      try {
        applyReceipts(JSON.parse(e.data));
      } catch (err) {
        /* ignore a malformed event */
      }
    });
    es.addEventListener("ticket", function (e) {
      try {
        applyTicket(JSON.parse(e.data));
      } catch (err) {
        /* ignore a malformed event */
      }
    });
  }

  // resync shows messages missed while the event stream was down. Messages
  // already shown are skipped by appendMessage.
  function resync() {
    var id = ticketId;
    if (!id) return;
    request("GET", "/tickets/" + encodeURIComponent(id))
      .then(function (res) {
        if (id !== ticketId || !res.ok || !res.data || !res.data.ticket) return;
        (res.data.ticket.messages || []).forEach(appendMessage);
        applyTicket(res.data.ticket);
      })
      .catch(function () {
        /* the next reconnect tries again */
      });
  }

  function adopt(ticket) {
    ticketId = ticket.id;
    try {
      sessionStorage.setItem(storageKey, ticketId);
    } catch (e) {
      /* storage may be blocked */
    }
    (ticket.messages || []).forEach(appendMessage);
    applyTicket(ticket);
    micBtn.disabled = busy;
    connect();
  }

  function stamp(t) {
    var n = Date.parse(t.updated_at || t.created_at || "");
    return isNaN(n) ? 0 : n;
  }

  function load() {
    loaded = true;
    shown = {};
    clearTicks();
    list.textContent = "";
    errorLine = null;
    setBusy(true);
    return request("GET", "/tickets")
      .then(function (res) {
        if (!res.ok || !res.data) throw new Error("list");
        var open = (res.data.tickets || []).filter(function (t) {
          return t.status !== "closed";
        });
        if (!open.length) return null;
        var stored = "";
        try {
          stored = sessionStorage.getItem(storageKey) || "";
        } catch (e) {
          stored = "";
        }
        var pick = open.filter(function (t) {
          return t.id === stored;
        })[0];
        if (!pick) {
          open.sort(function (a, b) {
            return stamp(b) - stamp(a);
          });
          pick = open[0];
        }
        return request("GET", "/tickets/" + encodeURIComponent(pick.id));
      })
      .then(function (res) {
        if (res && res.ok && res.data && res.data.ticket) adopt(res.data.ticket);
      })
      .catch(function () {
        loaded = false;
        showError();
      })
      .then(function () {
        setBusy(false);
      });
  }

  // --- sending ---

  function takeResult(data) {
    if (!data) return;
    // POST /tickets returns the whole ticket; message and voice replies
    // return only its mode and status.
    if (data.ticket && data.ticket.id) adopt(data.ticket);
    else if (data.ticket) applyTicket(data.ticket);
    appendMessage(data.message);
    appendMessage(data.reply);
    appendMessage(data.notice);
    if (data.walk) {
      document.dispatchEvent(new CustomEvent("gl-support:walk", { detail: data.walk }));
    }
  }

  function send(text) {
    clearError();
    setBusy(true);
    var req = ticketId
      ? request("POST", "/tickets/" + encodeURIComponent(ticketId) + "/messages", { message: text })
      : request("POST", "/tickets", { message: text, language: lang });
    return req
      .then(function (res) {
        if (!res.ok) {
          showError();
          return;
        }
        takeResult(res.data);
        input.value = "";
      })
      .catch(function () {
        showError();
      })
      .then(function () {
        setBusy(false);
        input.focus();
      });
  }

  form.addEventListener("submit", function (e) {
    e.preventDefault();
    if (busy) return;
    var text = input.value.trim();
    if (!text) return;
    send(text);
  });

  humanBtn.addEventListener("click", function () {
    if (!ticketId || busy) return;
    clearError();
    request("POST", "/tickets/" + encodeURIComponent(ticketId) + "/human")
      .then(function (res) {
        if (!res.ok) {
          showError();
          return;
        }
        if (res.data && res.data.ticket) {
          (res.data.ticket.messages || []).forEach(appendMessage);
          applyTicket(res.data.ticket);
        }
      })
      .catch(function () {
        showError();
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

  function uploadVoice(blob, seconds) {
    clearError();
    setBusy(true);
    var fd = new FormData();
    fd.append("audio", blob, "voice." + (/ogg/.test(blob.type) ? "ogg" : /mp4/.test(blob.type) ? "m4a" : "webm"));
    fd.append("duration", String(Math.round(seconds * 10) / 10));
    fd.append("language", lang);
    return request("POST", "/tickets/" + encodeURIComponent(ticketId) + "/voice", fd)
      .then(function (res) {
        if (res.status === 503 && res.data && res.data.error === "voice_unavailable") {
          addLine("system", label("system"), res.data.notice || label("error"));
          return;
        }
        if (!res.ok) {
          showError();
          return;
        }
        takeResult(res.data);
      })
      .catch(function () {
        showError();
      })
      .then(function () {
        setBusy(false);
      });
  }

  function finishRecording() {
    if (!recorder) return;
    var r = recorder;
    if (r.state !== "inactive") r.stop();
  }

  function startRecording() {
    if (!ticketId || busy) return;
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
            setBusy(false);
            return;
          }
          if (blob.size > 0) uploadVoice(blob, Math.min(seconds, MAX_RECORDING_SECONDS));
        });
        recStart = Date.now();
        recorder.start();
        setRecording(true);
        recTimer = setTimeout(finishRecording, MAX_RECORDING_SECONDS * 1000);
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
    root.classList.add("gl-support-open");
    if (!loaded) load();
    acknowledge();
    input.focus();
  }

  function hidePanel() {
    panel.hidden = true;
    launcher.setAttribute("aria-expanded", "false");
    root.classList.remove("gl-support-open");
  }

  launcher.addEventListener("click", function () {
    if (panel.hidden) openPanel();
    else hidePanel();
  });
  minimizeBtn.addEventListener("click", hidePanel);
  closeBtn.addEventListener("click", function () {
    if (recorder) {
      discardRecording = true;
      finishRecording();
    }
    hidePanel();
    if (source) {
      source.close();
      source = null;
    }
    ticketId = "";
    loaded = false;
    humanBtn.hidden = true;
    micBtn.disabled = true;
    try {
      sessionStorage.removeItem(storageKey);
    } catch (e) {
      /* storage may be blocked */
    }
  });

  humanBtn.hidden = true;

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
