const shownAtOnce = 200;
let entries = [], target = "", shown = [], state = 0; // state counts the changes of the entries
let chosen = ""; // id of the entry the user chose, or "" for the newest
const nodes = new Map(); // by id, so that new entries leave the others alone
// Makes search ignore case and accents, so "wiadomosc" finds "Wiadomość".
const plain = (s) => s.toLowerCase().replaceAll("ł", "l").normalize("NFD").replace(/\p{M}/gu, "");

function when(ms) {
  const d = new Date(ms), days = Math.round((new Date().setHours(0, 0, 0, 0) - new Date(ms).setHours(0, 0, 0, 0)) / 864e5);
  const time = d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  if (days === 0) return `Today ${time}`;
  if (days === 1) return `Yesterday ${time}`;
  return `${d.toLocaleDateString([], { day: "numeric", month: "long", year: "numeric" })}, ${time}`;
}

function load(answer) {
  if (!answer.entries) return say(answer.error, true);
  target = answer.target;
  state = answer.state;
  entries = answer.entries.map((e) => ({ ...e, plain: plain(`${e.text} ${e.machine}`) }));
  help();
  draw();
  if (answer.error) say(answer.error, true);
}

function help() {
  if (!entries.length) return say("Esc closes this window");
  const name = target.length > 40 ? `${target.slice(0, 39)}…` : target;
  say(target ? `Enter pastes into ${name}. Ctrl+C copies` : "Enter copies. Esc closes this window");
}

function makeNode(id) {
  const node = $("#entry").content.cloneNode(true).firstElementChild;
  node.addEventListener("mousedown", () => choose(id, false));
  for (const b of node.querySelectorAll("button"))
    b.addEventListener("click", () => act(b.dataset.action, entries.find((e) => e.id === id)));
  return node;
}

function set(node, text) {
  if (node.textContent !== text) node.textContent = text; // or a selection in it would be lost
}

function draw() {
  const words = plain($("#search").value).split(/\s+/).filter(Boolean);
  const found = entries.filter((e) => words.every((w) => e.plain.includes(w)));
  shown = found.slice(0, shownAtOnce);
  const ids = new Set(shown.map((e) => e.id));
  for (const [id, node] of nodes) if (!ids.has(id)) { node.remove(); nodes.delete(id); }
  shown.forEach((e, i) => {
    if (!nodes.has(e.id)) nodes.set(e.id, makeNode(e.id));
    const node = nodes.get(e.id);
    set(node.querySelector("time"), when(e.time));
    set(node.querySelector(".machine"), e.machine);
    set(node.querySelector("p"), e.text);
    node.querySelector("[data-action=paste]").hidden = !target;
    const there = $("#list").children[i];
    if (there !== node) $("#list").insertBefore(node, there ?? null);
  });
  $("#clear").hidden = !entries.some((e) => e.own);
  $("#empty").hidden = shown.length > 0;
  $("#empty").textContent = entries.length ? "Nothing matches" : "Your dictations will show up here";
  mark();
  if (found.length > shown.length) say(`Showing the latest ${shown.length} of ${found.length}. Search to find older ones`);
}

// place is the position of the chosen entry. Without a choice, that is the newest.
const place = () => Math.max(0, shown.findIndex((e) => e.id === chosen));

function mark() {
  const at = place();
  shown.forEach((e, i) => nodes.get(e.id).classList.toggle("chosen", i === at));
}

function choose(id, scroll = true) {
  chosen = id;
  mark();
  if (scroll) nodes.get(shown[place()]?.id)?.scrollIntoView({ block: "nearest" });
}

function step(by) {
  const next = shown[Math.max(0, Math.min(place() + by, shown.length - 1))];
  if (next) choose(next.id);
}

async function act(action, entry) {
  if (!entry) return;
  if (action === "delete") {
    const at = shown.findIndex((e) => e.id === entry.id);
    load(await call("DELETE", `/api/history/${entry.id}`));
    return choose(shown[Math.min(at, shown.length - 1)]?.id ?? "");
  }
  const { error } = await call("POST", `/api/history/${entry.id}/${action}`);
  say(error || (action === "copy" ? "Copied" : "Pasting"), !!error);
}

$("#search").addEventListener("input", () => { chosen = ""; help(); draw(); });
$("#settings").addEventListener("click", async () => {
  const { error } = await call("POST", "/api/settings/open");
  if (error) say(error, true);
});
$("#clear").addEventListener("click", async () => {
  const own = entries.filter((e) => e.own).length;
  const others = own < entries.length ? " Those from other computers stay." : "";
  if (confirm(`Delete the ${own} dictations made on this computer, with their files? This can't be undone.${others}`))
    load(await call("DELETE", "/api/history"));
});
addEventListener("keydown", (e) => {
  const onButton = e.target.tagName === "BUTTON";
  if (e.key === "ArrowDown") step(1);
  else if (e.key === "ArrowUp") step(-1);
  else if (e.key === "Enter" && !onButton) act(target ? "paste" : "copy", shown[place()]);
  else if (e.key === "Escape") call("POST", "/api/close/history");
  // With text selected, Ctrl+C keeps its usual meaning.
  else if (e.ctrlKey && e.key.toLowerCase() === "c" && getSelection().isCollapsed &&
    $("#search").selectionStart === $("#search").selectionEnd) act("copy", shown[place()]);
  else return;
  e.preventDefault();
});
// The window can stay open while the window to paste into changes.
addEventListener("focus", async () => load(await call("GET", "/api/history")));

// New texts show up by themselves, also without the focus: each answer comes when there is one.
async function follow() {
  load(await call("GET", "/api/history"));
  for (;;) {
    const answer = await call("GET", `/api/history/after/${state}`);
    if (answer.entries) load(answer);
    else await new Promise((wait) => setTimeout(wait, 3000));
  }
}
follow();
