package tray

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"slices"
	"strings"
	"testing"

	"dist-agent/assets"
)

func TestRenderICNSFromLogoPNG(t *testing.T) {
	icns, err := RenderICNS(assets.LogoPNG)
	if err != nil {
		t.Fatalf("RenderICNS failed: %v", err)
	}
	if len(icns) < 8 || string(icns[:4]) != "icns" {
		t.Fatalf("invalid icns header: %q", icns[:min(4, len(icns))])
	}
	total := int(binary.BigEndian.Uint32(icns[4:8]))
	if total != len(icns) {
		t.Fatalf("icns length mismatch: header=%d actual=%d", total, len(icns))
	}
	var kinds []string
	for off := 8; off < len(icns); {
		if off+8 > len(icns) {
			t.Fatalf("truncated chunk header at %d", off)
		}
		kind := string(icns[off : off+4])
		size := int(binary.BigEndian.Uint32(icns[off+4 : off+8]))
		if size < 8 || off+size > len(icns) {
			t.Fatalf("invalid chunk %s size=%d at %d", kind, size, off)
		}
		if kind == "icp4" || kind == "icp5" {
			t.Fatalf("must skip legacy icon chunk %s to prevent macOS IconServices corruption", kind)
		}
		if _, err := png.Decode(bytes.NewReader(icns[off+8 : off+size])); err != nil {
			t.Fatalf("chunk %s PNG decode failed: %v", kind, err)
		}
		kinds = append(kinds, kind)
		off += size
	}
	for _, want := range []string{"ic11", "ic12", "ic07", "ic13", "ic08", "ic14", "ic09", "ic10"} {
		if !slices.Contains(kinds, want) {
			t.Fatalf("missing expected icns chunk %s (got %v)", want, kinds)
		}
	}
}

func TestRenderTrayPNG(t *testing.T) {
	for _, state := range []string{"online", "busy", "paused", "unreachable"} {
		data, err := RenderTrayPNG(assets.LogoPNG, state)
		if err != nil {
			t.Fatalf("RenderTrayPNG(%s) failed: %v", state, err)
		}
		img, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("RenderTrayPNG(%s) decode failed: %v", state, err)
		}
		if img.Bounds().Dx() != 32 || img.Bounds().Dy() != 32 {
			t.Fatalf("RenderTrayPNG(%s) expected 32x32, got %v", state, img.Bounds())
		}
	}
}

func TestPatchInfoPlistIcon(t *testing.T) {
	orig := `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0">
<dict>
	<key>CFBundleIdentifier</key>
	<string>com.dist-agent.worker</string>
	<key>LSUIElement</key>
	<true/>
	<key>NSLocalNetworkUsageDescription</key>
	<string>LAN access</string>
</dict>
</plist>
`
	patched, changed := patchInfoPlistIcon([]byte(orig), "AppIcon.icns")
	if !changed {
		t.Fatalf("expected plist to be patched")
	}
	text := string(patched)
	for _, want := range []string{
		"<key>CFBundleIdentifier</key>",
		"<key>LSUIElement</key>",
		"<key>NSLocalNetworkUsageDescription</key>",
		"<key>CFBundleIconFile</key>\n\t<string>AppIcon.icns</string>",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("patched plist missing %q:\n%s", want, text)
		}
	}
	if _, changedAgain := patchInfoPlistIcon(patched, "AppIcon.icns"); changedAgain {
		t.Fatalf("expected idempotent patch when CFBundleIconFile already exists")
	}
}
