"use strict";
const token = new URLSearchParams(location.search).get("t") || "";
const $ = (id) => document.getElementById(id);
let state = null;
const seenTasks = new Set();
const watchTasks = new Map(); // task id -> true when started by this window

async function api(path, opts = {}) {
  const res = await fetch(path, { method: "POST", ...opts, headers: { "X-Token": token, ...(opts.headers || {}) } });
  const body = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(body.error || res.statusText);
  if (body.task) watchTasks.set(body.task, true);
  return body;
}

function toast(msg, err = false) {
  const el = document.createElement("div");
  el.className = "toast" + (err ? " err" : "");
  const x = document.createElement("button");
  x.textContent = "×";
  x.onclick = () => el.remove();
  el.append(x, document.createTextNode(msg));
  $("toasts").append(el);
  setTimeout(() => el.remove(), err ? 15000 : 5000);
}

const fmtBytes = (n) => n >= 1 << 30 ? (n / (1 << 30)).toFixed(2) + " GB" : (n / (1 << 20)).toFixed(0) + " MB";
const esc = (s) => String(s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));

async function poll() {
  try {
    const r = await fetch("/api/status", { headers: { "X-Token": token } });
    if (!r.ok) throw new Error();
    state = await r.json();
    render();
  } catch {
    $("status").className = "status";
    $("status").querySelector("span").textContent = "APK Runner closed. You can close this window.";
  }
}

function render() {
  const s = state;
  const st = $("status");
  const labels = { stopped: "Android is off", starting: "Starting Android…", running: "Android is running", stopping: "Stopping Android…" };
  st.className = "status " + s.android;
  st.querySelector("span").textContent = !s.setupDone ? "Android not set up" : (s.androidMsg || labels[s.android]);

  const setupTask = (s.tasks || []).find((t) => t.title === "Setting up Android" && (t.state === "running" || t.state === "queued"));
  const showSetup = !s.setupDone || !!setupTask;
  $("setup").hidden = !showSetup;
  $("home").hidden = showSetup;

  // setup screen
  if (showSetup) {
    $("comps").innerHTML = s.components.map((c) => `<li class="${c.installed ? "ok" : ""}"><span class="tick">${c.installed ? '<svg viewBox="0 0 24 24"><path d="M5 12.5l4.5 4.5L19 7.5"/></svg>' : ""}</span>${esc(c.name)}<span class="ver">${c.installed ? esc(c.version) : ""}</span></li>`).join("");
    const need = 12;
    $("disk").textContent = s.diskFreeGB ? `${s.diskFreeGB.toFixed(0)} GB free on this drive · Android needs about ${need} GB` : "";
    $("disk").classList.toggle("low", s.diskFreeGB > 0 && s.diskFreeGB < need);
    $("setupBtn").hidden = !!setupTask;
    $("setupProgress").hidden = !setupTask;
    if (setupTask) setBar($("setupProgress"), setupTask);
  }

  // header buttons
  const pb = $("powerBtn");
  pb.hidden = !s.setupDone;
  $("screenBtn").hidden = !s.setupDone || s.android !== "running";
  if (s.android === "running") { pb.textContent = "Stop Android"; pb.disabled = false; pb.dataset.act = "stop"; }
  else if (s.android === "stopped") { pb.textContent = "Start Android"; pb.disabled = false; pb.dataset.act = "start"; }
  else { pb.textContent = labels[s.android]; pb.disabled = true; }

  // virtualization warning
  const acc = s.accel && !s.accel.ok;
  $("accel").hidden = !acc;
  if (acc) {
    $("accelMsg").textContent = s.accel.message;
    $("hvBtn").hidden = !s.accel.fixable;
  }

  renderApps(s.apps || []);
  renderTasks(s.tasks || []);
}

function setBar(root, t) {
  const bar = root.querySelector(".bar");
  const pct = t.total > 0 ? Math.min(100, (t.done / t.total) * 100) : 0;
  bar.classList.toggle("indet", !(t.total > 0));
  bar.querySelector("i").style.width = t.total > 0 ? pct.toFixed(1) + "%" : "";
  root.querySelector(".step").textContent = t.step || t.title;
  root.querySelector(".num").textContent = t.total > 0 ? `${fmtBytes(t.done)} / ${fmtBytes(t.total)}` : "";
}

let lastAppsKey = "";
function renderApps(apps) {
  const key = JSON.stringify(apps);
  $("count").textContent = apps.length ? apps.length : "";
  $("empty").hidden = apps.length > 0;
  if (key === lastAppsKey) return;
  lastAppsKey = key;
  const v = Date.now();
  $("grid").innerHTML = apps.map((a) => `
    <div class="tile" data-pkg="${esc(a.pkg)}">
      ${a.open ? '<span class="live">Open</span>' : ""}
      ${a.hasIcon ? `<img class="ic" data-open src="/icons/${esc(a.pkg)}.png?v=${v}" alt="">` : `<div class="ic" data-open>${esc((a.label[0] || "?").toUpperCase())}</div>`}
      <h4 title="${esc(a.label)}">${esc(a.label)}</h4>
      <div class="meta" title="${esc(a.pkg)}">${a.version ? "v" + esc(a.version) : esc(a.pkg)}</div>
      <div class="row">
        ${a.open ? '<button class="btn" data-act="close">Close</button>' : '<button class="btn primary" data-act="open">Open</button>'}
        <button class="icon-btn more" data-act="menu" title="More"><svg viewBox="0 0 24 24"><circle cx="5" cy="12" r="1.3"/><circle cx="12" cy="12" r="1.3"/><circle cx="19" cy="12" r="1.3"/></svg></button>
      </div>
    </div>`).join("");
}

function renderTasks(tasks) {
  const box = $("tasks");
  const active = tasks.filter((t) => (t.state === "running" || t.state === "queued") && t.title !== "Setting up Android");
  box.innerHTML = active.map((t) => `
    <div class="task"><b>${esc(t.title)}</b>${t.state === "queued" ? ' <span class="muted" style="display:inline">· waiting</span>' : ""}
      <div class="bar ${t.total > 0 ? "" : "indet"}"><i style="width:${t.total > 0 ? ((t.done / t.total) * 100).toFixed(1) : 0}%"></i></div>
      <div class="bar-text"><span>${esc(t.step || "")}</span><span>${t.total > 0 ? fmtBytes(t.done) + " / " + fmtBytes(t.total) : ""}</span></div>
    </div>`).join("");
  for (const t of tasks) {
    if ((t.state === "done" || t.state === "failed") && !seenTasks.has(t.id)) {
      seenTasks.add(t.id);
      const mine = watchTasks.has(t.id);
      if (t.state === "failed" && (mine || !t.silent)) toast(t.error || t.title + " failed", true);
      else if (t.state === "done" && t.result && (mine || !t.silent)) toast(t.result);
    }
  }
}

// first status call marks old finished tasks as seen so they don't toast again
(async () => {
  try {
    const r = await fetch("/api/status", { headers: { "X-Token": token } });
    state = await r.json();
    (state.tasks || []).forEach((t) => { if (t.state === "done" || t.state === "failed") seenTasks.add(t.id); });
    render();
  } catch {}
  setInterval(poll, 1000);
})();

// keeps APK Runner alive while this window is open (even minimized)
const events = new EventSource("/api/events?t=" + encodeURIComponent(token));
events.addEventListener("quit", () => { events.close(); });

// --- actions ---
const run = (p) => p.catch((e) => toast(e.message, true));
$("setupBtn").onclick = () => run(api("/api/setup"));
$("powerBtn").onclick = (e) => run(api(e.currentTarget.dataset.act === "stop" ? "/api/android/stop" : "/api/android/start"));
$("screenBtn").onclick = () => run(api("/api/screen"));
$("emptyScreen").onclick = (e) => { e.preventDefault(); run(api("/api/screen")); };
$("hvBtn").onclick = () => run(api("/api/hypervisor").then(() => toast("Done. Restart Windows to finish turning it on, then open APK Runner again.")));
$("recheckBtn").onclick = () => run(api("/api/accel-recheck"));

$("grid").addEventListener("click", (e) => {
  const tile = e.target.closest(".tile");
  if (!tile) return;
  const pkg = tile.dataset.pkg;
  const el = e.target.closest("[data-act],[data-open]");
  if (!el) return;
  const act = el.dataset.act || "open";
  if (act === "menu") return openMenu(el, pkg);
  if (act === "open") {
    const a = state.apps.find((x) => x.pkg === pkg);
    if (a && a.open) return;
  }
  run(api(`/api/apps/${encodeURIComponent(pkg)}/${act}`));
});

function openMenu(anchor, pkg) {
  const a = state.apps.find((x) => x.pkg === pkg);
  const m = $("menu");
  const win = state.platform === "windows";
  m.innerHTML = `
    <button data-m="landscape">${a.landscape ? "✓ " : ""}Landscape window</button>
    <button data-m="mainscreen">${a.mainScreen ? "✓ " : ""}Open on the main Android screen</button>
    ${win ? `<button data-m="shortcut">${a.shortcut ? "Re-create" : "Add"} desktop shortcut</button>` : ""}
    <hr><button data-m="uninstall" class="danger">Uninstall</button>`;
  const r = anchor.getBoundingClientRect();
  m.hidden = false;
  m.style.left = Math.min(r.left, innerWidth - m.offsetWidth - 8) + "px";
  m.style.top = (r.bottom + 6 + m.offsetHeight > innerHeight ? r.top - m.offsetHeight - 6 : r.bottom + 6) + "px";
  m.onclick = (e) => {
    const b = e.target.closest("[data-m]");
    if (!b) return;
    m.hidden = true;
    const act = b.dataset.m;
    if (act === "uninstall" && !confirm(`Uninstall ${a.label}? Its data inside Android is deleted too.`)) return;
    run(api(`/api/apps/${encodeURIComponent(pkg)}/${act}`).then(() => {
      if (act === "shortcut") toast(`Shortcut for ${a.label} added to the desktop.`);
      if (act === "landscape") toast(`${a.label} will open ${a.landscape ? "upright" : "in landscape"} next time.`);
      if (act === "mainscreen") toast(a.mainScreen ? `${a.label} will open in its own window next time.` : `${a.label} will open on the main Android screen next time (for apps that close right away).`);
    }));
  };
}
document.addEventListener("click", (e) => { if (!e.target.closest("#menu,[data-act=menu]")) $("menu").hidden = true; });

// --- install: picker + drag & drop anywhere ---
function upload(file) {
  if (!/\.(apk|xapk|apks|apkm)$/i.test(file.name)) { toast(`${file.name} isn't an APK.`, true); return; }
  const el = document.createElement("div");
  el.className = "task";
  el.innerHTML = `<b></b><div class="bar"><i></i></div><div class="bar-text"><span>Copying to APK Runner…</span><span class="n"></span></div>`;
  el.querySelector("b").textContent = "Installing " + file.name;
  $("tasks").prepend(el);
  const xhr = new XMLHttpRequest();
  xhr.open("POST", "/api/install?name=" + encodeURIComponent(file.name));
  xhr.setRequestHeader("X-Token", token);
  xhr.upload.onprogress = (e) => {
    if (e.lengthComputable) {
      el.querySelector("i").style.width = ((e.loaded / e.total) * 100).toFixed(1) + "%";
      el.querySelector(".n").textContent = `${fmtBytes(e.loaded)} / ${fmtBytes(e.total)}`;
    }
  };
  xhr.onload = () => {
    el.remove();
    try {
      const b = JSON.parse(xhr.responseText);
      if (xhr.status !== 200) throw new Error(b.error);
      watchTasks.set(b.task, true);
    } catch (e) { toast(e.message || "Upload failed", true); }
  };
  xhr.onerror = () => { el.remove(); toast("Upload failed", true); };
  xhr.send(file);
}
$("file").onchange = (e) => { [...e.target.files].forEach(upload); e.target.value = ""; };
let dragDepth = 0;
addEventListener("dragenter", (e) => { if (e.dataTransfer.types.includes("Files")) { dragDepth++; document.body.classList.add("dragging"); } });
addEventListener("dragleave", () => { if (--dragDepth <= 0) { dragDepth = 0; document.body.classList.remove("dragging"); } });
addEventListener("dragover", (e) => e.preventDefault());
addEventListener("drop", (e) => {
  e.preventDefault();
  dragDepth = 0;
  document.body.classList.remove("dragging");
  if (!state || !state.setupDone) { toast("Set up Android first.", true); return; }
  [...e.dataTransfer.files].forEach(upload);
});

// --- settings ---
$("settingsBtn").onclick = () => {
  const s = state.settings;
  $("sRam").value = s.ramMB;
  $("sCores").value = s.cores;
  $("sHd").checked = s.hd;
  $("sStop").checked = s.stopOnExit;
  $("about").textContent = `APK Runner ${state.version} · data in ${state.home}`;
  $("removeBtn").hidden = !state.setupDone;
  $("settings").showModal();
};
$("saveSettings").onclick = () => run(api("/api/settings", {
  body: JSON.stringify({ ramMB: +$("sRam").value, cores: +$("sCores").value, hd: $("sHd").checked, stopOnExit: $("sStop").checked }),
  headers: { "Content-Type": "application/json" },
}).then(() => toast("Settings saved.")));
$("logsBtn").onclick = () => run(api("/api/logs"));
$("removeBtn").onclick = () => {
  if (!confirm("Delete Android and every app inside it? This frees about 10 GB. You can set it up again later.")) return;
  $("settings").close();
  run(api("/api/android/remove"));
};
