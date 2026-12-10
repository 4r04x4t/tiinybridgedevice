package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// The reference matrices below were produced by an independent encoder,
// libqrencode 4.1.1 ("qrencode -8 -l L -v <version> -m 0 -t ASCII"), for
// fixed texts in byte mode at error correction level L. That encoder picks
// its own mask, so data modules are compared after removing each side's mask
// with the mask conditions of ISO/IEC 18004; function patterns and format
// bits are compared at the positions the standard gives, which this file
// lists by hand.
type qrReference struct {
	text    string
	version int
	mask    int
	rows    []string
}

const qrRefUnit = "tiiny-bridge QR test vector; "

// qrencode -8 -l L -v 1 -m 0 -t ASCII (libqrencode 4.1.1), 6 bytes; it chose mask 0.
var qrRefV1 = qrReference{
	text:    "router",
	version: 1,
	mask:    0,
	rows: []string{
		"#######...#.#.#######",
		"#.....#.....#.#.....#",
		"#.###.#.#.#...#.###.#",
		"#.###.#.....#.#.###.#",
		"#.###.#..#.##.#.###.#",
		"#.....#..###..#.....#",
		"#######.#.#.#.#######",
		"........#.#..........",
		"###.#####.#.###...#..",
		"#..#.......#.#.#..###",
		"#....##.#.##.###.#.##",
		"#...##...#.###.##..##",
		"##.#..###..#.###.#..#",
		"........###...##....#",
		"#######.##..#...#####",
		"#.....#.#.#...###..##",
		"#.###.#.###.#.#.##.##",
		"#.###.#..###.#..#..#.",
		"#.###.#.##.#.####.#.#",
		"#.....#.##.###.....#.",
		"#######.#.##.####..##",
	},
}

// qrencode -8 -l L -v 2 -m 0 -t ASCII (libqrencode 4.1.1), 24 bytes; it chose mask 0.
var qrRefV2 = qrReference{
	text:    "QR vector 13:\nzvajb wvxn",
	version: 2,
	mask:    0,
	rows: []string{
		"#######...#..###..#######",
		"#.....#..#.....##.#.....#",
		"#.###.#.#..#..#.#.#.###.#",
		"#.###.#..#..#.##..#.###.#",
		"#.###.#..#..#.##..#.###.#",
		"#.....#...###..#..#.....#",
		"#######.#.#.#.#.#.#######",
		"........#..#.#..#........",
		"###.#####...###..##...#..",
		".##....#.#.###..####.#.##",
		"..#.#.###.###.#.#.#...#.#",
		".##.#..####.##...#.#...##",
		"##.#####..##.#.#..##.#..#",
		"...#.#..#.##.##.#.#......",
		"#.##.##.#....#..#.##...##",
		".#.........#.##.....#....",
		"#.#.###..##.##.######...#",
		"........#.#######...#....",
		"#######.##.###..#.#.#####",
		"#.....#.#...##.##...#..#.",
		"#.###.#.#..###..#####....",
		"#.###.#..#.#..####.###...",
		"#.###.#.#...#.#..#.###..#",
		"#.....#.###.##..##.#...#.",
		"#######.#..###..##.###.##",
	},
}

// qrencode -8 -l L -v 7 -m 0 -t ASCII (libqrencode 4.1.1), 140 bytes; it chose mask 2.
var qrRefV7 = qrReference{
	text:    strings.Repeat(qrRefUnit, 20)[:140],
	version: 7,
	mask:    2,
	rows: []string{
		"#######..#####.#.#.#.....#..###..#..#.#######",
		"#.....#.###.##....###.#.#.#..#.....#..#.....#",
		"#.###.#...######..#.....#.########.#..#.###.#",
		"#.###.#.##.#.#.####.######....##...##.#.###.#",
		"#.###.#..##...#..#..######.#..###.###.#.###.#",
		"#.....#.##.#####.##.#...#.#......#....#.....#",
		"#######.#.#.#.#.#.#.#.#.#.#.#.#.#.#.#.#######",
		"..........###.#...###...##.####.##...........",
		"#####.###..#####..########....#...##.#.#.#.#.",
		"######..#..#....#...##.....#.####..###..###.#",
		"####.####.##.#.#######.##.#.....#.###.#..###.",
		"#..#...##.#.##..#.##....#.#.#.###..##.######.",
		"#####.####..#..#####..####....##.#...#......#",
		"#.#.#...#..##.#....#...#.#.#.###...###.#.#..#",
		"####.##....##.....###..##.##.#.#.##...#....#.",
		"..#.##.##.####.##.#..#.#...##..##...##.####.#",
		".#.##.###.#.#....##.###.#....##..#...#...#.#.",
		"#....#...#...#.#.#.......#...##.##.##..#..#.#",
		"#.#.#.#.#..##.......######.##....##.#.#..#.#.",
		"######....###..#.###...########.#..##.#.####.",
		".#.######..#.#.####.#####.##...#..########..#",
		"..#.#...#.#..#......#...##..###....##...#..##",
		".####.#.##..#########.#.#####..#.####.#.####.",
		"##..#...##.##.##....#...#..##..###..#...#.#..",
		"###.######.#####.#########...###.#..#####....",
		".####....#..#...#..####..#.######..###...##.#",
		".#.#..#.#####..##...##.#.#.#...##.#..#.#..##.",
		"###..#.#....##..######.##.#.#####..#..##.##..",
		"..#.#.#..###.#..#####..###.#.###....#..##..#.",
		"#.#.##.....###.....##..##..####..#..#....#..#",
		"#..##.##...##..####.......##.....##.##...##..",
		"...###.....###.#.##....##...##..#..#.#.####..",
		"#....###....#....##.......#....#.##..####..#.",
		"##.#.#.....#.#.#...####.#..####.......##.#.##",
		"....#.#..#.......#...#....##.#.#.#####..##.#.",
		".####...##.#..##....#..####.#.#.##.########..",
		"#..##.###......####.######...#...#..######.##",
		"........#..##.#..#..#...##..###.#...#...#.###",
		"#######.#.#.###...###.#.#.#.##.....##.#.#..#.",
		"#.....#....##.#.##..#...#..##..##...#...#####",
		"#.###.#.#..#####..#.#####....###....######...",
		"#.###.#.##..#...#.#.#...##....###......##.#..",
		"#.###.#.#####..##......####.#....##.##......#",
		"#.....#.##..#...######.#...#####.#.###.##.#..",
		"#######.#..#.#.##.##..###.#...##.....#.#.#.#.",
	},
}

// qrencode -8 -l L -v 10 -m 0 -t ASCII (libqrencode 4.1.1), 250 bytes; it chose mask 2.
var qrRefV10 = qrReference{
	text:    strings.Repeat(qrRefUnit, 20)[:250],
	version: 10,
	mask:    2,
	rows: []string{
		"#######..##.###..#.#.#####....#.....##....######..#######",
		"#.....#.####.#.####..##...#.#..#....#.#.#...#..#..#.....#",
		"#.###.#....#...#..#....###.####.#......##..#####..#.###.#",
		"#.###.#.##..##.#.###....#.....##...##....###...#..#.###.#",
		"#.###.#...#...#.#....###..#####....###.#.###...#..#.###.#",
		"#.....#.##.....#####.#...##...##.##..##....#.##...#.....#",
		"#######.#.#.#.#.#.#.#.#.#.#.#.#.#.#.#.#.#.#.#.#.#.#######",
		"..........#...#.#.#..#.#.##...#.####....######...........",
		"#####.####.##...#.###.....######...##.#...##.#.#.#.#.#.#.",
		".###.#...##.###....#....#..#.#####......#.###..###.#.##.#",
		"###..##.#.###...##.###.##......#.###.##.#.......####..##.",
		"#..#...##..#.#..#......###.######.#..####.#.#...########.",
		"##.#..##........##..##...###.###.#######.#.#.....##.....#",
		"###.#..#.#...#....##...######.#......#.####.##.###...##.#",
		"##..#.##..##..##.###...#####......######.#...###.##.##...",
		"#...##....#..###..#.#....#..######.....##.###..##...###..",
		"#####.#..#.##..####.#..#.##..#.#....#.##..#..##...#....#.",
		".....#.#......#......####..#.####..###...##.#...##.##.#.#",
		".#.##.###..#.##..####.#.#.##.......#######...####.##..##.",
		"##.....####.#.#.##..###.##.##.#.##...#..###.#####..####..",
		"###.####..##.##..##....#####..##..###.....##......#..#.#.",
		"#.#..#..#......#...##.#.##...###...###..###....###.#...##",
		"#.#...###..####...#.##.###.###..#.#...##...#.##.###..###.",
		"..#..#...###.#.#..###...#...#...#.#...###.####.###.####.#",
		".#....##...#...######........###...####...##.......#....#",
		"##..##..#####.#..#.#...###..###....##..#.###....##.##...#",
		"#...#########..#..##..##..######.##...#..#.#....########.",
		"..###...#.#..#...###.####.#...#.####.....#####..#...###..",
		"##.##.#.##..##.##.#.#.#...#.#.#....##.#...##.#.##.#.#..#.",
		"#####...#.##.###.###.#.####...####..#.....#.#...#...#####",
		".#########.##.###...##..#######.###.####........########.",
		".####...####...#.##...###..#...###......#####..#..##..###",
		"#...###....##..######....#....##.####.#...##....#..##....",
		"..#.#...#.#.#.##......#.#.....##.#.#.#.######.....##.##.#",
		".###.##...####...##.###.##...###.####.#.#..####.#......#.",
		"...#...#.##.#..####....##.##.##.#....#.######.##.#######.",
		".#..#.#.##.#####..##.#..##.#####.#.###...#.#.##...###...#",
		"#.#.....##.#.#..#....###...#.##.#...##...##....#.#...#.##",
		"#######.#####..#####.#...####.#..######.......#..#.....##",
		"####.#..##.###..#....###.#.#....##......###.##.#..#.###..",
		"...####.##.#.##.###.##...##.####.####......#.##.#...##...",
		".#.#...########....#.#####.....#...###..###..#..#.#....##",
		"##.##.###..###..##...#..#.#####.#.#..###...#.##..#..####.",
		"#.#.#..###....##...#...##...#..##.#...#...#.##.#..##.##..",
		"##.##.#########..#.###.#..###.......###...##.....#.......",
		".##.......##......##...##.#..##.#...#..#.###...###....###",
		"#.#..###.#.#........#...###..##..####.##.#.##...##....##.",
		"#####....#####.#.##..#..###.....##....###...##.#.###.###.",
		"......#...##.#..#####..#..######.#.###...###..#.########.",
		"........#.###......#.######...#.....##...##....##...###.#",
		"#######.#.####.##.###.##.##.#.##..###.###..#..#.#.#.####.",
		"#.....#...####..#.###...#.#...###.##...####.###.#...###.#",
		"#.###.#.###.#.#..##....##.######..#####..##....######....",
		"#.###.#.##...#.#.######.#.#...#.#...##.##.#.##....#.#....",
		"#.###.#.###..#...##.##.##.#..##...#.###......######..##..",
		"#.....#.##.#..##.#####..##.#.##.##...#.#######..#..##.#..",
		"#######.##.##########....#.#.###.####....###.#.##.#.#..#.",
	},
}

var qrReferences = []qrReference{qrRefV1, qrRefV2, qrRefV7, qrRefV10}

// qrMaskConditions are the data mask patterns 000 to 111 of ISO/IEC 18004
// (i is the row, j the column); a module is inverted where the condition holds.
var qrMaskConditions = [8]func(i, j int) bool{
	func(i, j int) bool { return (i+j)%2 == 0 },
	func(i, j int) bool { return i%2 == 0 },
	func(i, j int) bool { return j%3 == 0 },
	func(i, j int) bool { return (i+j)%3 == 0 },
	func(i, j int) bool { return (i/2+j/3)%2 == 0 },
	func(i, j int) bool { return (i*j)%2+(i*j)%3 == 0 },
	func(i, j int) bool { return ((i*j)%2+(i*j)%3)%2 == 0 },
	func(i, j int) bool { return ((i+j)%2+(i*j)%3)%2 == 0 },
}

// qrFormatWordsL are the 15 format information bits for level L and masks 0
// to 7, most significant bit first (ISO/IEC 18004, format information table).
var qrFormatWordsL = [8]string{
	"111011111000100", "111001011110011", "111110110101010", "111100010011101",
	"110011000101111", "110001100011000", "110110001000001", "110100101110110",
}

// qrFormatBitPositions returns {row, column} of format bit number bit (0 is
// the least significant) in both copies, as drawn in the standard: the first
// copy runs down column 8 beside the top-left finder and then left along
// row 8; the second runs left along row 8 from the right edge and then down
// column 8 to the bottom edge.
func qrFormatBitPositions(size, bit int) (first, second [2]int) {
	switch {
	case bit <= 5:
		first = [2]int{bit, 8}
	case bit == 6:
		first = [2]int{7, 8}
	case bit == 7:
		first = [2]int{8, 8}
	case bit == 8:
		first = [2]int{8, 7}
	default:
		first = [2]int{8, 14 - bit}
	}
	if bit <= 7 {
		return first, [2]int{8, size - 1 - bit}
	}
	return first, [2]int{size - 15 + bit, 8}
}

// qrAlignmentCoordinates are the centre coordinates from the alignment
// pattern table of the standard for the versions under test.
var qrAlignmentCoordinates = map[int][]int{1: nil, 2: {6, 18}, 7: {6, 22, 38}, 10: {6, 28, 50}}

// qrAlignmentCentres pairs the coordinates up, leaving out the three
// positions taken by finder patterns. Centres on the timing lines stay.
func qrAlignmentCentres(version int) [][2]int {
	coords := qrAlignmentCoordinates[version]
	var centres [][2]int
	for i, r := range coords {
		for j, c := range coords {
			last := len(coords) - 1
			if (i == 0 && j == 0) || (i == 0 && j == last) || (i == last && j == 0) {
				continue
			}
			centres = append(centres, [2]int{r, c})
		}
	}
	return centres
}

type qrRegion int

const (
	qrData qrRegion = iota
	qrFunction
	qrFormat
)

// qrRegions classifies every module of a symbol from the layout rules of
// the standard alone.
func qrRegions(version int) [][]qrRegion {
	size := version*4 + 17
	regions := make([][]qrRegion, size)
	for r := range regions {
		regions[r] = make([]qrRegion, size)
	}
	fill := func(r0, r1, c0, c1 int, kind qrRegion) {
		for r := r0; r <= r1; r++ {
			for c := c0; c <= c1; c++ {
				regions[r][c] = kind
			}
		}
	}
	fill(6, 6, 0, size-1, qrFunction) // timing row
	fill(0, size-1, 6, 6, qrFunction) // timing column
	for _, centre := range qrAlignmentCentres(version) {
		fill(centre[0]-2, centre[0]+2, centre[1]-2, centre[1]+2, qrFunction)
	}
	if version >= 7 { // version information beside two finders
		fill(0, 5, size-11, size-9, qrFunction)
		fill(size-11, size-9, 0, 5, qrFunction)
	}
	fill(0, 7, 0, 7, qrFunction)           // finders with separators
	fill(0, 7, size-8, size-1, qrFunction) //
	fill(size-8, size-1, 0, 7, qrFunction) //
	for bit := 0; bit < 15; bit++ {
		first, second := qrFormatBitPositions(size, bit)
		regions[first[0]][first[1]] = qrFormat
		regions[second[0]][second[1]] = qrFormat
	}
	regions[size-8][8] = qrFunction // the module that is always dark
	return regions
}

func (ref qrReference) dark(r, c int) bool { return ref.rows[r][c] == '#' }

// The test's own layout tables are checked against the reference encoder
// first: its format bits must sit where qrFormatBitPositions says.
func TestQRReferenceVectorsAgreeWithTheSpecTables(t *testing.T) {
	for _, ref := range qrReferences {
		size := ref.version*4 + 17
		if len(ref.rows) != size || len(ref.rows[0]) != size {
			t.Fatalf("version %d reference is not %dx%d", ref.version, size, size)
		}
		word := qrFormatWordsL[ref.mask]
		for bit := 0; bit < 15; bit++ {
			want := word[14-bit] == '1'
			first, second := qrFormatBitPositions(size, bit)
			if ref.dark(first[0], first[1]) != want || ref.dark(second[0], second[1]) != want {
				t.Fatalf("version %d reference: format bit %d does not sit at %v and %v", ref.version, bit, first, second)
			}
		}
		if !ref.dark(size-8, 8) {
			t.Fatalf("version %d reference lacks the dark module", ref.version)
		}
	}
}

func TestQRMatrixMatchesReferenceEncoder(t *testing.T) {
	for _, ref := range qrReferences {
		got := qrModules(ref.text)
		size := ref.version*4 + 17
		if len(got) != size {
			t.Fatalf("version %d: matrix has %d rows, want %d", ref.version, len(got), size)
		}
		regions := qrRegions(ref.version)
		var wrong []string
		for r := 0; r < size; r++ {
			for c := 0; c < size; c++ {
				want, kind := ref.dark(r, c), "function pattern"
				switch regions[r][c] {
				case qrFormat:
					continue // checked bit by bit in the next test
				case qrData:
					// Same codeword bit once both masks are taken off.
					kind = "data"
					want = want != qrMaskConditions[ref.mask](r, c) != qrMaskConditions[0](r, c)
				}
				if got[r][c] != want {
					wrong = append(wrong, fmt.Sprintf("%s (%d,%d)", kind, r, c))
				}
			}
		}
		if len(wrong) > 0 {
			t.Errorf("version %d: %d modules differ from the reference, first: %s", ref.version, len(wrong), strings.Join(wrong[:min(len(wrong), 6)], ", "))
		}
	}
}

func TestQRFormatBitsSitWhereTheStandardPutsThem(t *testing.T) {
	word := qrFormatWordsL[0] // the encoder always uses level L with mask 0
	for _, ref := range qrReferences {
		got := qrModules(ref.text)
		size := len(got)
		for bit := 0; bit < 15; bit++ {
			want := word[14-bit] == '1'
			first, second := qrFormatBitPositions(size, bit)
			if got[first[0]][first[1]] != want {
				t.Errorf("version %d: format bit %d at row %d, column %d is %v, want %v", ref.version, bit, first[0], first[1], !want, want)
			}
			if got[second[0]][second[1]] != want {
				t.Errorf("version %d: format bit %d at row %d, column %d is %v, want %v", ref.version, bit, second[0], second[1], !want, want)
			}
		}
		if !got[size-8][8] {
			t.Errorf("version %d: the dark module at row %d, column 8 is light", ref.version, size-8)
		}
	}
}

func TestQRAlignmentPatternsIncludeThoseOnTheTimingLines(t *testing.T) {
	pattern := []string{"#####", "#...#", "#.#.#", "#...#", "#####"}
	wantCentres := map[int]int{1: 0, 2: 1, 7: 6, 10: 6}
	for _, ref := range qrReferences {
		got := qrModules(ref.text)
		centres := qrAlignmentCentres(ref.version)
		if len(centres) != wantCentres[ref.version] {
			t.Fatalf("version %d: test lists %d alignment patterns, want %d", ref.version, len(centres), wantCentres[ref.version])
		}
		for _, centre := range centres {
			wrong := 0
			for dr := -2; dr <= 2; dr++ {
				for dc := -2; dc <= 2; dc++ {
					if want := pattern[dr+2][dc+2] == '#'; got[centre[0]+dr][centre[1]+dc] != want {
						wrong++
					}
				}
			}
			if wrong > 0 {
				t.Errorf("version %d: no alignment pattern centred on row %d, column %d (%d of 25 modules differ)", ref.version, centre[0], centre[1], wrong)
			}
		}
	}
}

// Published worked example ("HELLO WORLD", version 1-M): 16 data codewords
// and their 10 error correction codewords.
func TestQRReedSolomonKnownVector(t *testing.T) {
	data := []byte{32, 91, 11, 120, 209, 114, 220, 77, 67, 64, 236, 17, 236, 17, 236, 17}
	want := []byte{196, 35, 39, 119, 235, 215, 231, 226, 93, 23}
	if got := qrReedSolomon(data, 10); !bytes.Equal(got, want) {
		t.Fatalf("error correction codewords = %v, want %v", got, want)
	}
}

func TestQRSvgDrawsEveryDarkModuleOnce(t *testing.T) {
	modules := qrModules(qrRefV1.text)
	dark := 0
	for _, row := range modules {
		for _, isDark := range row {
			if isDark {
				dark++
			}
		}
	}
	svg := encodeQRSvg(qrRefV1.text)
	if got := strings.Count(svg, "h1v1h-1z"); got != dark || !strings.HasPrefix(svg, "<svg") {
		t.Fatalf("SVG draws %d modules, matrix has %d dark ones", got, dark)
	}
	assertQRQuietZone(t, svg, modules)
	if encodeQRSvg("") != "" || encodeQRSvg(strings.Repeat("x", 272)) != "" || qrModules(strings.Repeat("x", 272)) != nil {
		t.Fatal("data outside the supported capacity must give no QR code")
	}
}

// assertQRQuietZone checks that the SVG puts the 4-module quiet zone of
// ISO/IEC 18004 around the matrix: the view box is 8 modules wider than the
// matrix and every drawn module is the dark matrix module 4 rows and 4
// columns up and to the left.
func assertQRQuietZone(t *testing.T, svg string, modules [][]bool) {
	t.Helper()
	const quiet = 4
	size := len(modules)
	if want := fmt.Sprintf(`viewBox="0 0 %d %d"`, size+2*quiet, size+2*quiet); !strings.Contains(svg, want) {
		t.Fatalf("SVG lacks %s for a %d-module matrix with a %d-module quiet zone: %.120s", want, size, quiet, svg)
	}
	for _, cell := range strings.Split(svg, "M")[1:] {
		var x, y int
		if _, err := fmt.Sscanf(cell, "%d,%d", &x, &y); err != nil {
			continue
		}
		c, r := x-quiet, y-quiet
		if r < 0 || c < 0 || r >= size || c >= size || !modules[r][c] {
			t.Fatalf("module drawn at (%d,%d) is not a dark matrix module behind a %d-module quiet zone", x, y, quiet)
		}
	}
}
