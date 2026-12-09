package main

import (
	"fmt"
	"strings"
)

// encodeQRSvg renders a compact, zero-dependency ISO/IEC 18004 QR Code SVG (Byte mode, ECC-L, versions 1-10)
// for WireGuard peer .conf strings. Returns "" if data exceeds capacity.
func encodeQRSvg(data string) string {
	raw := []byte(data)
	if len(raw) == 0 || len(raw) > 271 {
		return ""
	}
	ver, totalCW, eccCW, blocks := pickQRVersionL(len(raw))
	if ver == 0 {
		return ""
	}
	// Build byte-mode data codewords
	dataCW := totalCW - eccCW*blocks
	bits := make([]int, 0, dataCW*8)
	appendBits := func(val, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, (val>>i)&1)
		}
	}
	appendBits(0b0100, 4) // Byte mode
	ccLen := 8
	if ver >= 10 {
		ccLen = 16
	}
	appendBits(len(raw), ccLen)
	for _, b := range raw {
		appendBits(int(b), 8)
	}
	if len(bits)+4 <= dataCW*8 {
		appendBits(0, 4)
	}
	for len(bits)%8 != 0 {
		bits = append(bits, 0)
	}
	cw := make([]byte, 0, dataCW)
	for i := 0; i < len(bits); i += 8 {
		var v byte
		for j := 0; j < 8; j++ {
			v = (v << 1) | byte(bits[i+j])
		}
		cw = append(cw, v)
	}
	pad := []byte{0xEC, 0x11}
	for i := 0; len(cw) < dataCW; i++ {
		cw = append(cw, pad[i%2])
	}

	// Split into blocks & compute RS ECC
	b1, b2 := blocks, 0
	if blocks > 1 && dataCW%blocks != 0 {
		b2 = dataCW % blocks
		b1 = blocks - b2
	}
	s1 := dataCW / blocks
	dataBlocks := make([][]byte, blocks)
	eccBlocks := make([][]byte, blocks)
	pos := 0
	for i := 0; i < blocks; i++ {
		sz := s1
		if i >= b1 {
			sz++
		}
		dataBlocks[i] = cw[pos : pos+sz]
		eccBlocks[i] = qrReedSolomon(dataBlocks[i], eccCW)
		pos += sz
	}

	// Interleave data and ECC codewords
	finalCW := make([]byte, 0, totalCW)
	maxD := s1
	if b2 > 0 {
		maxD++
	}
	for col := 0; col < maxD; col++ {
		for i := 0; i < blocks; i++ {
			if col < len(dataBlocks[i]) {
				finalCW = append(finalCW, dataBlocks[i][col])
			}
		}
	}
	for col := 0; col < eccCW; col++ {
		for i := 0; i < blocks; i++ {
			finalCW = append(finalCW, eccBlocks[i][col])
		}
	}

	size := ver*4 + 17
	mat := make([][]int8, size) // -1 unset, 0 light, 1 dark, 2/3 reserved
	for i := range mat {
		mat[i] = make([]int8, size)
		for j := range mat[i] {
			mat[i][j] = -1
		}
	}
	setFunc := func(r, c int, dark bool) {
		if r >= 0 && r < size && c >= 0 && c < size {
			if dark {
				mat[r][c] = 3
			} else {
				mat[r][c] = 2
			}
		}
	}
	drawFinder := func(r, c int) {
		for dr := -1; dr <= 7; dr++ {
			for dc := -1; dc <= 7; dc++ {
				dark := dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6 &&
					(dr == 0 || dr == 6 || dc == 0 || dc == 6 || (dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4))
				setFunc(r+dr, c+dc, dark)
			}
		}
	}
	drawFinder(0, 0)
	drawFinder(0, size-7)
	drawFinder(size-7, 0)
	for i := 8; i < size-8; i++ {
		setFunc(6, i, i%2 == 0)
		setFunc(i, 6, i%2 == 0)
	}
	setFunc(size-8, 8, true)
	for i := 0; i < 9; i++ {
		if mat[8][i] == -1 {
			mat[8][i] = 2
		}
		if mat[i][8] == -1 {
			mat[i][8] = 2
		}
	}
	for i := 0; i < 8; i++ {
		if mat[8][size-1-i] == -1 {
			mat[8][size-1-i] = 2
		}
		if mat[size-1-i][8] == -1 {
			mat[size-1-i][8] = 2
		}
	}
	if ver >= 2 {
		ap := qrAlignPos(ver)
		for _, r := range ap {
			for _, c := range ap {
				if mat[r][c] != -1 {
					continue
				}
				for dr := -2; dr <= 2; dr++ {
					for dc := -2; dc <= 2; dc++ {
						dark := dr == -2 || dr == 2 || dc == -2 || dc == 2 || (dr == 0 && dc == 0)
						setFunc(r+dr, c+dc, dark)
					}
				}
			}
		}
	}
	if ver >= 7 {
		vInfo := qrVersionInfo(ver)
		for i := 0; i < 18; i++ {
			dark := ((vInfo >> i) & 1) == 1
			setFunc(size-11+(i%3), i/3, dark)
			setFunc(i/3, size-11+(i%3), dark)
		}
	}

	// Place data bits with mask 0 ((r+c)%2 == 0)
	bitIdx := 0
	totalBits := len(finalCW) * 8
	up := true
	for col := size - 1; col > 0; col -= 2 {
		if col == 6 {
			col--
		}
		for step := 0; step < size; step++ {
			r := step
			if up {
				r = size - 1 - step
			}
			for dc := 0; dc < 2; dc++ {
				c := col - dc
				if mat[r][c] != -1 {
					continue
				}
				var bit int
				if bitIdx < totalBits {
					bit = int((finalCW[bitIdx/8] >> (7 - (bitIdx % 8))) & 1)
					bitIdx++
				}
				if (r+c)%2 == 0 {
					bit ^= 1
				}
				mat[r][c] = int8(bit)
			}
		}
		up = !up
	}

	// Format info for ECC-L (01) + Mask 0 (000) -> 0b01000 -> BCH = 0x77C4
	const fmtBits = 0x77C4
	for i := 0; i < 15; i++ {
		dark := ((fmtBits >> i) & 1) == 1
		if i < 6 {
			setFunc(8, i, dark)
		} else if i == 6 {
			setFunc(8, 7, dark)
		} else if i == 7 {
			setFunc(8, 8, dark)
		} else if i == 8 {
			setFunc(7, 8, dark)
		} else {
			setFunc(14-i, 8, dark)
		}
		if i < 8 {
			setFunc(size-1-i, 8, dark)
		} else {
			setFunc(8, size-15+i, dark)
		}
	}

	var sb strings.Builder
	quiet := 2
	svgSize := size + quiet*2
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="180" height="180" style="background:#fff;border-radius:6px"><path fill="#000" d="`, svgSize, svgSize)
	for r := 0; r < size; r++ {
		for c := 0; c < size; c++ {
			if mat[r][c]&1 == 1 {
				fmt.Fprintf(&sb, "M%d,%dh1v1h-1z", c+quiet, r+quiet)
			}
		}
	}
	sb.WriteString(`"/></svg>`)
	return sb.String()
}

func pickQRVersionL(n int) (ver, totalCW, eccCW, blocks int) {
	// Version 1..10 ECC-L capacities (byte mode)
	table := [][5]int{
		{1, 17, 26, 7, 1},
		{2, 32, 44, 10, 1},
		{3, 53, 70, 15, 1},
		{4, 78, 100, 20, 1},
		{5, 106, 134, 26, 1},
		{6, 134, 172, 18, 2},
		{7, 154, 196, 20, 2},
		{8, 192, 242, 24, 2},
		{9, 230, 292, 30, 2},
		{10, 271, 346, 18, 4},
	}
	for _, row := range table {
		if n <= row[1] {
			return row[0], row[2], row[3], row[4]
		}
	}
	return 0, 0, 0, 0
}

func qrAlignPos(ver int) []int {
	tbl := map[int][]int{
		2: {6, 18}, 3: {6, 22}, 4: {6, 26}, 5: {6, 30}, 6: {6, 34},
		7: {6, 22, 38}, 8: {6, 24, 42}, 9: {6, 26, 46}, 10: {6, 28, 50},
	}
	return tbl[ver]
}

func qrVersionInfo(ver int) int {
	d := ver << 12
	rem := d
	for i := 17; i >= 12; i-- {
		if (rem>>i)&1 == 1 {
			rem ^= 0x1F25 << (i - 12)
		}
	}
	return d | rem
}

func qrReedSolomon(data []byte, eccLen int) []byte {
	gfExp := make([]int, 512)
	gfLog := make([]int, 256)
	x := 1
	for i := 0; i < 255; i++ {
		gfExp[i] = x
		gfLog[x] = i
		x <<= 1
		if x >= 256 {
			x ^= 0x11D
		}
	}
	for i := 255; i < 512; i++ {
		gfExp[i] = gfExp[i-255]
	}
	gfMul := func(a, b int) int {
		if a == 0 || b == 0 {
			return 0
		}
		return gfExp[gfLog[a]+gfLog[b]]
	}
	gen := []int{1}
	for i := 0; i < eccLen; i++ {
		next := make([]int, len(gen)+1)
		for j := 0; j < len(gen); j++ {
			next[j] ^= gen[j]
			next[j+1] ^= gfMul(gen[j], gfExp[i])
		}
		gen = next
	}
	res := make([]int, len(data)+eccLen)
	for i, b := range data {
		res[i] = int(b)
	}
	for i := 0; i < len(data); i++ {
		coef := res[i]
		if coef != 0 {
			for j := 0; j < len(gen); j++ {
				res[i+j] ^= gfMul(gen[j], coef)
			}
		}
	}
	out := make([]byte, eccLen)
	for i := 0; i < eccLen; i++ {
		out[i] = byte(res[len(data)+i])
	}
	return out
}

