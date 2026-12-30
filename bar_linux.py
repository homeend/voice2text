# A small button on the screen. Each line of the input says what to show, as JSON. Each click
# prints the name of an action.
import json
import os
import sys

# Only X programs may choose their place on the screen. Wayland desktops run them too.
os.environ["GDK_BACKEND"] = "x11"
try:
    import gi

    gi.require_version("Gdk", "3.0")
    gi.require_version("Gtk", "3.0")
    from gi.repository import Gdk, GLib, Gtk
except (ImportError, ValueError) as e:
    print(e, file=sys.stderr)
    sys.exit(3)

GLib.set_prgname("voice2text")
if not Gtk.init_check(None)[0]:
    print("bar: this desktop doesn't run X programs", file=sys.stderr)
    sys.exit(3)
if "--check" in sys.argv:
    sys.exit(0)

MARGIN = 10
BUTTONS = {
    "start": ("audio-input-microphone-symbolic", "Start dictation"),
    "stop": ("media-playback-stop-symbolic", "Stop dictation"),
    "cancel": ("window-close-symbolic", "Cancel"),
}
STYLE = b"""
window { background: transparent; }
#bar { background: rgba(27, 29, 33, 0.95); border: 1px solid #5a606a; border-radius: 16px; padding: 2px 4px; }
#bar.idle { border-color: rgba(90, 96, 106, 0.7); }
#bar button {
  background: none; border: none; box-shadow: none; outline: none; min-width: 30px; min-height: 25px;
  padding: 0; margin: 0 3px; border-radius: 13px; color: #f1f3f5; -gtk-icon-shadow: none; text-shadow: none;
}
#bar.idle button { opacity: 0.7; }
#bar button:hover, #bar.idle button:hover { background: #3e434b; opacity: 1; }
#sign { min-width: 24px; margin: 0 6px; }
.recording .dot { min-width: 12px; min-height: 12px; border-radius: 6px; background: #f04f4f; animation: pulse 1.2s infinite; }
.working .dot { min-width: 6px; min-height: 6px; border-radius: 3px; background: #5b9bff; animation: glow 1.2s infinite; }
.working .dot:nth-child(2) { animation-delay: 0.2s; }
.working .dot:nth-child(3) { animation-delay: 0.4s; }
@keyframes pulse { 50% { box-shadow: 0 0 0 4px rgba(240, 79, 79, 0.35); } }
@keyframes glow { 50% { opacity: 0.25; } }
"""

provider = Gtk.CssProvider()
provider.load_from_data(STYLE)
Gtk.StyleContext.add_provider_for_screen(Gdk.Screen.get_default(), provider, Gtk.STYLE_PROVIDER_PRIORITY_APPLICATION)

window = Gtk.Window(title="voice2text dictation", decorated=False, resizable=False, accept_focus=False, focus_on_map=False,
                    skip_taskbar_hint=True, skip_pager_hint=True, app_paintable=True)
visual = window.get_screen().get_rgba_visual()
if visual:
    window.set_visual(visual)
window.stick()
window.connect("delete-event", lambda *_: True)
bar = Gtk.Box(name="bar")
window.add(bar)
view = {"state": "", "show": False, "position": "bottom"}


def click(_, action):
    print(action, flush=True)


def fill(state, actions):
    for child in bar.get_children():
        child.destroy()
    style = bar.get_style_context()
    for name in ("idle", "recording", "working"):
        style.remove_class(name)
    style.add_class(state)
    dots = {"recording": 1, "working": 3}.get(state, 0)
    if dots:
        sign = Gtk.Box(name="sign", spacing=2)
        inner = Gtk.Box(spacing=2, halign=Gtk.Align.CENTER, valign=Gtk.Align.CENTER)
        for _ in range(dots):
            dot = Gtk.Box()
            dot.get_style_context().add_class("dot")
            inner.add(dot)
        sign.pack_start(inner, True, True, 0)
        bar.add(sign)
    for action in actions:
        icon, text = BUTTONS[action]
        button = Gtk.Button.new_from_icon_name(icon, Gtk.IconSize.MENU)
        button.set_can_focus(False)
        button.set_valign(Gtk.Align.CENTER)
        button.set_tooltip_text(text)
        button.connect("clicked", click, action)
        bar.add(button)
    bar.show_all()


def place():
    """Moves the bar to its place. The system's own bars and the screens can change."""
    display = Gdk.Display.get_default()
    monitor = display.get_primary_monitor() or display.get_monitor(0)
    if monitor and view["show"]:
        area = monitor.get_workarea()
        size = window.get_preferred_size()[1]
        where = view["position"].split("-")
        x, y = area.x + (area.width - size.width) // 2, area.y + (area.height - size.height) // 2
        if "left" in where:
            x = area.x + MARGIN
        if "right" in where:
            x = area.x + area.width - size.width - MARGIN
        if "top" in where:
            y = area.y + MARGIN
        if "bottom" in where:
            y = area.y + area.height - size.height - MARGIN
        window.move(x, y)
    return True


def change(new):
    if new["state"] != view["state"]:
        # A dock goes behind a full-screen program. While recording, the bar stays in front.
        idle = new["state"] == "idle"
        window.set_type_hint(Gdk.WindowTypeHint.DOCK if idle else Gdk.WindowTypeHint.NOTIFICATION)
        window.set_keep_above(not idle)
        fill(new["state"], new["actions"])
    view.update(new)
    place()
    window.set_visible(view["show"])
    place()


received = b""


def on_input(source, condition):
    global received
    data = os.read(0, 65536)
    if not data:  # the app is gone
        Gtk.main_quit()
        return False
    *lines, received = (received + data).split(b"\n")
    if lines:  # only the last one still counts
        change(json.loads(lines[-1]))
    return True


GLib.io_add_watch(0, GLib.PRIORITY_DEFAULT, GLib.IOCondition.IN | GLib.IOCondition.HUP, on_input)
GLib.timeout_add_seconds(2, place)
Gtk.main()
