#!/bin/bash
# Removes voice2text from this Ubuntu computer, with its settings, history and speech model.
#   bash remove.sh
# Ubuntu packages that the setup installed stay, because other programs may use them.
set -uo pipefail
PATH="/usr/bin:$PATH" # another gsettings, such as conda's, doesn't change GNOME's settings

if [ "$(id -u)" = 0 ]; then
    echo "Run this as yourself, without sudo. It asks for your password when it needs to." >&2
    exit 1
fi

share="${XDG_DATA_HOME:-$HOME/.local/share}"
mine=("$share/voice2text" "$share/applications/voice2text.desktop" "$HOME/.local/bin/voice2text"
    "${XDG_CONFIG_HOME:-$HOME/.config}/autostart/voice2text.desktop")
system=(/etc/udev/rules.d/60-voice2text.rules /etc/modules-load.d/voice2text.conf)

echo "This deletes voice2text with all its settings, history and the speech model:"
for path in "${mine[@]}" "${system[@]}"; do
    if [ -e "$path" ] || [ -L "$path" ]; then echo "  $path"; fi
done
read -r -p "Type yes to delete them: " answer
if [ "$answer" != yes ]; then
    echo "Nothing was deleted."
    exit 0
fi

# Quitting normally also takes the shortcuts out of Ubuntu's settings.
me="$(id -u)"
for pid in $(pgrep -u "$me" -x voice2text); do
    "/proc/$pid/exe" quit 2>/dev/null && break
done
for _ in $(seq 25); do
    pgrep -u "$me" -x voice2text >/dev/null || break
    sleep 0.2
done
pkill -u "$me" -x voice2text

# After a crash the shortcuts are still there.
keys=org.gnome.settings-daemon.plugins.media-keys
root=/org/gnome/settings-daemon/plugins/media-keys/custom-keybindings/voice2text
if list="$(gsettings get $keys custom-keybindings 2>/dev/null)" && [[ "$list" == *"$root-"* ]]; then
    kept="$(grep -o "'[^']*'" <<<"$list" | grep -v "$root-" | paste -sd, -)"
    gsettings set $keys custom-keybindings "[$kept]"
    for command in record stop cancel history; do
        gsettings reset-recursively "$keys.custom-keybinding:$root-$command/"
    done
fi

rm -rf "${mine[@]}"
if [ -e "${system[0]}" ] || [ -e "${system[1]}" ]; then
    sudo rm -f "${system[@]}"
fi

left=0
for path in "${mine[@]}" "${system[@]}"; do
    if [ -e "$path" ] || [ -L "$path" ]; then echo "Could not delete $path"; left=1; fi
done
[ $left = 0 ] && echo "voice2text is removed. Restart the computer to end the paste permission too."
echo "Delete the folder you unpacked it into yourself."
exit $left
