const token = new URLSearchParams(location.search).get("token");
const native = new URLSearchParams(location.search).has("native"); // the app's own window on Linux
document.documentElement.classList.toggle("native", native);
const $ = (selector) => document.querySelector(selector);
const $$ = (selector) => document.querySelectorAll(selector);

async function call(method, path, body, signal) {
  try {
    const r = await fetch(path, { method, signal, headers: { "X-Token": token }, body: body === undefined ? body : JSON.stringify(body) });
    if (!r.ok) throw new Error(await r.text());
    return await r.json();
  } catch {
    return { error: "voice2text is not running. Start it and open this window again." };
  }
}

function say(text, isError = false) {
  $("#status").textContent = text;
  $("#status").classList.toggle("error", isError);
}
