// CraftBox dashboard. Plain JS, no build step, no external assets.
// All dynamic text goes through textContent (see h()), never innerHTML:
// player names, MOTDs, SSIDs and log lines are untrusted.
"use strict";

// ---------------------------------------------------------------- helpers

function h(tag, props, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (v === undefined || v === null || v === false) continue;
    if (k === "class") el.className = v;
    else if (k === "text") el.textContent = v;
    else if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "value") el.value = v;
    else if (k === "checked") el.checked = !!v;
    else el.setAttribute(k, v === true ? "" : v);
  }
  for (const kid of kids.flat(Infinity)) {
    if (kid === undefined || kid === null || kid === false) continue;
    el.append(kid instanceof Node ? kid : document.createTextNode(String(kid)));
  }
  return el;
}
const $ = (sel, root = document) => root.querySelector(sel);
// fill replaces el's children, skipping null/false and flattening arrays.
function fill(el, ...kids) {
  el.replaceChildren(...kids.flat(Infinity).filter((k) => k !== null && k !== undefined && k !== false));
}

class ApiError extends Error {
  constructor(status, msg) { super(msg); this.status = status; }
}

let clockSkew = 0; // server time - local time, from the Date header

async function api(method, path, body) {
  const opts = { method, headers: {}, credentials: "same-origin" };
  if (method !== "GET") opts.headers["X-CraftBox"] = "1";
  if (body !== undefined) {
    opts.headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  const res = await fetch(path, opts);
  const d = res.headers.get("Date");
  if (d) clockSkew = new Date(d).getTime() - Date.now();
  let data = null;
  try { data = await res.json(); } catch { /* empty body */ }
  if (res.status === 401 && path !== "/api/login") {
    // Only switch to the login page once: redrawing it again would wipe
    // whatever the user is typing.
    if (state.loggedIn) { state.loggedIn = false; renderLogin(); }
    throw new ApiError(401, "Logged out");
  }
  if (!res.ok) throw new ApiError(res.status, (data && data.error) || res.statusText);
  return data;
}

let toastTimer;
function toast(msg, bad) {
  const t = $("#toast");
  t.textContent = msg;
  t.className = "toast show" + (bad ? " bad" : "");
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { t.className = "toast" + (bad ? " bad" : ""); }, bad ? 7000 : 3500);
}

// run disables a button while an async action runs and reports errors.
async function run(btn, label, fn, okMsg) {
  const old = btn ? [...btn.childNodes] : null;
  if (btn) { btn.disabled = true; fill(btn, h("span", { class: "spinner", "aria-hidden": "true" }), label); }
  try {
    const r = await fn();
    if (okMsg) toast(typeof okMsg === "function" ? okMsg(r) : okMsg);
    return r;
  } catch (e) {
    if (!(e instanceof ApiError && e.status === 401)) toast(e.message, true);
    return undefined;
  } finally {
    if (btn) { btn.disabled = false; fill(btn, ...old); }
  }
}

// ask shows a modal. With typeToConfirm, the confirm button stays disabled
// until that exact text is typed.
function ask({ title, body, confirm, danger, typeToConfirm }) {
  const dlg = $("#dlg");
  return new Promise((resolve) => {
    const input = typeToConfirm ? h("input", { type: "text", autocomplete: "off", "aria-label": "Type " + typeToConfirm + " to confirm" }) : null;
    const yes = h("button", { class: danger ? "danger solid" : "primary", text: confirm, disabled: !!typeToConfirm });
    const no = h("button", { text: "Cancel" });
    if (input) input.addEventListener("input", () => { yes.disabled = input.value !== typeToConfirm; });
    const close = (v) => { dlg.close(); resolve(v); };
    yes.onclick = () => close(true);
    no.onclick = () => close(false);
    dlg.onclose = () => resolve(false);
    fill(dlg, 
      h("h2", { text: title }),
      ...(Array.isArray(body) ? body : [body]).map((p) => (p instanceof Node ? p : h("p", { text: p }))),
      input ? h("div", { class: "field" }, h("label", { text: `Type “${typeToConfirm}” to confirm` }), input) : null,
      h("div", { class: "row" }, no, yes),
    );
    dlg.showModal();
    (input || no).focus();
  });
}

// askText asks for one line of text; resolves to the text or null.
function askText({ title, body, label, confirm, placeholder, maxlength }) {
  const dlg = $("#dlg");
  return new Promise((resolve) => {
    const input = h("input", { type: "text", autocomplete: "off", placeholder: placeholder || "", maxlength: maxlength || "60" });
    const yes = h("button", { class: "primary", type: "submit", text: confirm });
    const no = h("button", { type: "button", text: "Cancel" });
    const form = h("form", {}, h("h2", { text: title }), body ? h("p", { text: body }) : null,
      h("div", { class: "field" }, h("label", { text: label }), input), h("div", { class: "row" }, no, yes));
    let done = false;
    const close = (v) => { if (done) return; done = true; dlg.close(); resolve(v); };
    form.addEventListener("submit", (ev) => { ev.preventDefault(); close(input.value.trim()); });
    no.onclick = () => close(null);
    dlg.onclose = () => close(null);
    fill(dlg, form);
    dlg.showModal();
    input.focus();
  });
}

// readyMsg turns a start/restart/switch result into a truthful toast.
const readyMsg = (prefix) => (st) => st && st.ready
  ? `${prefix} Ready: players can join now.`
  : `${prefix} Still loading; join when the status light turns green.`;

function bytes(n) {
  if (!n) return "0 B";
  const u = ["B", "KB", "MB", "GB", "TB"];
  let i = 0;
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
  return (n >= 10 || i === 0 ? n.toFixed(0) : n.toFixed(1)) + " " + u[i];
}
function when(iso) {
  const d = new Date(iso);
  if (isNaN(d)) return "";
  return d.toLocaleString(undefined, { month: "short", day: "numeric", hour: "2-digit", minute: "2-digit" });
}
const ip = (cidr) => (cidr || "").split("/")[0];

// ---------------------------------------------------------------- state

const state = {
  loggedIn: false,
  info: {},
  pending: null,     // netd pending transaction
  lostSince: null,   // when we last failed to reach the box during a pending change
  wifi: null,        // cached AP names, so instructions survive a disconnect
};

const pages = {
  overview: { title: "Overview", render: renderOverview },
  guide: { title: "Guide", render: renderGuide },
  minecraft: { title: "Server", render: renderMinecraft },
  worlds: { title: "Worlds", render: renderWorlds },
  network: { title: "Network", render: renderNetwork },
  system: { title: "System", render: renderSystem },
};

let cleanup = [];
function onLeave(fn) { cleanup.push(fn); }
// every runs fn on an interval while the tab is visible (hidden tabs don't
// poll the box), and once immediately when the tab becomes visible again.
function every(ms, fn) {
  const id = setInterval(() => { if (!document.hidden) fn(); }, ms);
  const vis = () => { if (!document.hidden) fn(); };
  document.addEventListener("visibilitychange", vis);
  onLeave(() => { clearInterval(id); document.removeEventListener("visibilitychange", vis); });
}

// ---------------------------------------------------------------- shell

async function boot() {
  try {
    const s = await api("GET", "/api/session");
    state.info = s.info || {};
    state.passwordSet = s.password_set;
    state.loggedIn = s.logged_in;
  } catch (e) {
    fill($("#app"), h("p", { class: "pad", text: "Cannot reach CraftBox: " + e.message }));
    return;
  }
  if (!state.loggedIn) return renderLogin();
  startPendingWatch();
  route();
}

function renderLogin() {
  cleanup.forEach((f) => f()); cleanup = [];
  stopPendingWatch(); // no background polling while logged out
  $("#pending").hidden = true;
  const pw = h("input", { type: "password", id: "pw", autocomplete: "current-password", required: true });
  const err = h("p", { class: "err", role: "alert" });
  const btn = h("button", { class: "primary", type: "submit", text: "Log in" });
  const form = h("form", { class: "stack" },
    h("label", { for: "pw", text: "Admin password" }), pw,
    err,
    btn);
  form.addEventListener("submit", async (ev) => {
    ev.preventDefault();
    err.textContent = "";
    btn.disabled = true;
    try {
      await api("POST", "/api/login", { password: pw.value });
      state.loggedIn = true;
      pw.value = "";
      startPendingWatch();
      route();
    } catch (e) {
      err.textContent = e.message;
      pw.select();
    } finally { btn.disabled = false; }
  });
  const noPw = state.passwordSet === false
    ? h("p", { class: "err" }, "No admin password is set yet. On the CraftBox, run ", h("code", { text: "sudo -u craftbox craftboxctl web passwd" }))
    : null;
  fill($("#app"), h("div", { class: "login" },
    h("div", { class: "plate" },
      h("div", { class: "brand" }, h("span", { class: "brand-block" }), "CraftBox"),
      noPw, form)));
  pw.focus();
}

function shell(active) {
  const nav = h("nav", { class: "nav", "aria-label": "Sections" },
    Object.entries(pages).map(([k, p]) =>
      h("a", { href: "#/" + k, "aria-current": k === active ? "page" : null, text: p.title })));
  const main = h("main", { id: "main" });
  fill($("#app"), h("div", { class: "shell" },
    h("aside", { class: "rail" },
      h("div", { class: "brand" }, h("span", { class: "brand-block" }), state.info.hostname || "CraftBox"),
      nav,
      h("div", { class: "rail-foot", text: "CraftBox " + (state.info.version || "") })),
    main));
  return main;
}

function route() {
  if (!state.loggedIn) return renderLogin();
  cleanup.forEach((f) => f()); cleanup = [];
  const key = (location.hash.replace(/^#\/?/, "") || "overview").split("/")[0];
  const page = pages[key] || pages.overview;
  const main = shell(pages[key] ? key : "overview");
  document.title = page.title + " · CraftBox";
  page.render(main);
}
window.addEventListener("hashchange", route);

function head(main, title, sub) {
  main.append(h("div", { class: "page-head" }, h("h1", { text: title }), sub ? h("p", { class: "muted", text: sub }) : null));
}

// ---------------------------------------------------------------- pending network change

let pendingTimer = null, pendingDraw = null;
function stopPendingWatch() {
  clearInterval(pendingTimer); clearInterval(pendingDraw);
  pendingTimer = pendingDraw = null;
}
function startPendingWatch() {
  if (pendingTimer) return;
  const tick = async () => {
    try {
      const st = await api("GET", "/api/net");
      state.lostSince = null;
      state.pending = st && st.pending && st.pending.confirm_by ? st.pending : null;
    } catch (e) {
      if (state.pending && !(e instanceof ApiError)) state.lostSince = state.lostSince || Date.now();
    }
    drawPending();
  };
  tick();
  pendingTimer = setInterval(tick, 4000);
  pendingDraw = setInterval(drawPending, 1000);
}

// The banner is rebuilt only when its message changes; the countdown text
// is updated in place every second so the button stays clickable.
let pendingKey = "";
function drawPending() {
  const bar = $("#pending");
  const p = state.pending;
  if (!p || !state.loggedIn) { bar.hidden = true; pendingKey = ""; return; }
  const left = Math.max(0, Math.round((new Date(p.confirm_by).getTime() - (Date.now() + clockSkew)) / 1000));
  const target = p.to && p.to.mode;
  const phase = left === 0 ? "expired" : state.lostSince ? "lost" : "confirm";
  const key = [p.tx_id, target, phase].join("|");
  if (key !== pendingKey) {
    pendingKey = key;
    let msg, btn = null;
    if (phase === "expired") {
      msg = "Time ran out. CraftBox is switching back to the previous network.";
    } else if (phase === "lost") {
      msg = reconnectHelp(target);
    } else {
      msg = `CraftBox switched to ${modeName(target)}. Keep this setting? If you don't confirm, it switches back on its own.`;
      btn = h("button", { class: "primary", text: "Keep this network" });
      btn.onclick = () => run(btn, "Confirming…", async () => {
        await api("POST", "/api/net/confirm", { tx_id: p.tx_id });
        state.pending = null;
        drawPending();
        if (location.hash.startsWith("#/network")) route();
      }, "Network change kept");
    }
    fill(bar, h("span", { class: "count" }), h("p", { text: msg }), btn);
  }
  bar.firstChild.textContent = `${Math.floor(left / 60)}:${String(left % 60).padStart(2, "0")}`;
  bar.hidden = false;
}

function reconnectHelp(mode) {
  const host = (state.info.hostname || "craftbox") + ".local";
  if (mode === "ROADTRIP") {
    const ssid = state.wifi ? state.wifi.ap_ssid : "CraftBox";
    return `Lost connection. Join the “${ssid}” Wi-Fi, then reopen http://${host} (or http://${ip(state.wifi && state.wifi.ap_address) || "10.42.1.1"}) and confirm before the timer runs out.`;
  }
  if (mode === "FALLBACK") {
    const ssid = state.wifi ? state.wifi.recovery_ssid : "CraftBox-Recovery";
    return `Lost connection. Join the “${ssid}” Wi-Fi, then reopen http://${host} and confirm before the timer runs out.`;
  }
  return `Lost connection. Connect to the same Wi-Fi as CraftBox (or plug into its Ethernet port), then reopen http://${host} and confirm before the timer runs out.`;
}

// ---------------------------------------------------------------- overview

function joinPlate(mc, net) {
  const host = (state.info.hostname || "craftbox") + ".local";
  const port = state.info.mc_port && state.info.mc_port !== 25565 ? ":" + state.info.mc_port : "";
  const alts = [];
  const n = net && net.net;
  if (n && n.wifi && n.wifi.addr) alts.push([n.wifi.state === "ap" ? `on the “${n.wifi.ssid || "CraftBox"}” Wi-Fi` : `on “${n.wifi.ssid}”`, ip(n.wifi.addr)]);
  if (n && n.ethernet && n.ethernet.carrier && n.ethernet.addr) alts.push(["over Ethernet", ip(n.ethernet.addr)]);
  // Whatever address this page was opened with reaches the Minecraft port
  // too (e.g. a WireGuard address), so offer it first.
  const here = location.hostname;
  if (/^[0-9.]+$/.test(here) && !here.startsWith("127.") && !alts.some(([, a]) => a === here)) alts.unshift(["(the address of this page)", here]);

  let dot = "", label;
  if (!mc.container || !mc.container.exists) { label = "Server not installed"; dot = "bad"; }
  else if (!mc.running) label = "Server is stopped";
  else if (!mc.ready) { label = "Server is starting…"; dot = "warn"; }
  else { label = `Server is up · ${mc.players.length} of ${mc.max_players} playing`; dot = "ok"; }

  const actions = h("div", { class: "row actions" });
  if (mc.running) {
    const stop = h("button", { text: "Stop server" });
    stop.onclick = async () => {
      if (mc.players.length && !(await ask({ title: "Stop the server?", body: `${mc.players.length} player(s) will be disconnected. The world is saved first.`, confirm: "Stop server", danger: true }))) return;
      await run(stop, "Stopping…", () => api("POST", "/api/mc/stop"), "Server stopped");
      route();
    };
    actions.append(stop);
  } else {
    const start = h("button", { class: "primary", text: "Start server" });
    start.onclick = async () => { await run(start, "Starting… (about 20 s)", () => api("POST", "/api/mc/start"), readyMsg("Server started.")); route(); };
    actions.append(start);
  }

  return h("section", { class: "plate", "aria-label": "How to join" },
    h("div", { class: "state" }, h("span", { class: "dot " + dot }), label),
    h("div", { class: "plate-label", text: "Minecraft server address (Multiplayer → Add Server)" }),
    h("div", { class: "addr" }, host, port ? h("span", { class: "port", text: port }) : null),
    h("div", { class: "alts" },
      alts.length ? ["If that name doesn't work, use ", alts.map(([where, a], i) => [i ? " or " : "", h("b", { text: a + port }), " " + where]), ". This is for Minecraft, not the browser."]
        : "Enter this in Minecraft, not the browser."),
    actions);
}

// liveStats builds the stat tiles once and then updates them in place, so
// polling every second doesn't rebuild the DOM (and bars animate smoothly).
function liveStats() {
  const grid = h("div", { class: "grid stats" });
  const tiles = new Map();
  const tile = (key, label) => {
    let t = tiles.get(key);
    if (!t) {
      const value = h("div", { class: "value" });
      const fillEl = h("span");
      const bar = h("div", { class: "bar" }, fillEl);
      t = { el: h("div", { class: "panel stat" }, h("div", { class: "label", text: label }), value, bar), value, bar, fill: fillEl };
      tiles.set(key, t);
      grid.append(t.el);
    }
    return t;
  };
  const set = (key, label, value, frac, hot) => {
    const t = tile(key, label);
    t.value.textContent = value;
    t.bar.hidden = frac === undefined;
    t.bar.classList.toggle("hot", !!hot);
    if (frac !== undefined) t.fill.style.width = (Math.round(Math.min(1, Math.max(0, frac)) * 1000) / 10) + "%";
  };
  const update = (host) => {
    const cpu = host.cpu_percent || 0;
    set("cpu", "CPU", cpu.toFixed(0) + "%", cpu / 100, cpu > 90);
    if (host.mem_total) {
      const used = 1 - host.mem_available / host.mem_total;
      set("mem", "Memory", bytes(host.mem_total - host.mem_available) + " of " + bytes(host.mem_total), used, used > 0.9);
    }
    for (const d of host.disk || []) {
      const f = d.total ? 1 - d.free / d.total : 0;
      set("disk:" + d.path, d.path === "/" ? "Disk" : "Disk " + d.path, bytes(d.free) + " free", f, f > 0.9);
    }
    set("up", "Up for", durationLong(host.uptime_ns || 0));
  };
  return { el: grid, update };
}

function durationLong(ns) {
  let s = Math.floor(ns / 1e9);
  const d = Math.floor(s / 86400); s -= d * 86400;
  const hr = Math.floor(s / 3600); s -= hr * 3600;
  const m = Math.floor(s / 60); s -= m * 60;
  const pad = (n) => String(n).padStart(2, "0");
  return (d ? `${d}d ` : "") + `${hr}:${pad(m)}:${pad(s)}`;
}

// pollStats refreshes a liveStats every second while the page is open.
async function pollStats(stats, onInfo) {
  const tick = async () => {
    try {
      const s = await api("GET", "/api/system");
      stats.update(s.host);
      if (onInfo) onInfo(s);
    } catch { /* keep last values */ }
  };
  await tick();
  every(1000, tick);
}

async function renderOverview(main) {
  const body = h("div");
  const stats = liveStats();
  main.append(body, h("div", { class: "section" }, h("h2", { text: "This box" }), stats.el));
  const draw = async () => {
    let o;
    try { o = await api("GET", "/api/overview"); } catch (e) { if (e.status !== 401) fill(body, h("div", { class: "notice bad", text: e.message })); return; }
    const mc = o.mc;
    const net = o.net;
    const players = mc.players && mc.players.length
      ? h("ul", { class: "players" }, mc.players.map((p) => h("li", { text: p })))
      : h("p", { class: "muted", text: mc.ready ? "Nobody is playing right now." : "Players appear here once the server is up." });
    const netLine = net
      ? h("p", {}, h("b", { text: modeName(net.mode) }), " · " + modeBlurb(net.mode))
      : h("p", { class: "muted", text: "Network status unavailable: " + (o.net_error || "") });
    fill(body, 
      joinPlate(mc, net),
      mc.error && mc.running ? h("div", { class: "notice warn", text: mc.error }) : null,
      h("div", { class: "section grid" },
        h("div", {}, h("h2", { text: "Playing now" }), h("div", { class: "section-body" }, players)),
        h("div", {},
          h("h2", { text: "World" }),
          h("p", {}, h("b", { text: mc.world || "—" }), mc.version ? " · Minecraft " + mc.version : ""),
          h("a", { href: "#/worlds", text: "Manage worlds and backups" }))),
      h("div", { class: "section" }, h("h2", { text: "Network" }), netLine, h("a", { href: "#/network", text: "Change network" })));
  };
  await draw();
  every(5000, draw);
  pollStats(stats);
}

// ---------------------------------------------------------------- guide

const DIM_NAMES = { "minecraft:overworld": "Overworld", "minecraft:the_nether": "Nether", "minecraft:the_end": "End" };

async function renderGuide(main) {
  head(main, "Road to the End", "Beat Minecraft together: get to the End and defeat the Ender Dragon.");
  const body = h("div");
  main.append(body);
  const open = new Set(); // steps whose tips are expanded
  let lastKey = "";

  const draw = async (force) => {
    let r;
    try { r = await api("GET", "/api/guide"); } catch (e) { if (e.status !== 401) fill(body, h("div", { class: "notice bad", text: e.message })); return; }
    const g = r.guide;
    // Don't rebuild while nothing changed (keeps "Find it" results on screen).
    const key = JSON.stringify([g.world, g.preset, g.kitted, g.steps.map((s) => [s.id, s.done]), r.players, r.ready]);
    if (!force && key === lastKey) return;
    lastKey = key;
    const done = g.steps.filter((s) => s.done).length;
    const next = g.steps.find((s) => !s.done);
    const bar = h("div", { class: "bar" }, h("span"));
    bar.firstChild.style.width = Math.round((done / g.steps.length) * 100) + "%";

    const notices = [];
    if (g.preset !== "roadtrip") {
      notices.push(h("div", { class: "notice warn" },
        h("p", {}, h("b", { text: `“${g.world}” isn't a road trip world. ` }), "The steps still apply, but there's no starter kit or easy rules. To start fresh, create a world with “Road trip world” ticked on the ", h("a", { href: "#/worlds", text: "Worlds" }), " page and play it.")));
    } else {
      const who = g.kitted.length ? `Starter kits delivered to ${g.kitted.join(", ")}.` : "Starter kits are handed out when each player first joins.";
      notices.push(h("p", { class: "muted", text: who }));
    }
    if (!r.ready) notices.push(h("div", { class: "notice", text: "The server isn't running, so “Find it” won't work until it's started." }));

    const players = r.players || [];
    const steps = g.steps.map((s, i) => {
      const cb = h("input", { type: "checkbox", checked: s.done, "aria-label": "Done: " + s.title });
      cb.onchange = async () => {
        if (!(await run(null, "", () => api("POST", `/api/guide/steps/${s.id}`, { done: cb.checked })))) cb.checked = !cb.checked;
        draw(true);
      };
      const tips = h("ul", { class: "tips", hidden: !open.has(s.id) && !(next && next.id === s.id) }, s.tips.map((t) => h("li", { text: t })));
      const more = h("button", { type: "button", class: "link", text: tips.hidden ? "Show tips" : "Hide tips" });
      more.onclick = () => { tips.hidden = !tips.hidden; tips.hidden ? open.delete(s.id) : open.add(s.id); more.textContent = tips.hidden ? "Show tips" : "Hide tips"; };

      let finder = null;
      if (s.locate) {
        const who = h("select", { "aria-label": "Measure from player" },
          players.map((p) => h("option", { value: p, text: "near " + p })),
          h("option", { value: "", text: "near the world centre" }));
        const out = h("p", { class: "find-result", role: "status" });
        const btn = h("button", { type: "button", text: "Find it" });
        btn.onclick = async () => {
          const res = await run(btn, "Searching…", () => api("POST", "/api/guide/locate", { target: s.locate, player: who.value }));
          if (!res) return;
          fill(out, "The nearest ", res.label, " is in the ", DIM_NAMES[res.dimension] || res.dimension, " at ",
            h("b", { class: "num", text: `X ${res.x}, Z ${res.z}` }),
            `, about ${res.distance} blocks ${res.from ? "from " + res.from + (res.dimension === "minecraft:the_nether" ? " (in Nether blocks)" : "") : "from the centre"}.`,
            " Press F3 in game to see your own X and Z, or check the minimap.");
        };
        finder = h("div", { class: "row finder" }, btn, players.length ? who : null, out);
      }
      return h("li", { class: "step" + (s.done ? " done" : "") + (next && next.id === s.id ? " next" : "") },
        h("div", { class: "step-head" },
          h("label", { class: "check" }, cb, h("span", { class: "step-num", text: String(i + 1) }), h("span", { class: "step-title", text: s.title })),
          s.auto ? h("span", { class: "tag soft", text: "done in game" }) : null,
          next && next.id === s.id ? h("span", { class: "tag", text: "Next" }) : null),
        h("p", { class: "step-goal", text: s.goal }),
        tips, finder, h("div", {}, more));
    });

    const kit = h("details", { class: "kit" }, h("summary", { text: "What's in the starter kit" }),
      h("ul", { class: "players" }, (r.kit || []).map((k) => h("li", { text: `${k.count > 1 ? k.count + " × " : ""}${k.id.replace("minecraft:", "").replaceAll("_", " ")}` }))));

    fill(body,
      h("div", { class: "panel" },
        h("div", { class: "row spread" }, h("b", { text: `${done} of ${g.steps.length} done` }), h("span", { class: "muted", text: "World: " + g.world })),
        bar),
      notices,
      h("ol", { class: "steps-list" }, steps),
      g.preset === "roadtrip" ? kit : null,
      h("p", { class: "muted small section", text: "Steps tick themselves when either of you does them in game. Tick or untick any step by hand; both of you see the same list. Save a checkpoint on the Worlds page before risky moves." }));
  };
  await draw(true);
  every(5000, () => draw(false));
}


// ---------------------------------------------------------------- command reference

// Plain-English summaries; the exact syntax comes live from the server.
const CMD_HELP = {
  advancement: "Give or take away advancements (achievements) from a player.",
  attribute: "Read or change a player's or mob's stats (max health, speed, …).",
  execute: "Run another command as/at someone or somewhere, or only if a condition holds. The power-user tool.",
  bossbar: "Create and control custom boss bars at the top of the screen.",
  clear: "Remove items from a player's inventory.",
  clone: "Copy a box of blocks to another place.",
  compute: "Calculate values for commands (advanced).",
  damage: "Hurt a player or mob by a set amount.",
  data: "Read or change raw data of blocks, mobs and players (e.g. a player's position).",
  datapack: "Turn data packs (rule/recipe add-ons) on or off.",
  debug: "Start/stop a performance profile (troubleshooting).",
  defaultgamemode: "Game mode new players start in.",
  dialog: "Show or close custom dialog windows (advanced).",
  difficulty: "Peaceful, easy, normal or hard. Peaceful removes hostile mobs (and blazes/endermen, so you can't beat the game).",
  effect: "Give or clear potion effects (speed, night vision, …).",
  me: "Post an action message in chat (\"* Steve waves\").",
  enchant: "Enchant the item a player is holding.",
  experience: "Add, set or check XP levels/points.",
  xp: "Short for experience.",
  fill: "Fill a box with one kind of block.",
  fillbiome: "Change the biome in a box.",
  forceload: "Keep chunks loaded even with nobody near.",
  function: "Run a data-pack function.",
  gamemode: "Survival, creative, adventure or spectator for a player.",
  gamerule: "World rules: keep_inventory, advance_time (day/night), spawn_monsters, mob_griefing, …",
  give: "Give a player items.",
  help: "List commands, or show one command's syntax.",
  item: "Put or change items in inventories and containers.",
  kick: "Disconnect a player (they can rejoin).",
  kill: "Kill players or mobs (\"kill @e[type=zombie]\" removes all zombies).",
  list: "Who's online.",
  locate: "Find the nearest structure, biome or point of interest.",
  loot: "Drop or give the loot a mob/chest/block would produce.",
  msg: "Private message to a player.",
  tell: "Same as msg.",
  w: "Same as msg.",
  swing: "Make a player or mob swing its arm (cosmetic).",
  particle: "Show particle effects.",
  place: "Place a feature, structure or jigsaw piece (a tree, a village piece, …).",
  playsound: "Play a sound to players.",
  posteffect: "Apply a screen effect to players (cosmetic).",
  random: "Roll a random number.",
  reload: "Reload data packs.",
  recipe: "Unlock or lock crafting recipes in a player's recipe book.",
  fetchprofile: "Look up a player profile (advanced).",
  return: "Return a value from a function (data packs).",
  ride: "Make a player/mob ride or dismount another.",
  rotate: "Turn a player or mob to face a direction.",
  say: "Broadcast a message to everyone.",
  schedule: "Run a function later (data packs).",
  scoreboard: "Scores and objectives shown in the sidebar or tab list.",
  seed: "Show the world seed.",
  version: "Show the server's Minecraft version.",
  setblock: "Change one block.",
  spawnpoint: "Set where a player respawns.",
  setworldspawn: "Set the world's spawn point.",
  spectate: "Make a spectator-mode player watch through another's eyes.",
  spreadplayers: "Scatter players randomly over an area.",
  stopsound: "Stop sounds playing.",
  stopwatch: "Timers for data packs.",
  summon: "Spawn a mob or entity.",
  tag: "Label mobs/players for use in other commands.",
  team: "Teams (shared colour, friendly fire on/off).",
  teammsg: "Message your team.",
  tm: "Same as teammsg.",
  teleport: "Move players or mobs.",
  tp: "Same as teleport (\"tp Alex Steve\" brings Alex to Steve).",
  tellraw: "Send a formatted chat message.",
  test: "Run game tests (developers).",
  tick: "Slow down, speed up or freeze the game's clock.",
  time: "Set or add time of day (\"time set day\").",
  title: "Show big text in the middle of a player's screen.",
  trigger: "Let players trigger data-pack scores.",
  waypoint: "Manage locator-bar waypoints.",
  weather: "Clear, rain or thunder.",
  worldborder: "Set the size of the world border.",
  jfr: "Java performance recording (troubleshooting).",
  "ban-ip": "Ban an IP address.",
  banlist: "Show bans.",
  ban: "Ban a player.",
  deop: "Remove a player's operator (admin) rights.",
  op: "Make a player an operator so they can use commands in game.",
  pardon: "Unban a player.",
  "pardon-ip": "Unban an IP address.",
  perf: "Short performance capture (troubleshooting).",
  "save-all": "Save the world to disk now.",
  "save-off": "Pause automatic saving (CraftBox uses this during backups).",
  "save-on": "Resume automatic saving.",
  setidletimeout: "Kick players idle for this many minutes.",
  stop: "Shut the server down. Use the dashboard's Stop button instead.",
  transfer: "Send a player to another server.",
  whitelist: "Who may join when the whitelist is on.",
};

// Ready-to-run commands, grouped. {p} is the chosen player, {p2} the other
// online player. Game-rule names are the 26.x ones, checked on the server.
const USEFUL_CMDS = [
  ["Time and weather", "Day, night and rain.", [
    ["Make it day", "time set day"],
    ["Make it night", "time set night"],
    ["Always day (no night mobs)", "gamerule advance_time false"],
    ["Day and night again", "gamerule advance_time true"],
    ["Clear weather", "weather clear"],
    ["Make it rain", "weather rain"],
    ["Stop weather changing", "gamerule advance_weather false"],
  ]],
  ["Getting around", "Teleport and find each other.", [
    ["Bring {p2} to {p}", "tp {p2} {p}"],
    ["Send {p} to {p2}", "tp {p} {p2}"],
    ["{p} back to their bed (respawn, keeps items)", "kill {p}"],
    ["Where is {p}?", "data get entity {p} Pos"],
    ["{p} to exact coordinates", "tp {p} X 100 Z"],
  ]],
  ["Finding places", "Nearest structure to {p}. Answers come back as X, Z coordinates.", [
    ["Nearest village", "execute at {p} run locate structure #minecraft:village"],
    ["Stronghold", "execute at {p} run locate structure minecraft:stronghold"],
    ["Ruined portal (free obsidian)", "execute at {p} run locate structure #minecraft:ruined_portal"],
    ["Mineshaft", "execute at {p} run locate structure #minecraft:mineshaft"],
    ["Nether fortress (while in the Nether)", "execute at {p} run locate structure minecraft:fortress"],
    ["Bastion (while in the Nether)", "execute at {p} run locate structure minecraft:bastion_remnant"],
    ["Nearest cherry grove", "execute at {p} run locate biome minecraft:cherry_grove"],
  ]],
  ["Healing and effects", "Help {p} survive.", [
    ["Heal fully", "effect give {p} minecraft:instant_health 1 10"],
    ["Fill hunger", "effect give {p} minecraft:saturation 1 20"],
    ["Fire resistance 10 min (Nether, lava)", "effect give {p} minecraft:fire_resistance 600"],
    ["Night vision 10 min (caves)", "effect give {p} minecraft:night_vision 600"],
    ["Speed 5 min", "effect give {p} minecraft:speed 300 1"],
    ["Water breathing 10 min", "effect give {p} minecraft:water_breathing 600"],
    ["Slow falling 2 min", "effect give {p} minecraft:slow_falling 120"],
    ["Clear all effects", "effect clear {p}"],
    ["+10 XP levels (for enchanting)", "experience add {p} 10 levels"],
  ]],
  ["Items", "Give {p} useful stuff.", [
    ["32 cooked beef", "give {p} minecraft:cooked_beef 32"],
    ["5 golden apples", "give {p} minecraft:golden_apple 5"],
    ["64 torches", "give {p} minecraft:torch 64"],
    ["32 iron ingots", "give {p} minecraft:iron_ingot 32"],
    ["A bed", "give {p} minecraft:red_bed 1"],
    ["64 arrows", "give {p} minecraft:arrow 64"],
    ["Water bucket", "give {p} minecraft:water_bucket 1"],
    ["64 cobblestone", "give {p} minecraft:cobblestone 64"],
  ]],
  ["Shortcuts (skip the grind)", "For when you're stuck or out of time.", [
    ["16 ender pearls", "give {p} minecraft:ender_pearl 16"],
    ["7 blaze rods", "give {p} minecraft:blaze_rod 7"],
    ["12 eyes of ender", "give {p} minecraft:ender_eye 12"],
  ]],
  ["World rules", "How the world behaves for everyone.", [
    ["Keep items when you die", "gamerule keep_inventory true"],
    ["Creepers don't wreck blocks", "gamerule mob_griefing false"],
    ["No monsters at all (also stops endermen!)", "gamerule spawn_monsters false"],
    ["Monsters back", "gamerule spawn_monsters true"],
    ["No fall damage", "gamerule fall_damage false"],
    ["One sleeper skips the night", "gamerule players_sleeping_percentage 1"],
    ["Kill all zombies", "kill @e[type=minecraft:zombie]"],
    ["Kill all skeletons", "kill @e[type=#minecraft:skeletons]"],
    ["Kill all creepers", "kill @e[type=minecraft:creeper]"],
  ]],
  ["Game mode and server", "Modes, admin rights and info.", [
    ["Creative (testing only)", "gamemode creative {p}"],
    ["Survival", "gamemode survival {p}"],
    ["Spectator (fly through walls, look around)", "gamemode spectator {p}"],
    ["Let {p} use commands in game", "op {p}"],
    ["Show the world seed", "seed"],
    ["Who's online", "list"],
    ["Say something to everyone", "say Dinner stop in 10 minutes!"],
  ]],
];

// ---------------------------------------------------------------- minecraft

async function renderMinecraft(main) {
  head(main, "Server");
  const ctl = h("div", { class: "row" });
  const status = h("p", { class: "muted" });
  main.append(h("div", { class: "panel row spread" }, status, ctl));

  const drawStatus = async () => {
    let s;
    try { s = await api("GET", "/api/mc"); } catch { return; }
    fill(status, h("span", { class: "dot " + (s.ready ? "ok" : s.running ? "warn" : "") }), " ",
      s.ready ? `Running · ${s.players.length}/${s.max_players} players · world ${s.world}` : s.running ? "Starting…" : "Stopped");
    status.className = "row";
    const mk = (label, action, cls, busy, msg) => {
      const b = h("button", { class: cls, text: label });
      b.onclick = async () => {
        if (action !== "start" && s.players.length && !(await ask({ title: label + "?", body: `${s.players.length} player(s) will be disconnected.`, confirm: label, danger: true }))) return;
        await run(b, busy, () => api("POST", "/api/mc/" + action), msg);
        drawStatus();
      };
      return b;
    };
    fill(ctl, ...(s.running
      ? [mk("Restart", "restart", "", "Restarting…", readyMsg("Server restarted.")), mk("Stop", "stop", "danger", "Stopping…", "Server stopped")]
      : [mk("Start", "start", "primary", "Starting…", readyMsg("Server started."))]));
  };
  drawStatus();
  every(5000, drawStatus);

  // console
  const out = h("div", { class: "console", role: "log", "aria-live": "off", tabindex: "0" });
  const input = h("input", { type: "text", placeholder: "say Dinner in 10 minutes!", "aria-label": "Console command", autocomplete: "off", maxlength: "1000" });
  const send = h("button", { class: "primary", type: "submit", text: "Run" });
  const form = h("form", { class: "console-input" }, input, send);
  const mine = [];
  let lastLog = [];
  const paint = () => {
    const stick = out.scrollTop + out.clientHeight >= out.scrollHeight - 20;
    fill(out, ...lastLog.map((l) => h("div", { class: /WARN/.test(l) ? "warn" : /ERROR|Exception/.test(l) ? "err" : "", text: l })),
      ...mine.map((l) => h("div", { class: "me", text: l })));
    if (stick) out.scrollTop = out.scrollHeight;
  };
  const drawLogs = async () => {
    try { lastLog = (await api("GET", "/api/mc/logs?n=300")).lines; paint(); } catch { /* keep old */ }
  };
  form.addEventListener("submit", async (ev) => {
    ev.preventDefault();
    const cmd = input.value.trim();
    if (!cmd) return;
    const r = await run(send, "…", () => api("POST", "/api/mc/command", { command: cmd }));
    if (r) {
      mine.push("> " + cmd, ...(r.output ? [r.output] : []));
      input.value = "";
      paint();
      out.scrollTop = out.scrollHeight;
    }
  });
  main.append(h("section", { class: "section" },
    h("h2", { text: "Console" }),
    h("p", { class: "muted small", text: "Server log and console. Commands run as the server, without a leading slash." }),
    out, form));

  // command reference: click a command to put it in the console box
  const useCmd = (cmd) => { input.value = cmd; input.focus(); input.setSelectionRange(cmd.length, cmd.length); input.scrollIntoView({ block: "center", behavior: "smooth" }); };
  const refBox = h("div");
  const playerPick = h("select", { "aria-label": "Player for commands" });
  // Second player for two-person commands (teleport to/from). With three or
  // more online you choose exactly who; it never matches the first pick.
  const otherPick = h("select", { "aria-label": "Other player for two-person commands" });
  const drawRef = async () => {
    let st = null, cmds = null;
    try { st = await api("GET", "/api/mc"); } catch { /* ignore */ }
    const players = (st && st.players) || [];
    const prev = playerPick.value;
    fill(playerPick, players.length ? players.map((p) => h("option", { value: p, text: p })) : h("option", { value: "PLAYER", text: "(nobody online)" }));
    if (players.includes(prev)) playerPick.value = prev;
    const fillOther = () => {
      const prevOther = otherPick.value;
      const others = players.filter((x) => x !== playerPick.value);
      fill(otherPick, others.length ? others.map((x) => h("option", { value: x, text: x })) : h("option", { value: "OTHER", text: "(nobody else online)" }));
      if (others.includes(prevOther)) otherPick.value = prevOther;
    };
    fillOther();
    const sub = (c) => {
      const p = playerPick.value || "PLAYER";
      const p2 = otherPick.value || "OTHER";
      return c.replaceAll("{p2}", p2).replaceAll("{p}", p);
    };
    const useful = h("div");
    const drawChips = () => fill(useful, h("div", { class: "cmd-grid" }, USEFUL_CMDS.map(([group, blurb, items]) => h("section", { class: "cmd-card" },
      h("h3", { text: group }),
      h("p", { class: "muted small", text: sub(blurb) }),
      h("ul", { class: "cmd-items" }, items.map(([label, c]) => {
        const b = h("button", { type: "button", class: "cmd-item", title: sub(c) },
          h("span", { class: "cmd-label", text: sub(label) }),
          h("code", { class: "cmd-text", text: sub(c) }));
        b.onclick = () => useCmd(sub(c));
        return h("li", {}, b);
      }))))));
    drawChips();
    try { cmds = (await api("GET", "/api/mc/commands")).commands; } catch (e) { cmds = null; }
    if (cmds && !cmds.length) cmds = null;
    const filter = h("input", { type: "text", placeholder: "Filter commands (e.g. time, give, gamerule)", "aria-label": "Filter commands" });
    const list = h("div", { class: "cmd-list" });
    const drawList = () => {
      const q = filter.value.trim().toLowerCase();
      fill(list, (cmds || []).filter((c) => !q || c.name.includes(q) || (CMD_HELP[c.name] || "").toLowerCase().includes(q)).map((c) => {
        const usage = c.usage.map((u) => (u.length > 300 ? u.slice(0, 300) + "…" : u));
        const btn = h("button", { type: "button", class: "link", text: c.name });
        btn.onclick = () => useCmd(c.name + " ");
        return h("div", { class: "cmd" },
          h("div", { class: "cmd-head" }, btn, h("span", { class: "muted small", text: CMD_HELP[c.name] || "" })),
          h("code", { class: "cmd-usage", text: usage.join("\n") }));
      }));
    };
    filter.oninput = drawList;
    playerPick.onchange = () => { fillOther(); drawChips(); };
    otherPick.onchange = drawChips;
    fill(refBox,
      h("div", { class: "row" }, h("span", { class: "muted", text: "Quick commands for" }), playerPick,
        h("span", { class: "muted", text: "and" }), otherPick,
        h("span", { class: "muted small", text: "(the second player is only used by two-person commands like teleporting)" })),
      useful,
      h("details", { class: "kit" }, h("summary", { text: cmds ? `All ${cmds.length} commands on this server, with usage` : "All commands (start the server to load them)" }),
        cmds ? [filter, list] : null));
    if (cmds) drawList();
  };
  main.append(h("section", { class: "section" },
    h("h2", { text: "Commands" }),
    h("p", { class: "muted small" }, "Click one to put it in the console box above, change anything you like, then press Run. In usage, ", h("code", { text: "<x>" }), " means required, ", h("code", { text: "[x]" }), " optional, and ", h("code", { text: "(a|b)" }), " pick one."),
    refBox));
  drawRef();
  await drawLogs();
  out.scrollTop = out.scrollHeight;
  every(3000, drawLogs);

  // settings
  const settings = h("form", { class: "panel" });
  main.append(h("section", { class: "section" }, h("h2", { text: "Settings" }), settings));
  const st = await api("GET", "/api/mc/settings").catch(() => null);
  if (st) {
    const inputs = {};
    const fields = st.fields.map((f) => {
      const v = st.values[f.key] ?? "";
      let el;
      if (f.kind === "bool") {
        el = h("input", { type: "checkbox", id: "s-" + f.key, checked: v === "true" });
        inputs[f.key] = () => (el.checked ? "true" : "false");
        return h("div", { class: "field" }, h("label", { class: "check", for: "s-" + f.key }, el, f.label));
      }
      if (f.kind === "enum") el = h("select", { id: "s-" + f.key }, f.options.map((o) => h("option", { value: o, text: o[0].toUpperCase() + o.slice(1), selected: o === v })));
      else if (f.kind === "int") el = h("input", { type: "number", id: "s-" + f.key, min: f.min, max: f.max, value: v });
      else el = h("input", { type: "text", id: "s-" + f.key, maxlength: f.max || 200, value: v });
      inputs[f.key] = () => el.value;
      return h("div", { class: "field" }, h("label", { for: "s-" + f.key, text: f.label }), el);
    });
    const save = h("button", { class: "primary", type: "submit", text: "Save settings" });
    settings.append(h("div", { class: "grid" }, fields), save);
    settings.addEventListener("submit", async (ev) => {
      ev.preventDefault();
      const changes = {};
      for (const [k, get] of Object.entries(inputs)) if (get() !== (st.values[k] ?? "")) changes[k] = get();
      if (!Object.keys(changes).length) return toast("Nothing changed");
      const r = await run(save, "Saving…", () => api("PUT", "/api/mc/settings", changes));
      if (!r) return;
      Object.assign(st.values, changes);
      toast(r.restart_needed ? "Settings saved. Restart the server to apply them." : "Settings saved");
    });
  }

  // player setup files (public join page)
  const filesBox = h("div");
  const drawFiles = async () => {
    const r = await api("GET", "/api/client-files").catch(() => null);
    if (!r) return;
    fill(filesBox, r.files.length
      ? h("ul", { class: "netlist" }, r.files.map((f) => {
          const del = h("button", { type: "button", class: "danger", text: "Remove" });
          del.onclick = async () => {
            if (!(await ask({ title: `Remove ${f.name}?`, body: "Players will no longer be able to download it from the join page.", confirm: "Remove", danger: true }))) return;
            if (await run(del, "…", () => api("DELETE", "/api/client-files/" + encodeURIComponent(f.name)), "Removed")) drawFiles();
          };
          return h("li", {}, h("span", {}, h("a", { href: "/files/" + encodeURIComponent(f.name), text: f.name }), h("span", { class: "muted small", text: " · " + bytes(f.size) })), del);
        }))
      : h("p", { class: "muted", text: "No files yet." }));
  };
  const upFile = h("input", { type: "file", accept: ".mrpack,.zip", "aria-label": "Pack file" });
  const upBtn = h("button", { type: "button", text: "Upload" });
  upBtn.onclick = async () => {
    const f = upFile.files[0];
    if (!f) return;
    await run(upBtn, "Uploading…", async () => {
      const res = await fetch("/api/client-files/" + encodeURIComponent(f.name), { method: "PUT", headers: { "X-CraftBox": "1" }, body: f });
      if (!res.ok) throw new ApiError(res.status, ((await res.json().catch(() => ({}))).error) || res.statusText);
    }, "Uploaded");
    upFile.value = "";
    drawFiles();
  };
  main.append(h("section", { class: "section" },
    h("h2", { text: "Player setup" }),
    h("p", {}, "Players open ", h("a", { href: "/join.html", target: "_blank", text: "http://" + (state.info.hostname || "craftbox") + ".local/join.html" }),
      " (no password needed) to get the Prism Launcher pack and joining steps."),
    filesBox,
    h("div", { class: "row section" }, upFile, upBtn)));
  drawFiles();

  // whitelist
  const who = h("input", { type: "text", placeholder: "Player name", "aria-label": "Player name", maxlength: "16", autocomplete: "off" });
  const add = h("button", { type: "button", text: "Add to whitelist" });
  const rm = h("button", { type: "button", class: "danger", text: "Remove" });
  const wl = (b, addIt) => run(b, "…", () => api("POST", "/api/mc/whitelist", { player: who.value.trim(), add: addIt }), (r) => r.output || "Done");
  add.onclick = () => wl(add, true);
  rm.onclick = () => wl(rm, false);
  main.append(h("section", { class: "section" },
    h("h2", { text: "Whitelist" }),
    h("p", { class: "muted", text: "With the whitelist on (see Settings), only these players can join. The server must be running." }),
    h("div", { class: "row" }, who, add, rm)));
}

// ---------------------------------------------------------------- worlds

async function renderWorlds(main) {
  head(main, "Worlds", "Each world is a separate save. Only the selected one is played.");
  const list = h("div");
  main.append(list);

  const draw = async () => {
    let r;
    try { r = await api("GET", "/api/worlds"); } catch (e) { fill(list, h("div", { class: "notice bad", text: e.message })); return; }
    if (!r.worlds.length) {
      fill(list, h("p", { class: "muted", text: "No worlds yet. Create one below, or start the server to make the default world." }));
      return;
    }
    const rows = r.worlds.map((w) => {
      const tr = h("tr", { class: w.current ? "current" : "" });
      const backupsRow = h("tr", { hidden: true }, h("td", { colspan: "4" }));
      const play = !w.current ? h("button", { class: "primary", text: "Play this world" }) : null;
      if (play) play.onclick = async () => {
        if (!(await ask({ title: `Switch to “${w.name}”?`, body: "The server restarts on this world (or starts, if it was stopped). Anyone playing is disconnected; the current world is saved first.", confirm: "Play this world" }))) return;
        await run(play, "Loading world…", () => api("POST", `/api/worlds/${w.name}/select`), readyMsg(`Now playing ${w.name}.`));
        draw();
      };
      const backup = h("button", { text: "Back up now" });
      backup.onclick = async () => { await run(backup, "Backing up…", () => api("POST", `/api/worlds/${w.name}/backup`), (b) => `Backup saved (${bytes(b.size_bytes)})`); if (!backupsRow.hidden) showBackups(w, backupsRow.firstChild); };
      const cp = h("button", { text: "Save checkpoint" });
      cp.onclick = async () => {
        const label = await askText({ title: `Save a checkpoint of “${w.name}”`, body: "Named checkpoints are kept until you delete them, so you can always go back to this moment.", label: "Name", placeholder: "before the Nether", confirm: "Save checkpoint" });
        if (!label) return;
        await run(cp, "Saving…", () => api("POST", `/api/worlds/${w.name}/backup`, { label }), (b) => `Checkpoint “${b.label}” saved`);
        if (!backupsRow.hidden) showBackups(w, backupsRow.firstChild);
      };
      const hist = h("button", { text: "Backups" });
      hist.onclick = () => { backupsRow.hidden = !backupsRow.hidden; if (!backupsRow.hidden) showBackups(w, backupsRow.firstChild); };
      const dl = h("a", { class: "btn", href: `/api/worlds/${w.name}/export`, download: "", text: "Download" });
      const del = h("button", { class: "danger", text: "Delete", disabled: w.current, title: w.current ? "Switch to another world first" : null });
      del.onclick = async () => {
        if (!(await ask({ title: `Delete “${w.name}”?`, body: "A final backup is kept in Backups, but the world disappears from this list.", confirm: "Delete world", danger: true, typeToConfirm: w.name }))) return;
        await run(del, "Deleting…", () => api("DELETE", `/api/worlds/${w.name}?confirm=${encodeURIComponent(w.name)}`), "World deleted");
        draw();
      };
      tr.append(
        h("td", {}, h("b", { text: w.name }), " ", w.current ? h("span", { class: "tag", text: "Playing" }) : null,
          !w.generated ? h("span", { class: "tag soft", text: "Not generated yet" }) : null,
          w.preset === "roadtrip" ? h("span", { class: "tag soft", text: "Road trip" }) : null,
          w.type && w.type !== "normal" ? h("div", { class: "muted small", text: w.type.replace("_", " ") }) : null),
        h("td", { class: "num", text: bytes(w.size_bytes) }),
        h("td", { class: "muted small", text: w.modified ? when(w.modified) : "" }),
        h("td", {}, h("div", { class: "row" }, play, cp, backup, hist, dl, del)));
      return [tr, backupsRow];
    });
    fill(list, h("div", { class: "scroll-x" }, h("table", {},
      h("thead", {}, h("tr", {}, h("th", { text: "World" }), h("th", { text: "Size" }), h("th", { text: "Last played" }), h("th", { text: "" }))),
      h("tbody", {}, rows.flat()))));
  };

  async function showBackups(w, cell) {
    fill(cell, h("p", { class: "muted", text: "Loading backups…" }));
    let r;
    try { r = await api("GET", `/api/worlds/${w.name}/backups`); } catch (e) { fill(cell, h("p", { text: e.message })); return; }
    if (!r.backups.length) { fill(cell, h("p", { class: "muted", text: "No backups of this world yet." })); return; }
    fill(cell, h("ul", { class: "netlist" }, r.backups.map((b) => {
      const restore = h("button", { text: "Restore" });
      restore.onclick = async () => {
        if (!(await ask({ title: `Restore ${w.name} from ${when(b.created)}?`, body: "Progress since then is replaced. A safety backup of the world as it is now is taken first. If this world is being played, the server restarts.", confirm: "Restore backup", danger: true }))) return;
        await run(restore, "Restoring…", () => api("POST", `/api/worlds/${w.name}/restore`, { file: b.file }), "World restored");
        draw();
      };
      return h("li", {},
        h("span", {}, b.label ? h("b", { text: b.label + " " }) : null, when(b.created),
          b.auto ? h("span", { class: "tag soft", text: "auto" }) : null,
          h("span", { class: "muted small", text: " · " + bytes(b.size_bytes) })),
        h("span", { class: "row" },
          h("a", { class: "btn", href: `/api/worlds/${w.name}/backups/${encodeURIComponent(b.file)}`, download: "", text: "Download" }),
          restore));
    })));
  }

  await draw();

  // create
  const name = h("input", { type: "text", id: "w-name", required: true, pattern: "[a-z0-9][a-z0-9_\\-]{0,31}", maxlength: "32", autocomplete: "off", placeholder: "island-adventure" });
  const seed = h("input", { type: "text", id: "w-seed", maxlength: "64", autocomplete: "off" });
  const type = h("select", { id: "w-type" },
    [["normal", "Normal"], ["flat", "Superflat"], ["large_biomes", "Large biomes"], ["amplified", "Amplified"]].map(([v, t]) => h("option", { value: v, text: t })));
  const roadtrip = h("input", { type: "checkbox", id: "w-roadtrip", checked: true });
  const create = h("button", { class: "primary", type: "submit", text: "Create world" });
  const cform = h("form", { class: "panel" },
    h("div", { class: "grid" },
      h("div", { class: "field" }, h("label", { for: "w-name" }, "Name ", h("span", { class: "hint", text: "lowercase letters, numbers, - and _" })), name),
      h("div", { class: "field" }, h("label", { for: "w-seed" }, "Seed ", h("span", { class: "hint", text: "optional" })), seed),
      h("div", { class: "field" }, h("label", { for: "w-type", text: "Type" }), type)),
    h("div", { class: "field" },
      h("label", { class: "check", for: "w-roadtrip" }, roadtrip, "Road trip world (recommended)"),
      h("p", { class: "hint", text: "Easy mode, you keep your items when you die, one person sleeping skips the night, no phantoms, and everyone starts with iron gear, food, blocks and a Nether portal kit. Follow it on the Guide page." })),
    h("p", { class: "muted small", text: "The world is generated the first time you play it." }),
    create);
  cform.addEventListener("submit", async (ev) => {
    ev.preventDefault();
    const r = await run(create, "Creating…", () => api("POST", "/api/worlds", { name: name.value, seed: seed.value, type: type.value, preset: roadtrip.checked ? "roadtrip" : "" }), `Created ${name.value}`);
    if (r) { name.value = ""; seed.value = ""; draw(); }
  });

  // import
  const iname = h("input", { type: "text", id: "i-name", required: true, pattern: "[a-z0-9][a-z0-9_\\-]{0,31}", maxlength: "32", autocomplete: "off" });
  const file = h("input", { type: "file", id: "i-file", required: true, accept: ".zip,.tar.gz,.tgz,application/zip,application/gzip" });
  const up = h("button", { class: "primary", type: "submit", text: "Upload world" });
  const prog = h("div", { class: "bar", hidden: true }, h("span"));
  file.addEventListener("change", () => {
    if (!iname.value && file.files[0]) iname.value = file.files[0].name.toLowerCase().replace(/\.(zip|tar\.gz|tgz)$/, "").replace(/[^a-z0-9_-]+/g, "-").replace(/^[-_]+/, "").slice(0, 32);
  });
  const iform = h("form", { class: "panel" },
    h("div", { class: "grid" },
      h("div", { class: "field" }, h("label", { for: "i-file" }, "World file ", h("span", { class: "hint", text: ".zip or .tar.gz containing level.dat" })), file),
      h("div", { class: "field" }, h("label", { for: "i-name", text: "Save as" }), iname)),
    prog, up);
  iform.addEventListener("submit", (ev) => {
    ev.preventDefault();
    const f = file.files[0];
    if (!f) return;
    up.disabled = true; prog.hidden = false;
    const xhr = new XMLHttpRequest();
    xhr.open("POST", `/api/worlds/${encodeURIComponent(iname.value)}/import`);
    xhr.setRequestHeader("X-CraftBox", "1");
    xhr.setRequestHeader("Content-Type", "application/octet-stream");
    xhr.upload.onprogress = (e) => { if (e.lengthComputable) prog.firstChild.style.width = Math.round((e.loaded / e.total) * 100) + "%"; };
    xhr.onloadend = () => {
      up.disabled = false; prog.hidden = true; prog.firstChild.style.width = "0";
      let msg = "Upload failed";
      try { msg = JSON.parse(xhr.responseText).error || msg; } catch { /* not JSON */ }
      if (xhr.status === 200) { toast(`Imported ${iname.value}`); iform.reset(); draw(); }
      else if (xhr.status === 401) { state.loggedIn = false; renderLogin(); }
      else toast(msg, true);
    };
    xhr.send(f);
  });

  main.append(
    h("section", { class: "section" }, h("h2", { text: "New world" }), cform),
    h("section", { class: "section" }, h("h2", { text: "Upload a world" }),
      h("p", { class: "muted", text: "Bring a single-player save from a laptop: zip its folder from the Minecraft saves directory and upload it here." }), iform));
}

// ---------------------------------------------------------------- network

const MODES = {
  ROADTRIP: { name: "Road trip", blurb: "CraftBox makes its own Wi-Fi. No Internet needed; players join its network." },
  CLIENT: { name: "Join Wi-Fi", blurb: "CraftBox is on an existing Wi-Fi network. The Ethernet port doesn't get Internet." },
  SHARE: { name: "Join Wi-Fi", blurb: "CraftBox is on an existing Wi-Fi network and shares its Internet with the Ethernet port." },
  FALLBACK: { name: "Recovery", blurb: "Emergency Wi-Fi network for fixing settings." },
};
const modeName = (m) => (MODES[m] ? MODES[m].name : m === "UNKNOWN" ? "Not managed yet" : m || "Unknown");
const modeBlurb = (m) => (MODES[m] ? MODES[m].blurb : "CraftBox hasn't taken over the network settings yet.");

async function renderNetwork(main) {
  head(main, "Network");
  let st;
  try { st = await api("GET", "/api/net"); } catch (e) { main.append(h("div", { class: "notice bad", text: e.message })); return; }
  const n = st.net;
  state.wifi = await api("GET", "/api/net/wifi").catch(() => state.wifi);

  const trusted = new Set(st.trusted_networks || []);
  function trustRow(ssid) {
    const on = trusted.has(ssid);
    const b = h("button", { type: "button", class: on ? "danger" : "", text: on ? "Stop trusting" : "Trust this network" });
    b.onclick = async () => {
      if (!on && !(await ask({ title: `Trust “${ssid}”?`, body: "Anyone on this Wi-Fi will be able to reach the dashboard login page (still password-protected) and SSH. Only do this for your own network.", confirm: "Trust network" }))) return;
      if (await run(b, "Saving…", () => api("POST", "/api/net/trust", { ssid, trusted: !on }), on ? "Dashboard no longer reachable from this Wi-Fi" : "Dashboard now reachable from this Wi-Fi")) route();
    };
    return h("tr", {}, h("th", { text: "Your network" }),
      h("td", {}, h("div", { class: "row spread" },
        h("span", { text: on ? "Trusted: the dashboard is reachable from this Wi-Fi." : "Not trusted: from this Wi-Fi only Minecraft is reachable." }), b)));
  }

  const wifiLine = !n.wifi.present ? "No Wi-Fi adapter found"
    : n.wifi.state === "ap" ? `Broadcasting “${n.wifi.ssid}” at ${ip(n.wifi.addr)}`
    : n.wifi.state === "client" ? `Connected to “${n.wifi.ssid}” as ${ip(n.wifi.addr)}`
    : n.wifi.state === "connecting" ? "Connecting…" : "Off";
  const ethLine = !n.ethernet.present ? "No Ethernet port found"
    : n.ethernet.carrier ? `Cable connected · ${ip(n.ethernet.addr)}` : `No cable · laptops that plug in get an address automatically (CraftBox is ${ip(n.ethernet.addr) || "10.42.0.1"})`;

  main.append(h("div", { class: "panel" },
    h("p", {}, h("b", { text: modeName(st.mode) }), " · " + modeBlurb(st.mode)),
    h("table", {}, h("tbody", {},
      h("tr", {}, h("th", { text: "Wi-Fi" }), h("td", { text: wifiLine })),
      h("tr", {}, h("th", { text: "Ethernet" }), h("td", { text: ethLine })),
      n.sharing ? h("tr", {}, h("th", { text: "Sharing" }), h("td", { text: "Internet is shared to the Ethernet port" })) : null,
      n.wifi.state === "client" && n.wifi.ssid ? trustRow(n.wifi.ssid) : null))));

  // change mode
  // Two choices in the UI. "Join Wi-Fi" maps to CLIENT or SHARE depending on
  // the sharing checkbox (ticked by default; kept off if it is off now).
  const choice = {
    kind: null, ssid: "", psk: "", share: st.mode !== "CLIENT",
    get mode() { return this.kind === "JOIN" ? (this.share ? "SHARE" : "CLIENT") : this.kind; },
  };
  const isJoin = st.mode === "CLIENT" || st.mode === "SHARE";
  const cards = [
    ["ROADTRIP", "Road trip", "CraftBox makes its own Wi-Fi network. No Internet needed; players join it directly.", st.mode === "ROADTRIP"],
    ["JOIN", "Join Wi-Fi", "CraftBox joins an existing Wi-Fi network, like at home or a rental. Players use that network.", isJoin],
  ];
  const radios = cards.map(([k, name, blurb, current]) => {
    const r = h("input", { type: "radio", name: "mode", value: k });
    r.onchange = () => { choice.kind = k; drawDetails(); };
    return h("label", { class: "mode" + (current ? " is-current" : "") }, r,
      h("h3", {}, name, current ? h("span", { class: "tag soft", text: "Current" }) : null),
      h("p", { text: blurb }));
  });
  const details = h("div", { class: "section" });
  const planOut = h("div");
  main.append(h("section", { class: "section" },
    h("h2", { text: "Change network" }),
    h("div", { class: "notice warn" },
      h("p", { text: `Changing the network can disconnect this page. You'll have ${Math.round((state.info.confirm_seconds || 120) / 60 * 10) / 10} minutes to reconnect and confirm; otherwise CraftBox switches back by itself.` })),
    h("div", { class: "modes", role: "radiogroup", "aria-label": "Network mode" }, radios),
    details, planOut));

  function drawDetails() {
    fill(planOut, );
    const needs = choice.kind === "JOIN";
    const parts = [];
    if (needs) {
      const ssid = h("input", { type: "text", id: "n-ssid", maxlength: "32", autocomplete: "off", value: choice.ssid });
      const psk = h("input", { type: "password", id: "n-psk", maxlength: "64", autocomplete: "new-password" });
      const trustCb = h("input", { type: "checkbox", id: "n-trust", checked: trusted.has(choice.ssid) });
      const syncTrust = () => { trustCb.checked = trusted.has(choice.ssid.trim()); choice.trust = trustCb.checked; };
      trustCb.onchange = () => { choice.trust = trustCb.checked; };
      choice.trust = trustCb.checked;
      ssid.oninput = () => { choice.ssid = ssid.value; syncTrust(); };
      psk.oninput = () => { choice.psk = psk.value; };
      const nets = h("ul", { class: "netlist" });
      const scan = h("button", { type: "button", text: "Look for networks" });
      scan.onclick = async () => {
        const r = await run(scan, "Scanning…", () => api("GET", "/api/net/scan"));
        if (!r) return;
        fill(nets, ...r.networks.filter((x) => x.ssid).map((x) => {
          const pick = h("button", { type: "button", text: "Use" });
          pick.onclick = () => { ssid.value = choice.ssid = x.ssid; syncTrust(); psk.focus(); };
          const info = x.cached ? `seen earlier${x.security ? "" : " · open"}` : `${x.signal}%${x.security ? "" : " · open"}`;
          return h("li", {}, h("span", {}, x.ssid, " ", h("span", { class: "signal", text: info })), pick);
        }));
        const apMode = n.wifi.state === "ap";
        if (!r.networks.length) {
          fill(nets, h("li", { class: "muted", text: apMode
            ? "CraftBox can't scan while it's broadcasting its own Wi-Fi, and it hasn't seen any networks yet. Type the network name below."
            : "No networks found." }));
        } else if (apMode) {
          nets.prepend(h("li", { class: "muted small", text: "CraftBox can't scan while it's broadcasting its own Wi-Fi, so these are networks it saw earlier. You can also type a name below." }));
        }
      };
      parts.push(
        h("div", { class: "row" }, scan), nets,
        h("div", { class: "field section" }, h("label", { for: "n-ssid", text: "Network name" }), ssid),
        h("div", { class: "field" }, h("label", { for: "n-psk" }, "Password ", h("span", { class: "hint", text: "leave empty for open networks or ones CraftBox already knows" })), psk),
        (() => {
          const cb = h("input", { type: "checkbox", id: "n-share", checked: choice.share });
          cb.onchange = () => { choice.share = cb.checked; };
          return h("div", { class: "field" },
            h("label", { class: "check", for: "n-share" }, cb, "Share Internet with the Ethernet port"),
            h("p", { class: "hint", text: "A laptop plugged into CraftBox gets Internet too. Turn off if you don't want devices on the cable online." }));
        })(),
        h("div", { class: "field" },
          h("label", { class: "check", for: "n-trust" }, trustCb, "This is my network: allow the dashboard from it"),
          h("p", { class: "hint", text: "Leave unticked on Airbnb, hotel or other shared Wi-Fi. Players can join Minecraft either way." })));
    }
    if (choice.mode === "ROADTRIP" && state.wifi) {
      parts.push(h("p", {}, "Players will join ", h("b", { text: `“${state.wifi.ap_ssid}”` }), " with password ", h("span", { class: "secret", text: state.wifi.ap_psk }), "."));
    }
    const preview = h("button", { type: "button", text: "Preview changes" });
    const go = h("button", { type: "button", class: "primary", text: choice.kind === "JOIN" ? "Join this network" : "Switch to Road trip" });
    const req = () => ({ mode: choice.mode, ssid: needs ? choice.ssid.trim() : "", psk: needs ? choice.psk : "" });
    preview.onclick = async () => {
      const r = await run(preview, "Checking…", () => api("POST", "/api/net/plan", req()));
      if (r) fill(planOut, h("div", { class: "notice" },
        h("p", { text: "CraftBox would:" }), h("ol", { class: "steps" }, (r.steps || []).map((s) => h("li", { text: s }))),
        (r.warnings || []).map((w) => h("p", { class: "small", text: "Note: " + w }))));
    };
    go.onclick = async () => {
      const body = [
        h("p", { text: needs ? `CraftBox will join “${choice.ssid}”${choice.share ? " and share its Internet with the Ethernet port" : ""}.` : "CraftBox will start its own Wi-Fi network." }),
        h("p", { text: reconnectHelp(choice.mode).replace("Lost connection. ", "If this page stops responding: ") }),
      ];
      if (!(await ask({ title: "Switch network?", body, confirm: "Switch now" }))) return;
      try {
        const r = await run(go, "Switching…", async () => {
          const want = !!choice.trust, have = trusted.has(choice.ssid.trim());
          if (needs && want !== have) {
            await api("POST", "/api/net/trust", { ssid: choice.ssid.trim(), trusted: want });
            want ? trusted.add(choice.ssid.trim()) : trusted.delete(choice.ssid.trim());
          }
          try { return await api("POST", "/api/net/apply", req()); }
          catch (e) {
            if (e instanceof ApiError) throw e;
            // The connection dropped mid-change: that's expected when the
            // browser was on the network being changed.
            state.pending = { to: { mode: choice.mode }, confirm_by: new Date(Date.now() + clockSkew + (state.info.confirm_seconds || 120) * 1000).toISOString(), tx_id: "" };
            state.lostSince = Date.now();
            drawPending();
            return null;
          }
        });
        if (!r) return;
        const res = r.result || {};
        if (r.error) {
          fill(planOut, h("div", { class: "notice bad" },
            h("p", { text: `The switch didn't work: ${r.error}` }),
            h("p", { text: res.outcome === "rolled-back" ? "CraftBox went back to the previous network." : res.outcome === "fallback" ? `CraftBox started its recovery Wi-Fi “${state.wifi ? state.wifi.recovery_ssid : "CraftBox-Recovery"}”.` : "" })));
          return;
        }
        choice.psk = "";
        if (res.outcome === "pending-confirm") {
          state.pending = { tx_id: res.tx_id, to: { mode: res.to }, confirm_by: res.confirm_by };
          drawPending();
          toast("Switched. Confirm to keep it.");
        } else toast("Network updated");
        route(); // redraw with the new state; also clears the password field
      } finally { /* nothing */ }
    };
    fill(details, ...parts, h("div", { class: "row" }, preview, go));
  }

  // CraftBox's own Wi-Fi
  if (state.wifi) {
    const reveal = h("button", { type: "button", class: "link", text: "Show passwords" });
    const pwds = [h("span", { class: "secret", text: "••••••••" }), h("span", { class: "secret", text: "••••••••" })];
    reveal.onclick = () => {
      pwds[0].textContent = state.wifi.ap_psk || "(not set)";
      pwds[1].textContent = state.wifi.recovery_psk || "(not set)";
      reveal.hidden = true;
    };
    main.append(h("section", { class: "section" },
      h("h2", { text: "CraftBox's own Wi-Fi" }),
      h("div", { class: "panel" }, h("table", {}, h("tbody", {},
        h("tr", {}, h("th", { text: "Road trip network" }), h("td", {}, h("b", { text: state.wifi.ap_ssid }), " · password ", pwds[0])),
        h("tr", {}, h("th", { text: "Recovery network" }), h("td", {}, h("b", { text: state.wifi.recovery_ssid }), " · password ", pwds[1])))),
        h("p", { class: "muted small" }, "The recovery network turns on by itself if a change fails. Write its password down somewhere safe. ", reveal))));
  }

  // forget
  const fssid = h("input", { type: "text", "aria-label": "Network name to forget", maxlength: "32", autocomplete: "off", placeholder: "Network name" });
  const forget = h("button", { type: "button", class: "danger", text: "Forget network" });
  forget.onclick = async () => {
    if (!fssid.value.trim()) return;
    if (!(await ask({ title: `Forget “${fssid.value}”?`, body: "CraftBox deletes its saved password for this network.", confirm: "Forget network", danger: true }))) return;
    if (await run(forget, "Forgetting…", () => api("POST", "/api/net/forget", { ssid: fssid.value.trim() }), "Network forgotten")) fssid.value = "";
  };
  main.append(h("section", { class: "section" }, h("h2", { text: "Saved networks" }),
    h("p", { class: "muted", text: "CraftBox remembers Wi-Fi passwords it has used. Forget one you no longer trust." }),
    h("div", { class: "row" }, fssid, forget)));
}

// ---------------------------------------------------------------- system

async function renderSystem(main) {
  head(main, "System");
  const stats = liveStats();
  const about = h("p", { class: "muted small section" });
  main.append(stats.el, about);
  await pollStats(stats, (s) => { about.textContent = `${s.info.hostname} · CraftBox ${s.info.version} · ${s.host.cpus} CPU cores`; });

  // password
  const cur = h("input", { type: "password", id: "p-cur", autocomplete: "current-password", required: true });
  const nw = h("input", { type: "password", id: "p-new", autocomplete: "new-password", minlength: "8", maxlength: "128", required: true });
  const nw2 = h("input", { type: "password", id: "p-new2", autocomplete: "new-password", required: true });
  const save = h("button", { class: "primary", type: "submit", text: "Change password" });
  const pform = h("form", { class: "panel" },
    h("div", { class: "field" }, h("label", { for: "p-cur", text: "Current password" }), cur),
    h("div", { class: "field" }, h("label", { for: "p-new" }, "New password ", h("span", { class: "hint", text: "at least 8 characters; a short phrase works well" })), nw),
    h("div", { class: "field" }, h("label", { for: "p-new2", text: "Repeat new password" }), nw2),
    save);
  pform.addEventListener("submit", async (ev) => {
    ev.preventDefault();
    if (nw.value !== nw2.value) return toast("The new passwords don't match", true);
    if (await run(save, "Saving…", () => api("POST", "/api/password", { current: cur.value, new: nw.value }), "Password changed. Other devices were logged out.")) pform.reset();
  });

  // power
  const power = (action, label, body) => {
    const b = h("button", { class: "danger", text: label });
    b.onclick = async () => {
      if (!(await ask({ title: label + "?", body, confirm: label, danger: true }))) return;
      const r = await run(b, "Saving world…", () => api("POST", "/api/system/" + action));
      if (r) {
        fill($("#app"), h("div", { class: "pad" },
          h("h1", { text: action === "reboot" ? "Restarting…" : "Shutting down…" }),
          h("p", { text: action === "reboot" ? "This page reloads by itself when CraftBox is back, usually within two minutes." : "Wait for the power light to go off before unplugging CraftBox." })));
        if (action === "reboot") setTimeout(function wait() { fetch("/api/session").then(() => location.reload(), () => setTimeout(wait, 4000)); }, 30000);
      }
    };
    return b;
  };
  const logout = h("button", { text: "Log out" });
  logout.onclick = async () => { await api("POST", "/api/logout").catch(() => {}); state.loggedIn = false; renderLogin(); };

  main.append(
    h("section", { class: "section" }, h("h2", { text: "Admin password" }), pform),
    h("section", { class: "section" }, h("h2", { text: "Power" }),
      h("p", { class: "muted", text: "The Minecraft world is saved and the server stopped before CraftBox restarts or turns off." }),
      h("div", { class: "row" },
        power("reboot", "Restart CraftBox", "Players are disconnected and the dashboard is unavailable for a minute or two."),
        power("poweroff", "Shut down", "CraftBox turns off. To turn it on again, press its power button."),
        logout)));
}

boot();
