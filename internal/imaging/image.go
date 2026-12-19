// Copyright 2014 Eryx <evorui at gmail dot com>, All rights reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package imaging

import (
	"image"
	"image/draw"
	"math"
)

type resampleWeight struct {
	// index is the source pixel index along the resampled axis.
	index int

	// weight is the normalized filter contribution.
	weight float64
}

type resampleContrib struct {
	// weights holds all contributing source samples for one output coordinate.
	weights []resampleWeight
}

// Thumbnail scales and center-crops src to fit dstW x dstH exactly using a
// separable two-pass Catmull-Rom filter with standard library primitives only.
// Returns nil if src is nil or any dimension is non-positive.
func Thumbnail(src image.Image, dstW, dstH int) *image.RGBA {
	if src == nil || dstW <= 0 || dstH <= 0 {
		return nil
	}

	bounds := src.Bounds()
	srcW := bounds.Dx()
	srcH := bounds.Dy()
	if srcW <= 0 || srcH <= 0 {
		return nil
	}

	// Center-crop source rectangle to match target aspect ratio.
	cropW := srcW
	cropH := srcH
	if srcW*dstH > dstW*srcH {
		cropW = int(math.Round(float64(srcH) * float64(dstW) / float64(dstH)))
		if cropW < 1 {
			cropW = 1
		}
		if cropW > srcW {
			cropW = srcW
		}
	} else if srcW*dstH < dstW*srcH {
		cropH = int(math.Round(float64(srcW) * float64(dstH) / float64(dstW)))
		if cropH < 1 {
			cropH = 1
		}
		if cropH > srcH {
			cropH = srcH
		}
	}

	cropMin := image.Point{
		X: bounds.Min.X + (srcW-cropW)/2,
		Y: bounds.Min.Y + (srcH-cropH)/2,
	}

	// Materialize only the cropped region into a contiguous premultiplied RGBA buffer.
	cropped := image.NewRGBA(image.Rect(0, 0, cropW, cropH))
	draw.Draw(cropped, cropped.Bounds(), src, cropMin, draw.Src)

	if cropW == dstW && cropH == dstH {
		return cropped
	}

	// Pass 1: horizontal resample (cropW x cropH -> dstW x cropH).
	tmp := image.NewRGBA(image.Rect(0, 0, dstW, cropH))
	hContrib := buildResampleContrib(cropW, dstW)
	for y := 0; y < cropH; y++ {
		srcRow := y * cropped.Stride
		dstRow := y * tmp.Stride
		for x := 0; x < dstW; x++ {
			var r, g, b, a float64
			for _, w := range hContrib[x].weights {
				off := srcRow + w.index*4
				r += float64(cropped.Pix[off]) * w.weight
				g += float64(cropped.Pix[off+1]) * w.weight
				b += float64(cropped.Pix[off+2]) * w.weight
				a += float64(cropped.Pix[off+3]) * w.weight
			}
			writeClampedRGBA(tmp.Pix[dstRow+x*4:], r, g, b, a)
		}
	}

	// Pass 2: vertical resample (dstW x cropH -> dstW x dstH).
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	vContrib := buildResampleContrib(cropH, dstH)
	for y := 0; y < dstH; y++ {
		dstRow := y * dst.Stride
		weights := vContrib[y].weights
		for x := 0; x < dstW; x++ {
			var r, g, b, a float64
			col := x * 4
			for _, w := range weights {
				off := w.index*tmp.Stride + col
				r += float64(tmp.Pix[off]) * w.weight
				g += float64(tmp.Pix[off+1]) * w.weight
				b += float64(tmp.Pix[off+2]) * w.weight
				a += float64(tmp.Pix[off+3]) * w.weight
			}
			writeClampedRGBA(dst.Pix[dstRow+col:], r, g, b, a)
		}
	}

	return dst
}

// buildResampleContrib precomputes normalized 1D Catmull-Rom filter weights.
func buildResampleContrib(srcLen, dstLen int) []resampleContrib {
	contribs := make([]resampleContrib, dstLen)
	ratio := float64(srcLen) / float64(dstLen)
	scale := 1.0
	if ratio > 1.0 {
		scale = ratio
	}
	support := 2.0 * scale

	for i := 0; i < dstLen; i++ {
		center := (float64(i)+0.5)*ratio - 0.5
		left := int(math.Floor(center - support))
		right := int(math.Ceil(center + support))
		if left < 0 {
			left = 0
		}
		if right >= srcLen {
			right = srcLen - 1
		}

		weights := make([]resampleWeight, 0, right-left+1)
		sum := 0.0
		for j := left; j <= right; j++ {
			w := catmullRom((float64(j) - center) / scale)
			if w == 0 {
				continue
			}
			weights = append(weights, resampleWeight{index: j, weight: w})
			sum += w
		}

		if sum == 0 {
			nearest := int(math.Round(center))
			if nearest < 0 {
				nearest = 0
			} else if nearest >= srcLen {
				nearest = srcLen - 1
			}
			weights = []resampleWeight{{index: nearest, weight: 1.0}}
		} else {
			inv := 1.0 / sum
			for k := range weights {
				weights[k].weight *= inv
			}
		}

		contribs[i] = resampleContrib{weights: weights}
	}

	return contribs
}

// catmullRom evaluates the Catmull-Rom cubic kernel (a = -0.5, support = [-2, 2]).
func catmullRom(x float64) float64 {
	if x < 0 {
		x = -x
	}
	if x < 1.0 {
		return (1.5*x-2.5)*x*x + 1.0
	}
	if x < 2.0 {
		return ((-0.5*x+2.5)*x-4.0)*x + 2.0
	}
	return 0
}

// writeClampedRGBA clamps channels to [0, 255] and preserves premultiplied alpha.
func writeClampedRGBA(out []byte, r, g, b, a float64) {
	ca := clampByte(a)
	cr := clampByte(r)
	cg := clampByte(g)
	cb := clampByte(b)
	if cr > ca {
		cr = ca
	}
	if cg > ca {
		cg = ca
	}
	if cb > ca {
		cb = ca
	}
	out[0] = cr
	out[1] = cg
	out[2] = cb
	out[3] = ca
}

func clampByte(v float64) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(math.Round(v))
}
