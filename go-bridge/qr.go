package main

import (
	"fmt"
	"strings"
)

// qrModules returns the module matrix (true = dark) of an ISO/IEC 18004 QR
// code for data: byte mode, error correction level L, versions 1-10, mask 0.
// It returns nil when data is empty or exceeds the capacity.
func qrModules(data string) [][]bool {
	raw := []byte(data)
	ver, totalCW, eccCW, blocks := pickQRVersionL(len(raw))
	if len(raw) == 0 || ver == 0 {
		return nil
	}
	codewords := qrInterleave(qrDataCodewords(raw, ver, totalCW-eccCW*blocks), eccCW, blocks)
	mat := newQRMatrix(ver)
	mat.drawFunctionPatterns(ver)
	mat.placeData(codewords)
	mat.drawFormatBits()
	return mat.modules()
}

// encodeQRSvg renders a compact, zero-dependency QR Code SVG for WireGuard
// peer .conf strings. Returns "" if data exceeds capacity.
func encodeQRSvg(data string) string {
	mat := qrModules(data)
	if mat == nil {
		return ""
	}
	size := len(mat)
	var sb strings.Builder
	// ISO/IEC 18004 asks for a 4-module light margin; several phone scanners
	// fail to find the code with less.
	quiet := 4
	svgSize := size + quiet*2
	fmt.Fprintf(&sb, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="180" height="180" style="background:#fff;border-radius:6px"><path fill="#000" d="`, svgSize, svgSize)
	for r := 0; r < size; r++ {
		for c := 0; c < size; c++ {
			if mat[r][c] {
				fmt.Fprintf(&sb, "M%d,%dh1v1h-1z", c+quiet, r+quiet)
			}
		}
	}
	sb.WriteString(`"/></svg>`)
	return sb.String()
}

// qrDataCodewords builds the byte-mode data codewords: mode, length, data,
// terminator and pad bytes up to dataCW codewords.
func qrDataCodewords(raw []byte, ver, dataCW int) []byte {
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
	return cw
}

// qrInterleave splits the data codewords into blocks (the shorter ones
// first), adds Reed-Solomon codewords to each and interleaves the result.
func qrInterleave(cw []byte, eccCW, blocks int) []byte {
	longBlocks := len(cw) % blocks
	shortSize := len(cw) / blocks
	dataBlocks := make([][]byte, blocks)
	eccBlocks := make([][]byte, blocks)
	pos := 0
	for i := 0; i < blocks; i++ {
		sz := shortSize
		if i >= blocks-longBlocks {
			sz++
		}
		dataBlocks[i] = cw[pos : pos+sz]
		eccBlocks[i] = qrReedSolomon(dataBlocks[i], eccCW)
		pos += sz
	}
	out := make([]byte, 0, len(cw)+eccCW*blocks)
	for col := 0; col <= shortSize; col++ {
		for i := 0; i < blocks; i++ {
			if col < len(dataBlocks[i]) {
				out = append(out, dataBlocks[i][col])
			}
		}
	}
	for col := 0; col < eccCW; col++ {
		for i := 0; i < blocks; i++ {
			out = append(out, eccBlocks[i][col])
		}
	}
	return out
}

// qrMatrix holds one value per module, indexed [row][column]: -1 not set
// yet, 0/1 light/dark data, 2/3 light/dark function pattern.
type qrMatrix [][]int8

func newQRMatrix(ver int) qrMatrix {
	size := ver*4 + 17
	mat := make(qrMatrix, size)
	for i := range mat {
		mat[i] = make([]int8, size)
		for j := range mat[i] {
			mat[i][j] = -1
		}
	}
	return mat
}

func (mat qrMatrix) setFunc(r, c int, dark bool) {
	if r < 0 || r >= len(mat) || c < 0 || c >= len(mat) {
		return
	}
	mat[r][c] = 2
	if dark {
		mat[r][c] = 3
	}
}

// reserve marks a module as a function module without changing one that is
// already set; the format bits are written there after the data.
func (mat qrMatrix) reserve(r, c int) {
	if mat[r][c] == -1 {
		mat[r][c] = 2
	}
}

func (mat qrMatrix) drawFinder(r, c int) {
	for dr := -1; dr <= 7; dr++ {
		for dc := -1; dc <= 7; dc++ {
			dark := dr >= 0 && dr <= 6 && dc >= 0 && dc <= 6 &&
				(dr == 0 || dr == 6 || dc == 0 || dc == 6 || (dr >= 2 && dr <= 4 && dc >= 2 && dc <= 4))
			mat.setFunc(r+dr, c+dc, dark)
		}
	}
}

func (mat qrMatrix) drawFunctionPatterns(ver int) {
	size := len(mat)
	mat.drawFinder(0, 0)
	mat.drawFinder(0, size-7)
	mat.drawFinder(size-7, 0)
	for i := 8; i < size-8; i++ {
		mat.setFunc(6, i, i%2 == 0)
		mat.setFunc(i, 6, i%2 == 0)
	}
	mat.setFunc(size-8, 8, true) // the module that is always dark
	for i := 0; i < 9; i++ {
		mat.reserve(8, i)
		mat.reserve(i, 8)
	}
	for i := 0; i < 8; i++ {
		mat.reserve(8, size-1-i)
		mat.reserve(size-1-i, 8)
	}
	mat.drawAlignmentPatterns(ver)
	if ver >= 7 {
		vInfo := qrVersionInfo(ver)
		for i := 0; i < 18; i++ {
			dark := ((vInfo >> i) & 1) == 1
			mat.setFunc(size-11+(i%3), i/3, dark)
			mat.setFunc(i/3, size-11+(i%3), dark)
		}
	}
}

// drawAlignmentPatterns draws a pattern on every pair of the version's
// centre coordinates except the three that lie under a finder pattern.
// Centres on a timing line (versions 7 and up) are drawn: the pattern and
// the timing line agree there. Skipping them, as an "is this module already
// set" test did, shifts every data module that follows.
func (mat qrMatrix) drawAlignmentPatterns(ver int) {
	coords := qrAlignPos(ver)
	last := len(coords) - 1
	for i, r := range coords {
		for j, c := range coords {
			if (i == 0 && j == 0) || (i == 0 && j == last) || (i == last && j == 0) {
				continue
			}
			for dr := -2; dr <= 2; dr++ {
				for dc := -2; dc <= 2; dc++ {
					dark := dr == -2 || dr == 2 || dc == -2 || dc == 2 || (dr == 0 && dc == 0)
					mat.setFunc(r+dr, c+dc, dark)
				}
			}
		}
	}
}

// placeData writes the codeword bits into the free modules, in two-module
// columns from the bottom right upwards, with mask 0 ((row+column)%2 == 0).
func (mat qrMatrix) placeData(codewords []byte) {
	size := len(mat)
	bitIdx := 0
	totalBits := len(codewords) * 8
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
					bit = int((codewords[bitIdx/8] >> (7 - (bitIdx % 8))) & 1)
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
}

// qrFormatBitsL0 is the format information for level L (01) with mask 0
// (000), including its BCH bits and the fixed XOR mask.
const qrFormatBitsL0 = 0x77C4

// drawFormatBits writes both copies of the format information; bit 0 is the
// least significant. All coordinates are (row, column), like the data: the
// first copy runs down column 8 beside the top-left finder and then left
// along row 8, the second runs left along row 8 from the right edge and
// then down column 8 to the bottom edge.
func (mat qrMatrix) drawFormatBits() {
	size := len(mat)
	for i := 0; i < 15; i++ {
		dark := ((qrFormatBitsL0 >> i) & 1) == 1
		switch {
		case i < 6:
			mat.setFunc(i, 8, dark)
		case i == 6:
			mat.setFunc(7, 8, dark)
		case i == 7:
			mat.setFunc(8, 8, dark)
		case i == 8:
			mat.setFunc(8, 7, dark)
		default:
			mat.setFunc(8, 14-i, dark)
		}
		if i < 8 {
			mat.setFunc(8, size-1-i, dark)
		} else {
			mat.setFunc(size-15+i, 8, dark)
		}
	}
}

func (mat qrMatrix) modules() [][]bool {
	out := make([][]bool, len(mat))
	for r := range mat {
		out[r] = make([]bool, len(mat))
		for c := range mat[r] {
			out[r][c] = mat[r][c]&1 == 1
		}
	}
	return out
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
