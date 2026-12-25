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

function show({ parts, running, ready, note, start_key, error }) {
  if (!parts) return say(error, true);
  const complete = parts.every((p) => p.state === "done");
  $("#parts").replaceChildren(...parts.map(row));
  $("#parts").hidden = !parts.length;
  $("#title").textContent = complete ? "This computer is ready" : "Set up this computer";
  $("#note").textContent = note;
  $("#note").hidden = !note || !complete;
  $("#start").hidden = running || complete;
  $("#start").textContent = parts.some((p) => p.state === "failed") ? "Try again" : "Set up";
  $("main").hidden = false;
  if (complete) say(`Press ${start_key} and speak`);
  else if (running) say("You can close this window. The setup continues");
  else if (parts.some((p) => p.state === "failed")) say("Something didn't work", true);
  else say(ready ? "You can dictate, but not everything will work" : "Dictation works after the setup");
  if (running) setTimeout(refresh, 500);
}

const refresh = () => call("GET", "/api/setup").then(show);
$("#start").addEventListener("click", () => call("POST", "/api/setup").then(show));
refresh();
