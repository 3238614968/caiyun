package slider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"math"
	"math/rand"
	"strings"
	"testing"
	"time"
)

func TestSolveExchangeKnownOffsets(t *testing.T) {
	tests := []struct {
		name                           string
		width, height, offset, content int
		left, right                    int
		repeatedRows                   bool
	}{
		{"padded", 97, 31, 43, 19, 7, 5, false},
		{"fully opaque truncates last column", 161, 53, 72, 31, 0, 0, false},
		{"zero offset with left padding", 48, 4, 0, 7, 9, 2, false},
		{"maximum width", 4096, 1, 3071, 8, 4, 2, false},
		{"maximum height and last included offset", 7, 2048, 2, 4, 1, 2, true},
		{"maximum pixel count", 1024, 2048, 81, 9, 3, 1, true},
	}
	for i, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			picture := exchangeTestTexture(tt.width, tt.height, int64(100+i), tt.repeatedRows)
			puzzle := exchangeTestPuzzle(picture, tt.offset, tt.content, tt.left, tt.right)
			result, err := SolveExchange(context.Background(), Request{
				Picture: exchangeTestEncode(t, picture), Puzzle: exchangeTestEncode(t, puzzle),
			})
			if err != nil {
				t.Fatal(err)
			}
			wantWidth := tt.content
			if tt.right == 0 {
				wantWidth--
			}
			exchangeTestAssertMatch(t, result, tt.offset, tt.width, wantWidth)
		})
	}
}

func TestSolveExchangeIgnoresCoordinateMetadata(t *testing.T) {
	picture := exchangeTestTexture(127, 27, 201, false)
	puzzle := exchangeTestPuzzle(picture, 57, 23, 11, 5)
	pictureB64, puzzleB64 := exchangeTestEncode(t, picture), exchangeTestEncode(t, puzzle)
	for _, width := range []int{-900, 0, 1, 63, 99999999} {
		for _, top := range []int{-1000000, 1000000} {
			t.Run(fmt.Sprintf("width=%d/top=%d", width, top), func(t *testing.T) {
				result, err := SolveExchange(nil, Request{
					Picture: pictureB64, Puzzle: puzzleB64, PictureWidth: width, PuzzleTop: &top,
				})
				if err != nil {
					t.Fatal(err)
				}
				// Neither subtract nor add the eleven transparent columns.
				exchangeTestAssertMatch(t, result, 57, 127, 23)
			})
		}
	}
}

func TestSolveExchangeStraightRGBAndFullHeight(t *testing.T) {
	picture := exchangeTestTexture(91, 17, 301, false)
	// The background is never alpha-cropped, even at its outer columns.
	alphas := []uint8{0, 64, 127, 128, 200, 255}
	for y := 0; y < 17; y++ {
		for x := 0; x < 91; x++ {
			picture.Pix[picture.PixOffset(x, y)+3] = alphas[(x+y)%len(alphas)]
		}
	}
	puzzle := exchangeTestPuzzle(picture, 43, 17, 4, 5)
	for y := 0; y < 17; y++ {
		for x := 0; x < puzzle.Bounds().Dx(); x++ {
			a := uint8(127) // Must not extend the alpha >= 128 crop into either margin.
			if x >= 4 && x < 21 {
				a = alphas[(x+y)%len(alphas)]
				if y < 3 {
					a = 0 // Keep the RGB of fully transparent top rows; never crop Y.
				}
			}
			puzzle.Pix[puzzle.PixOffset(x, y)+3] = a
		}
	}
	// Pin the threshold exactly, including both crop endpoints.
	puzzle.Pix[puzzle.PixOffset(4, 16)+3] = 128
	puzzle.Pix[puzzle.PixOffset(20, 16)+3] = 128
	encoded := exchangeTestEncode(t, puzzle)
	result, err := SolveExchange(context.Background(), Request{
		Picture: exchangeTestEncode(t, picture), Puzzle: encoded,
	})
	if err != nil {
		t.Fatal(err)
	}
	exchangeTestAssertMatch(t, result, 43, 91, 17)

	decoded, err := decodeExchangeImage(context.Background(), encoded)
	if err != nil {
		t.Fatal(err)
	}
	raster, err := makeExchangeRaster(context.Background(), decoded, true)
	if err != nil {
		t.Fatal(err)
	}
	if raster.height != 17 || len(raster.gradient) != 16*17 {
		t.Fatalf("Y must remain uncropped: %dx%d, gradients=%d", raster.width, raster.height, len(raster.gradient))
	}
	// An independently calculated first-row difference includes hidden alpha=0
	// RGB; compositing against black or white would produce a different result.
	a, b := puzzle.NRGBAAt(4, 0), puzzle.NRGBAAt(5, 0)
	want := exchangeTestGray(b) - exchangeTestGray(a)
	if want < 0 {
		want = -want
	}
	if want == 0 || raster.gradient[0] != want {
		t.Fatalf("transparent RGB gradient=%g, want %g", raster.gradient[0], want)
	}
}

func TestSolveExchangeNoOpaqueColumnsKeepsCanvas(t *testing.T) {
	picture := exchangeTestTexture(63, 9, 401, false)
	puzzle := exchangeTestPuzzle(picture, 29, 11, 0, 0)
	for i := 3; i < len(puzzle.Pix); i += 4 {
		puzzle.Pix[i] = 127
	}
	result, err := SolveExchange(context.Background(), Request{
		Picture: exchangeTestEncode(t, picture), Puzzle: exchangeTestEncode(t, puzzle),
	})
	if err != nil {
		t.Fatal(err)
	}
	// The source does not crop at all if np.where(alpha >= 128) is empty.
	exchangeTestAssertMatch(t, result, 29, 63, 11)
}

func TestSolveExchangeReferenceLoopAndTies(t *testing.T) {
	t.Run("rightmost window excluded", func(t *testing.T) {
		picture := exchangeTestGrayImage([]uint8{0, 10, 35, 80, 150, 255}, 1)
		puzzle := exchangeTestGrayImage([]uint8{80, 150, 255, 0}, 1)
		result, err := SolveExchange(context.Background(), Request{
			Picture: exchangeTestEncode(t, picture), Puzzle: exchangeTestEncode(t, puzzle),
		})
		if err != nil {
			t.Fatal(err)
		}
		// There is an exact match at 3, but range(5-2) only searches 0, 1, 2.
		if result.Offset != 2 || result.PuzzleWidth != 3 || result.Confidence >= 1 {
			t.Fatalf("unexpected reference boundary result: %+v", result)
		}
	})
	t.Run("first equal maximum wins", func(t *testing.T) {
		picture := exchangeTestGrayImage([]uint8{0, 10, 30, 0, 10, 30, 0, 10}, 1)
		puzzle := exchangeTestGrayImage([]uint8{0, 10, 30, 99}, 1)
		result, err := SolveExchange(context.Background(), Request{
			Picture: exchangeTestEncode(t, picture), Puzzle: exchangeTestEncode(t, puzzle),
		})
		if err != nil {
			t.Fatal(err)
		}
		exchangeTestAssertMatch(t, result, 0, 8, 3)
	})
}

func TestSolveExchangeIndependentReference(t *testing.T) {
	rng := rand.New(rand.NewSource(503))
	for i := 0; i < 64; i++ {
		t.Run(fmt.Sprintf("sample-%02d", i), func(t *testing.T) {
			height := 1 + rng.Intn(18)
			picture := exchangeTestTexture(30+rng.Intn(70), height, int64(600+i), false)
			puzzle := exchangeTestTexture(5+rng.Intn(13), height, int64(900+i), false)
			for j := 3; j < len(picture.Pix); j += 4 {
				picture.Pix[j] = uint8(rng.Intn(256))
			}
			for j := 3; j < len(puzzle.Pix); j += 4 {
				switch i % 4 {
				case 0:
					puzzle.Pix[j] = 127
				case 1:
					puzzle.Pix[j] = 255
				default:
					puzzle.Pix[j] = []uint8{0, 127, 128, 255}[rng.Intn(4)]
				}
			}
			want, err := exchangeTestReference(picture, puzzle)
			if err != nil {
				t.Fatal(err)
			}
			got, err := SolveExchange(context.Background(), Request{
				Picture: exchangeTestEncode(t, picture), Puzzle: exchangeTestEncode(t, puzzle), PictureWidth: 1,
			})
			if err != nil {
				t.Fatal(err)
			}
			if got.Offset != want.Offset || got.PictureWidth != want.PictureWidth || got.PuzzleWidth != want.PuzzleWidth {
				t.Fatalf("got %+v, independent reference %+v", got, want)
			}
			// The direct reference uses float32 reductions, while production uses
			// float64 accumulation. Reduction order also varies between NumPy builds.
			if math.Abs(got.Confidence-want.Confidence) > 5e-5 {
				t.Fatalf("confidence %.10f, reference %.10f", got.Confidence, want.Confidence)
			}
		})
	}
}

func TestSolveExchangeBase64Variants(t *testing.T) {
	picture := exchangeTestTexture(73, 11, 1001, false)
	puzzle := exchangeTestPuzzle(picture, 31, 13, 3, 4)
	pictureData, puzzleData := exchangeTestPNG(t, picture), exchangeTestPNG(t, puzzle)
	// Force padding so the raw-base64 case actually exercises the fallback.
	if len(pictureData)%3 == 0 {
		pictureData = append(pictureData, 0)
	}
	if len(puzzleData)%3 == 0 {
		puzzleData = append(puzzleData, 0)
	}
	pictureB64 := base64.StdEncoding.EncodeToString(pictureData)
	puzzleB64 := base64.StdEncoding.EncodeToString(puzzleData)
	variants := map[string]func(string) string{
		"padded":             func(s string) string { return s },
		"raw":                func(s string) string { return strings.TrimRight(s, "=") },
		"data URI":           func(s string) string { return "data:image/png;base64," + s },
		"raw data URI":       func(s string) string { return "data:image/png;base64," + strings.TrimRight(s, "=") },
		"surrounding spaces": func(s string) string { return " \r\n\t" + s + "\n " },
		"base64 line breaks": func(s string) string { return s[:20] + "\r\n" + s[20:] },
	}
	for name, wrap := range variants {
		t.Run(name, func(t *testing.T) {
			result, err := SolveExchange(context.Background(), Request{Picture: wrap(pictureB64), Puzzle: wrap(puzzleB64)})
			if err != nil {
				t.Fatal(err)
			}
			exchangeTestAssertMatch(t, result, 31, 73, 13)
		})
	}
}

func TestSolveExchangeInvalidInputs(t *testing.T) {
	picture := exchangeTestTexture(64, 12, 1101, false)
	puzzle := exchangeTestPuzzle(picture, 19, 15, 3, 4)
	pictureB64, puzzleB64 := exchangeTestEncode(t, picture), exchangeTestEncode(t, puzzle)
	truncated := exchangeTestPNG(t, picture)
	truncated = truncated[:len(truncated)-10]
	lastOnly := image.NewNRGBA(image.Rect(0, 0, 8, 12))
	lastOnly.SetNRGBA(7, 5, color.NRGBA{R: 200, A: 128})
	oneColumn := image.NewNRGBA(image.Rect(0, 0, 8, 12))
	oneColumn.SetNRGBA(3, 5, color.NRGBA{R: 200, A: 128})
	verticalOnly := image.NewNRGBA(image.Rect(0, 0, 12, 12))
	for y := 0; y < 12; y++ {
		for x := 0; x < 12; x++ {
			verticalOnly.SetNRGBA(x, y, color.NRGBA{R: uint8(y * 17), A: 255})
		}
	}
	tests := []struct{ name, picture, puzzle string }{
		{"empty picture", "", puzzleB64},
		{"empty puzzle", pictureB64, ""},
		{"invalid base64", "!not-base64", puzzleB64},
		{"invalid puzzle base64", pictureB64, "!not-base64"},
		{"URI missing marker", "data:image/png," + pictureB64, puzzleB64},
		{"URI missing comma", "data:image/png;base64", puzzleB64},
		{"unrecognized image", base64.StdEncoding.EncodeToString([]byte("not an image")), puzzleB64},
		{"truncated image", base64.StdEncoding.EncodeToString(truncated), puzzleB64},
		{"height mismatch", pictureB64, exchangeTestEncode(t, exchangeTestTexture(19, 11, 1102, false))},
		{"constant picture", exchangeTestEncode(t, exchangeTestGrayImage(make([]uint8, 64), 12)), puzzleB64},
		{"constant puzzle", pictureB64, exchangeTestEncode(t, exchangeTestGrayImage(make([]uint8, 16), 12))},
		{"vertical-only texture", pictureB64, exchangeTestEncode(t, verticalOnly)},
		{"background one column", exchangeTestEncode(t, exchangeTestTexture(1, 12, 1103, false)), puzzleB64},
		{"empty alpha crop", pictureB64, exchangeTestEncode(t, lastOnly)},
		{"one-column alpha crop", pictureB64, exchangeTestEncode(t, oneColumn)},
		{"same gradient width", pictureB64, exchangeTestEncode(t, exchangeTestTexture(65, 12, 1104, false))},
		{"wider puzzle", pictureB64, exchangeTestEncode(t, exchangeTestTexture(70, 12, 1105, false))},
		{"all searched windows zero", exchangeTestEncode(t, exchangeTestGrayImage([]uint8{0, 0, 0, 0, 0, 255}, 12)), exchangeTestEncode(t, exchangeTestGrayImage([]uint8{0, 100, 200}, 12))},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := SolveExchange(context.Background(), Request{Picture: tt.picture, Puzzle: tt.puzzle})
			if err == nil || result != nil {
				t.Fatalf("unsafe fallback: result=%+v, err=%v", result, err)
			}
		})
	}
}

func TestSolveExchangeImageLimits(t *testing.T) {
	picture := exchangeTestTexture(32, 5, 1201, false)
	puzzle := exchangeTestPuzzle(picture, 11, 8, 2, 3)
	pictureData := exchangeTestPNG(t, picture)
	puzzleB64 := exchangeTestEncode(t, puzzle)
	t.Run("decoded byte limit inclusive", func(t *testing.T) {
		data := make([]byte, maxImageBytes)
		copy(data, pictureData)
		result, err := SolveExchange(context.Background(), Request{
			Picture: base64.StdEncoding.EncodeToString(data), Puzzle: puzzleB64,
		})
		if err != nil {
			t.Fatal(err)
		}
		exchangeTestAssertMatch(t, result, 11, 32, 8)
	})
	t.Run("decoded bytes above limit despite allowed base64 length", func(t *testing.T) {
		data := make([]byte, maxImageBytes+1)
		copy(data, pictureData)
		encoded := base64.StdEncoding.EncodeToString(data)
		if len(encoded) > base64.StdEncoding.EncodedLen(maxImageBytes) {
			t.Fatal("fixture must exercise decoded byte limit, not encoded length")
		}
		result, err := SolveExchange(context.Background(), Request{Picture: encoded, Puzzle: puzzleB64})
		if result != nil || err == nil || !strings.Contains(err.Error(), "大小限制") {
			t.Fatalf("result=%+v, err=%v", result, err)
		}
	})
	t.Run("encoded bytes above limit", func(t *testing.T) {
		encoded := strings.Repeat("A", base64.StdEncoding.EncodedLen(maxImageBytes)+1)
		result, err := SolveExchange(context.Background(), Request{Picture: encoded, Puzzle: puzzleB64})
		if result != nil || err == nil || !strings.Contains(err.Error(), "大小限制") {
			t.Fatalf("result=%+v, err=%v", result, err)
		}
	})
	for _, dimensions := range [][2]int{{4097, 1}, {1, 2049}, {2048, 1025}} {
		t.Run(fmt.Sprintf("header-%dx%d", dimensions[0], dimensions[1]), func(t *testing.T) {
			// A valid IHDR but no image body proves the size check precedes Decode:
			// otherwise this would fail on the missing IDAT instead of dimensions.
			data := exchangeTestPNGHeader(dimensions[0], dimensions[1])
			config, _, err := image.DecodeConfig(bytes.NewReader(data))
			if err != nil || config.Width != dimensions[0] || config.Height != dimensions[1] {
				t.Fatalf("invalid header fixture: %+v, %v", config, err)
			}
			result, err := SolveExchange(context.Background(), Request{
				Picture: base64.StdEncoding.EncodeToString(data), Puzzle: puzzleB64,
			})
			if result != nil || err == nil || !strings.Contains(err.Error(), "尺寸超过限制") {
				t.Fatalf("result=%+v, err=%v", result, err)
			}
		})
	}
	t.Run("matching work budget", func(t *testing.T) {
		picture := exchangeTestTexture(1200, 256, 1202, true)
		puzzle := exchangeTestPuzzle(picture, 211, 601, 0, 0)
		result, err := SolveExchange(context.Background(), Request{
			Picture: exchangeTestEncode(t, picture), Puzzle: exchangeTestEncode(t, puzzle),
		})
		if result != nil || err == nil || !strings.Contains(err.Error(), "计算量超过限制") {
			t.Fatalf("result=%+v, err=%v", result, err)
		}
	})
}

func TestSolveExchangeCancellation(t *testing.T) {
	picture := exchangeTestTexture(173, 64, 1301, false)
	puzzle := exchangeTestPuzzle(picture, 71, 27, 4, 7)
	req := Request{Picture: exchangeTestEncode(t, picture), Puzzle: exchangeTestEncode(t, puzzle)}
	t.Run("already cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		result, err := SolveExchange(ctx, req)
		if result != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("result=%+v, err=%v", result, err)
		}
	})
	t.Run("expired deadline", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		result, err := SolveExchange(ctx, req)
		if result != nil || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("result=%+v, err=%v", result, err)
		}
	})
	t.Run("cancel during matching", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		// Deterministic cancellation on an Err poll, after decoding, gradient
		// conversion and prefix construction. No sleeps or scheduling assumptions.
		polled := &exchangeTestCancelContext{Context: ctx, cancel: cancel, remaining: 300}
		result, err := SolveExchange(polled, req)
		if result != nil || !errors.Is(err, context.Canceled) || polled.remaining > 0 {
			t.Fatalf("result=%+v, err=%v, polls remaining=%d", result, err, polled.remaining)
		}
	})
}

type exchangeTestCancelContext struct {
	context.Context
	cancel    context.CancelFunc
	remaining int
}

func (c *exchangeTestCancelContext) Err() error {
	c.remaining--
	if c.remaining <= 0 {
		c.cancel()
	}
	return c.Context.Err()
}

func exchangeTestAssertMatch(t *testing.T, result *ExchangeResult, offset, pictureWidth, puzzleWidth int) {
	t.Helper()
	if result == nil || result.Offset != offset || result.PictureWidth != pictureWidth || result.PuzzleWidth != puzzleWidth {
		t.Fatalf("result=%+v, want offset=%d, pictureWidth=%d, puzzleWidth=%d", result, offset, pictureWidth, puzzleWidth)
	}
	if math.IsNaN(result.Confidence) || math.Abs(result.Confidence-1) > 2e-6 {
		t.Fatalf("exact match confidence=%g", result.Confidence)
	}
}

func exchangeTestTexture(width, height int, seed int64, repeatedRows bool) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	rng := rand.New(rand.NewSource(seed))
	for y := 0; y < height; y++ {
		if repeatedRows && y > 0 {
			copy(img.Pix[y*img.Stride:(y+1)*img.Stride], img.Pix[:img.Stride])
			continue
		}
		for x := 0; x < width; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(rng.Intn(256)), G: uint8(rng.Intn(256)), B: uint8(rng.Intn(256)), A: 255})
		}
	}
	return img
}

func exchangeTestPuzzle(picture *image.NRGBA, offset, content, left, right int) *image.NRGBA {
	puzzle := image.NewNRGBA(image.Rect(0, 0, left+content+right, picture.Bounds().Dy()))
	for y := 0; y < puzzle.Bounds().Dy(); y++ {
		for x := 0; x < puzzle.Bounds().Dx(); x++ {
			c := color.NRGBA{R: 111, G: 21, B: 88, A: 0}
			if x >= left && x < left+content {
				c = picture.NRGBAAt(offset+x-left, y)
				c.A = 255
			}
			puzzle.SetNRGBA(x, y, c)
		}
	}
	return puzzle
}

func exchangeTestGrayImage(row []uint8, height int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, len(row), height))
	for y := 0; y < height; y++ {
		for x, value := range row {
			img.SetNRGBA(x, y, color.NRGBA{R: value, G: value, B: value, A: 255})
		}
	}
	return img
}

func exchangeTestPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func exchangeTestEncode(t *testing.T, img image.Image) string {
	t.Helper()
	return base64.StdEncoding.EncodeToString(exchangeTestPNG(t, img))
}

func exchangeTestPNGHeader(width, height int) []byte {
	data := []byte("\x89PNG\r\n\x1a\n")
	chunk := make([]byte, 4+4+13+4)
	binary.BigEndian.PutUint32(chunk[:4], 13)
	copy(chunk[4:8], "IHDR")
	binary.BigEndian.PutUint32(chunk[8:12], uint32(width))
	binary.BigEndian.PutUint32(chunk[12:16], uint32(height))
	chunk[16], chunk[17] = 8, 6 // 8-bit RGBA, with no IDAT body.
	binary.BigEndian.PutUint32(chunk[21:25], crc32.ChecksumIEEE(chunk[4:21]))
	return append(data, chunk...)
}

func exchangeTestGray(c color.NRGBA) float32 {
	red := float32(0.299) * float32(c.R)
	green := float32(0.587) * float32(c.G)
	blue := float32(0.114) * float32(c.B)
	return (red + green) + blue
}

// exchangeTestReference is a direct, independent transcription of the supplied
// algorithm on synthetic straight-RGBA pixels. It never calls production decoding,
// cropping, gradients or scoring, and deliberately recomputes each window norm.
func exchangeTestReference(picture, puzzle *image.NRGBA) (*ExchangeResult, error) {
	gray := func(src *image.NRGBA, crop bool) ([][]float32, int) {
		width, height := src.Bounds().Dx(), src.Bounds().Dy()
		lo, hi := 0, width
		if crop {
			first, last := width, -1
			for y := 0; y < height; y++ {
				for x := 0; x < width; x++ {
					if src.Pix[src.PixOffset(x, y)+3] >= 128 {
						if x < first {
							first = x
						}
						if x > last {
							last = x
						}
					}
				}
			}
			if last >= 0 {
				lo, hi = first, last+1
				if hi > width-1 {
					hi = width - 1
				}
			}
		}
		rows := make([][]float32, height)
		for y := 0; y < height; y++ {
			values := make([]float32, hi-lo)
			for x := lo; x < hi; x++ {
				values[x-lo] = exchangeTestGray(src.NRGBAAt(x, y))
			}
			rows[y] = make([]float32, len(values)-1)
			for x := 1; x < len(values); x++ {
				d := values[x] - values[x-1]
				if d < 0 {
					d = -d
				}
				rows[y][x-1] = d
			}
		}
		return rows, hi - lo
	}
	bg, pictureWidth := gray(picture, false)
	pc, puzzleWidth := gray(puzzle, true)
	bw, tw := len(bg[0]), len(pc[0])
	if tw >= bw {
		return nil, fmt.Errorf("reference template too wide")
	}
	var pe float32
	for _, row := range pc {
		for _, v := range row {
			pe += v * v
		}
	}
	if pe == 0 {
		return nil, fmt.Errorf("reference template has no energy")
	}
	pn := float32(math.Sqrt(float64(pe)))
	bestX, bestScore := -1, float32(-1)
	for x := 0; x < bw-tw; x++ {
		var we, dot float32
		for y := range pc {
			for j, v := range pc[y] {
				b := bg[y][x+j]
				we += b * b
				dot += b * v
			}
		}
		if we == 0 {
			continue
		}
		wn := float32(math.Sqrt(float64(we)))
		score := dot / (wn * pn)
		if score > bestScore {
			bestX, bestScore = x, score
		}
	}
	if bestX < 0 {
		return nil, fmt.Errorf("reference windows have no energy")
	}
	return &ExchangeResult{Offset: bestX, Confidence: float64(bestScore), PictureWidth: pictureWidth, PuzzleWidth: puzzleWidth}, nil
}
