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
  var errorLine = null;

  function label(key) {
    return labels[key] || key;
  }

  // --- requests ---

  function request(method, path, body) {
    var headers = { Accept: "application/json" };
    var meta = document.querySelector('meta[name="csrf-token"]');
    if (meta && meta.content) headers["X-CSRF-Token"] = meta.content;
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

  function addLine(kind, who, text) {
    var el = document.createElement("div");
    el.className = "gl-support-msg gl-support-msg-" + kind;
    var w = document.createElement("div");
    w.className = "gl-support-who";
    w.textContent = who;
    var t = document.createElement("div");
    t.className = "gl-support-text";
    t.textContent = text;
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
    if (m.audio_url) {
      var audio = document.createElement("audio");
      audio.controls = true;
      audio.preload = "none";
      audio.src = m.audio_url;
      el.appendChild(audio);
    }
  }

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
  }

  // --- ticket loading and live updates ---

  function connect() {
    if (source) {
      source.close();
      source = null;
    }
    if (!ticketId || typeof EventSource === "undefined") return;
    var channel = "private-support.ticket." + ticketId;
    source = new EventSource(endpoint + "/events?channel=" + encodeURIComponent(channel));
    source.addEventListener("message", function (e) {
      try {
        appendMessage(JSON.parse(e.data));
      } catch (err) {
        /* ignore a malformed event */
      }
    });
    source.addEventListener("ticket", function (e) {
      try {
        var t = JSON.parse(e.data);
        if (t && t.mode === "live") humanBtn.hidden = true;
      } catch (err) {
        /* ignore a malformed event */
      }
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
    if (data.ticket) adopt(data.ticket);
    appendMessage(data.message);
    appendMessage(data.reply);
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
          recorder = null;
          stopTracks();
          setRecording(false);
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
    finishRecording();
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
})();
