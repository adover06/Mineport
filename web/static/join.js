// Public join page: no login, read-only.
"use strict";
(async () => {
  const el = (id) => document.getElementById(id);
  let d;
  try {
    const r = await fetch("/api/public/join");
    d = await r.json();
  } catch {
    el("status").textContent = "Can't reach CraftBox right now.";
    return;
  }
  const host = (d.hostname || "craftbox") + ".local";
  el("addr").textContent = host + (d.port && d.port !== 25565 ? ":" + d.port : "");
  el("status").textContent = d.ready
    ? `Server is up${d.version ? " · Minecraft " + d.version : ""}. Use exactly this version.`
    : "The server is off right now; the files below still work.";
  const box = el("files");
  box.replaceChildren();
  if (!d.files || !d.files.length) {
    const p = document.createElement("p");
    p.className = "muted";
    p.textContent = "No pack has been uploaded yet. Ask whoever runs CraftBox.";
    box.append(p);
    return;
  }
  const ul = document.createElement("ul");
  ul.className = "netlist";
  for (const f of d.files) {
    const li = document.createElement("li");
    const name = document.createElement("span");
    name.textContent = f.name;
    const a = document.createElement("a");
    a.className = "btn primary-link";
    a.href = "/files/" + encodeURIComponent(f.name);
    a.download = "";
    a.textContent = `Download (${Math.max(1, Math.round(f.size / 1024))} KB)`;
    li.append(name, a);
    ul.append(li);
  }
  box.append(ul);
})();
