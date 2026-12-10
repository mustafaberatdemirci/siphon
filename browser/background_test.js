"use strict";

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const source = fs.readFileSync(path.join(__dirname, "background.js"), "utf8");
const url = "https://example.test/file.zip";

function startCapture({ pauseFails = false, cancelFails = false, resumeFails = false } = {}) {
  const calls = [];
  const titles = [];
  let onCreated, message, disconnect, expire;
  let sent;
  const posted = new Promise((resolve) => { sent = resolve; });
  const ignore = { addListener() {} };
  const browser = {
    action: {
      onClicked: ignore,
      setBadgeText() {},
      setBadgeBackgroundColor() {},
      setTitle({ title }) { titles.push(title); },
    },
    contextMenus: { onClicked: ignore },
    storage: { local: { get: async (defaults) => defaults } },
    runtime: {
      onInstalled: ignore,
      connectNative() {
        return {
          onMessage: { addListener: (fn) => { message = fn; } },
          onDisconnect: { addListener: (fn) => { disconnect = fn; } },
          postMessage(req) { calls.push("capture"); sent(req); },
          disconnect() { calls.push("disconnect"); },
        };
      },
    },
    downloads: {
      onCreated: { addListener: (fn) => { onCreated = fn; } },
      async pause() {
        calls.push("pause");
        if (pauseFails) throw new Error("couldn't pause");
      },
      async resume() {
        calls.push("resume");
        if (resumeFails) throw new Error("couldn't resume");
      },
      async cancel() {
        calls.push("cancel");
        if (cancelFails) throw new Error("couldn't cancel");
      },
      async erase() { calls.push("erase"); },
    },
  };
  vm.runInNewContext(source, {
    browser, URL,
    setTimeout(fn, delay) { if (delay > 6000) expire = fn; },
    clearTimeout() {},
  });
  const done = onCreated({ id: 4, url, totalBytes: 2 * 1024 * 1024 });
  return { calls, titles, posted, done, respond: (reply) => message(reply), close: () => disconnect(), timeout: () => expire() };
}

test("capture waits for a saved job before canceling the browser download", async () => {
  const capture = startCapture();
  const req = await capture.posted;
  assert.equal(req.type, "capture");
  assert.deepEqual(Array.from(req.links), [url]);
  assert.deepEqual(capture.calls, ["pause", "capture"]);
  capture.respond({ ok: true, saved: 1 });
  await capture.done;
  assert.deepEqual(capture.calls, ["pause", "capture", "disconnect", "cancel", "erase"]);
});

test("capture resumes after a rejection, a draft reply, a disconnect or a timeout", async () => {
  for (const finish of [
    (c) => c.respond({ ok: false, error: "queue save failed" }),
    (c) => c.respond({ ok: true, added: 1 }),
    (c) => c.respond({ ok: true, saved: 0 }),
    (c) => c.close(),
    (c) => c.timeout(),
  ]) {
    const capture = startCapture();
    await capture.posted;
    finish(capture);
    await capture.done;
    assert.deepEqual(capture.calls, ["pause", "capture", "disconnect", "resume"]);
    assert.match(capture.titles.at(-1), /The browser download resumed\.$/);
  }
});

test("capture shows Siphon's reason as a sentence", async () => {
  for (const [error, shown] of [
    ["canceled in Siphon", "Canceled in Siphon. The browser download resumed."],
    ["the download wasn't confirmed in Siphon in time", "The download wasn't confirmed in Siphon in time. The browser download resumed."],
    ["Siphon saved nothing from this link.", "Siphon saved nothing from this link. The browser download resumed."],
  ]) {
    const capture = startCapture();
    await capture.posted;
    capture.respond({ ok: false, error });
    await capture.done;
    assert.ok(capture.titles.at(-1).endsWith(shown), capture.titles.at(-1));
  }
});

test("capture leaves the browser download alone when pausing fails", async () => {
  const capture = startCapture({ pauseFails: true });
  await capture.done;
  assert.deepEqual(capture.calls, ["pause"]);
});

test("capture keeps the browser history when canceling fails", async () => {
  const capture = startCapture({ cancelFails: true });
  await capture.posted;
  capture.respond({ ok: true, saved: 1 });
  await capture.done;
  assert.deepEqual(capture.calls, ["pause", "capture", "disconnect", "cancel", "resume"]);
});

test("capture asks the user to check the browser when resuming fails", async () => {
  for (const cancelFails of [false, true]) {
    const capture = startCapture({ cancelFails, resumeFails: true });
    await capture.posted;
    capture.respond(cancelFails ? { ok: true, saved: 1 } : { ok: false, error: "queue save failed" });
    await capture.done;
    const message = cancelFails ? "Siphon queued the download." : "Queue save failed.";
    assert.equal(capture.titles.at(-1), message + " Check the download in your browser.");
    assert.equal(capture.calls.at(-1), "resume");
    assert.ok(!capture.calls.includes("erase"));
  }
});
