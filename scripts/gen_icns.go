//go:build ignore

// gen_icns 把 512x512 PNG 封裝為跨平台可重現的 macOS AppIcon.icns（ic09 + ic08 PNG chunk），
// 不依賴 macOS 專屬工具（sips/iconutil），在 Linux 與 macOS 皆可產出相同圖示檔。
package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintf(os.Stderr, "usage: go run scripts/gen_icns.go <in.png> <out.icns>\n")
		os.Exit(2)
	}
	srcBytes, err := os.ReadFile(os.Args[1])
	if err != nil {
		fmt.Fprintf(os.Stderr, "gen_icns: read %s: %v\n", os.Args[1], err)
		os.Exit(1)
	}
	img, err := png.Decode(bytes.NewReader(srcBytes))
	if err != nil {
		fmt.Fprintf(os.Stderr, "gen_icns: decode png: %v\n", err)
		os.Exit(1)
	}
	png512, err := encodePNG(resizeBox(img, 512))
	if err != nil {
		fmt.Fprintf(os.Stderr, "gen_icns: encode 512: %v\n", err)
		os.Exit(1)
	}
	png256, err := encodePNG(resizeBox(img, 256))
	if err != nil {
		fmt.Fprintf(os.Stderr, "gen_icns: encode 256: %v\n", err)
		os.Exit(1)
	}
	png128, err := encodePNG(resizeBox(img, 128))
	if err != nil {
		fmt.Fprintf(os.Stderr, "gen_icns: encode 128: %v\n", err)
		os.Exit(1)
	}

	type chunk struct {
		tag  [4]byte
		data []byte
	}
	chunks := []chunk{
		{[4]byte{'i', 'c', '0', '9'}, png512},
		{[4]byte{'i', 'c', '0', '8'}, png256},
		{[4]byte{'i', 'c', '0', '7'}, png128},
	}
	total := uint32(8)
	for _, c := range chunks {
		total += uint32(8 + len(c.data))
	}
	var out bytes.Buffer
	out.Grow(int(total))
	out.WriteString("icns")
	_ = binary.Write(&out, binary.BigEndian, total)
	for _, c := range chunks {
		out.Write(c.tag[:])
		_ = binary.Write(&out, binary.BigEndian, uint32(8+len(c.data)))
		out.Write(c.data)
	}
	if err := os.WriteFile(os.Args[2], out.Bytes(), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "gen_icns: write %s: %v\n", os.Args[2], err)
		os.Exit(1)
	}
}

func encodePNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// resizeBox 以 2x/4x 面積平均縮小正方形 PNG，維持透明邊緣乾淨無鋸齒。
func resizeBox(src image.Image, size int) *image.RGBA {
	b := src.Bounds()
	rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(rgba, rgba.Bounds(), src, b.Min, draw.Src)
	if b.Dx() == size && b.Dy() == size {
		return rgba
	}
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	scaleX := float64(b.Dx()) / float64(size)
	scaleY := float64(b.Dy()) / float64(size)
	for y := 0; y < size; y++ {
		y0 := int(float64(y) * scaleY)
		y1 := int(float64(y+1) * scaleY)
		if y1 <= y0 {
			y1 = y0 + 1
		}
		if y1 > b.Dy() {
			y1 = b.Dy()
		}
		for x := 0; x < size; x++ {
			x0 := int(float64(x) * scaleX)
			x1 := int(float64(x+1) * scaleX)
			if x1 <= x0 {
				x1 = x0 + 1
			}
			if x1 > b.Dx() {
				x1 = b.Dx()
			}
			var r, g, bl, a, n uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					off := rgba.PixOffset(sx, sy)
					r += uint64(rgba.Pix[off+0])
					g += uint64(rgba.Pix[off+1])
					bl += uint64(rgba.Pix[off+2])
					a += uint64(rgba.Pix[off+3])
					n++
				}
			}
			if n == 0 {
				continue
			}
			doff := dst.PixOffset(x, y)
			dst.Pix[doff+0] = uint8(r / n)
			dst.Pix[doff+1] = uint8(g / n)
			dst.Pix[doff+2] = uint8(bl / n)
			dst.Pix[doff+3] = uint8(a / n)
		}
	}
	return dst
}
