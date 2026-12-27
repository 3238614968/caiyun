package slider

import (
	"context"
	"image"
	"image/color"
	"testing"
)

// Expected coordinates were also checked by extracting and executing only
// solve_slide_png from the supplied mall_rush_split.py with PIL/NumPy. No
// reference module imports, account files, browser or network code ran.
func TestSolveExchangeExtractedPythonOffsets(t *testing.T) {
	base := []uint8{5, 44, 22, 87, 12, 99, 31, 105, 48, 16, 77, 63, 14, 118}
	tests := []struct {
		name                   string
		picture, puzzle, alpha []uint8
		want                   int
	}{
		{"excluded rightmost", []uint8{0, 10, 35, 80, 150, 255}, []uint8{80, 150, 255, 0}, nil, 2},
		{"first equal peak", []uint8{0, 10, 30, 0, 10, 30, 0, 10}, []uint8{0, 10, 30, 99}, nil, 0},
		{"cropped left margin", base, []uint8{0, 0, 99, 31, 105, 48, 0, 0}, []uint8{0, 0, 255, 255, 255, 255, 0, 0}, 5},
		{"valid zero with margin", base, []uint8{0, 0, 5, 44, 22, 87, 0, 0}, []uint8{0, 0, 255, 255, 255, 255, 0, 0}, 0},
	}
	encode := func(values, alpha []uint8) string {
		img := image.NewNRGBA(image.Rect(0, 0, len(values), 1))
		for x, value := range values {
			a := uint8(255)
			if alpha != nil {
				a = alpha[x]
			}
			img.SetNRGBA(x, 0, color.NRGBA{R: value, G: value, B: value, A: a})
		}
		return exchangeTestEncode(t, img)
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result, err := SolveExchange(context.Background(), Request{Picture: encode(test.picture, nil), Puzzle: encode(test.puzzle, test.alpha), PictureWidth: 680})
			if err != nil || result.Offset != test.want {
				t.Fatalf("offset result=%+v err=%v, Python reference=%d", result, err, test.want)
			}
		})
	}
}
