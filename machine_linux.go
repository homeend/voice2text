package main

import (
	"os"
	"strings"
)

// systemID is different on every computer and stays the same, or is "" if there is none.
func systemID() string {
	id, _ := os.ReadFile("/etc/machine-id")
	return strings.TrimSpace(string(id))
}
