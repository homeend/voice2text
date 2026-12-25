const shownAtOnce = 200;
let entries = [], target = "", shown = [], chosen = 0;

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
  entries = answer.entries.map((e) => ({ ...e, plain: plain(e.text) }));
  draw();
  if (answer.error) say(answer.error, true);
  else help();
}

function help() {
  if (!entries.length) return say("Esc closes this window");
  const name = target.length > 40 ? `${target.slice(0, 39)}…` : target;
  say(target ? `Enter pastes into ${name}. Ctrl+C copies` : "Enter copies. Esc closes this window");
}

function draw() {
  const words = plain($("#search").value).split(/\s+/).filter(Boolean);
  const found = entries.filter((e) => words.every((w) => e.plain.includes(w)));
  shown = found.slice(0, shownAtOnce);
  $("#list").replaceChildren(...shown.map((e, i) => {
    const node = $("#entry").content.cloneNode(true).firstElementChild;
    node.querySelector("time").textContent = when(e.time);
    node.querySelector("p").textContent = e.text;
    node.querySelector("[data-action=paste]").hidden = !target;
    node.addEventListener("mousedown", () => choose(i, false));
    for (const b of node.querySelectorAll("button")) b.addEventListener("click", () => act(b.dataset.action, e));
    return node;
  }));
  $("#clear").hidden = !entries.length;
  $("#empty").hidden = shown.length > 0;
  $("#empty").textContent = entries.length ? "Nothing matches" : "Your dictations will show up here";
  choose(0, false);
  if (found.length > shown.length) say(`Showing the latest ${shown.length} of ${found.length}. Search to find older ones`);
}

function choose(i, scroll = true) {
  chosen = Math.max(0, Math.min(i, shown.length - 1));
  [...$("#list").children].forEach((node, n) => node.classList.toggle("chosen", n === chosen));
  if (scroll) $("#list").children[chosen]?.scrollIntoView({ block: "nearest" });
}

async function act(action, entry) {
  if (!entry) return;
  if (action === "delete") {
    const at = chosen;
    load(await call("DELETE", `/api/history/${entry.id}`));
    return choose(at);
  }
  const { error } = await call("POST", `/api/history/${entry.id}/${action}`);
  say(error || (action === "copy" ? "Copied" : "Pasting"), !!error);
}

$("#search").addEventListener("input", () => { help(); draw(); });
$("#clear").addEventListener("click", async () => {
  if (confirm("Delete all transcriptions? This can't be undone.")) load(await call("DELETE", "/api/history"));
});
addEventListener("keydown", (e) => {
  const onButton = e.target.tagName === "BUTTON";
  if (e.key === "ArrowDown") choose(chosen + 1);
  else if (e.key === "ArrowUp") choose(chosen - 1);
  else if (e.key === "Enter" && !onButton) act(target ? "paste" : "copy", shown[chosen]);
  else if (e.key === "Escape") call("POST", "/api/close/history");
  // With text selected, Ctrl+C keeps its usual meaning.
  else if (e.ctrlKey && e.key.toLowerCase() === "c" && getSelection().isCollapsed &&
    $("#search").selectionStart === $("#search").selectionEnd) act("copy", shown[chosen]);
  else return;
  e.preventDefault();
});
// The window can stay open while new texts arrive or the target changes.
addEventListener("focus", async () => load(await call("GET", "/api/history")));
call("GET", "/api/history").then(load);
