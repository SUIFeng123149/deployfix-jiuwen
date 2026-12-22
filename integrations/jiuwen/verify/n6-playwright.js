"use strict";

const fs = require("node:fs");
const path = require("node:path");
const { chromium } = require(
  "C:/Users/22768/AppData/Local/npm-cache/_npx/e41f203b7505f1fb/node_modules/playwright"
);

const baseURL = process.env.N6_PANEL_URL || "http://127.0.0.1:2983/";
const artifacts = process.env.N6_ARTIFACTS ||
  path.resolve(__dirname, "..", "_artifacts");
const evidenceFile = path.join(artifacts, "n6-browser-evidence.json");

async function inspect(page, label) {
  const result = await page.evaluate(() => {
    const visible = (selector) => {
      const element = document.querySelector(selector);
      return Boolean(element && !element.hidden && element.getClientRects().length);
    };
    const items = [...document.querySelectorAll("#events .event")];
    const boxes = items.map((element) => {
      const box = element.getBoundingClientRect();
      return { seq: element.dataset.seq, left: box.left, right: box.right, top: box.top, bottom: box.bottom };
    });
    const overlaps = [];
    for (let i = 0; i < boxes.length; i++) {
      for (let j = i + 1; j < boxes.length; j++) {
        const a = boxes[i], b = boxes[j];
        if (a.left < b.right && b.left < a.right && a.top < b.bottom && b.top < a.bottom) {
          overlaps.push([a.seq, b.seq]);
        }
          if (Math.abs(a.top - b.top) < 1 && a.right > b.left && b.right > a.left) {
            overlaps.push([a.seq, b.seq]);
          }
      }
    }
    const workflowOpacity = (selector) => {
      const element = document.querySelector(selector);
      return element ? Number(getComputedStyle(element).opacity) : null;
    };
    return {
      viewport: { width: innerWidth, height: innerHeight },
      documentWidth: document.documentElement.scrollWidth,
      bodyWidth: document.body.scrollWidth,
      overflowX: document.documentElement.scrollWidth > innerWidth,
      connection: document.querySelector("#connection-label")?.textContent,
      connectionState: document.querySelector("#connection")?.dataset.state,
      timelineVisible: visible("#timeline"),
      workflowVisible: visible("#workflow"),
      hash: location.hash,
      eventCountText: document.querySelector("#event-count")?.textContent,
      eventRows: items.length,
      scenario: document.querySelector("#scenario-name")?.textContent,
      agents: document.querySelector("#agent-count")?.textContent,
      reasons: document.querySelector("#reason-count")?.textContent,
      source: document.querySelector("#source-badge")?.textContent,
      activeTab: document.querySelector(".tab.is-active")?.dataset.viewTarget,
      seenSteps: document.querySelectorAll(".flow-step.is-seen").length,
      workflowOpacity: {
        view: workflowOpacity("#workflow"),
        heading: workflowOpacity("#workflow h2"),
        step: workflowOpacity(".flow-step"),
      },
      overlaps,
      emptyVisible: visible("#empty-state"),
    };
  });
  return { label, ...result };
}

async function waitForReady(page) {
  await page.goto(baseURL, { waitUntil: "networkidle" });
  await page.waitForFunction(() => {
    const connection = document.querySelector("#connection")?.dataset.state;
    const loading = document.querySelector("#source-badge")?.textContent === "来源检查中";
    return connection === "open" && !loading && document.querySelectorAll("#events .event").length > 0;
  }, { timeout: 15000 });
    await page.waitForTimeout(700);
}

async function main() {
  fs.mkdirSync(artifacts, { recursive: true });
  const source = "D:/tmp/jiuwen-n6-panel/integrations/jiuwen/_artifacts/mcp-events-final.jsonl";
  const browser = await chromium.launch({ headless: true });
  const consoleErrors = [];
  const pageErrors = [];
  let page;
  const results = [];
  try {
    page = await browser.newPage({ viewport: { width: 1440, height: 1000 }, deviceScaleFactor: 1 });
    page.on("console", (message) => {
      if (message.type() === "error") consoleErrors.push(message.text());
    });
    page.on("pageerror", (error) => pageErrors.push(error.message));
    await waitForReady(page);
    results.push(await inspect(page, "desktop-timeline"));
    await page.screenshot({
      path: path.join(artifacts, "n6-desktop-1440-final.jpg"),
      type: "jpeg", quality: 92, fullPage: true,
    });

    const requested = [];
    const refreshed = page.waitForEvent("request", (request) => {
      return request.method() === "GET" && new URL(request.url()).pathname === "/api/v1/jiuwen/events";
    });
    await page.reload({ waitUntil: "domcontentloaded" });
    requested.push(new URL((await refreshed).url()).pathname + new URL((await refreshed).url()).search);
    await page.waitForFunction(() => document.querySelector("#connection")?.dataset.state === "open");

    await page.locator('.tab[data-view-target="workflow"]').click();
    await page.waitForFunction(() => {
      return getComputedStyle(document.querySelector("#workflow")).opacity === "1";
    });
    results.push(await inspect(page, "desktop-workflow"));
    await page.screenshot({
      path: path.join(artifacts, "n6-workflow-desktop-1440-final.jpg"),
      type: "jpeg", quality: 92, fullPage: true,
    });
    await page.locator('.tab[data-view-target="timeline"]').click();

    await page.setViewportSize({ width: 390, height: 844 });
    await page.waitForFunction(() => {
      return getComputedStyle(document.querySelector("#timeline")).opacity === "1";
    });
    results.push(await inspect(page, "mobile-timeline"));
    await page.screenshot({
      path: path.join(artifacts, "n6-mobile-390-final.jpg"),
      type: "jpeg", quality: 92, fullPage: true,
    });
    await page.locator('.tab[data-view-target="workflow"]').click();
    await page.waitForFunction(() => {
      return getComputedStyle(document.querySelector("#workflow")).opacity === "1";
    });
    results.push(await inspect(page, "mobile-workflow"));
    await page.screenshot({
      path: path.join(artifacts, "n6-workflow-mobile-390-final.jpg"),
      type: "jpeg", quality: 92, fullPage: true,
    });
    const documentWidthCheck = await page.evaluate(() => ({
      viewport: innerWidth,
      documentWidth: document.documentElement.scrollWidth,
    }));

    if (process.env.N6_VERIFY_APPEND === "1") {
      const appendClient = await browser.newPage({ viewport: { width: 1440, height: 1000 } });
      const appendConsoleErrors = [];
      const appendPageErrors = [];
      appendClient.on("console", (message) => {
        if (message.type() === "error") appendConsoleErrors.push(message.text());
      });
      appendClient.on("pageerror", (error) => appendPageErrors.push(error.message));
      await waitForReady(appendClient);
      const initial = await appendClient.locator("#event-count").textContent();
      const latest = JSON.parse(fs.readFileSync(source, "utf8").trim().split(/\r?\n/).at(-1));
      const appendRow = {
        seq: Number(latest.seq) + 1,
        ts: Number(latest.ts) + 1,
        agent: "Verifier",
        action: "N6 SSE append transport check",
        handoff_to: "",
        reason: "Appended source line received without page reload",
        scenario: "live-append-check",
        ended_ms: Number(latest.ts) + 2,
        ok: false,
      };
      fs.appendFileSync(source, JSON.stringify(appendRow) + "\n", "utf8");
      await appendClient.waitForFunction((seq) => {
        return document.querySelector(`#events .event[data-seq="${seq}"]`) !== null;
      }, appendRow.seq, { timeout: 10000 });
      const appended = await inspect(appendClient, "desktop-sse-append");
      await appendClient.screenshot({
        path: path.join(artifacts, "n6-sse-append-desktop-final.jpg"),
        type: "jpeg", quality: 92, fullPage: true,
      });
      results.push({ ...appended, appendRow, loadedBefore: initial, consoleErrors: appendConsoleErrors, pageErrors: appendPageErrors });
      await appendClient.close();
    }

    const evidence = {
      url: baseURL,
      results,
      documentWidthCheck,
      requestedJiuwenEvents: requested,
      consoleErrors,
      pageErrors,
    };
    fs.writeFileSync(evidenceFile, JSON.stringify(evidence, null, 2) + "\n", "utf8");
    process.stdout.write(JSON.stringify(evidence, null, 2) + "\n");
    const lowContrast = results.some((result) => {
      const values = Object.values(result.workflowOpacity);
      return values.some((value) => value !== null && value < 0.99);
    });
    if (consoleErrors.length || pageErrors.length || lowContrast) process.exitCode = 1;
  } finally {
    if (page) await page.close();
    await browser.close();
  }
}

main().catch((error) => {
  console.error(error);
  process.exit(1);
});
