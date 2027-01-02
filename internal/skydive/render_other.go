//go:build !windows

package skydive

import (
	"image"
	"image/color"
)

func renderPlatformLabelText(_ *image.RGBA, _ image.Rectangle, _, _, _ float64, _ string, _ bool, _, _ color.NRGBA) bool {
	return false
}
