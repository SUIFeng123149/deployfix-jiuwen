"use strict";

const EVENTS_PATH = "/api/v1/jiuwen/events";
const STATUS_PATH = "/api/v1/jiuwen/status";
const agents = ["IntakeScout", "DependencyPlanner", "Diagnoser", "Verifier"];
const roles = {
  IntakeScout: "形态侦察",
  DependencyPlanner: "依赖编排",
  Diagnoser: "根因诊断",
  Verifier: "证据判定"
};

const list = document.getElementById("events");
const empty = document.getElementById("empty-state");
const emptyMessage = document.getElementById("empty-message");
const connection = document.getElementById("connection");
const connectionLabel = document.getElementById("connection-label");
const lastEvent = document.getElementById("last-event");
const sourceBadge = document.getElementById("source-badge");
const sourceFile = document.getElementById("source-file");
const scenarioName = document.getElementById("scenario-name");
const eventCount = document.getElementById("event-count");
const agentCount = document.getElementById("agent-count");
const reasonCount = document.getElementById("reason-count");
const latestHandoff = document.getElementById("latest-handoff");

let received = [];
let currentScenario = "";

function text(tag, className, content) {
  const element = document.createElement(tag);
  if (className) element.className = className;
  element.textContent = content;
  return element;
}

function handoffIcon() {
  const namespace = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(namespace, "svg");
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  const path = document.createElementNS(namespace, "path");
  path.setAttribute("d", "M5 12h14m-5-5 5 5-5 5");
  svg.appendChild(path);
  return svg;
}

function renderEvent(event) {
  if (!event || typeof event !== "object") return;
  const seq = Number(event.seq);
  if (!Number.isInteger(seq) || seq <= 0) return;
  if (received.some((item) => item.seq === seq)) return;
  received.push(event);
  received.sort((a, b) => Number(a.seq) - Number(b.seq));

  const row = document.createElement("li");
  row.className = "event";
  row.dataset.seq = String(seq);
  row.appendChild(text("span", "event-seq", `#${String(seq).padStart(2, "0")}`));
  const identity = document.createElement("div");
  identity.className = "event-agent";
  identity.appendChild(text("strong", "", String(event.agent || "未知 Agent")));
  identity.appendChild(text("span", "", roles[event.agent] || "编排参与者"));
  row.appendChild(identity);
  const copy = document.createElement("div");
  copy.className = "event-copy";
  copy.appendChild(text("strong", "", String(event.action || "未记录动作")));
  const reason = String(event.reason || "").trim();
  copy.appendChild(text("p", reason ? "" : "is-missing", reason ? `理由 · ${reason}` : "未给理由"));
  row.appendChild(copy);
  const handoff = document.createElement("span");
  handoff.className = event.handoff_to ? "event-handoff" : "event-handoff is-final";
  handoff.appendChild(handoffIcon());
  handoff.appendChild(document.createTextNode(event.handoff_to ? String(event.handoff_to) : "流程终点"));
  row.appendChild(handoff);
  list.appendChild(row);

  if (event.scenario) currentScenario = String(event.scenario);
  updateSummary();
  updateWorkflow();
}

function updateSummary() {
  empty.hidden = received.length > 0;
  list.hidden = received.length === 0;
  eventCount.textContent = String(received.length);
  scenarioName.textContent = currentScenario || "未标注场景";
  const seenAgents = new Set(received.map((event) => event.agent).filter(Boolean));
  agentCount.textContent = `${seenAgents.size} / ${agents.length}`;
  const handoffs = received.filter((event) => Boolean(event.handoff_to));
  const explained = handoffs.filter((event) => String(event.reason || "").trim());
  reasonCount.textContent = `${explained.length} / ${handoffs.length}`;
  if (received.length) {
    const last = received[received.length - 1];
    const stamp = Number(last.ts);
    lastEvent.textContent = Number.isFinite(stamp) && stamp > 0
      ? `${last.agent} · ${new Date(stamp).toLocaleTimeString("zh-CN", { hour12: false })}`
      : `${last.agent} · 已接收`;
  }
}

function updateWorkflow() {
  const seen = new Set(received.map((event) => event.agent));
  document.querySelectorAll(".flow-step").forEach((step) => {
    const active = seen.has(step.dataset.agent);
    step.classList.toggle("is-seen", active);
    step.querySelector(".flow-status").textContent = active ? "已参与本次运行" : "未出现";
  });
  const handoffs = received.filter((event) => Boolean(event.handoff_to) && String(event.reason || "").trim());
  if (!handoffs.length) {
    latestHandoff.textContent = "尚无可展示的记录";
    return;
  }
  const latest = handoffs[handoffs.length - 1];
  latestHandoff.textContent = `${latest.agent} → ${latest.handoff_to} · ${latest.reason}`;
}

function setConnection(state, label) {
  connection.dataset.state = state;
  connectionLabel.textContent = label;
}

async function loadStatus() {
  try {
    const response = await fetch(STATUS_PATH, { cache: "no-store" });
    if (!response.ok) throw new Error(`HTTP ${response.status}`);
    const status = await response.json();
    sourceBadge.dataset.state = status.state || "unknown";
    sourceBadge.textContent = status.state === "ready"
      ? `已载入 ${status.loaded} 条记录`
      : "来源未就绪";
    sourceFile.textContent = status.path || "来源未配置";
    if (status.state !== "ready") {
      emptyMessage.textContent = status.message || "未配置真实事件来源。";
    }
  } catch (error) {
    sourceBadge.dataset.state = "error";
    sourceBadge.textContent = "来源状态不可用";
    emptyMessage.textContent = `无法读取来源状态：${error.message}`;
  }
}

function connect() {
  setConnection("connecting", "正在连接 SSE");
  const stream = new EventSource(EVENTS_PATH);
  stream.onopen = () => setConnection("open", "SSE 已连接 · 只读");
  stream.onmessage = (message) => {
    try {
      renderEvent(JSON.parse(message.data));
    } catch (error) {
      setConnection("error", "收到无效事件");
      console.error("invalid SSE event", error);
    }
  };
  stream.onerror = () => {
    if (stream.readyState === EventSource.CONNECTING) {
      setConnection("connecting", "SSE 重连中");
    } else {
      setConnection("error", "SSE 连接中断");
    }
  };
}

function bindTabs() {
  document.querySelectorAll(".tab").forEach((tab) => {
    tab.addEventListener("click", () => {
      const target = tab.dataset.viewTarget;
      document.body.dataset.view = target;
      document.querySelectorAll(".tab").forEach((item) => {
        const active = item === tab;
        item.classList.toggle("is-active", active);
        item.setAttribute("aria-pressed", String(active));
      });
      document.querySelectorAll(".view").forEach((view) => {
        view.hidden = view.id !== target;
      });
      if (location.hash !== `#${target}`) history.replaceState(null, "", `#${target}`);
    });
  });
  const requested = location.hash.slice(1);
  const initial = document.querySelector(`.tab[data-view-target="${requested}"]`);
  if (initial) initial.click();
}

list.hidden = true;
bindTabs();
loadStatus();
connect();
