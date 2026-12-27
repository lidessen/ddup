package main

import "embed"

// frontend holds the built web UI. Slice 1 ships a minimal placeholder
// dist/index.html; Slice 2 replaces dist/ with the Vite build.
//
//go:embed dist/index.html all:dist
var frontend embed.FS
