package imaging

import (
	"image"
	"image/color"
	"image/draw"
	"testing"
)

func solidRGBA(r image.Rectangle, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(r)
	draw.Draw(img, r, &image.Uniform{C: c}, image.Point{}, draw.Src)
	return img
}

func TestThumbnail(t *testing.T) {
	red := color.RGBA{R: 255, A: 255}
	green := color.RGBA{G: 255, A: 255}
	blue := color.RGBA{B: 255, A: 255}

	// Landscape 300x100: left/right 100px bands red, center 100x100 green.
	landscape := solidRGBA(image.Rect(0, 0, 300, 100), red)
	draw.Draw(landscape, image.Rect(100, 0, 200, 100), &image.Uniform{C: green}, image.Point{}, draw.Src)

	// Portrait 100x300: top/bottom 100px bands red, center 100x100 blue.
	portrait := solidRGBA(image.Rect(0, 0, 100, 300), red)
	draw.Draw(portrait, image.Rect(0, 100, 100, 200), &image.Uniform{C: blue}, image.Point{}, draw.Src)

	// Semi-transparent NRGBA image.
	nrgba := image.NewNRGBA(image.Rect(0, 0, 128, 128))
	for y := 0; y < 128; y++ {
		for x := 0; x < 128; x++ {
			nrgba.SetNRGBA(x, y, color.NRGBA{R: 200, G: 100, B: 50, A: 128})
		}
	}

	tests := []struct {
		name      string
		src       image.Image
		dstW      int
		dstH      int
		wantNil   bool
		wantColor *color.RGBA
		checkPM   bool
	}{
		{
			name:    "nil image",
			src:     nil,
			dstW:    96,
			dstH:    96,
			wantNil: true,
		},
		{
			name:    "zero target width",
			src:     solidRGBA(image.Rect(0, 0, 10, 10), red),
			dstW:    0,
			dstH:    96,
			wantNil: true,
		},
		{
			name:    "negative target height",
			src:     solidRGBA(image.Rect(0, 0, 10, 10), red),
			dstW:    96,
			dstH:    -1,
			wantNil: true,
		},
		{
			name:    "empty source bounds",
			src:     image.NewRGBA(image.Rectangle{}),
			dstW:    96,
			dstH:    96,
			wantNil: true,
		},
		{
			name:      "exact size copy",
			src:       solidRGBA(image.Rect(0, 0, 96, 96), green),
			dstW:      96,
			dstH:      96,
			wantColor: &green,
		},
		{
			name:      "landscape center crop",
			src:       landscape,
			dstW:      96,
			dstH:      96,
			wantColor: &green,
		},
		{
			name:      "portrait center crop",
			src:       portrait,
			dstW:      96,
			dstH:      96,
			wantColor: &blue,
		},
		{
			name:      "small upscale 16x16",
			src:       solidRGBA(image.Rect(0, 0, 16, 16), blue),
			dstW:      96,
			dstH:      96,
			wantColor: &blue,
		},
		{
			name:      "1x1 upscale",
			src:       solidRGBA(image.Rect(0, 0, 1, 1), red),
			dstW:      96,
			dstH:      96,
			wantColor: &red,
		},
		{
			name:      "non-zero bounds min",
			src:       solidRGBA(image.Rect(20, 30, 120, 130), green),
			dstW:      96,
			dstH:      96,
			wantColor: &green,
		},
		{
			name:    "semi-transparent premultiplied invariant",
			src:     nrgba,
			dstW:    96,
			dstH:    96,
			checkPM: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Thumbnail(tc.src, tc.dstW, tc.dstH)
			if tc.wantNil {
				if got != nil {
					t.Fatalf("expected nil, got %v", got.Bounds())
				}
				return
			}
			if got == nil {
				t.Fatal("expected non-nil image")
			}
			if got.Bounds().Dx() != tc.dstW || got.Bounds().Dy() != tc.dstH {
				t.Fatalf("bounds = %v, want %dx%d", got.Bounds(), tc.dstW, tc.dstH)
			}
			if tc.wantColor != nil {
				// Check center and edge pixels.
				for _, pt := range []image.Point{{X: tc.dstW / 2, Y: tc.dstH / 2}, {X: 4, Y: 4}, {X: tc.dstW - 5, Y: tc.dstH - 5}} {
					px := got.RGBAAt(pt.X, pt.Y)
					if px != *tc.wantColor {
						t.Fatalf("pixel at %v = %+v, want %+v", pt, px, *tc.wantColor)
					}
				}
			}
			if tc.checkPM {
				for y := 0; y < tc.dstH; y++ {
					for x := 0; x < tc.dstW; x++ {
						px := got.RGBAAt(x, y)
						if px.R > px.A || px.G > px.A || px.B > px.A {
							t.Fatalf("pixel (%d,%d) violates premultiplied invariant: %+v", x, y, px)
						}
						if px.A == 0 || px.A == 255 {
							t.Fatalf("pixel (%d,%d) unexpected alpha: %d", x, y, px.A)
						}
					}
				}
			}
		})
	}
}

func BenchmarkThumbnail(b *testing.B) {
	src := solidRGBA(image.Rect(0, 0, 512, 512), color.RGBA{R: 120, G: 180, B: 240, A: 255})
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Thumbnail(src, 96, 96)
	}
}
