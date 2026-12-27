package main

import _ "embed"

// Application icon (256x256, Pearl/teal geometric DDUP emblem), embedded for
// non-macOS window icons and metadata.
//
//go:embed assets/icon.png
var iconPNG []byte

// Menu bar template icon (36x36 monochrome black+alpha) for macOS, which
// tints it to match the menu bar.
//
//go:embed assets/trayTemplate.png
var trayPNG []byte
