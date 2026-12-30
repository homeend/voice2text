package main

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"

	"golang.org/x/sys/unix"
)

//go:embed all:bundle/linux
var bundle embed.FS

const bundleDir = "bundle/linux"

var systemPackages = []string{
	"wl-clipboard", "xclip", "pulseaudio-utils", "libnotify-bin", "xdg-utils", "libvulkan1", "mesa-vulkan-drivers",
	"python3-gi", "gir1.2-gtk-3.0", "gir1.2-webkit2-4.1",
}

const (
	pasteRule   = "/etc/udev/rules.d/60-voice2text.rules"
	pasteModule = "/etc/modules-load.d/voice2text.conf"
)

// allowPasting lets whoever is logged in at this computer create a virtual keyboard.
const allowPasting = `
echo 'KERNEL=="uinput", SUBSYSTEM=="misc", TAG+="uaccess", OPTIONS+="static_node=uinput"' > ` + pasteRule + `
echo uinput > ` + pasteModule + `
modprobe uinput || true
udevadm control --reload || true
udevadm trigger --name-match=uinput --settle || true
`

func systemParts() []part {
	return []part{{
		name: "Ubuntu packages and paste permission",
		hint: "Asks for your password. The permission lets programs you run press keys for you.",
		missing: func() bool {
			return len(missingPackages()) > 0 || !pastingAllowed()
		},
		install: func(context.Context, func(int64)) error {
			missing := missingPackages()
			if len(missing) > 0 && !hasCommand("apt-get") {
				return errors.New("install the programs " + strings.Join(missing, ", ") + " with your system's package manager")
			}
			return runAsRoot(systemScript(missing))
		},
	}}
}

// installPackages installs $packages. When apt can't, for example because the computer has
// updated libraries but no longer gets updates, it takes what is left from Ubuntu's own server.
// That server is only used here and is not added to the computer's package sources.
const installPackages = `
export DEBIAN_FRONTEND=noninteractive
other=
install() { apt-get install -y --no-install-recommends --no-remove -o DPkg::Lock::Timeout=300 $other "$@"; }
install_each() {
	failed=
	for package in "$@"; do install "$package" || failed="$failed $package"; done
}

apt-get update -qq || echo 'Could not refresh the package list, trying anyway'
if install $packages; then exit 0; fi
echo 'That did not work, trying the packages one by one'
install_each $packages

codename=$(. /etc/os-release && echo "$UBUNTU_CODENAME")
keys=/usr/share/keyrings/ubuntu-archive-keyring.gpg
if [ -n "$failed" ] && [ -n "$codename" ] && [ -e $keys ]; then
	echo "Trying Ubuntu's own server for:$failed"
	temp=$(mktemp -d /tmp/voice2text.XXXXXX)
	trap 'rm -rf "$temp"' EXIT
	chmod 755 "$temp" # apt downloads as another user
	mkdir -p "$temp/lists/partial"
	for suite in $codename $codename-updates $codename-security; do
		echo "deb [signed-by=$keys] http://archive.ubuntu.com/ubuntu $suite main universe"
	done > "$temp/ubuntu.list"
	other="-o Dir::Etc::sourcelist=$temp/ubuntu.list -o Dir::Etc::sourceparts=/dev/null -o Dir::State::lists=$temp/lists
		-o Dir::Cache::pkgcache= -o Dir::Cache::srcpkgcache= -o APT::Get::Always-Include-Phased-Updates=true"
	if apt-get update -qq -o APT::Update::Error-Mode=any $other; then install_each $failed; fi
fi
if [ -n "$failed" ]; then
	echo "Ubuntu could not install:$failed"
	exit 1
fi
`

// systemScript allows pasting first, so that it works even if a package can't be installed.
func systemScript(packages []string) string {
	script := "set -e\n" + allowPasting
	if len(packages) > 0 {
		script += "packages='" + strings.Join(packages, " ") + "'\n" + installPackages
	}
	return script
}

func hasCommand(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// missingPackages lists Ubuntu packages, or the commands that matter most on other systems.
func missingPackages() (missing []string) {
	if !hasCommand("dpkg-query") || !hasCommand("apt-get") {
		for _, name := range []string{"parec", "xclip"} {
			if !hasCommand(name) {
				missing = append(missing, name)
			}
		}
		return missing
	}
	// It fails when a package is unknown, but still lists the others.
	out, _ := exec.Command("dpkg-query", append([]string{"-W", "-f", "${Package} ${db:Status-Status}\n"}, systemPackages...)...).Output()
	installed := map[string]bool{}
	for line := range strings.Lines(string(out)) {
		if name, status, _ := strings.Cut(strings.TrimSpace(line), " "); status == "installed" {
			installed[name] = true
		}
	}
	for _, name := range systemPackages {
		if !installed[name] {
			missing = append(missing, name)
		}
	}
	return missing
}

func canPressKeys() bool { return unix.Access("/dev/uinput", unix.W_OK) == nil }

// pastingAllowed is also true when the permission only starts working after a restart.
func pastingAllowed() bool {
	_, err := os.Stat(pasteRule)
	return err == nil || canPressKeys()
}

// setupNote is something the user still has to do after the setup.
func setupNote() string {
	if pastingAllowed() && !canPressKeys() {
		return "Restart the computer once, so that voice2text is allowed to paste for you."
	}
	return ""
}

// runAsRoot asks for the password in the terminal, or in a window if there is none.
func runAsRoot(script string) error {
	command := []string{"pkexec"}
	inTerminal := isTerminal(os.Stdin)
	switch {
	case os.Geteuid() == 0:
		command = nil
	case inTerminal, exec.Command("sudo", "-n", "true").Run() == nil:
		command = []string{"sudo"}
	case !hasCommand("pkexec"):
		return errors.New(`open a terminal and run "voice2text setup" there`)
	}
	command = append(command, "/bin/sh", "-c", script)
	cmd := exec.Command(command[0], command[1:]...)
	var out bytes.Buffer
	if inTerminal {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	} else {
		cmd.Stdout, cmd.Stderr = &out, &out
	}
	err := cmd.Run()
	if !inTerminal { // otherwise the user has seen it
		log.Printf("system setup: %s", strings.TrimSpace(out.String()))
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && command[0] == "pkexec" && (exit.ExitCode() == 126 || exit.ExitCode() == 127) {
		return errors.New("the password was not given")
	}
	if err != nil {
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		return fmt.Errorf("%w %s", err, lines[len(lines)-1])
	}
	return nil
}

func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
}
