package main

import (
	"bytes"
	"encoding/json"
	"image/color"
	"image/png"
	"io/fs"
	"os"
	"strings"
	"testing"
)

func TestEmbeddedIconAndTrayPNG(t *testing.T) {
	icon, err := png.Decode(bytes.NewReader(iconPNG))
	if err != nil {
		t.Fatalf("decode icon.png: %v", err)
	}
	if b := icon.Bounds(); b.Dx() != 256 || b.Dy() != 256 {
		t.Fatalf("icon bounds = %dx%d, want 256x256", b.Dx(), b.Dy())
	}
	var iconOpaque, iconTransparent, teal, pearl int
	for y := 0; y < 256; y++ {
		for x := 0; x < 256; x++ {
			c := color.NRGBAModel.Convert(icon.At(x, y)).(color.NRGBA)
			switch {
			case c.A == 0:
				iconTransparent++
			case c.A == 255:
				iconOpaque++
			}
			if c.A > 200 && int(c.G) > int(c.R)+20 && int(c.B) > int(c.R)+20 {
				teal++
			}
			if c.A > 200 && c.R > 200 && c.G > 200 && c.B > 180 {
				pearl++
			}
		}
	}
	corner := color.NRGBAModel.Convert(icon.At(0, 0)).(color.NRGBA)
	if corner.A != 0 {
		t.Fatalf("icon corner alpha = %d, want transparent rounded corner", corner.A)
	}
	center := color.NRGBAModel.Convert(icon.At(128, 128)).(color.NRGBA)
	if center.A != 255 {
		t.Fatalf("icon center alpha = %d, want opaque", center.A)
	}
	if iconOpaque < 256*256*3/4 || iconTransparent == 0 {
		t.Fatalf("icon coverage: opaque=%d transparent=%d", iconOpaque, iconTransparent)
	}
	if teal < 256*256/4 || pearl < 256*256/20 {
		t.Fatalf("icon palette: teal=%d pearl=%d", teal, pearl)
	}

	tray, err := png.Decode(bytes.NewReader(trayPNG))
	if err != nil {
		t.Fatalf("decode trayTemplate.png: %v", err)
	}
	if b := tray.Bounds(); b.Dx() != 36 || b.Dy() != 36 {
		t.Fatalf("tray bounds = %dx%d, want 36x36", b.Dx(), b.Dy())
	}
	trayCorner := color.NRGBAModel.Convert(tray.At(0, 0)).(color.NRGBA)
	if trayCorner.A != 0 {
		t.Fatalf("tray corner alpha = %d, want transparent", trayCorner.A)
	}
	var trayInk, traySolid int
	for y := 0; y < 36; y++ {
		for x := 0; x < 36; x++ {
			c := color.NRGBAModel.Convert(tray.At(x, y)).(color.NRGBA)
			if c.A == 0 {
				continue
			}
			trayInk++
			if c.A == 255 {
				traySolid++
			}
			if c.R != 0 || c.G != 0 || c.B != 0 {
				t.Fatalf("tray pixel (%d,%d) is not monochrome black: %+v", x, y, c)
			}
		}
	}
	if trayInk < 40 || traySolid < 20 {
		t.Fatalf("tray template ink coverage: ink=%d solid=%d", trayInk, traySolid)
	}
}

func TestMygoManifest(t *testing.T) {
	data, err := os.ReadFile("mygo.json")
	if err != nil {
		t.Fatalf("ReadFile(mygo.json): %v", err)
	}
	var manifest struct {
		Name       string `json:"name"`
		Slug       string `json:"slug"`
		Identifier string `json:"identifier"`
		Version    string `json:"version"`
		Icon       string `json:"icon"`
		Main       string `json:"main"`
		Out        string `json:"out"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		t.Fatalf("parse mygo.json: %v", err)
	}
	if manifest.Name != "DDUP" || manifest.Slug != "ddup" || manifest.Identifier != "dev.ddup.app" ||
		manifest.Version != "0.2.0" || manifest.Icon != "assets/icon.png" ||
		manifest.Main != "." || manifest.Out != "build" {
		t.Fatalf("manifest = %+v", manifest)
	}
	if _, err := os.Stat(manifest.Icon); err != nil {
		t.Fatalf("manifest icon %q: %v", manifest.Icon, err)
	}
}

func TestEmbeddedFrontendPlaceholder(t *testing.T) {
	sub, err := fs.Sub(frontend, "dist")
	if err != nil {
		t.Fatalf("fs.Sub: %v", err)
	}
	index, err := fs.ReadFile(sub, "index.html")
	if err != nil {
		t.Fatalf("read embedded index.html: %v", err)
	}
	if len(index) == 0 || !strings.Contains(string(index), "DDUP") {
		t.Fatalf("embedded index.html = %q", index)
	}
	if _, err := fs.Stat(frontend, "dist/index.html"); err != nil {
		t.Fatalf("frontend embed missing dist/index.html: %v", err)
	}
}
