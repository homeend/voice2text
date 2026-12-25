#!/bin/bash
# Installs voice2text for the current user on Ubuntu. Run it again to update.
#   bash install.sh              install and start
#   bash install.sh --uninstall  remove the program, but keep settings, history and models
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")"

data="${XDG_DATA_HOME:-$HOME/.local/share}/voice2text"
app="$data/app"
launcher="${XDG_DATA_HOME:-$HOME/.local/share}/applications/voice2text.desktop"
command="$HOME/.local/bin/voice2text"

if [ "$(id -u)" = 0 ]; then
    echo "Run this as yourself, without sudo. It asks for your password when it needs to." >&2
    exit 1
fi

stop_app() {
    if [ -x "$app/voice2text" ]; then
        "$app/voice2text" quit || true
        for _ in $(seq 25); do
            pgrep -u "$(id -u)" -f "^$app/voice2text" >/dev/null || return 0
            sleep 0.2
        done
        pkill -u "$(id -u)" -f "^$app/voice2text" || true
    fi
}

if [ "${1:-}" = --uninstall ]; then
    stop_app
    rm -rf "$app" "$data"/engine-*
    rm -f "$launcher" "$command" "${XDG_CONFIG_HOME:-$HOME/.config}/autostart/voice2text.desktop"
    sudo rm -f /etc/udev/rules.d/60-voice2text.rules /etc/modules-load.d/voice2text.conf
    echo "Removed. Settings, history and models are still in $data"
    exit 0
fi

if [ "$(uname -m)" != x86_64 ]; then
    echo "This package is for x86_64 computers, not $(uname -m)." >&2
    exit 1
fi

echo "== Program"
stop_app
mkdir -p "$app" "$data/models" "$(dirname "$launcher")" "$(dirname "$command")"
rm -rf "$app/engine" # from before the engine was part of the program
install -m 755 voice2text "$app/voice2text"
ln -sf "$app/voice2text" "$command"
cat >"$launcher" <<EOF
[Desktop Entry]
Type=Application
Name=voice2text
Comment=Dictate text into any window
Exec="$app/voice2text"
Icon=audio-input-microphone
Categories=Utility;AudioVideo;
StartupNotify=false
EOF
for model in *.gguf; do # a model copied here by hand saves the download
    if [ -f "$model" ] && [ ! -f "$data/models/$model" ]; then
        cp "$model" "$data/models/"
    fi
done

echo "== What this computer lacks (may ask for your password)"
"$app/voice2text" setup || echo "Not everything worked. The app shows what is missing and lets you try again."

echo "== Check"
"$app/voice2text" check || true
setsid --fork "$app/voice2text" >/dev/null 2>&1 </dev/null
echo
echo "voice2text is running. Press Super+F9, speak, and press Super+F9 again."
echo "To start it when you log in, turn that on in its settings."
