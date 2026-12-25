let settings, labels, system, waiting = false;

// On Linux, only the window that has the focus can see a shortcut, so this page reads it.
function pressedHere(signal) {
  const names = { Escape: "esc", Enter: "enter", " ": "space" };
  return new Promise((resolve) => {
    // The app's own window reports shortcuts itself, including the Super key.
    window.onShortcut = resolve;
    addEventListener("keydown", (e) => {
      e.preventDefault();
      if (new URLSearchParams(location.search).has("native") || ["Control", "Shift", "Alt", "Meta", "OS", "Super"].includes(e.key)) return;
      const key = e.code.startsWith("Digit") ? e.code.slice(5) : e.code.startsWith("Numpad") ? `num${e.key}` : names[e.key] ?? e.key.toLowerCase();
      resolve([e.ctrlKey && "ctrl", e.shiftKey && "shift", e.altKey && "alt", e.metaKey && "win", key].filter(Boolean).join("+"));
    }, { capture: true, signal });
  });
}

async function capture() {
  if (system !== "linux") return call("POST", "/api/capture");
  const done = new AbortController();
  try {
    // The app answers for its own shortcuts, which never get here.
    return await Promise.race([
      pressedHere(done.signal).then((key) => ({ key })),
      call("POST", "/api/capture", undefined, done.signal),
    ]);
  } finally {
    done.abort();
    window.onShortcut = undefined;
  }
}

function show(answer) {
  if (!answer.settings) return;
  ({ settings, labels, system } = answer);
  $("#hold").hidden = system === "linux";
  const mics = $("#microphone");
  mics.replaceChildren(new Option("System default", ""), ...answer.microphones.map((m) => new Option(m, m)));
  for (const input of $$("[data-setting]")) {
    const value = settings[input.dataset.setting];
    if (input.type === "checkbox") { input.checked = value; continue; }
    // A value set by hand, or a microphone that isn't connected right now.
    if (![...input.options].some((o) => o.value === String(value)))
      input.add(new Option(input === mics ? `${value} (not connected)` : value, value));
    input.value = value;
  }
  $(`[name=mode][value=${settings.mode}]`).checked = true;
  $("#hotkey-name").textContent = { toggle: "Start and stop", start_stop: "Start", hold: "Hold to record" }[settings.mode];
  $("#stop-row").hidden = settings.mode !== "start_stop";
  for (const b of $$("[data-off]")) b.hidden = settings[b.dataset.off] === "none";
  for (const b of $$("[data-key]")) b.textContent = labels[settings[b.dataset.key]] ?? "Off";
  $("#version").textContent = `voice2text ${answer.version}`;
  $("main").hidden = false;
}

async function save(change) {
  const answer = await call("PUT", "/api/settings", change);
  show(answer);
  say(answer.error || "Saved", !!answer.error);
}

for (const input of $$("[data-setting]"))
  input.addEventListener("change", () => {
    const name = input.dataset.setting;
    save({ [name]: input.type === "checkbox" ? input.checked : typeof settings[name] === "number" ? Number(input.value) : input.value });
  });
for (const radio of $$("[name=mode]"))
  radio.addEventListener("change", () => save({ mode: radio.value }));
for (const button of $$("[data-off]"))
  button.addEventListener("click", () => save({ [button.dataset.off]: "none" }));

for (const button of $$("[data-key]"))
  button.addEventListener("click", async () => {
    if (waiting) return;
    waiting = true;
    button.classList.add("waiting");
    button.textContent = "Press keys";
    say("Press the new shortcut now");
    const { key, error } = await capture();
    waiting = false;
    button.classList.remove("waiting");
    if (key) return save({ [button.dataset.key]: key });
    button.textContent = labels[settings[button.dataset.key]] ?? "Off";
    say(`Not changed: ${error}`, true);
  });

$("#test").addEventListener("click", async () => {
  $("#test").disabled = true;
  say("Say something now");
  const { level, error } = await call("POST", "/api/microphone-test");
  $("#test").disabled = false;
  if (error) say(error, true);
  else if (level < 0.002) say("No sound. Is this microphone switched on?", true);
  else if (level < 0.02) say("Very quiet. Speak louder or move closer", true);
  else say(`This microphone hears you (level ${Math.round(level * 100)}%)`);
});

call("GET", "/api/settings").then((answer) => {
  show(answer);
  say(answer.error || "Changes are saved right away", !!answer.error);
});
