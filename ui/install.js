const boxes = $$("#choices input"), startBox = $("[name=start]"), pinBox = $("[name=pin]");
let pinned = false;

function show({ version, installed, change, folder, shortcuts, pin, used, error }) {
  if (error) return say(error, true);
  say("");
  const [title, about, button] = {
    install: ["Install voice2text",
      used ? `This is ${version}. Your settings, history and speech model are kept.`
        : `This is ${version}. After installing, it downloads the speech model (2.4 GB).`, "Install"],
    update: ["Update voice2text", `This updates ${installed} to ${version}. Your settings, history and speech model are kept.`, "Update"],
    same: ["voice2text is already installed", `You have ${version}, the same version as this file.`, "Install again"],
    older: ["A newer version is installed", `You have ${installed}. This file is the older ${version}.`, "Install the older one"],
  }[change];
  $("#title").textContent = title;
  $("#about").textContent = about;
  $("#folder").textContent = `Folder: ${folder}`;
  $("#install").textContent = button;
  for (const box of boxes) box.checked = !!shortcuts[box.name];
  $("#pin").hidden = !pin;
  if (pin === "pinned") {
    pinBox.checked = pinBox.disabled = pinned = true;
    $("#pin-hint").textContent = "It is there already";
  }
  const main = change === "install" || change === "update" ? "#install" : "#open";
  $(main).classList.add("main");
  $("#open").hidden = main === "#install";
  $("main").hidden = false;
}

function busy(on) {
  for (const e of $$("button, input")) e.disabled = on || (e === pinBox && pinned);
}

// Windows pins only programs that are in the Start menu.
pinBox.addEventListener("change", () => { if (pinBox.checked) startBox.checked = true; });
startBox.addEventListener("change", () => { if (!startBox.checked && !pinned) pinBox.checked = false; });
$("#install").addEventListener("click", async () => {
  busy(true);
  say("Installing");
  const { error, complete, start_key } = await call("POST", "/api/install",
    Object.fromEntries([...boxes].map((box) => [box.name, box.checked && !(box === pinBox && pinned)])));
  busy(false);
  if (error) return say(`Not installed: ${error}`, true);
  // The app now opens its own window for the download, and closes this one.
  if (!complete) return say("Installed. Starting the download");
  say("");
  $("#title").textContent = "voice2text is installed and running";
  $("#about").textContent = `Press ${start_key} to dictate. It runs in the background, so you can close this window. You can delete the file you downloaded.`;
  $("#choices").hidden = $("#install").hidden = $("#folder").hidden = true;
  $("#taskbar").hidden = !$("#pin").hidden; // only needed where the app can't ask
  $("#open").hidden = false;
  $("#open").textContent = "Open voice2text";
  $("#open").classList.remove("main");
  $("#close").textContent = "Close window";
  $("#close").classList.add("main");
});
$("#open").addEventListener("click", async () => {
  busy(true);
  const { error } = await call("POST", "/api/install/run");
  busy(false);
  if (error) say(error, true);
});
$("#close").addEventListener("click", async () => {
  const { error } = await call("POST", "/api/close/install");
  if (error) return say(error, true);
  setTimeout(() => say("You can close this tab now"), 1500);
});

// The installer ends when this connection does.
call("GET", "/api/install/open");
call("GET", "/api/install").then(show);
