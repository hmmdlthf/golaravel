#!/usr/bin/env node
// Browser check of the chat widget against the demo server (main.go).
//
//   NODE_PATH=<where playwright is> node check.js http://127.0.0.1:18432
//
// CHAT_ONLY=name,name runs only those checks; CHAT_SHOTS=<folder> saves a
// picture of each look. Prints "ok <name>" or "FAIL <name>: reason" per check
// and exits non-zero when any check fails.
"use strict";

const { chromium } = require("playwright");

const base = (process.argv[2] || "").replace(/\/+$/, "");
if (!/^https?:\/\//.test(base)) {
  console.error("usage: node check.js <url of the demo server>");
  process.exit(2);
}
const shots = process.env.CHAT_SHOTS || "";

function expect(ok, what) {
  if (!ok) throw new Error(what);
}

let users = 0;
// open signs a new user in, loads the page and opens the chat.
async function open(browser, name, query, context) {
  const ctx = await browser.newContext(Object.assign({ viewport: { width: 1200, height: 800 }, deviceScaleFactor: 2 }, context));
  const page = await ctx.newPage();
  page.problems = [];
  page.on("pageerror", (e) => page.problems.push(String(e)));
  await page.goto(`${base}/?as=${name}-${Date.now().toString(36)}${users++}${query || ""}`);
  await page.click(".gl-support-launcher");
  return page;
}

const messages = (page) => page.locator(".gl-support-messages").innerText();
const input = ".gl-support-input";
const send = ".gl-support-send";
const done = (page) => page.waitForSelector(`${send}:not(.gl-support-stop)`);
async function ask(page, text) {
  await page.fill(input, text);
  await page.press(input, "Enter");
}
async function answered(page, text) {
  await ask(page, text);
  await page.waitForSelector(".gl-support-stop");
  await done(page);
}
async function shot(page, name) {
  if (shots) await page.screenshot({ path: `${shots}/${name}.png` });
}

const checks = {
  async "steps and the answer as it is written"(browser) {
    const page = await open(browser, "steps");
    await page.waitForSelector(".gl-support-hello");
    await shot(page, "new-chat");
    await page.click(".gl-support-suggestion >> nth=0");
    await page.waitForSelector(".gl-support-now");
    expect((await messages(page)).includes("Which student owes money?"), "the question does not show at once");
    expect(await page.isEnabled(input), "the field is locked while the assistant works");
    await page.waitForFunction(() => document.querySelector(".gl-support-now")?.textContent.includes("Who owes"));
    await shot(page, "working");
    await page.waitForSelector(".gl-support-caret");
    const early = (await messages(page)).length;
    await page.waitForTimeout(400);
    expect((await messages(page)).length > early, "the answer does not grow");
    expect(!(await messages(page)).includes("**"), "stars show while writing");
    await shot(page, "writing");
    await done(page);
    expect((await page.locator(".gl-support-msg-ai").count()) === 1, "the answer shows twice");
    expect((await page.locator(".gl-support-msg-user").count()) === 1, "the question shows twice");
    expect((await page.locator(".gl-support-msg-ai ul li").count()) === 2, "no bullet list");
    expect((await page.locator(".gl-support-msg-ai ol li").count()) === 2, "no numbered list");
    expect((await page.locator(".gl-support-msg-ai strong").count()) === 3, "no bold words");
    expect(!(await page.locator(".gl-support-caret").count()), "the caret stays");
    expect(await page.evaluate(() => document.activeElement.className.includes("gl-support-input")), "the field lost the focus");
    const summary = await page.innerText(".gl-support-work summary");
    expect(/^Worked for \d+ seconds, 3 steps$/.test(summary), "summary: " + summary);
    await page.click(".gl-support-work summary");
    expect((await page.locator(".gl-support-steps li").count()) === 3, "steps are not listed");
    await shot(page, "answered");
    expect((await page.innerText(".gl-support-spoken")).startsWith("Open Who owes."), "the answer is not announced");
    return page;
  },
  async "stop keeps what was written"(browser) {
    const page = await open(browser, "stop");
    await ask(page, "a slow one");
    await page.waitForSelector(".gl-support-caret");
    await page.waitForTimeout(500);
    await page.fill(input, "my next question");
    await page.press(input, "Enter");
    expect((await page.inputValue(input)) === "my next question", "Enter while busy lost the text");
    await page.click(send);
    await page.waitForFunction(() => document.querySelector(".gl-support-messages").textContent.includes("You stopped this answer."));
    await done(page);
    const text = await messages(page);
    expect(text.includes("one more line"), "the partial answer is gone");
    expect(text.split("You stopped this answer.").length === 2, "the notice shows twice");
    expect((await page.locator(".gl-support-msg-ai").count()) === 1, "answers: " + (await page.locator(".gl-support-msg-ai").count()));
    await page.press(input, "Enter");
    await page.waitForFunction(() => document.querySelector(".gl-support-messages").textContent.includes("I read: my next question"));
    return page;
  },
  async "stop before the first event"(browser) {
    const page = await open(browser, "early");
    await ask(page, "a slow one");
    await page.click(".gl-support-stop");
    await done(page);
    expect((await messages(page)).includes("You stopped this answer."), "no notice");
    expect(!(await page.locator(".gl-support-now").count()), "it still works");
    return page;
  },
  async "reading above is left alone"(browser) {
    const page = await open(browser, "scroll");
    await ask(page, "a slow one");
    await page.waitForFunction(() => { const l = document.querySelector(".gl-support-messages"); return l.scrollHeight > l.clientHeight + 400; });
    const top = () => page.evaluate(() => { const l = document.querySelector(".gl-support-messages"); return { top: l.scrollTop, gap: l.scrollHeight - l.scrollTop - l.clientHeight }; });
    expect((await top()).gap < 60, "it does not follow the answer");
    await page.evaluate(() => { document.querySelector(".gl-support-messages").scrollTop = 0; });
    await page.waitForTimeout(700);
    expect((await top()).top === 0, "it pulls the reader down");
    await shot(page, "jump");
    await page.click(".gl-support-jump");
    await page.waitForTimeout(300);
    expect((await top()).gap < 60, "the button does not go to the newest");
    await page.click(".gl-support-stop");
    await done(page);
    return page;
  },
  async "one question is answered with a press"(browser) {
    const page = await open(browser, "ask");
    await answered(page, "Something looks wrong");
    expect((await page.locator(".gl-support-option").count()) === 3, "no buttons");
    expect(!(await messages(page)).includes("- Revenue"), "the options show as text too");
    await shot(page, "question");
    await page.click(".gl-support-option >> nth=1");
    await page.waitForSelector(".gl-support-stop");
    await done(page);
    expect((await messages(page)).includes("I read: who owes") || (await page.locator(".gl-support-msg-ai").count()) === 2, "no second answer");
    expect((await page.innerText(".gl-support-chosen")) === "Who owes", "the choice is not marked");
    expect(await page.isDisabled(".gl-support-option >> nth=0"), "an old question can still be answered");
    await page.reload();
    await page.click(".gl-support-launcher");
    await page.waitForSelector(".gl-support-chosen");
    expect((await page.innerText(".gl-support-chosen")) === "Who owes", "the choice is lost after a reload");
    return page;
  },
  async "several questions go out together"(browser) {
    const page = await open(browser, "several");
    await answered(page, "several things");
    const go = ".gl-support-questions .gl-support-primary";
    expect(await page.isDisabled(go), "nothing chosen can be sent");
    await page.click("text=Sales");
    await page.click("text=Stock");
    await page.click("text=Owners");
    await page.click("text=Everyone");
    await page.fill(".gl-support-own >> nth=2", "Friday");
    await shot(page, "questions");
    await page.click(go);
    await page.waitForSelector(".gl-support-stop");
    await done(page);
    const said = await page.locator(".gl-support-msg-user .gl-support-text").last().innerText();
    expect(said === "What should it show?\nSales, Stock\n\nWho sees it?\nEveryone\n\nBy when?\nFriday", "sent: " + said);
    expect((await page.locator(".gl-support-chosen").count()) === 3, "the choices are not marked");
    return page;
  },
  async "a person takes over"(browser) {
    const page = await open(browser, "person");
    await answered(page, "let me talk to a person");
    await page.waitForFunction(() => document.querySelector(".gl-support-messages").textContent.includes("A person from the support team will answer here."));
    expect(!(await page.isVisible(".gl-support-human")), "the button stays");
    const ticket = await page.evaluate(() => sessionStorage.getItem("gl-support-ticket:/support"));
    await page.click(".gl-support-close");
    await page.waitForSelector(".gl-support-launcher:visible");
    expect(await page.evaluate(() => document.activeElement.className.includes("launcher")), "the focus is lost on close");
    await page.request.get(`${base}/demo/staff?ticket=${ticket}`);
    await page.waitForSelector(".gl-support-unread");
    await page.click(".gl-support-launcher");
    expect((await messages(page)).includes("I am Sam"), "the answer of the person is missing");
    expect(!(await page.locator(".gl-support-unread").count()), "the dot stays");
    await ask(page, "thank you");
    await page.waitForSelector(".gl-support-tick");
    expect(!(await page.locator(".gl-support-now").count()), "it says the assistant thinks");
    await shot(page, "person");
    return page;
  },
  async "the button for a person starts a conversation"(browser) {
    const page = await open(browser, "button");
    await page.waitForSelector(".gl-support-hello");
    await page.click(".gl-support-human");
    await page.waitForFunction(() => document.querySelector(".gl-support-messages").textContent.includes("A person from the support team will answer here."));
    return page;
  },
  async "a lost connection keeps the question"(browser) {
    const page = await open(browser, "offline");
    await page.waitForSelector(".gl-support-hello");
    await page.route("**/support/tickets", (r) => r.abort());
    await ask(page, "hello there");
    await page.waitForSelector(".gl-support-retry");
    expect((await messages(page)).includes("Your question is kept."), "no reason");
    await shot(page, "failed");
    await page.unroute("**/support/tickets");
    await page.click(".gl-support-retry");
    await page.waitForFunction(() => document.querySelector(".gl-support-messages").textContent.includes("I read: hello there"));
    expect((await page.locator(".gl-support-msg-user").count()) === 1, "the question shows twice");
    expect(!(await page.locator(".gl-support-msg-error").count()), "the error stays");
    return page;
  },
  async "an answer cut off arrives by itself"(browser) {
    const page = await open(browser, "cut");
    await ask(page, "a question that is cut off in the middle of a rather long answer from the assistant");
    await page.waitForFunction(() => document.querySelector(".gl-support-messages").textContent.includes("I read: a question that is cut off"), null, { timeout: 15000 });
    await done(page);
    await page.waitForTimeout(500);
    expect((await page.locator(".gl-support-msg-ai").count()) === 1, "answers: " + (await page.locator(".gl-support-msg-ai").count()));
    expect(!(await page.locator(".gl-support-msg-error").count()), "the error stays");
    return page;
  },
  async "too long a message is not lost"(browser) {
    const page = await open(browser, "long");
    await page.waitForSelector(".gl-support-hello");
    await page.waitForTimeout(200);
    await ask(page, "x".repeat(2001));
    await page.waitForSelector(".gl-support-msg-error");
    expect((await messages(page)).includes("The limit is 2000 characters."), "no reason");
    expect((await page.inputValue(input)).length === 2001, "the text is gone");
    return page;
  },
  async "a failing assistant says so"(browser) {
    const page = await open(browser, "broken");
    await answered(page, "broken");
    expect((await messages(page)).includes("The assistant is unavailable right now."), "no notice");
    expect(!(await page.locator(".gl-support-work:visible").count()), "steps of no answer stay");
    return page;
  },
  async "the answer goes on after another page"(browser) {
    const page = await open(browser, "leave");
    await answered(page, "first");
    await ask(page, "this one is asked just before the user goes to another page of the application");
    await page.waitForSelector(".gl-support-now");
    await page.waitForTimeout(200);
    await page.reload();
    await page.click(".gl-support-launcher");
    await page.waitForSelector(".gl-support-now");
    await page.waitForFunction(() => document.querySelector(".gl-support-messages").textContent.includes("I read: this one is asked"));
    await done(page);
    expect((await page.locator(".gl-support-msg-ai").count()) === 2, "answers: " + (await page.locator(".gl-support-msg-ai").count()));
    return page;
  },
  async "new chat and earlier chats"(browser) {
    const page = await open(browser, "earlier");
    await answered(page, "the first chat");
    await page.click(".gl-support-new");
    await page.waitForSelector(".gl-support-hello");
    await answered(page, "the second chat");
    await page.click(".gl-support-earlier-open");
    await page.waitForSelector(".gl-support-row >> nth=1");
    await shot(page, "earlier");
    expect(!(await page.isVisible(".gl-support-form")), "the field shows under the list");
    await page.click(".gl-support-row >> nth=1");
    await page.waitForFunction(() => document.querySelector(".gl-support-messages").textContent.includes("I read: the first chat"));
    expect(!(await messages(page)).includes("second"), "two chats are mixed");
    await answered(page, "and on");
    return page;
  },
  async "typing"(browser) {
    const page = await open(browser, "typing");
    await page.waitForSelector(".gl-support-hello");
    expect(await page.isDisabled(send), "an empty message can be sent");
    const height = () => page.evaluate(() => document.querySelector(".gl-support-input").offsetHeight);
    const one = await height();
    await page.type(input, "one");
    for (let i = 0; i < 12; i++) await page.press(input, "Shift+Enter");
    await page.type(input, "two");
    expect((await height()) > one && (await height()) <= 140, "the field is " + (await height()) + "px");
    await page.press(input, "Enter");
    await page.waitForSelector(".gl-support-stop");
    expect((await height()) === one, "the field stays tall");
    await done(page);
    await page.press(input, "Escape");
    expect(!(await page.isVisible(".gl-support-panel")), "Escape does not close");
    return page;
  },
  async "bigger"(browser) {
    const page = await open(browser, "bigger", "&big=1");
    const width = () => page.evaluate(() => document.querySelector(".gl-support-panel").offsetWidth);
    expect((await width()) === 408, "width " + (await width()));
    await page.click(".gl-support-bigger");
    await page.waitForTimeout(300);
    expect((await width()) === 680, "width " + (await width()));
    await page.reload();
    await page.click(".gl-support-launcher");
    expect((await width()) === 680, "the size is forgotten");
    return page;
  },
  async "dark"(browser) {
    const page = await open(browser, "dark", "&dark=1");
    await answered(page, "who owes money");
    await answered(page, "wrong");
    await shot(page, "dark");
    return page;
  },
  async "right to left"(browser) {
    const page = await open(browser, "rtl", "&lang=ar");
    await answered(page, "who owes money");
    await shot(page, "arabic");
    const box = await page.locator(".gl-support-panel").boundingBox();
    expect(box.x === 20, "the panel is at " + box.x);
    const bubble = await page.locator(".gl-support-msg-user").boundingBox();
    expect(bubble.x < box.x + 40, "the user's message is on the wrong side");
    return page;
  },
  async "phone"(browser) {
    const page = await open(browser, "phone", "&big=1", { viewport: { width: 390, height: 780 }, hasTouch: true, isMobile: true });
    await page.waitForSelector(".gl-support-hello");
    await shot(page, "phone-new");
    expect(!(await page.evaluate(() => document.activeElement.className.includes("gl-support-input"))), "the keyboard opens by itself");
    const box = await page.locator(".gl-support-panel").boundingBox();
    expect(box.x === 0 && box.y === 0 && box.width === 390 && box.height === 780, "the panel is " + JSON.stringify(box));
    await answered(page, "who owes money");
    await shot(page, "phone");
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth), "the page scrolls sideways");
    const small = await page.evaluate(() => [...document.querySelectorAll(".gl-support-panel button")].filter((b) => b.offsetWidth && (b.offsetWidth < 40 || b.offsetHeight < 40)).map((b) => b.className));
    expect(!small.length, "too small to press: " + small);
    return page;
  },
};

(async () => {
  const browser = await chromium.launch();
  const only = (process.env.CHAT_ONLY || "").split(",").filter(Boolean);
  let failed = 0;
  await Promise.all(Object.keys(checks).filter((n) => !only.length || only.includes(n)).map(async (name) => {
    try {
      const page = await checks[name](browser);
      expect(!page.problems.length, "script errors: " + page.problems.join("; "));
      await page.context().close();
      console.log("ok " + name);
    } catch (e) {
      failed++;
      console.log("FAIL " + name + ": " + String(e.message || e).split("\n").slice(0, 3).join(" "));
    }
  }));
  await browser.close();
  process.exit(failed ? 1 : 0);
})();
