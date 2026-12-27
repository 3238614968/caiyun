package slider

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
)

// Limit the full-resolution dot products separately from the decoded image
// limits. A valid-sized image must not imply an unbounded quadratic search.
const maxExchangeProducts int64 = 64 << 20

// ExchangeResult uses original image pixels, not the server's declared width.
// Offset is the matched, X-cropped puzzle's position, not its canvas origin.
type ExchangeResult struct {
	Offset       int
	Confidence   float64 // Raw gradient cosine similarity, not a success probability.
	PictureWidth int
	PuzzleWidth  int // Pixel width after the reference's alpha-column crop.
}

type exchangeRaster struct {
	width, height int
	gradient      []float32 // Absolute adjacent-X differences, with width-1 columns.
}

// SolveExchange implements the exchange reference's full-height horizontal
// gradient matching. PictureWidth and PuzzleTop are intentionally ignored; Solve
// retains its separate canvas-origin and coordinate-scaling behavior.
func SolveExchange(ctx context.Context, req Request) (*ExchangeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	pictureImage, err := decodeExchangeImage(ctx, req.Picture)
	if err != nil {
		return nil, fmt.Errorf("解码背景图: %w", err)
	}
	puzzleImage, err := decodeExchangeImage(ctx, req.Puzzle)
	if err != nil {
		return nil, fmt.Errorf("解码滑块图: %w", err)
	}
	if pictureImage.Bounds().Dy() != puzzleImage.Bounds().Dy() {
		return nil, fmt.Errorf("背景图与滑块图高度不一致")
	}
	background, err := makeExchangeRaster(ctx, pictureImage, false)
	if err != nil {
		return nil, fmt.Errorf("背景梯度: %w", err)
	}
	puzzle, err := makeExchangeRaster(ctx, puzzleImage, true)
	if err != nil {
		return nil, fmt.Errorf("滑块梯度: %w", err)
	}
	bw, tw := background.width-1, puzzle.width-1
	// Deliberately exclude x == bw-tw, exactly as range(bw - tw) does.
	positions := bw - tw
	if positions <= 0 {
		return nil, fmt.Errorf("滑块梯度宽度必须小于背景梯度宽度")
	}
	if int64(positions)*int64(len(puzzle.gradient)) > maxExchangeProducts {
		return nil, fmt.Errorf("原图匹配计算量超过限制")
	}

	// Keep the reference's float32 gray/diff values, but accumulate dot products
	// and energies in float64 to reduce summation error on larger images.
	var puzzleEnergy float64
	for i, value := range puzzle.gradient {
		if i&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		v := float64(value)
		puzzleEnergy += v * v
	}
	if puzzleEnergy == 0 {
		return nil, fmt.Errorf("滑块图缺少横向梯度能量")
	}
	// Sum squared gradients per column, then prefix-sum the columns. Every
	// full-height background window's norm is subsequently available in O(1).
	prefix := make([]float64, bw+1)
	for y := 0; y < background.height; y++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for x, value := range background.gradient[y*bw : (y+1)*bw] {
			v := float64(value)
			prefix[x+1] += v * v
		}
	}
	for x := 0; x < bw; x++ {
		prefix[x+1] += prefix[x]
	}
	if prefix[bw] == 0 {
		return nil, fmt.Errorf("背景图缺少横向梯度能量")
	}
	puzzleNorm := math.Sqrt(puzzleEnergy)
	bestX, bestScore := -1, -1.0
	for x := 0; x < positions; x++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		windowEnergy := prefix[x+tw] - prefix[x]
		// A tiny window next to high-energy columns can lose precision in the
		// prefix subtraction. Re-sum only these windows, including apparent zeros.
		if windowEnergy <= (prefix[x+tw]+prefix[x])*1e-12 {
			windowEnergy = 0
			for y := 0; y < background.height; y++ {
				if y&15 == 0 {
					if err := ctx.Err(); err != nil {
						return nil, err
					}
				}
				for _, value := range background.gradient[y*bw+x : y*bw+x+tw] {
					v := float64(value)
					windowEnergy += v * v
				}
			}
		}
		if windowEnergy == 0 {
			continue
		}
		var dot float64
		for y := 0; y < puzzle.height; y++ {
			if y&15 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			bgRow := background.gradient[y*bw+x : y*bw+x+tw]
			pcRow := puzzle.gradient[y*tw : (y+1)*tw]
			for i, value := range pcRow {
				dot += float64(bgRow[i]) * float64(value)
			}
		}
		score := dot / (math.Sqrt(windowEnergy) * puzzleNorm)
		if score > bestScore {
			bestX, bestScore = x, score
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if bestX < 0 {
		// Unlike the reference's (0, -1) fallback, never guess when all searched
		// windows have zero energy (even if an excluded column has texture).
		return nil, fmt.Errorf("背景搜索窗口缺少横向梯度能量")
	}
	return &ExchangeResult{
		Offset: bestX, Confidence: bestScore,
		PictureWidth: background.width, PuzzleWidth: puzzle.width,
	}, nil
}

// This decoder shares the old decoder's data-URI and padded/raw standard-base64
// syntax, but does not reuse its smoothing, matte removal, or alpha/luma masks.
func decodeExchangeImage(ctx context.Context, encoded string) (image.Image, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	encoded = strings.TrimSpace(encoded)
	if strings.HasPrefix(encoded, "data:") {
		comma := strings.IndexByte(encoded, ',')
		if comma < 0 || !strings.HasSuffix(encoded[:comma], ";base64") {
			return nil, fmt.Errorf("图片 data URI 无效")
		}
		encoded = encoded[comma+1:]
	}
	if len(encoded) == 0 || len(encoded) > base64.StdEncoding.EncodedLen(maxImageBytes) {
		return nil, fmt.Errorf("图片为空或超过大小限制")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		data, err = base64.RawStdEncoding.DecodeString(encoded)
	}
	if err != nil {
		return nil, fmt.Errorf("图片 base64 无效")
	}
	if len(data) > maxImageBytes {
		return nil, fmt.Errorf("图片超过大小限制")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	config, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("图片格式无效: %w", err)
	}
	if !validExchangeDimensions(config.Width, config.Height) {
		return nil, fmt.Errorf("图片尺寸超过限制")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		return nil, err
	}
	if !validExchangeDimensions(img.Bounds().Dx(), img.Bounds().Dy()) {
		return nil, fmt.Errorf("图片尺寸超过限制")
	}
	return img, nil
}

func validExchangeDimensions(width, height int) bool {
	return width > 0 && height > 0 && width <= 4096 && height <= 2048 &&
		int64(width)*int64(height) <= maxImagePixels
}

func makeExchangeRaster(ctx context.Context, img image.Image, alphaCrop bool) (*exchangeRaster, error) {
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	col0, col1 := 0, width
	if alphaCrop {
		minX, maxX := width, -1
		for y := 0; y < height; y++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			for x := 0; x < width; x++ {
				if exchangeRGBAAt(img, bounds.Min.X+x, bounds.Min.Y+y).A >= 128 {
					minX, maxX = min(minX, x), max(maxX, x)
				}
			}
		}
		if maxX >= 0 {
			// Preserve the reference's exclusive upper bound, including its
			// last-column truncation for an entirely opaque puzzle.
			col0, col1 = minX, min(maxX+1, width-1)
		}
		// With no alpha >= 128, the reference uses the entire RGB canvas.
	}
	width = col1 - col0
	if width < 2 {
		return nil, fmt.Errorf("图片横向有效区域过小")
	}
	r := &exchangeRaster{width: width, height: height, gradient: make([]float32, (width-1)*height)}
	for y := 0; y < height; y++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		previous := exchangeGray(exchangeRGBAAt(img, bounds.Min.X+col0, bounds.Min.Y+y))
		for x := 1; x < width; x++ {
			value := exchangeGray(exchangeRGBAAt(img, bounds.Min.X+col0+x, bounds.Min.Y+y))
			diff := value - previous
			if diff < 0 {
				diff = -diff
			}
			r.gradient[y*(width-1)+x-1] = diff
			previous = value
		}
	}
	return r, nil
}

func exchangeRGBAAt(img image.Image, x, y int) color.NRGBA {
	if src, ok := img.(*image.NRGBA); ok {
		// Preserve straight RGB even at alpha == 0, as PIL.convert("RGBA") does.
		return src.NRGBAAt(x, y)
	}
	return color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
}

func exchangeGray(c color.NRGBA) float32 {
	// Explicit float32 rounding follows the reference's NumPy float32 array;
	// alpha is used only to select columns, never to multiply or mask RGB.
	r := float32(float32(0.299) * float32(c.R))
	g := float32(float32(0.587) * float32(c.G))
	b := float32(float32(0.114) * float32(c.B))
	return float32(float32(r+g) + b)
}
