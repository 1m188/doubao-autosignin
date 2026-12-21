package doubao

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"regexp"
	"strings"
	"testing"
)

func buildTestQRMatrix(size int) [][]bool {
	m := make([][]bool, size)
	for i := range m {
		m[i] = make([]bool, size)
	}
	drawFinder := func(ox, oy int) {
		for y := 0; y < 7; y++ {
			for x := 0; x < 7; x++ {
				dark := x == 0 || x == 6 || y == 0 || y == 6 || (x >= 2 && x <= 4 && y >= 2 && y <= 4)
				m[oy+y][ox+x] = dark
			}
		}
	}
	drawFinder(0, 0)
	drawFinder(size-7, 0)
	drawFinder(0, size-7)
	for i := 8; i <= size-9; i++ {
		m[6][i] = i%2 == 0
		m[i][6] = i%2 == 0
	}
	return m
}

func testQRDataURI(t *testing.T, matrix [][]bool, scale, quiet int) string {
	t.Helper()
	size := len(matrix)
	imgSize := (size + quiet*2) * scale
	img := image.NewRGBA(image.Rect(0, 0, imgSize, imgSize))
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	black := color.RGBA{A: 255}
	for y := 0; y < imgSize; y++ {
		for x := 0; x < imgSize; x++ {
			img.SetRGBA(x, y, white)
		}
	}
	for row := 0; row < size; row++ {
		for col := 0; col < size; col++ {
			if !matrix[row][col] {
				continue
			}
			x0 := (col + quiet) * scale
			y0 := (row + quiet) * scale
			for y := y0; y < y0+scale; y++ {
				for x := x0; x < x0+scale; x++ {
					img.SetRGBA(x, y, black)
				}
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestRenderTerminalQR(t *testing.T) {
	matrix := buildTestQRMatrix(29)
	dataURI := testQRDataURI(t, matrix, 9, 2)
	out, err := RenderTerminalQR(dataURI)
	if err != nil {
		t.Fatalf("RenderTerminalQR failed: %v", err)
	}
	plain := regexp.MustCompile(`\x1b\[[0-9;]*m`).ReplaceAllString(out, "")
	lines := strings.Split(strings.TrimSuffix(plain, "\n"), "\n")
	wantWidth := 29 + 8 // quiet zone included in renderer
	if len(lines) == 0 {
		t.Fatal("empty terminal QR output")
	}
	for i, line := range lines {
		if len([]rune(line)) != wantWidth {
			t.Fatalf("line %d width = %d, want %d", i, len([]rune(line)), wantWidth)
		}
	}
	if !strings.Contains(out, "\x1b[30;47m") || !strings.Contains(out, "█") {
		t.Fatalf("unexpected ANSI QR output: %q", out)
	}
}

func TestDecodeQRCodePNGErrors(t *testing.T) {
	if _, err := DecodeQRCodePNG(""); err == nil {
		t.Fatal("expected error for empty data URI")
	}
	if _, err := DecodeQRCodePNG("data:image/png;base64,!!!"); err == nil {
		t.Fatal("expected error for invalid base64")
	}
}
