#!/usr/bin/env node
// Browser check of the guide overlay against the demo server (main.go).
//
//   node check.js http://127.0.0.1:18431
//
// Drives the installed Chrome headless over the DevTools protocol with Node's
// built-ins only (CHROME overrides the binary). Every check gets its own
// browser context (fresh cookies and storage), its own signed-in user and so
// its own ticket and walk. Input is real (Input.dispatch*), so the overlay
// sees trusted events. Prints "ok <name>" or "FAIL <name>: reason" per check
// and exits non-zero when any check fails.
"use strict";

const { spawn } = require("child_process");
const fs = require("fs");
const os = require("os");
const path = require("path");

const base = (process.argv[2] || "").replace(/\/+$/, "");
if (!/^https?:\/\//.test(base)) {
  console.error("usage: node check.js <url of the demo server>");
  process.exit(2);
}
const CHROME = process.env.CHROME || "/usr/bin/google-chrome";

// ---- DevTools protocol helper ----

function startChrome(dir) {
  const proc = spawn(CHROME, [
    "--headless=new", "--remote-debugging-port=0", "--user-data-dir=" + dir,
    "--no-first-run", "--no-default-browser-check", "--disable-gpu", "about:blank",
  ], { stdio: ["ignore", "ignore", "pipe"] });
  const ws = new Promise((resolve, reject) => {
    let err = "";
    const timer = setTimeout(() => reject(new Error("Chrome did not start: " + err.slice(-400))), 20000);
    proc.stderr.on("data", (d) => {
      err += d;
      const m = err.match(/DevTools listening on (ws:\/\/\S+)/);
      if (m) { clearTimeout(timer); resolve(m[1]); }
    });
    proc.on("error", (e) => { clearTimeout(timer); reject(e); });
    proc.on("exit", (code) => { clearTimeout(timer); reject(new Error("Chrome exited (" + code + "): " + err.slice(-400))); });
  });
  return { proc, ws };
}

function connect(url) {
  return new Promise((resolve, reject) => {
    const ws = new WebSocket(url);
    let id = 0;
    const pending = new Map();
    const listeners = new Set();
    ws.onopen = () => resolve({
      send(method, params, sessionId) {
        const msg = { id: ++id, method, params: params || {} };
        if (sessionId) msg.sessionId = sessionId;
        return new Promise((res, rej) => { pending.set(msg.id, { res, rej, method }); ws.send(JSON.stringify(msg)); });
      },
      on(fn) { listeners.add(fn); return () => listeners.delete(fn); },
      close() { ws.close(); },
    });
    ws.onerror = () => reject(new Error("cannot connect to " + url));
    ws.onmessage = (e) => {
      const msg = JSON.parse(e.data);
      if (msg.id && pending.has(msg.id)) {
        const p = pending.get(msg.id);
        pending.delete(msg.id);
        if (msg.error) p.rej(new Error(p.method + ": " + msg.error.message));
        else p.res(msg.result);
        return;
      }
      listeners.forEach((fn) => fn(msg));
    };
  });
}

// newPage opens a tab in a fresh browser context and records its requests
// and uncaught exceptions.
async function newPage(cdp, metrics) {
  const { browserContextId } = await cdp.send("Target.createBrowserContext", { disposeOnDetach: true });
  const { targetId } = await cdp.send("Target.createTarget", { url: "about:blank", browserContextId });
  const { sessionId } = await cdp.send("Target.attachToTarget", { targetId, flatten: true });
  const page = {
    requests: [], errors: [],
    send: (method, params) => cdp.send(method, params, sessionId),
    close: () => cdp.send("Target.disposeBrowserContext", { browserContextId }).catch(() => {}),
  };
  page.off = cdp.on((msg) => {
    if (msg.sessionId !== sessionId) return;
    if (msg.method === "Network.requestWillBeSent") {
      const r = msg.params.request;
      const entry = { id: msg.params.requestId, url: r.url, method: r.method, body: r.postData || "" };
      page.requests.push(entry);
      if (r.hasPostData && !r.postData) {
        page.send("Network.getRequestPostData", { requestId: entry.id }).then((d) => { entry.body = d.postData; }, () => {});
      }
    }
    if (msg.method === "Runtime.exceptionThrown") {
      const d = msg.params.exceptionDetails;
      page.errors.push((d.exception && d.exception.description) || d.text);
    }
  });
  await page.send("Page.enable");
  await page.send("Runtime.enable");
  await page.send("Network.enable");
  if (metrics) await page.send("Emulation.setDeviceMetricsOverride", metrics);
  return page;
}

async function evaluate(page, expression) {
  const r = await page.send("Runtime.evaluate", { expression, awaitPromise: true, returnByValue: true });
  if (r.exceptionDetails) throw new Error("evaluate: " + (r.exceptionDetails.exception ? r.exceptionDetails.exception.description : r.exceptionDetails.text));
  return r.result.value;
}

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

// waitFor polls expression in the page until it is truthy.
async function waitFor(page, expression, what, timeout = 6000) {
  const end = Date.now() + timeout;
  for (;;) {
    let v;
    try { v = await evaluate(page, expression); } catch (e) { v = undefined; } // a page load in between
    if (v) return v;
    if (Date.now() > end) throw new Error("timed out waiting for " + (what || expression));
    await sleep(50);
  }
}

async function clickAt(page, x, y) {
  await page.send("Input.dispatchMouseEvent", { type: "mouseMoved", x, y });
  await page.send("Input.dispatchMouseEvent", { type: "mousePressed", x, y, button: "left", clickCount: 1 });
  await page.send("Input.dispatchMouseEvent", { type: "mouseReleased", x, y, button: "left", clickCount: 1 });
}

async function click(page, selector) {
  const at = await evaluate(page, `(() => {
    const el = document.querySelector(${JSON.stringify(selector)});
    if (!el) return null;
    const r = el.getBoundingClientRect();
    return { x: r.left + r.width / 2, y: r.top + r.height / 2 };
  })()`);
  if (!at) throw new Error("no element " + selector);
  await clickAt(page, at.x, at.y);
}

const KEYS = { Tab: 9, Enter: 13, Escape: 27, ArrowDown: 40 };
async function key(page, name) {
  const k = { key: name, code: name, windowsVirtualKeyCode: KEYS[name], nativeVirtualKeyCode: KEYS[name] };
  await page.send("Input.dispatchKeyEvent", Object.assign({ type: "keyDown", text: name === "Enter" ? "\r" : undefined }, k));
  await page.send("Input.dispatchKeyEvent", Object.assign({ type: "keyUp" }, k));
}

const type = (page, text) => page.send("Input.insertText", { text });

// ---- the demo application ----

// open signs a new user in and loads path.
async function open(page, name, path) {
  const user = "u-" + name + "-" + Date.now().toString(36) + Math.random().toString(36).slice(2, 6);
  const want = new URL(base + path);
  await page.send("Page.navigate", { url: base + "/login?as=" + encodeURIComponent(user) + "&to=" + encodeURIComponent(path) });
  await waitFor(page, `document.readyState === "complete" && location.pathname === ${JSON.stringify(want.pathname)} &&
    !!document.getElementById("gl-support") && document.getElementById("gl-support").getAttribute("data-ready") === "1"`, "the page " + path);
}

// startWalk asks the chat, by typing into it, to add a product.
async function startWalk(page) {
  await click(page, ".gl-support-launcher");
  await waitFor(page, `!document.querySelector(".gl-support-panel").hidden && !document.querySelector(".gl-support-input").disabled`, "the chat panel");
  await click(page, ".gl-support-input");
  await type(page, "add a product");
  await key(page, "Enter");
  await waitFor(page, `!!document.querySelector(".gl-guide-bubble")`, "the overlay");
}

// The key of the marked control the highlight ring sits on.
const HIGHLIGHTED = `(() => {
  const ring = document.querySelector(".gl-guide-ring");
  if (!ring || ring.hidden) return null;
  const r = ring.getBoundingClientRect();
  const cx = r.left + r.width / 2, cy = r.top + r.height / 2;
  for (const el of document.querySelectorAll("[data-guide]")) {
    const e = el.getBoundingClientRect();
    if (e.width && Math.abs(e.left + e.width / 2 - cx) < 2 && Math.abs(e.top + e.height / 2 - cy) < 2) return el.getAttribute("data-guide");
  }
  return null;
})()`;

const highlighted = (page, key) => waitFor(page, `${HIGHLIGHTED} === ${JSON.stringify(key)}`, "the highlight on " + key);

const OVERLAY_GONE = `!document.querySelector(".gl-guide") && !document.querySelector(".gl-guide-dim")`;

// posts returns the parsed bodies of the requests to the guide route ending in suffix.
function posts(page, suffix) {
  return page.requests
    .filter((r) => r.method === "POST" && new URL(r.url).pathname.endsWith(suffix) && r.url.includes("/support/guide/"))
    .map((r) => { try { return JSON.parse(r.body); } catch (e) { return { unreadable: r.body }; } });
}

async function waitPost(page, suffix, test, what) {
  const end = Date.now() + 6000;
  for (;;) {
    const found = posts(page, suffix).find(test);
    if (found) return found;
    if (Date.now() > end) throw new Error("no request " + what + "; got " + JSON.stringify(posts(page, suffix)));
    await sleep(50);
  }
}

function expect(cond, why) {
  if (!cond) throw new Error(why);
}

// ---- checks ----

const checks = {
  "reads-controls": async (page) => {
    await open(page, "reads", "/products/new?ref=abc#top");
    await startWalk(page);
    const body = await waitPost(page, "/plan", () => true, "to plan");
    expect(body.path === "/products/new", "path is " + JSON.stringify(body.path));
    const by = {};
    for (const c of body.controls) by[c.key] = c;
    const keys = Object.keys(by).sort().join(",");
    expect(keys === "active,add-row,category,name,nav-products,notes,price,save,secret", "keys are " + keys);
    const kinds = { name: "text", price: "number", category: "select", active: "checkbox", secret: "text", notes: "custom", "add-row": "button", save: "button", "nav-products": "link" };
    for (const k in kinds) expect(by[k].kind === kinds[k], k + " has kind " + by[k].kind);
    expect(by.secret.private === true, "secret is not private");
    for (const k in kinds) if (k !== "secret") expect(!by[k].private, k + " is private");
    expect(by.save.commit === true, "save is not a commit");
    for (const k in kinds) if (k !== "save") expect(!by[k].commit, k + " is a commit");
    expect(JSON.stringify(by.category.choices) === '["Mugs","Plates"]', "category choices " + JSON.stringify(by.category.choices));
    expect(by.name.label === "Name <b>bold</b>", "name label " + JSON.stringify(by.name.label));
    expect(by.notes.label === "Notes", "notes label " + JSON.stringify(by.notes.label));
    expect(!JSON.stringify(body).includes("Draft notes"), "the custom control's content was sent");
  },

  "guide-two-pages": async (page) => {
    await open(page, "two", "/");
    await startWalk(page);
    await highlighted(page, "nav-products");
    await click(page, '[data-guide="nav-products"]');
    await waitFor(page, `location.pathname === "/products/new"`, "the form page");
    await highlighted(page, "name");
    await click(page, "#name");
    await type(page, "Blue mug zq");
    await key(page, "Tab");
    await highlighted(page, "price");
    await waitFor(page, `document.activeElement && document.activeElement.id === "price"`, "focus on price");
    await type(page, "4321");
    await key(page, "Tab");
    await highlighted(page, "category");
    await waitFor(page, `document.activeElement && document.activeElement.id === "category"`, "focus on category");
    await key(page, "ArrowDown");
    await highlighted(page, "save");
    await click(page, '[data-guide="save"]');
    await waitFor(page, `location.pathname === "/products/1"`, "the saved page");
    await waitFor(page, OVERLAY_GONE, "the overlay to go");
    await waitFor(page, `!document.querySelector(".gl-support-panel").hidden &&
      document.querySelector(".gl-support-messages").textContent.includes("Finished: Add a product")`, "the finished notice in the chat");
    const plans = posts(page, "/plan");
    const last = plans[plans.length - 1];
    expect(last.path === "/products/1", "last plan path " + last.path);
    expect(["name", "price", "category", "save"].every((k) => last.done.includes(k)), "done keys " + JSON.stringify(last.done));
    expect(last.status === "Saved.", "status " + JSON.stringify(last.status));
    const steps = posts(page, "/actions").flatMap((b) => b.actions || []);
    for (const k of ["nav-products", "name", "price", "category", "save"]) {
      expect(steps.some((a) => a.kind === "step" && a.control === k && a.by === "user" && a.detail === "done"), "no step report for " + k);
    }
    for (const r of page.requests.filter((r) => r.url.includes("/support/guide/"))) {
      expect(!r.body.includes("Blue mug zq") && !r.body.includes("4321") && !r.url.includes("4321"), "a typed value was sent to " + r.url);
    }
  },

  "only-highlighted-accepts-input": async (page) => {
    await open(page, "only", "/products/new");
    await startWalk(page);
    await highlighted(page, "name");
    await click(page, "#price");
    await sleep(100);
    const active = await evaluate(page, `document.activeElement ? document.activeElement.id : ""`);
    expect(active !== "price", "the price field took focus");
    expect(await evaluate(page, HIGHLIGHTED) === "name", "the highlight moved");
  },

  "esc-ends": async (page) => {
    await open(page, "esc", "/products/new");
    await startWalk(page);
    await highlighted(page, "name");
    await key(page, "Escape");
    await waitFor(page, OVERLAY_GONE, "the overlay to go");
    await waitPost(page, "/end", (b) => b.state === "stopped", "to end as stopped");
  },

  "stop-ends": async (page) => {
    await open(page, "stop", "/products/new");
    await startWalk(page);
    await highlighted(page, "name");
    await click(page, ".gl-guide-stop");
    await waitFor(page, OVERLAY_GONE, "the overlay to go");
    await waitPost(page, "/end", (b) => b.state === "stopped", "to end as stopped");
  },

  "markup-as-text": async (page) => {
    await open(page, "markup", "/products/new");
    const before = await evaluate(page, `document.querySelectorAll("b").length`);
    await startWalk(page);
    await highlighted(page, "name");
    const text = await evaluate(page, `document.querySelector(".gl-guide-bubble").textContent`);
    expect(text.includes("Name <b>bold</b>"), "bubble text " + JSON.stringify(text));
    const after = await evaluate(page, `document.querySelectorAll("b").length`);
    expect(after === before, "b elements went from " + before + " to " + after);
  },

  rtl: async (page) => {
    await open(page, "rtl", "/?lang=ar");
    await startWalk(page);
    const dir = await evaluate(page, `document.querySelector(".gl-guide-bubble").getAttribute("dir")`);
    expect(dir === "rtl", "bubble dir " + dir);
  },

  narrow: async (page) => {
    await open(page, "narrow", "/products/new");
    await startWalk(page);
    await highlighted(page, "name");
    const box = await evaluate(page, `(() => { const r = document.querySelector(".gl-guide-bubble").getBoundingClientRect();
      return { l: r.left, t: r.top, r: r.right, b: r.bottom, w: innerWidth, h: innerHeight }; })()`);
    expect(box.w === 375, "viewport width " + box.w);
    expect(box.l >= 0 && box.t >= 0 && box.r <= box.w && box.b <= box.h, "bubble at " + JSON.stringify(box));
  },

  "left-ends": async (page) => {
    await open(page, "left", "/");
    await startWalk(page);
    await highlighted(page, "nav-products");
    await page.send("Page.navigate", { url: base + "/other" });
    await waitFor(page, `location.pathname === "/other" && document.readyState === "complete"`, "the other page");
    await waitPost(page, "/end", (b) => b.state === "left", "to end as left");
    await waitFor(page, OVERLAY_GONE, "no overlay");
  },
};

// What the page looks like when a check fails (GUIDE_DEBUG=1).
const DEBUG = `JSON.stringify({ at: location.href, active: document.activeElement && (document.activeElement.id || document.activeElement.className),
  bubble: document.querySelector(".gl-guide-bubble") && document.querySelector(".gl-guide-bubble").textContent,
  highlighted: ${HIGHLIGHTED}, state: Object.keys(sessionStorage).map((k) => k + "=" + sessionStorage.getItem(k)) })`;

const viewports = { narrow: { width: 375, height: 740, deviceScaleFactor: 1, mobile: true } };

async function main() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "guide-check-"));
  const chrome = startChrome(dir);
  let cdp = null;
  let failed = 0;
  const cleanup = () => {
    try { chrome.proc.kill("SIGKILL"); } catch (e) { /* gone */ }
    try { fs.rmSync(dir, { recursive: true, force: true }); } catch (e) { /* best effort */ }
  };
  process.on("SIGINT", () => { cleanup(); process.exit(130); });
  try {
    cdp = await connect(await chrome.ws);
    for (const name of Object.keys(checks)) {
      const page = await newPage(cdp, viewports[name]);
      try {
        await Promise.race([checks[name](page), sleep(45000).then(() => { throw new Error("check took too long"); })]);
        if (page.errors.length) throw new Error("uncaught exception: " + page.errors[0]);
        console.log("ok " + name);
      } catch (e) {
        failed++;
        console.log("FAIL " + name + ": " + e.message.split("\n")[0]);
        if (process.env.GUIDE_DEBUG) console.log(await evaluate(page, DEBUG).catch((x) => x.message));
      } finally {
        page.off();
        await page.close();
      }
    }
  } catch (e) {
    failed++;
    console.log("FAIL setup: " + e.message);
  } finally {
    if (cdp) { await cdp.send("Browser.close").catch(() => {}); cdp.close(); }
    await new Promise((r) => { if (chrome.proc.exitCode !== null) return r(); chrome.proc.once("exit", r); setTimeout(r, 3000); });
    cleanup();
  }
  process.exit(failed ? 1 : 0);
}

main();
