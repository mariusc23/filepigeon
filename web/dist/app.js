const view = document.getElementById("view");
const toastEl = document.getElementById("toast");
const reviewCount = document.getElementById("review-count");
const pauseAll = document.getElementById("pause-all");
const live = document.getElementById("live");

let status = { home: "", folders: [], paused_all: false };
let current = "";
let signedOut = false;

class SignedOut extends Error {}

async function api(path, { method = "GET", body, headers = {} } = {}) {
  const res = await fetch(path, {
    method,
    headers: body ? { "Content-Type": "application/json", ...headers } : headers,
    body: body ? JSON.stringify(body) : undefined,
    credentials: "same-origin",
  });
  if (res.status === 401) throw new SignedOut();
  const text = await res.text();
  const data = text ? JSON.parse(text) : null;
  if (!res.ok) throw new Error(data?.error || `${res.status} ${res.statusText}`);
  return data;
}

const esc = (s) =>
  String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]);

function tilde(p) {
  const home = status.home;
  if (home && (p === home || p.startsWith(home + "/"))) return "~" + p.slice(home.length);
  return p;
}

function rel(p, base) {
  if (base && p.startsWith(base + "/")) return p.slice(base.length + 1);
  return tilde(p);
}

const base = (p) => p.slice(p.lastIndexOf("/") + 1);
const dir = (p) => p.slice(0, p.lastIndexOf("/"));

function ago(iso) {
  const t = Date.parse(iso);
  if (!t || t < 0) return "never";
  const s = Math.round((Date.now() - t) / 1000);
  if (s < 60) return "just now";
  if (s < 3600) return `${Math.round(s / 60)} min ago`;
  if (s < 86400) return `${Math.round(s / 3600)} h ago`;
  return new Date(t).toLocaleDateString(undefined, { month: "short", day: "numeric" });
}

const when = (iso) =>
  new Date(iso).toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });

let toastTimer;
function toast(message, error = false) {
  toastEl.textContent = message;
  toastEl.classList.toggle("error", error);
  toastEl.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => (toastEl.hidden = true), error ? 8000 : 3500);
}

function reason(text) {
  return text
    .split("; ")
    .filter(Boolean)
    .map((part) => part.replace(/^llm /, "model ").replace(/ \(cached\)$/, ""))
    .join(" and ");
}

function summary(actions) {
  const kinds = actions.map((a) => (a.review ? "rename" : a.kind));
  if (kinds[0] === "trash") return "Move to Trash";
  if (kinds[0] === "copy") return kinds.length > 1 ? "Copy and rename" : "Copy";
  if (kinds.length > 1) return "Move and rename";
  const a = actions[0];
  return dir(a.from) === dir(a.to) ? "Rename" : "Move";
}

/* Review */

async function renderReview() {
  const items = await api("/api/queue");
  updateCount(items.length);
  if (items.length === 0) {
    view.innerHTML = `
      <h1>Review</h1>
      <div class="empty">
        <p>Nothing waits for review. New files in review folders, and renames that a model proposes, show up here.</p>
      </div>`;
    return;
  }
  const byFolder = Map.groupBy(items, (it) => it.folder);
  let html = `<h1>Review</h1>
    <p class="lede">Approve to apply. You can change a proposed name before you approve it. Rejected files stay out of the queue until they change.</p>`;
  for (const [folder, group] of byFolder) {
    html += `<h2><span class="folder">${esc(tilde(folder))}</span> <button type="button" class="quiet" data-select="${esc(folder)}">Select all</button></h2>
      <ul class="items">${group.map((it) => itemRow(it, folder)).join("")}</ul>`;
  }
  html += `<div class="bulk" id="bulk" hidden>
      <span id="bulk-label"></span>
      <button type="button" class="reject" data-bulk="reject">Reject</button>
      <button type="button" class="approve" data-bulk="approve">Approve</button>
    </div>`;
  view.innerHTML = html;
}

function itemRow(it, folder) {
  const first = it.actions[0];
  const last = it.actions[it.actions.length - 1];
  const trash = last.kind === "trash";
  const original = base(first.from);
  const proposed = trash ? "" : base(last.to);
  const target = trash
    ? `<span class="trash-note">Move to Trash</span>`
    : `<span class="dir path">${esc(rel(dir(last.to), folder) || ".")}/</span>
       <input class="name ${proposed === original ? "same" : ""}" value="${esc(proposed)}" data-original="${esc(proposed)}"
         aria-label="New name for ${esc(original)}" spellcheck="false">`;
  return `<li class="item" data-id="${it.id}">
      <input type="checkbox" aria-label="Select ${esc(original)}" data-check="${it.id}" data-folder="${esc(folder)}">
      <div>
        <div class="from path">${esc(rel(first.from, folder))}</div>
        <div class="to">${trash ? "" : "to"} ${target}</div>
      </div>
      <div class="row-actions">
        <button type="button" class="reject" data-reject="${it.id}">Reject</button>
        <button type="button" class="approve" data-approve="${it.id}">Approve</button>
      </div>
      <div class="reason">${esc(summary(it.actions))}${last.reason ? ", proposed by " + esc(reason(last.reason)) : ""}</div>
      ${it.status === "failed" ? `<div class="failed">Could not apply: ${esc(it.error)}</div>` : ""}
    </li>`;
}

function names(ids) {
  const out = {};
  for (const id of ids) {
    const input = view.querySelector(`.item[data-id="${id}"] .name`);
    if (input && input.value.trim() !== input.dataset.original) out[id] = input.value.trim();
  }
  return out;
}

async function decide(verb, ids) {
  for (const id of ids) view.querySelector(`.item[data-id="${id}"]`)?.classList.add("leaving");
  for (const b of view.querySelectorAll("button")) b.disabled = true;
  try {
    const body = { ids: ids.map(Number) };
    if (verb === "approve") body.names = names(ids);
    const res = await api(`/api/queue/${verb}`, { method: "POST", body });
    if (verb === "approve") {
      if (res.error) toast(`Applied ${res.done} of ${ids.length}. ${res.error}`, true);
      else toast(`Applied ${res.done} ${res.done === 1 ? "item" : "items"}. Undo it from History.`);
    } else {
      toast(`Rejected ${ids.length} ${ids.length === 1 ? "item" : "items"}.`);
    }
  } catch (err) {
    handle(err);
  }
  await show();
}

function syncBulk() {
  const bulk = document.getElementById("bulk");
  if (!bulk) return;
  const n = view.querySelectorAll("[data-check]:checked").length;
  bulk.hidden = n === 0;
  document.getElementById("bulk-label").textContent = `${n} selected`;
}

view.addEventListener("click", (e) => {
  const t = e.target.closest("button");
  if (!t) return;
  if (t.dataset.approve) decide("approve", [t.dataset.approve]);
  else if (t.dataset.reject) decide("reject", [t.dataset.reject]);
  else if (t.dataset.bulk) {
    const ids = [...view.querySelectorAll("[data-check]:checked")].map((c) => c.dataset.check);
    decide(t.dataset.bulk, ids);
  } else if (t.dataset.select !== undefined) {
    const boxes = [...view.querySelectorAll(`[data-check][data-folder="${CSS.escape(t.dataset.select)}"]`)];
    const on = boxes.some((b) => !b.checked);
    boxes.forEach((b) => (b.checked = on));
    syncBulk();
  } else if (t.dataset.run) folderAction("run", t.dataset.run);
  else if (t.dataset.pause) folderAction("pause", t.dataset.pause);
  else if (t.dataset.resume) folderAction("resume", t.dataset.resume);
  else if (t.dataset.undo) undo(t.dataset.undo);
});

view.addEventListener("change", (e) => {
  if (e.target.matches("[data-check]")) syncBulk();
});

view.addEventListener("input", (e) => {
  if (!e.target.matches(".name")) return;
  const edited = e.target.value.trim() !== e.target.dataset.original;
  e.target.classList.toggle("edited", edited);
});

view.addEventListener("keydown", (e) => {
  if (e.key === "Enter" && e.target.matches(".name")) {
    decide("approve", [e.target.closest(".item").dataset.id]);
  }
});

function updateCount(n) {
  reviewCount.hidden = n === 0;
  reviewCount.textContent = n;
}

/* Folders */

async function renderFolders() {
  status = await api("/api/status");
  syncPauseAll();
  if (status.folders.length === 0) {
    view.innerHTML = `<h1>Folders</h1>
      <div class="empty"><p>No folders yet. Add one under <code>folders:</code> in <code>${esc(tilde(status.config))}</code>, then restart <code>filepigeon serve</code>.</p></div>`;
    return;
  }
  view.innerHTML = `<h1>Folders</h1>
    <p class="lede">Each folder runs when it changes, or on its schedule. Paused folders wait until you resume them.</p>
    <div class="cabinet">${status.folders.map(hole).join("")}</div>`;
}

function hole(f) {
  const runs = f.schedule ? `On schedule <code>${esc(f.schedule)}</code>` : "When it changes";
  const mode = f.mode === "auto" ? "Applies changes" : "Asks first";
  return `<section class="hole ${f.paused ? "paused" : ""}" aria-label="${esc(tilde(f.path))}">
      <div class="plate">${esc(tilde(f.path))}</div>
      <div class="tally">
        <strong class="${f.queued ? "" : "zero"}">${f.queued}</strong>
        ${f.queued ? `<a href="#review">waiting for review</a>` : `<span>waiting</span>`}
      </div>
      <dl class="facts">
        <dt>Mode</dt><dd>${f.copy ? "Copies, " + mode.toLowerCase() : mode}</dd>
        <dt>Runs</dt><dd>${f.paused ? "Paused" : runs}</dd>
        <dt>Last run</dt><dd>${esc(ago(f.last_run))}</dd>
        <dt>Applied</dt><dd>${f.applied} without review</dd>
        ${f.dest !== f.path ? `<dt>Sorts into</dt><dd class="path">${esc(tilde(f.dest))}</dd>` : ""}
        <dt>Model</dt><dd>${f.provider ? esc(f.provider) : "Rules only"}</dd>
      </dl>
      ${f.last_error ? `<div class="err">Last run failed: ${esc(f.last_error)}</div>` : ""}
      <div class="buttons">
        <button type="button" class="quiet" data-run="${esc(f.path)}" ${f.paused ? "disabled" : ""}>Run now</button>
        ${f.paused
          ? `<button type="button" class="quiet" data-resume="${esc(f.path)}" ${status.paused_all ? "disabled" : ""}>Resume</button>`
          : `<button type="button" class="quiet" data-pause="${esc(f.path)}">Pause</button>`}
      </div>
    </section>`;
}

async function folderAction(verb, path) {
  try {
    if (verb === "run") {
      await api("/api/folders/run", { method: "POST", body: { path } });
      toast(`Running ${tilde(path)}.`);
    } else {
      await api(`/api/${verb}`, { method: "POST", body: { path } });
      toast(`${verb === "pause" ? "Paused" : "Resumed"} ${tilde(path)}.`);
    }
  } catch (err) {
    handle(err);
  }
  show();
}

function syncPauseAll() {
  pauseAll.textContent = status.paused_all ? "Resume all" : "Pause all";
}

pauseAll.addEventListener("click", async () => {
  try {
    await api(status.paused_all ? "/api/resume" : "/api/pause", { method: "POST", body: {} });
    status.paused_all = !status.paused_all;
    syncPauseAll();
    toast(status.paused_all ? "Paused every folder." : "Resumed every folder.");
  } catch (err) {
    handle(err);
  }
  show();
});

/* History */

async function renderHistory() {
  const plans = await api("/api/history?limit=100");
  if (plans.length === 0) {
    view.innerHTML = `<h1>History</h1><div class="empty"><p>Nothing applied yet. Every change filepigeon makes shows up here, and you can undo it.</p></div>`;
    return;
  }
  view.innerHTML = `<h1>History</h1>
    <p class="lede">Each entry is one batch of changes. Undo puts the files back where they were.</p>
    <ul class="log">${plans.map(planRow).join("")}</ul>`;
  for (const d of view.querySelectorAll("details[data-plan]")) {
    d.addEventListener("toggle", () => d.open && loadEntries(d), { once: true });
  }
}

function planRow(p) {
  const undone = p.reverted === p.actions;
  const state = undone ? "Undone" : p.reverted ? `${p.reverted} undone` : "";
  return `<li>
      <div class="plan-head">
        <span class="when">${esc(when(p.at))}</span>
        <details data-plan="${esc(p.id)}">
          <summary><span class="path">${esc(base(p.first.from))}</span>
            <span class="undone">${p.actions > 1 ? `and ${p.actions - 1} more ${p.actions === 2 ? "change" : "changes"}` : ""}${state ? ` (${state})` : ""}</span></summary>
          <ul class="entries"><li class="stamp">Loading</li></ul>
        </details>
        <button type="button" class="quiet" data-undo="${esc(p.id)}" ${undone ? "disabled" : ""}>Undo</button>
      </div>
    </li>`;
}

async function loadEntries(d) {
  const list = d.querySelector(".entries");
  try {
    const entries = await api(`/api/history/${encodeURIComponent(d.dataset.plan)}`);
    list.innerHTML = entries.reverse().map((e) => entryRow(e)).join("");
  } catch (err) {
    handle(err);
  }
}

function entryRow(e, withTime = false) {
  const a = e.action;
  const target = a.kind === "trash" ? "Trash" : rel(a.to, dir(a.from));
  return `<li class="entry ${e.reverted ? "reverted" : ""}">
      ${withTime ? `<span class="stamp">${esc(when(e.at))}</span>` : ""}
      <span class="kind">${esc(a.kind)}</span>
      <span class="path">${esc(tilde(a.from))} → ${esc(target)}</span>
    </li>`;
}

async function undo(id) {
  if (!confirm("Put the files of this batch back where they were?")) return;
  try {
    const res = await api(`/api/history/${encodeURIComponent(id)}/undo`, { method: "POST" });
    if (res.error) toast(`Undid ${res.reverted}. ${res.error}`, true);
    else toast(`Undid ${res.reverted} ${res.reverted === 1 ? "change" : "changes"}.`);
  } catch (err) {
    handle(err);
  }
  show();
}

/* Activity */

async function renderActivity() {
  const entries = await api("/api/activity?limit=200");
  view.innerHTML = entries.length
    ? `<h1>Activity</h1><p class="lede">The latest file changes, newest first. Struck-through changes were undone.</p>
       <ul class="log activity">${entries.map((e) => entryRow(e, true)).join("")}</ul>`
    : `<h1>Activity</h1><div class="empty"><p>No file changes yet.</p></div>`;
}

/* Models */

async function renderModels() {
  view.innerHTML = `<h1>Models</h1><p class="lede">Checking model servers.</p>`;
  const { configured, detected } = await api("/api/providers");
  const ok = (s) => s.startsWith("ok");
  view.innerHTML = `<h1>Models</h1>
    <p class="lede">Providers come from <code>providers:</code> in <code>${esc(tilde(status.config || "the config"))}</code>.</p>
    <h2>In your config</h2>
    ${configured.length
      ? `<ul class="models">${configured.map((p) => `<li>
          <strong>${esc(p.name)}</strong>
          <span><code>${esc(p.model)}</code> at <code>${esc(p.url)}</code><br>
          <span class="${ok(p.status) ? "ok" : "bad"}">${esc(p.status)}</span></span></li>`).join("")}</ul>`
      : `<div class="empty"><p>No providers. Folders use rules only.</p></div>`}
    <h2>On this computer</h2>
    <ul class="models">${detected.map((s) => `<li>
        <strong>${esc(s.Name === "lmstudio" ? "LM Studio" : s.Name === "ollama" ? "Ollama" : s.Name)}</strong>
        <span>${s.Found
          ? `<span class="ok">Running</span> at <code>${esc(s.URL)}</code>, first chat model <code>${esc(s.Model)}</code>`
          : `<span class="bad">Not running</span> at <code>${esc(s.URL)}</code>`}</span></li>`).join("")}</ul>`;
}

/* Shell */

const views = { review: renderReview, folders: renderFolders, history: renderHistory, activity: renderActivity, models: renderModels };

async function show() {
  const name = location.hash.slice(1) in views ? location.hash.slice(1) : "review";
  const changed = name !== current;
  current = name;
  for (const a of document.querySelectorAll(".tabs a")) {
    a.toggleAttribute("aria-current", a.dataset.view === name);
    if (a.dataset.view === name) a.setAttribute("aria-current", "page");
  }
  if (signedOut) return renderSignedOut();
  try {
    await views[name]();
    if (name !== "review") api("/api/queue").then((q) => updateCount(q.length), () => {});
    if (changed) view.focus({ preventScroll: true });
  } catch (err) {
    handle(err);
  }
}

function renderSignedOut() {
  view.innerHTML = `<h1>Open filepigeon from the terminal</h1>
    <div class="empty"><p>This page needs the key that <code>filepigeon serve</code> keeps on your computer. Run <code>filepigeon open</code> to open it signed in.</p></div>`;
}

function handle(err) {
  if (err instanceof SignedOut) {
    signedOut = true;
    renderSignedOut();
    return;
  }
  toast(err.message, true);
}

let refreshTimer;
function refresh() {
  clearTimeout(refreshTimer);
  refreshTimer = setTimeout(() => {
    if (view.querySelector(".name.edited, [data-check]:checked, details[open], :focus.name")) {
      api("/api/queue").then((q) => updateCount(q.length), () => {});
      return;
    }
    show();
  }, 400);
}

function connect() {
  const events = new EventSource("/api/events");
  events.onopen = () => {
    live.classList.add("on");
    live.textContent = "Live";
    live.title = "Changes show up as they happen";
  };
  events.onmessage = refresh;
  events.onerror = () => {
    live.classList.remove("on");
    live.textContent = "Offline";
    live.title = "Live updates are off. filepigeon serve may have stopped.";
  };
}

async function start() {
  const token = new URLSearchParams(location.hash.slice(1)).get("token");
  if (token) {
    history.replaceState(null, "", location.pathname + "#review");
    try {
      await api("/api/session", { method: "POST", headers: { Authorization: `Bearer ${token}` } });
    } catch (err) {
      handle(err);
    }
  }
  try {
    status = await api("/api/status");
    syncPauseAll();
  } catch (err) {
    handle(err);
  }
  window.addEventListener("hashchange", show);
  await show();
  if (!signedOut) {
    connect();
    setInterval(refresh, 30000);
  }
}

start();
