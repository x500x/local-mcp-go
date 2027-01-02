//go:build windows

package skydive

import (
	"image"
	"image/color"
	"math"
	"strings"
	"unicode/utf16"
	"unsafe"
)

const (
	inkAntialiasedQuality = 4 // Grayscale antialiasing (R==G==B coverage on black DIB, zero ClearType fringes)
	inkFWMedium           = 500
	inkFWBold             = 700
)

func renderPlatformLabelText(dst *image.RGBA, clip image.Rectangle, tx, ty, fontPx float64, text string, bare bool, textCol, accentCol color.NRGBA) bool {
	if dst == nil || strings.TrimSpace(text) == "" {
		return false
	}
	if pCreateFontW.Find() != nil || pDrawTextW.Find() != nil || pCreateDIBSection.Find() != nil {
		return false
	}

	screenDC, _, _ := pGetDC.Call(0)
	if screenDC == 0 {
		return false
	}
	defer pReleaseDC.Call(0, screenDC)

	memDC, _, _ := pCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return false
	}
	defer pDeleteDC.Call(memDC)

	pxHeight := max(12, min(72, int(math.Round(fontPx))))
	font, _, _ := pCreateFontW.Call(
		uintptr(int32(-pxHeight)),
		0, 0, 0,
		inkFWMedium,
		0, 0, 0,
		1, // DEFAULT_CHARSET
		0, 0,
		inkAntialiasedQuality,
		0,
		uintptr(unsafe.Pointer(&hudFontFamily[0])),
	)
	if font == 0 {
		return false
	}
	defer pDeleteObject.Call(font)

	oldFont, _, _ := pSelectObject.Call(memDC, font)
	defer pSelectObject.Call(memDC, oldFont)

	norm := strings.ReplaceAll(text, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	norm = strings.ReplaceAll(norm, "\n", "\r\n")
	u16 := utf16.Encode([]rune(norm))
	if len(u16) == 0 {
		return false
	}

	maxW := max(160, min(640, clip.Dx()-24))
	rc := wRect{Left: 0, Top: 0, Right: int32(maxW), Bottom: int32(max(pxHeight*12, 240))}
	flags := uintptr(dtLeft | dtWordBreak | dtNoPrefix)
	_, _, _ = pDrawTextW.Call(
		memDC,
		uintptr(unsafe.Pointer(&u16[0])),
		uintptr(len(u16)),
		uintptr(unsafe.Pointer(&rc)),
		flags|dtCalcRect,
	)

	textW := max(1, min(maxW, int(rc.Right-rc.Left)+4))
	textH := max(pxHeight, min(clip.Dy()-16, int(rc.Bottom-rc.Top)+2))

	var bi wBitmapInfo
	bi.BmiHeader.BiSize = uint32(unsafe.Sizeof(bi.BmiHeader))
	bi.BmiHeader.BiWidth = int32(textW)
	bi.BmiHeader.BiHeight = -int32(textH) // top-down
	bi.BmiHeader.BiPlanes = 1
	bi.BmiHeader.BiBitCount = 32

	var bits unsafe.Pointer
	dib, _, _ := pCreateDIBSection.Call(memDC, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if dib == 0 || bits == nil {
		return false
	}
	defer pDeleteObject.Call(dib)

	// Zero-fill DIB to pure black so grayscale antialiased white text yields exact 0..255 alpha coverage.
	pixBytes := unsafe.Slice((*byte)(bits), textW*textH*4)
	clear(pixBytes)

	oldBmp, _, _ := pSelectObject.Call(memDC, dib)
	defer pSelectObject.Call(memDC, oldBmp)

	_, _, _ = pSetBkMode.Call(memDC, 1)            // TRANSPARENT
	_, _, _ = pSetTextColor.Call(memDC, 0x00FFFFFF) // RGB(255,255,255)
	drawRC := wRect{Left: 0, Top: 0, Right: int32(textW), Bottom: int32(textH)}
	_, _, _ = pDrawTextW.Call(
		memDC,
		uintptr(unsafe.Pointer(&u16[0])),
		uintptr(len(u16)),
		uintptr(unsafe.Pointer(&drawRC)),
		flags,
	)

	padX := 10.0
	padY := 5.0
	if bare {
		padX, padY = 0, 0
	}

	// Keep label pill cleanly inside the clip viewport so top/right edges never get cut off.
	boxW := float64(textW) + 2*padX
	boxH := float64(textH) + 2*padY
	bx := tx - padX
	by := ty - padY
	if bx+boxW > float64(clip.Max.X)-4 {
		bx = float64(clip.Max.X) - 4 - boxW
	}
	if bx < float64(clip.Min.X)+4 {
		bx = float64(clip.Min.X) + 4
	}
	if by+boxH > float64(clip.Max.Y)-4 {
		by = float64(clip.Max.Y) - 4 - boxH
	}
	if by < float64(clip.Min.Y)+4 {
		by = float64(clip.Min.Y) + 4
	}

	if !bare {
		pillFill := color.NRGBA{20, 22, 26, 228}
		pillStroke := accentCol
		if pillStroke.A == 0 {
			pillStroke = color.NRGBA{255, 255, 255, 90}
		} else {
			pillStroke.A = 220
		}
		drawRoundedRect(dst, clip, bx, by, bx+boxW, by+boxH, 7.0, 1.5, pillFill, pillStroke)
	}

	if textCol.A == 0 {
		textCol = color.NRGBA{255, 255, 255, 255}
	}

	ox := int(math.Round(bx + padX))
	oy := int(math.Round(by + padY))
	for y := 0; y < textH; y++ {
		dy := oy + y
		if dy < clip.Min.Y || dy >= clip.Max.Y {
			continue
		}
		dstRow := (dy - dst.Rect.Min.Y) * dst.Stride
		srcRow := y * textW * 4
		for x := 0; x < textW; x++ {
			dx := ox + x
			if dx < clip.Min.X || dx >= clip.Max.X {
				continue
			}
			si := srcRow + x*4
			cov := max(pixBytes[si+0], max(pixBytes[si+1], pixBytes[si+2]))
			if cov == 0 {
				continue
			}
			c := textCol
			c.A = uint8((uint32(textCol.A)*uint32(cov) + 127) / 255)
			if c.A == 0 {
				continue
			}
			blendPixel(dst, dstRow+(dx-dst.Rect.Min.X)*4, c)
		}
	}
	return true
}
