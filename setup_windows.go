package main

import "embed"

// The engine, and the Visual C++ runtime that many computers lack.
//
//go:embed all:bundle/windows
var bundle embed.FS

const bundleDir = "bundle/windows"

// systemParts is empty: Windows has everything else.
func systemParts() []part { return nil }

func setupNote() string { return "" }
