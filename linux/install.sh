#!/bin/bash
# Installs voice2text for the current user on Ubuntu. Run it again to update.
#   bash install.sh              install and start
#   bash install.sh --uninstall  remove the program, but keep settings, history and models
set -euo pipefail
cd "$(dirname "$(readlink -f "$0")")"

data="${XDG_DATA_HOME:-$HOME/.local/share}/voice2text"
app="$data/app"
models="$data/models"
launcher="${XDG_DATA_HOME:-$HOME/.local/share}/applications/voice2text.desktop"
command="$HOME/.local/bin/voice2text"
rule=/etc/udev/rules.d/60-voice2text.rules
module=/etc/modules-load.d/voice2text.conf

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
    rm -rf "$app"
    rm -f "$launcher" "$command" "$HOME/.config/autostart/voice2text.desktop"
    sudo rm -f "$rule" "$module"
    echo "Removed. Settings, history and models are still in $data"
    exit 0
fi

if [ "$(uname -m)" != x86_64 ]; then
    echo "This package is for x86_64 computers, not $(uname -m)." >&2
    exit 1
fi

echo "== System packages (needs your password)"
sudo apt-get update -qq || echo "Could not refresh the package list, trying anyway"
sudo apt-get install -y --no-install-recommends \
    wl-clipboard xclip pulseaudio-utils libnotify-bin curl xdg-utils \
    libvulkan1 mesa-vulkan-drivers python3-gi gir1.2-gtk-3.0 gir1.2-webkit2-4.1

echo "== Permission to paste for you"
# Lets whoever is logged in at this computer create a virtual keyboard.
echo 'KERNEL=="uinput", SUBSYSTEM=="misc", TAG+="uaccess", OPTIONS+="static_node=uinput"' | sudo tee "$rule" >/dev/null
echo uinput | sudo tee "$module" >/dev/null
sudo modprobe uinput || true
sudo udevadm control --reload || true
sudo udevadm trigger --name-match=uinput --settle || true

echo "== Program"
stop_app
mkdir -p "$app" "$models" "$(dirname "$launcher")" "$(dirname "$command")"
rm -rf "$app/engine"
mkdir "$app/engine"
unpacked="$(mktemp -d)"
trap 'rm -rf "$unpacked"' EXIT
tar -xzf engine.tar.gz -C "$unpacked"
# -a keeps the links between library versions.
find "$unpacked" \( -name '*.so' -o -name '*.so.*' -o -type d -name licenses \) -prune -exec cp -a -t "$app/engine" {} +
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

echo "== Speech models"
get_model() { # file, address, checksum
    local target="$models/$1" found
    [ -f "$target" ] && return
    for found in "./$1" "$HOME/.t3/userdata/speech/models/$1"; do
        if [ -f "$found" ] && echo "$3  $found" | sha256sum --check --status; then
            echo "Using $found"
            ln "$found" "$target" 2>/dev/null || cp "$found" "$target"
            return
        fi
    done
    echo "Downloading $1"
    curl --fail --location --retry 3 --continue-at - --output "$target.part" "https://huggingface.co/handy-computer/$2/$1"
    if ! echo "$3  $target.part" | sha256sum --check --status; then
        rm -f "$target.part"
        echo "The download of $1 was damaged. Run this again." >&2
        exit 1
    fi
    mv "$target.part" "$target"
}
get_model silero-vad-v6.2-F32.gguf \
    silero-vad-v6.2-gguf/resolve/97bbd75179f535e4708bccdf61e9278b8b60dfc7 \
    0d871a800c420fdd5d1b17a3aea4296d1c39608f0ff4a9295eb76457eb1c88e6
get_model cohere-transcribe-2.0-Q8_0.gguf \
    cohere-transcribe-2.0-gguf/resolve/c5ee570b152bafdede71a08da15a10526d889209 \
    5541edf296d1c2eac72aa299d653ad750dc1161c8986e1a3df560c3f1507d9ca

echo "== Check"
"$app/voice2text" check || true
setsid --fork "$app/voice2text" >/dev/null 2>&1 </dev/null
echo
echo "voice2text is running. Press Super+F9, speak, and press Super+F9 again."
if [ ! -w /dev/uinput ]; then
    echo "Restart the computer once, so that it is allowed to paste for you."
fi
echo "To start it when you log in: cp '$launcher' ~/.config/autostart/"
