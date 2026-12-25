function element(tag, className, text) {
  const e = document.createElement(tag);
  e.className = className;
  e.textContent = text;
  return e;
}

function row(part) {
  const text = element("span", "", part.name);
  text.append(element("span", "hint", part.hint));
  if (part.error) text.append(element("span", "problem", part.error));
  let state = { missing: "Missing", working: "Working", done: "Ready", failed: "Failed" }[part.state];
  if (part.state === "working" && part.size) {
    const bar = element("progress", "", "");
    bar.max = part.size;
    bar.value = part.done;
    bar.setAttribute("aria-label", part.name);
    text.append(bar);
    state = `${Math.floor((part.done / part.size) * 100)}%`;
  }
  const line = element("div", "row part", "");
  line.append(text, element("span", "state", state));
  return line;
}

// Leaves a text alone that didn't change, so that screen readers don't repeat it.
function write(selector, text) {
  if ($(selector).textContent !== text) $(selector).textContent = text;
}

function about(parts, running, ready) {
  if (parts.every((p) => p.state === "done")) return "It runs in the background, so you can close this window.";
  if (running) return "This can take a while. It continues if you close this window. To see it again, start voice2text again or click its round icon.";
  const failed = parts.some((p) => p.state === "failed");
  if (ready) return `${failed ? "Something didn't work. " : ""}You can dictate already, but not everything will work.`;
  return failed ? "Something didn't work. You can't dictate yet." : "voice2text needs this before you can dictate. It's done only once.";
}

function guide({ settings, labels, system }) {
  const then = {
    toggle: "press the key, speak, and press it again",
    start_stop: `press the key, speak, and press ${labels[settings.stop_key]}`,
    hold: "hold the key while you speak",
  }[settings.mode];
  write("#how", settings.paste === "none" ? `To get text into the clipboard, ${then}` : `Click where the text should go, ${then}`);
  write("#start-key", labels[settings.hotkey]);
  write("#history-key", labels[settings.history_key] ?? "");
  $("#history").hidden = settings.history_key === "none";
  write("#where", system === "linux"
    ? "Use the round icon at the top of the screen, or start voice2text again"
    : "Click the round icon near the clock. Windows may hide it behind the ^ arrow");
}

function show(answer) {
  const { parts, running, ready, note, error } = answer;
  if (!parts) return say(error, true);
  say("");
  const complete = parts.every((p) => p.state === "done");
  write("#title", complete ? "voice2text is ready to use" : running ? "Setting up voice2text" : "Set up voice2text");
  write("#about", about(parts, running, ready));
  write("#note", note);
  $("#note").hidden = !note || !complete;
  $("#parts").replaceChildren(...parts.map(row));
  $("#parts").hidden = complete;
  $("#guide").hidden = !complete;
  if (complete) guide(answer);
  $("#start").hidden = running || complete;
  write("#start", parts.some((p) => p.state === "failed") ? "Try again" : "Set up");
  // There is nothing else to see until the app can work.
  $("#close").hidden = $("#settings").hidden = running || !ready;
  $("#close").classList.toggle("main", complete);
  $("main").hidden = false;
  if (running) setTimeout(refresh, 500);
}

const refresh = () => call("GET", "/api/setup").then(show);
$("#start").addEventListener("click", () => call("POST", "/api/setup").then(show));
$("#settings").addEventListener("click", async () => {
  const { error } = await call("POST", "/api/setup/settings");
  if (error) say(error, true);
});
$("#close").addEventListener("click", async () => {
  const { error } = await call("POST", "/api/close/setup");
  if (error) return say(error, true);
  // Still here: this is a tab in a normal browser, which only the user can close.
  setTimeout(() => say("You can close this tab now"), 1500);
});
refresh();