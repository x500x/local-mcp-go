package skydive

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"strings"

	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// ScaleRGBAInto fast-scales src into dstRect of dst using 2x2 sub-pixel sampling for downscales.
func ScaleRGBAInto(dst *image.RGBA, dstRect image.Rectangle, src *image.RGBA) {
	if dst == nil || src == nil {
		return
	}
	dstRect = dstRect.Intersect(dst.Bounds())
	dw, dh := dstRect.Dx(), dstRect.Dy()
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if dw <= 0 || dh <= 0 || sw <= 0 || sh <= 0 {
		return
	}
	if dw == sw && dh == sh {
		for y := 0; y < dh; y++ {
			sOff := (sb.Min.Y+y-src.Rect.Min.Y)*src.Stride + (sb.Min.X-src.Rect.Min.X)*4
			dOff := (dstRect.Min.Y+y-dst.Rect.Min.Y)*dst.Stride + (dstRect.Min.X-dst.Rect.Min.X)*4
			copy(dst.Pix[dOff:dOff+dw*4], src.Pix[sOff:sOff+dw*4])
		}
		return
	}
	for dy := 0; dy < dh; dy++ {
		sy0 := sb.Min.Y + (dy*2*sh)/(dh*2)
		sy1 := sb.Min.Y + ((dy*2+1)*sh)/(dh*2)
		if sy0 >= sb.Max.Y {
			sy0 = sb.Max.Y - 1
		}
		if sy1 >= sb.Max.Y {
			sy1 = sb.Max.Y - 1
		}
		sRow0 := (sy0 - src.Rect.Min.Y) * src.Stride
		sRow1 := (sy1 - src.Rect.Min.Y) * src.Stride
		dRow := (dstRect.Min.Y+dy-dst.Rect.Min.Y)*dst.Stride + (dstRect.Min.X-dst.Rect.Min.X)*4
		for dx := 0; dx < dw; dx++ {
			sx0 := sb.Min.X + (dx*2*sw)/(dw*2)
			sx1 := sb.Min.X + ((dx*2+1)*sw)/(dw*2)
			if sx0 >= sb.Max.X {
				sx0 = sb.Max.X - 1
			}
			if sx1 >= sb.Max.X {
				sx1 = sb.Max.X - 1
			}
			i00 := sRow0 + (sx0-src.Rect.Min.X)*4
			i10 := sRow0 + (sx1-src.Rect.Min.X)*4
			i01 := sRow1 + (sx0-src.Rect.Min.X)*4
			i11 := sRow1 + (sx1-src.Rect.Min.X)*4
			di := dRow + dx*4
			dst.Pix[di+0] = uint8((uint32(src.Pix[i00+0]) + uint32(src.Pix[i10+0]) + uint32(src.Pix[i01+0]) + uint32(src.Pix[i11+0]) + 2) >> 2)
			dst.Pix[di+1] = uint8((uint32(src.Pix[i00+1]) + uint32(src.Pix[i10+1]) + uint32(src.Pix[i01+1]) + uint32(src.Pix[i11+1]) + 2) >> 2)
			dst.Pix[di+2] = uint8((uint32(src.Pix[i00+2]) + uint32(src.Pix[i10+2]) + uint32(src.Pix[i01+2]) + uint32(src.Pix[i11+2]) + 2) >> 2)
			dst.Pix[di+3] = 255
		}
	}
}

// ImageToRGBA converts any image.Image to *image.RGBA without copying if already *image.RGBA.
func ImageToRGBA(img image.Image) *image.RGBA {
	if img == nil {
		return nil
	}
	if rgba, ok := img.(*image.RGBA); ok {
		return rgba
	}
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			out.Set(x, y, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return out
}

// ComposeFrameRGBA builds the complete Skydive picture (display area + active Canvas shapes + optional 128px multi-display strip).
func ComposeFrameRGBA(activeImg *image.RGBA, activeDisplay Display, f Frame, beside []Thumb, thumbImgs map[uint32]*image.RGBA, shapes []Shape) *image.RGBA {
	if f.W <= 0 || f.H <= 0 {
		return nil
	}
	out := image.NewRGBA(image.Rect(0, 0, f.W, f.H))
	wide := f.wide()
	if activeImg != nil && wide > 0 {
		ScaleRGBAInto(out, image.Rect(0, 0, wide, f.H), activeImg)
	}
	if len(shapes) > 0 && wide > 0 && activeDisplay.W > 0 && activeDisplay.H > 0 {
		DrawCanvasShapes(out, image.Rect(0, 0, wide, f.H), activeDisplay.Rect, shapes)
	}
	if f.Side > 0 {
		fillSolidRect(out, image.Rect(wide, 0, f.W, f.H), color.NRGBA{0, 0, 0, 255})
		for _, t := range beside {
			tr := image.Rect(t.X, t.Y, t.X+t.W, t.Y+t.H)
			var src *image.RGBA
			if t.On {
				src = activeImg
			} else if thumbImgs != nil {
				src = thumbImgs[t.ID]
			}
			if src != nil {
				ScaleRGBAInto(out, tr, src)
			} else {
				fillSolidRect(out, tr, color.NRGBA{90, 90, 94, 255})
			}
			if t.On {
				// 2px red border around the currently shown display thumbnail
				red := color.NRGBA{255, 59, 48, 255}
				drawRectBorder(out, tr.Inset(-2), 2, red)
			}
		}
	}
	return out
}

// EncodeFrameJPEG encodes an RGBA frame to JPEG at quality 82.
func EncodeFrameJPEG(img *image.RGBA) ([]byte, error) {
	var buf bytes.Buffer
	buf.Grow(96 * 1024)
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 82}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func fillSolidRect(dst *image.RGBA, r image.Rectangle, c color.NRGBA) {
	r = r.Intersect(dst.Bounds())
	if r.Empty() {
		return
	}
	for y := r.Min.Y; y < r.Max.Y; y++ {
		row := (y - dst.Rect.Min.Y) * dst.Stride
		for x := r.Min.X; x < r.Max.X; x++ {
			blendPixel(dst, row+(x-dst.Rect.Min.X)*4, c)
		}
	}
}

func drawRectBorder(dst *image.RGBA, r image.Rectangle, thickness int, c color.NRGBA) {
	if thickness <= 0 {
		return
	}
	fillSolidRect(dst, image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+thickness), c)
	fillSolidRect(dst, image.Rect(r.Min.X, r.Max.Y-thickness, r.Max.X, r.Max.Y), c)
	fillSolidRect(dst, image.Rect(r.Min.X, r.Min.Y+thickness, r.Min.X+thickness, r.Max.Y-thickness), c)
	fillSolidRect(dst, image.Rect(r.Max.X-thickness, r.Min.Y+thickness, r.Max.X, r.Max.Y-thickness), c)
}

func rgbaColour(c [4]float64) color.NRGBA {
	clamp := func(v float64) uint8 {
		if v <= 0 {
			return 0
		}
		if v >= 1 {
			return 255
		}
		return uint8(math.Round(v * 255))
	}
	return color.NRGBA{R: clamp(c[0]), G: clamp(c[1]), B: clamp(c[2]), A: clamp(c[3])}
}

func blendPixel(dst *image.RGBA, idx int, src color.NRGBA) {
	if src.A == 0 || idx < 0 || idx+3 >= len(dst.Pix) {
		return
	}
	if src.A == 255 {
		dst.Pix[idx+0] = src.R
		dst.Pix[idx+1] = src.G
		dst.Pix[idx+2] = src.B
		dst.Pix[idx+3] = 255
		return
	}
	sa := uint32(src.A)
	da := uint32(dst.Pix[idx+3])
	inv := 255 - sa
	outA := sa + (da*inv+127)/255
	if outA == 0 {
		return
	}
	// dst is premultiplied RGBA
	sr := (uint32(src.R)*sa + 127) / 255
	sg := (uint32(src.G)*sa + 127) / 255
	sb := (uint32(src.B)*sa + 127) / 255
	dst.Pix[idx+0] = uint8(min(uint32(255), sr+(uint32(dst.Pix[idx+0])*inv+127)/255))
	dst.Pix[idx+1] = uint8(min(uint32(255), sg+(uint32(dst.Pix[idx+1])*inv+127)/255))
	dst.Pix[idx+2] = uint8(min(uint32(255), sb+(uint32(dst.Pix[idx+2])*inv+127)/255))
	dst.Pix[idx+3] = uint8(min(uint32(255), outA))
}

// DrawCanvasShapes renders Skydive Shape annotations (stored in display-local coordinates 0..display.W, 0..display.H)
// onto targetRect of dst. Works both for scaled capture frames and 1:1 transparent desktop overlays.
func DrawCanvasShapes(dst *image.RGBA, targetRect image.Rectangle, display Rect, shapes []Shape) {
	if dst == nil || display.W <= 0 || display.H <= 0 || len(shapes) == 0 {
		return
	}
	targetRect = targetRect.Intersect(dst.Bounds())
	if targetRect.Empty() {
		return
	}
	kx := float64(targetRect.Dx()) / display.W
	ky := float64(targetRect.Dy()) / display.H
	mapPt := func(p [2]float64) (float64, float64) {
		return float64(targetRect.Min.X) + p[0]*kx, float64(targetRect.Min.Y) + p[1]*ky
	}

	for _, s := range shapes {
		strokeCol := rgbaColour(s.Stroke)
		fillCol := rgbaColour(s.Fill)
		lw := math.Max(1.0, s.Width*kx)

		switch s.Kind {
		case "line", "polyline", "stroke":
			if len(s.Points) == 1 {
				x, y := mapPt(s.Points[0])
				drawDisc(dst, targetRect, x, y, lw/2, strokeCol)
			}
			for i := 1; i < len(s.Points); i++ {
				x0, y0 := mapPt(s.Points[i-1])
				x1, y1 := mapPt(s.Points[i])
				drawThickSegment(dst, targetRect, x0, y0, x1, y1, lw, strokeCol)
			}

		case "rect", "platter":
			if len(s.Points) < 2 {
				continue
			}
			x0, y0 := mapPt(s.Points[0])
			x1, y1 := mapPt(s.Points[1])
			if x0 > x1 {
				x0, x1 = x1, x0
			}
			if y0 > y1 {
				y0, y1 = y1, y0
			}
			rad := math.Max(0, s.Radius*kx)
			drawRoundedRect(dst, targetRect, x0, y0, x1, y1, rad, lw, fillCol, strokeCol)
			if txt := strings.TrimSpace(s.Text); txt != "" {
				fontPx := 16.0 * ky
				if s.Size > 0 {
					fontPx = s.Size * ky
				}
				fontPx = math.Max(14, math.Min(fontPx, 36))
				if s.Kind == "platter" {
					txtCol := color.NRGBA{255, 255, 255, 255}
					if fillCol.A > 180 && (int(fillCol.R)*299+int(fillCol.G)*587+int(fillCol.B)*114)/1000 > 170 {
						txtCol = color.NRGBA{20, 22, 26, 255}
					}
					drawLabelText(dst, targetRect, x0+12, y0+8, fontPx, txt, true, txtCol, strokeCol)
				} else {
					estH := fontPx + 14
					lx := x0 + 10
					ly := y0 - estH - 4
					if ly < float64(targetRect.Min.Y)+10 {
						ly = y0 + math.Max(8, lw+6)
					}
					drawLabelText(dst, targetRect, lx, ly, fontPx, txt, false, color.NRGBA{255, 255, 255, 255}, strokeCol)
				}
			}

		case "circle", "arc":
			if len(s.Points) == 0 || s.Radius <= 0 {
				continue
			}
			cx, cy := mapPt(s.Points[0])
			r := s.Radius * kx
			startDeg, endDeg := 0.0, 360.0
			if s.Kind == "arc" {
				startDeg, endDeg = s.Start, s.End
			}
			drawCircleOrArc(dst, targetRect, cx, cy, r, startDeg, endDeg, lw, fillCol, strokeCol)
			if txt := strings.TrimSpace(s.Text); txt != "" {
				fontPx := 16.0 * ky
				if s.Size > 0 {
					fontPx = s.Size * ky
				}
				fontPx = math.Max(14, math.Min(fontPx, 36))
				lx := cx - r
				ly := cy - r - fontPx - 16
				if ly < float64(targetRect.Min.Y)+10 {
					ly = cy + r + 10
				}
				drawLabelText(dst, targetRect, lx, ly, fontPx, txt, false, color.NRGBA{255, 255, 255, 255}, strokeCol)
			}

		case "text":
			if len(s.Points) == 0 || s.Text == "" {
				continue
			}
			tx, ty := mapPt(s.Points[0])
			fontPx := math.Max(13, s.Size*ky)
			drawLabelText(dst, targetRect, tx, ty, fontPx, s.Text, s.Bare, strokeCol, strokeCol)
		}
	}
}

func drawDisc(dst *image.RGBA, clip image.Rectangle, cx, cy, r float64, col color.NRGBA) {
	if col.A == 0 || r <= 0 {
		return
	}
	minX := max(clip.Min.X, int(math.Floor(cx-r-1)))
	maxX := min(clip.Max.X-1, int(math.Ceil(cx+r+1)))
	minY := max(clip.Min.Y, int(math.Floor(cy-r-1)))
	maxY := min(clip.Max.Y-1, int(math.Ceil(cy+r+1)))
	for y := minY; y <= maxY; y++ {
		dy := float64(y) + 0.5 - cy
		row := (y - dst.Rect.Min.Y) * dst.Stride
		for x := minX; x <= maxX; x++ {
			dx := float64(x) + 0.5 - cx
			d := math.Hypot(dx, dy)
			cov := clamp01(r + 0.5 - d)
			if cov > 0 {
				c := col
				c.A = uint8(math.Round(float64(col.A) * cov))
				blendPixel(dst, row+(x-dst.Rect.Min.X)*4, c)
			}
		}
	}
}

func drawThickSegment(dst *image.RGBA, clip image.Rectangle, x0, y0, x1, y1, width float64, col color.NRGBA) {
	if col.A == 0 || width <= 0 {
		return
	}
	r := width / 2
	minX := max(clip.Min.X, int(math.Floor(min(x0, x1)-r-1)))
	maxX := min(clip.Max.X-1, int(math.Ceil(max(x0, x1)+r+1)))
	minY := max(clip.Min.Y, int(math.Floor(min(y0, y1)-r-1)))
	maxY := min(clip.Max.Y-1, int(math.Ceil(max(y0, y1)+r+1)))
	vx, vy := x1-x0, y1-y0
	lenSq := vx*vx + vy*vy
	for y := minY; y <= maxY; y++ {
		py := float64(y) + 0.5
		row := (y - dst.Rect.Min.Y) * dst.Stride
		for x := minX; x <= maxX; x++ {
			px := float64(x) + 0.5
			t := 0.0
			if lenSq > 1e-9 {
				t = clamp01(((px-x0)*vx + (py-y0)*vy) / lenSq)
			}
			d := math.Hypot(px-(x0+t*vx), py-(y0+t*vy))
			cov := clamp01(r + 0.5 - d)
			if cov > 0 {
				c := col
				c.A = uint8(math.Round(float64(col.A) * cov))
				blendPixel(dst, row+(x-dst.Rect.Min.X)*4, c)
			}
		}
	}
}

func sdfRoundedBox(px, py, x0, y0, x1, y1, rad float64) float64 {
	cx, cy := (x0+x1)*0.5, (y0+y1)*0.5
	hx, hy := (x1-x0)*0.5, (y1-y0)*0.5
	rad = math.Min(rad, math.Min(hx, hy))
	qx := math.Abs(px-cx) - (hx - rad)
	qy := math.Abs(py-cy) - (hy - rad)
	out := math.Hypot(math.Max(qx, 0), math.Max(qy, 0))
	in := math.Min(math.Max(qx, qy), 0)
	return out + in - rad
}

func drawRoundedRect(dst *image.RGBA, clip image.Rectangle, x0, y0, x1, y1, rad, lw float64, fillCol, strokeCol color.NRGBA) {
	pad := lw + 2
	minX := max(clip.Min.X, int(math.Floor(x0-pad)))
	maxX := min(clip.Max.X-1, int(math.Ceil(x1+pad)))
	minY := max(clip.Min.Y, int(math.Floor(y0-pad)))
	maxY := min(clip.Max.Y-1, int(math.Ceil(y1+pad)))
	halfW := lw * 0.5
	for y := minY; y <= maxY; y++ {
		py := float64(y) + 0.5
		row := (y - dst.Rect.Min.Y) * dst.Stride
		for x := minX; x <= maxX; x++ {
			px := float64(x) + 0.5
			sd := sdfRoundedBox(px, py, x0, y0, x1, y1, rad)
			if fillCol.A > 0 {
				fcov := clamp01(0.5 - sd)
				if fcov > 0 {
					fc := fillCol
					fc.A = uint8(math.Round(float64(fillCol.A) * fcov))
					blendPixel(dst, row+(x-dst.Rect.Min.X)*4, fc)
				}
			}
			if strokeCol.A > 0 && lw > 0 {
				scov := clamp01(halfW + 0.5 - math.Abs(sd))
				if scov > 0 {
					sc := strokeCol
					sc.A = uint8(math.Round(float64(strokeCol.A) * scov))
					blendPixel(dst, row+(x-dst.Rect.Min.X)*4, sc)
				}
			}
		}
	}
}

func angleInArc(deg, startDeg, endDeg float64) bool {
	span := endDeg - startDeg
	if math.Abs(span) >= 359.9 {
		return true
	}
	if span < 0 {
		startDeg, endDeg = endDeg, startDeg
		span = -span
	}
	norm := math.Mod(deg-startDeg, 360)
	if norm < 0 {
		norm += 360
	}
	return norm <= span
}

func drawCircleOrArc(dst *image.RGBA, clip image.Rectangle, cx, cy, r, startDeg, endDeg, lw float64, fillCol, strokeCol color.NRGBA) {
	full := math.Abs(endDeg-startDeg) >= 359.9
	pad := r + lw + 2
	minX := max(clip.Min.X, int(math.Floor(cx-pad)))
	maxX := min(clip.Max.X-1, int(math.Ceil(cx+pad)))
	minY := max(clip.Min.Y, int(math.Floor(cy-pad)))
	maxY := min(clip.Max.Y-1, int(math.Ceil(cy+pad)))
	halfW := lw * 0.5
	for y := minY; y <= maxY; y++ {
		dy := float64(y) + 0.5 - cy
		row := (y - dst.Rect.Min.Y) * dst.Stride
		for x := minX; x <= maxX; x++ {
			dx := float64(x) + 0.5 - cx
			d := math.Hypot(dx, dy)
			if !full {
				ang := math.Atan2(dy, dx) * 180 / math.Pi
				if !angleInArc(ang, startDeg, endDeg) {
					continue
				}
			}
			if fillCol.A > 0 && full {
				fcov := clamp01(r + 0.5 - d)
				if fcov > 0 {
					fc := fillCol
					fc.A = uint8(math.Round(float64(fillCol.A) * fcov))
					blendPixel(dst, row+(x-dst.Rect.Min.X)*4, fc)
				}
			}
			if strokeCol.A > 0 {
				scov := clamp01(halfW + 0.5 - math.Abs(d-r))
				if scov > 0 {
					sc := strokeCol
					sc.A = uint8(math.Round(float64(strokeCol.A) * scov))
					blendPixel(dst, row+(x-dst.Rect.Min.X)*4, sc)
				}
			}
		}
	}
}

func drawLabelText(dst *image.RGBA, clip image.Rectangle, tx, ty, fontPx float64, text string, bare bool, col, accentCol color.NRGBA) {
	if renderPlatformLabelText(dst, clip, tx, ty, fontPx, text, bare, col, accentCol) {
		return
	}
	face := basicfont.Face7x13
	scale := max(1, int(math.Round(fontPx/13.0)))
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	charW := 7 * scale
	lineH := 14 * scale
	maxCols := 0
	for _, l := range lines {
		cols := 0
		for _, r := range l {
			if r > 0x7f {
				cols += 2
			} else {
				cols++
			}
		}
		if cols > maxCols {
			maxCols = cols
		}
	}
	if !bare && maxCols > 0 {
		padX, padY := float64(4*scale), float64(2*scale)
		bw := float64(maxCols*charW) + 2*padX
		bh := float64(len(lines)*lineH) + 2*padY
		drawRoundedRect(dst, clip, tx-padX, ty-padY, tx-padX+bw, ty-padY+bh, float64(4*scale), 0, color.NRGBA{28, 28, 30, 215}, color.NRGBA{})
	}
	if col.A == 0 {
		col = color.NRGBA{255, 255, 255, 255}
	}
	for li, l := range lines {
		cx := int(math.Round(tx))
		cy := int(math.Round(ty)) + li*lineH
		for _, r := range l {
			if r >= 0x20 && r <= 0x7e {
				drawBasicGlyph(dst, clip, face, r, cx, cy, scale, col)
				cx += charW
			} else {
				// Distinct readable glyph block for non-ASCII characters in software fallback
				drawNonASCIIGlyph(dst, clip, r, cx, cy, charW*2-scale, 12*scale, scale, col)
				cx += charW * 2
			}
		}
	}
}

func drawBasicGlyph(dst *image.RGBA, clip image.Rectangle, face *basicfont.Face, r rune, x0, y0, scale int, col color.NRGBA) {
	dr, mask, maskp, _, ok := face.Glyph(fixed.P(0, face.Ascent), r)
	if !ok {
		return
	}
	for gy := dr.Min.Y; gy < dr.Max.Y; gy++ {
		for gx := dr.Min.X; gx < dr.Max.X; gx++ {
			_, _, _, a := mask.At(maskp.X+(gx-dr.Min.X), maskp.Y+(gy-dr.Min.Y)).RGBA()
			if a == 0 {
				continue
			}
			fillSolidRect(dst, image.Rect(x0+gx*scale, y0+gy*scale, x0+(gx+1)*scale, y0+(gy+1)*scale).Intersect(clip), col)
		}
	}
}

func drawNonASCIIGlyph(dst *image.RGBA, clip image.Rectangle, r rune, x0, y0, w, h, scale int, col color.NRGBA) {
	box := image.Rect(x0+scale, y0+scale, x0+w-scale, y0+h)
	drawRectBorder(dst, box.Intersect(clip), max(1, scale), col)
	// Deterministic internal strokes from rune bits so different CJK characters look distinct
	bits := uint32(r)
	for row := 0; row < 3; row++ {
		for c := 0; c < 3; c++ {
			if (bits>>(uint(row*3+c)))&1 != 0 {
				px := box.Min.X + scale + c*max(1, (box.Dx()-2*scale)/3)
				py := box.Min.Y + scale + row*max(1, (box.Dy()-2*scale)/3)
				fillSolidRect(dst, image.Rect(px, py, px+scale*2, py+scale).Intersect(clip), col)
			}
		}
	}
}

func clamp01(v float64) float64 {
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return 1
	}
	return v
}
