package pwa

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
)

const macOSAppIcon = "/Applications/Antigravity.app/Contents/Resources/icon.icns"

// EnsureIcons prepares icon-192.png, icon-512.png, and apple-touch-icon.png (180x180 opaque)
// inside iconsDir. Uses the local Antigravity.app icon on macOS when present, otherwise
// synthesizes crisp pure-Go icons so agyhub works out-of-the-box on any machine.
func EnsureIcons(iconsDir string) map[string][]byte {
	out := make(map[string][]byte, 3)
	specs := []struct {
		name   string
		size   int
		opaque bool
	}{
		{"apple-touch-icon.png", 180, true},
		{"icon-192.png", 192, false},
		{"icon-512.png", 512, false},
	}

	_ = os.MkdirAll(iconsDir, 0o700)

	// Try extracting from local macOS Antigravity.app once if available.
	var baseImg image.Image
	if _, err := os.Stat(macOSAppIcon); err == nil {
		if sips, err := exec.LookPath("sips"); err == nil {
			tmp := filepath.Join(iconsDir, ".src-512.png")
			if err := exec.Command(sips, "-s", "format", "png", "-Z", "512", macOSAppIcon, "--out", tmp).Run(); err == nil {
				if raw, err := os.ReadFile(tmp); err == nil {
					if img, err := png.Decode(bytes.NewReader(raw)); err == nil {
						baseImg = img
					}
				}
				_ = os.Remove(tmp)
			}
		}
	}

	for _, sp := range specs {
		dst := filepath.Join(iconsDir, sp.name)
		if raw, err := os.ReadFile(dst); err == nil && len(raw) > 100 {
			out[sp.name] = raw
			continue
		}
		var data []byte
		if baseImg != nil {
			data = encodeResized(baseImg, sp.size, sp.opaque)
		} else {
			data = generateFallbackPNG(sp.size, sp.opaque)
		}
		if len(data) > 0 {
			_ = os.WriteFile(dst, data, 0o644)
			out[sp.name] = data
		}
	}
	return out
}

func encodeResized(src image.Image, size int, opaque bool) []byte {
	sb := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	if opaque {
		draw.Draw(dst, dst.Bounds(), &image.Uniform{color.White}, image.Point{}, draw.Src)
	}
	sw, sh := float64(sb.Dx()), float64(sb.Dy())
	for y := 0; y < size; y++ {
		sy := sb.Min.Y + int((float64(y)+0.5)*sh/float64(size))
		if sy >= sb.Max.Y {
			sy = sb.Max.Y - 1
		}
		for x := 0; x < size; x++ {
			sx := sb.Min.X + int((float64(x)+0.5)*sw/float64(size))
			if sx >= sb.Max.X {
				sx = sb.Max.X - 1
			}
			c := color.NRGBAModel.Convert(src.At(sx, sy)).(color.NRGBA)
			if opaque {
				a := float64(c.A) / 255.0
				r := uint8(math.Round(float64(c.R)*a + 255.0*(1-a)))
				g := uint8(math.Round(float64(c.G)*a + 255.0*(1-a)))
				b := uint8(math.Round(float64(c.B)*a + 255.0*(1-a)))
				dst.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: 255})
			} else {
				dst.SetNRGBA(x, y, c)
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, dst)
	return buf.Bytes()
}

// generateFallbackPNG draws a minimal, clean monochrome rounded-square mark with an
// upward chevron/delta emblem so agyhub works seamlessly without Antigravity.app installed.
func generateFallbackPNG(size int, opaque bool) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	bg := color.NRGBA{R: 15, G: 15, B: 18, A: 255}
	fg := color.NRGBA{R: 245, G: 245, B: 247, A: 255}
	s := float64(size)
	rad := s * 0.22

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			fx, fy := float64(x)+0.5, float64(y)+0.5
			inCard := true
			if !opaque {
				// Rounded square mask
				cx := math.Max(rad, math.Min(s-rad, fx))
				cy := math.Max(rad, math.Min(s-rad, fy))
				dx, dy := fx-cx, fy-cy
				inCard = math.Hypot(dx, dy) <= rad
			}
			if !inCard {
				continue
			}

			// Minimal geometric 'A' / delta arch centered in icon
			nx := (fx/s - 0.5) * 2.0
			ny := (fy/s - 0.5) * 2.0
			// Two clean strokes forming an inverted-V peak with soft inner cutout
			leftDist := math.Abs((ny+0.42) - 2.15*(nx+0.38))
			rightDist := math.Abs((ny+0.42) + 2.15*(nx-0.38))
			inBounds := ny >= -0.46 && ny <= 0.44 && math.Abs(nx) <= 0.44
			stroke := 0.145
			if inBounds && ((nx <= 0 && leftDist <= stroke) || (nx >= 0 && rightDist <= stroke)) {
				img.SetNRGBA(x, y, fg)
			} else if ny >= 0.06 && ny <= 0.18 && math.Abs(nx) <= 0.20 {
				img.SetNRGBA(x, y, fg)
			} else {
				img.SetNRGBA(x, y, bg)
			}
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}
