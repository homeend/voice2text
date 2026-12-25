# Shows one page in a window: title, address, width, height.
import json
import sys

try:
    import gi

    gi.require_version("Gdk", "3.0")
    gi.require_version("Gtk", "3.0")
    gi.require_version("WebKit2", "4.1")
    from gi.repository import Gdk, GLib, Gtk, WebKit2
except (ImportError, ValueError) as e:
    print(e, file=sys.stderr)
    sys.exit(3)
if sys.argv[1] == "--check":
    sys.exit(0)

title, url, width, height = sys.argv[1:]
GLib.set_prgname("voice2text")

NAMES = {
    "Escape": "esc", "Return": "enter", "Page_Up": "pageup", "Page_Down": "pagedown", "Scroll_Lock": "scrolllock",
    "KP_Multiply": "num*", "KP_Subtract": "num-", "KP_Decimal": "num.", "KP_Divide": "num/",
}
MODIFIERS = (
    (Gdk.ModifierType.CONTROL_MASK, "ctrl"), (Gdk.ModifierType.SHIFT_MASK, "shift"),
    (Gdk.ModifierType.MOD1_MASK, "alt"), (Gdk.ModifierType.SUPER_MASK, "win"),
)


def on_key(window, event):
    """Tells the page about each shortcut, because web pages can't see the Super key reliably."""
    pressed = Gdk.keyval_name(event.keyval) or ""
    if pressed.startswith(("Control_", "Shift_", "Alt_", "Super_", "Meta_", "Hyper_", "ISO_", "Caps_", "Num_")):
        return False
    keymap = Gdk.Keymap.get_for_display(window.get_display())
    state = keymap.add_virtual_modifiers(event.state)
    if not isinstance(state, Gdk.ModifierType):
        state = event.state | Gdk.ModifierType(0)
    if event.state & Gdk.ModifierType.MOD4_MASK:
        state |= Gdk.ModifierType.SUPER_MASK
    found, keyval, *_ = keymap.translate_keyboard_state(event.hardware_keycode, Gdk.ModifierType(0), event.group)
    name = Gdk.keyval_name(keyval if found else event.keyval) or ""
    name = NAMES.get(name, name.lower().replace("kp_", "num"))
    shortcut = "+".join([n for mask, n in MODIFIERS if state & mask] + [name])
    script = f"window.onShortcut && window.onShortcut({json.dumps(shortcut)})"
    if hasattr(view, "evaluate_javascript"):
        view.evaluate_javascript(script, -1, None, None, None, None)
    else:
        view.run_javascript(script, None, None)
    return False


view = WebKit2.WebView.new_with_context(WebKit2.WebContext.new_ephemeral())
# Leaves room for the title bar and the system's own bars on a small screen.
monitors = Gdk.Display.get_default()
screen = min((monitors.get_monitor(i).get_workarea().height for i in range(monitors.get_n_monitors())), default=800)
window = Gtk.Window(title=title, default_width=int(width), default_height=min(int(height), screen - 100))
window.set_icon_name("audio-input-microphone")
window.add(view)
window.connect("destroy", Gtk.main_quit)
window.connect("key-press-event", on_key)
view.connect("web-process-terminated", Gtk.main_quit)
view.load_uri(url + "&native=1")
window.show_all()
window.present()
view.grab_focus()
Gtk.main()
