package doubao

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// DecodeQRCodePNG extracts the PNG bytes from the data URI returned by get_qrcode.
func DecodeQRCodePNG(dataURI string) ([]byte, error) {
	raw := strings.TrimSpace(dataURI)
	if raw == "" {
		return nil, fmt.Errorf("empty qrcode data")
	}
	if strings.HasPrefix(raw, "data:") {
		if !strings.Contains(raw, ";base64,") {
			return nil, fmt.Errorf("unsupported qrcode data URI")
		}
		raw = raw[strings.Index(raw, ";base64,")+len(";base64,"):]
	}
	raw = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, raw)
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(raw, "="))
	}
	if err != nil {
		return nil, fmt.Errorf("decode qrcode base64: %w", err)
	}
	if len(decoded) == 0 {
		return nil, fmt.Errorf("empty qrcode image")
	}
	return decoded, nil
}

// SaveQRCodeImage writes the official qrcode PNG to path and returns the absolute path.
func SaveQRCodeImage(dataURI, path string) (string, error) {
	pngData, err := DecodeQRCodePNG(dataURI)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create qrcode directory %q: %w", dir, err)
	}
	if err := os.WriteFile(path, pngData, 0o600); err != nil {
		return "", fmt.Errorf("write qrcode image %q: %w", path, err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return path, nil
	}
	return abs, nil
}

// RenderTerminalQR renders the official qrcode PNG as an ANSI black-on-white
// half-block QR code that can be scanned directly from an SSH terminal.
func RenderTerminalQR(dataURI string) (string, error) {
	pngData, err := DecodeQRCodePNG(dataURI)
	if err != nil {
		return "", err
	}
	img, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		return "", fmt.Errorf("decode qrcode PNG: %w", err)
	}
	matrix, err := decodeQRMatrix(img)
	if err != nil {
		return "", err
	}
	return renderQRMatrix(matrix), nil
}

func decodeQRMatrix(img image.Image) ([][]bool, error) {
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return nil, fmt.Errorf("qrcode image is empty")
	}

	minX, minY := b.Max.X, b.Max.Y
	maxX, maxY := b.Min.X-1, b.Min.Y-1
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if isDarkColor(img.At(x, y)) {
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if maxX < minX || maxY < minY {
		return nil, fmt.Errorf("qrcode image has no dark pixels")
	}

	boxW := maxX - minX + 1
	boxH := maxY - minY + 1
	// The top row of the dark bounding box starts with the 7-module finder pattern.
	run := 0
	for x := minX; x <= maxX && isDarkColor(img.At(x, minY)); x++ {
		run++
	}
	if run == 0 {
		return nil, fmt.Errorf("qrcode finder pattern not found")
	}
	moduleSize := float64(run) / 7.0
	estimate := (float64(boxW) + float64(boxH)) / 2.0 / moduleSize

	type candidate struct {
		size int
		dist float64
	}
	var candidates []candidate
	for size := 21; size <= 177; size += 4 {
		candidates = append(candidates, candidate{size: size, dist: math.Abs(float64(size) - estimate)})
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].dist < candidates[j].dist })

	for i := 0; i < len(candidates) && i < 3; i++ {
		size := candidates[i].size
		matrix := sampleQRMatrix(img, minX, minY, boxW, boxH, size)
		if validQRMatrix(matrix) {
			return matrix, nil
		}
	}
	return nil, fmt.Errorf("could not locate QR modules (estimated %d)", int(math.Round(estimate)))
}

func sampleQRMatrix(img image.Image, minX, minY, boxW, boxH, size int) [][]bool {
	matrix := make([][]bool, size)
	for row := 0; row < size; row++ {
		matrix[row] = make([]bool, size)
		sampleY := minY + int(math.Floor((float64(row)+0.5)*float64(boxH)/float64(size)))
		for col := 0; col < size; col++ {
			sampleX := minX + int(math.Floor((float64(col)+0.5)*float64(boxW)/float64(size)))
			matrix[row][col] = isDarkColor(img.At(sampleX, sampleY))
		}
	}
	return matrix
}

func validQRMatrix(matrix [][]bool) bool {
	size := len(matrix)
	if size < 21 || (size-21)%4 != 0 {
		return false
	}
	if !checkFinderPattern(matrix, 0, 0) ||
		!checkFinderPattern(matrix, size-7, 0) ||
		!checkFinderPattern(matrix, 0, size-7) {
		return false
	}
	for x := 8; x <= size-9; x++ {
		if matrix[6][x] != (x%2 == 0) {
			return false
		}
	}
	for y := 8; y <= size-9; y++ {
		if matrix[y][6] != (y%2 == 0) {
			return false
		}
	}
	return true
}

func checkFinderPattern(matrix [][]bool, ox, oy int) bool {
	size := len(matrix)
	if ox < 0 || oy < 0 || ox+7 > size || oy+7 > size {
		return false
	}
	for y := 0; y < 7; y++ {
		for x := 0; x < 7; x++ {
			dark := x == 0 || x == 6 || y == 0 || y == 6 || (x >= 2 && x <= 4 && y >= 2 && y <= 4)
			if matrix[oy+y][ox+x] != dark {
				return false
			}
		}
	}
	return true
}

func isDarkColor(c color.Color) bool {
	r, g, b, a := c.RGBA()
	if a == 0 {
		return false
	}
	if a < 0xffff {
		// Composite transparent pixels over a white background.
		white := uint32(0xffff - a)
		r += white
		g += white
		b += white
		if r > 0xffff {
			r = 0xffff
		}
		if g > 0xffff {
			g = 0xffff
		}
		if b > 0xffff {
			b = 0xffff
		}
	}
	luma := (299*r + 587*g + 114*b) / 1000
	return luma < 0x8000
}

func renderQRMatrix(matrix [][]bool) string {
	// Two modules of quiet zone keep the code compact enough for SSH terminals.
	const quiet = 2
	m := len(matrix)
	width := m + quiet*2
	height := width
	if height%2 == 1 {
		height++ // extra white row at the bottom so rows pair evenly
	}
	darkAt := func(x, y int) bool {
		x -= quiet
		y -= quiet
		if x < 0 || y < 0 || x >= m || y >= m {
			return false
		}
		return matrix[y][x]
	}

	var b strings.Builder
	for y := 0; y < height; y += 2 {
		lastFg, lastBg := -1, -1
		for x := 0; x < width; x++ {
			// Render each cell as an upper half block whose foreground is the
			// top module and whose background is the bottom module. Using the
			// cell background for the lower module avoids gaps caused by the
			// terminal's line-height.
			fg := 37 // white top module
			if darkAt(x, y) {
				fg = 30 // black top module
			}
			bg := 47 // white bottom module
			if darkAt(x, y+1) {
				bg = 40 // black bottom module
			}
			if fg != lastFg || bg != lastBg {
				b.WriteString("\x1b[")
				b.WriteString(strconv.Itoa(fg))
				b.WriteByte(';')
				b.WriteString(strconv.Itoa(bg))
				b.WriteByte('m')
				lastFg, lastBg = fg, bg
			}
			b.WriteRune('▀')
		}
		b.WriteString("\x1b[0m\n")
	}
	return b.String()
}
