package tray

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"strings"
)

// RenderICNS 将源 PNG 图标渲染为 macOS 规范的 PNG-in-ICNS 字节流。
// 按 macOS IconServices 规范跳过 icp4/icp5（16/32px），由 ic11/ic12 缩放呈现以避免小图标花屏。
func RenderICNS(src []byte) ([]byte, error) {
	img, err := png.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, err
	}
	entries := []struct {
		kind string
		size int
	}{
		{"ic11", 32},
		{"ic12", 64},
		{"ic07", 128},
		{"ic13", 256},
		{"ic08", 256},
		{"ic14", 512},
		{"ic09", 512},
		{"ic10", 1024},
	}
	var body bytes.Buffer
	for _, e := range entries {
		var p bytes.Buffer
		if err := png.Encode(&p, resizeIcon(img, e.size)); err != nil {
			return nil, err
		}
		body.WriteString(e.kind)
		_ = binary.Write(&body, binary.BigEndian, uint32(p.Len()+8))
		body.Write(p.Bytes())
	}
	var out bytes.Buffer
	out.WriteString("icns")
	_ = binary.Write(&out, binary.BigEndian, uint32(body.Len()+8))
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

// RenderTrayPNG 将源 PNG 缩放至 32x32，并在右上角叠加对应运行状态圆点。
func RenderTrayPNG(src []byte, state string) ([]byte, error) {
	img, err := png.Decode(bytes.NewReader(src))
	if err != nil {
		return nil, err
	}
	dst := resizeIcon(img, 32)
	badge := color.NRGBA{34, 197, 94, 255} // online
	switch state {
	case "busy":
		badge = color.NRGBA{37, 99, 235, 255}
	case "paused":
		badge = color.NRGBA{234, 179, 8, 255}
	case "unreachable":
		badge = color.NRGBA{239, 68, 68, 255}
	}
	// 先绘白色细描边，确保状态圆点在深浅菜单栏/托盘背景下都清晰可见。
	drawDot(dst, 26, 6, 5, color.NRGBA{255, 255, 255, 235})
	drawDot(dst, 26, 6, 4, badge)
	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func drawDot(dst *image.NRGBA, cx, cy, r int, c color.NRGBA) {
	b := dst.Bounds()
	for y := cy - r; y <= cy+r; y++ {
		for x := cx - r; x <= cx+r; x++ {
			if (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r && image.Pt(x, y).In(b) {
				dst.SetNRGBA(x, y, c)
			}
		}
	}
}

// resizeIcon 将图像缩放为 size×size 正方形（缩小时区域平均，放大时双线性插值）。
func resizeIcon(img image.Image, size int) *image.NRGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	if w == 0 || h == 0 || size <= 0 {
		return dst
	}
	sx, sy := float64(w)/float64(size), float64(h)/float64(size)
	at := func(x, y int) (float64, float64, float64, float64) {
		cx := min(max(x, 0), w-1)
		cy := min(max(y, 0), h-1)
		c := color.NRGBAModel.Convert(img.At(b.Min.X+cx, b.Min.Y+cy)).(color.NRGBA)
		a := float64(c.A)
		// 预乘 alpha 避免透明边缘发黑。
		return float64(c.R) * a, float64(c.G) * a, float64(c.B) * a, a
	}
	for y := range size {
		for x := range size {
			var r, g, bl, a, n float64
			if sx >= 1 && sy >= 1 {
				x0, x1 := int(float64(x)*sx), max(int(float64(x+1)*sx), int(float64(x)*sx)+1)
				y0, y1 := int(float64(y)*sy), max(int(float64(y+1)*sy), int(float64(y)*sy)+1)
				for yy := y0; yy < y1; yy++ {
					for xx := x0; xx < x1; xx++ {
						cr, cg, cb, ca := at(xx, yy)
						r, g, bl, a, n = r+cr, g+cg, bl+cb, a+ca, n+1
					}
				}
			} else {
				fx, fy := (float64(x)+0.5)*sx-0.5, (float64(y)+0.5)*sy-0.5
				x0, y0 := int(fx), int(fy)
				dx, dy := fx-float64(x0), fy-float64(y0)
				for _, s := range [4]struct {
					x, y int
					wt   float64
				}{
					{x0, y0, (1 - dx) * (1 - dy)},
					{x0 + 1, y0, dx * (1 - dy)},
					{x0, y0 + 1, (1 - dx) * dy},
					{x0 + 1, y0 + 1, dx * dy},
				} {
					cr, cg, cb, ca := at(s.x, s.y)
					r, g, bl, a, n = r+cr*s.wt, g+cg*s.wt, bl+cb*s.wt, a+ca*s.wt, n+s.wt
				}
			}
			if a == 0 || n == 0 {
				continue
			}
			dst.SetNRGBA(x, y, color.NRGBA{
				R: uint8(min(max(r/a+0.5, 0), 255)),
				G: uint8(min(max(g/a+0.5, 0), 255)),
				B: uint8(min(max(bl/a+0.5, 0), 255)),
				A: uint8(min(max(a/n+0.5, 0), 255)),
			})
		}
	}
	return dst
}

// patchInfoPlistIcon 仅在 Info.plist 缺少 CFBundleIconFile 时向最后一个 </dict> 前插入图标键，完整保留既有键。
func patchInfoPlistIcon(raw []byte, iconFile string) ([]byte, bool) {
	text := string(raw)
	if strings.Contains(text, "<key>CFBundleIconFile</key>") {
		return raw, false
	}
	idx := strings.LastIndex(text, "</dict>")
	if idx < 0 {
		return raw, false
	}
	insertion := "\t<key>CFBundleIconFile</key>\n\t<string>" + iconFile + "</string>\n"
	updated := text[:idx] + insertion + text[idx:]
	return []byte(updated), true
}
