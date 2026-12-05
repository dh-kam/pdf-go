package splash

import (
	"errors"
	"math"
)

// DefaultMaxBitmapBytes is the default safety cap (512MB) for NewBitmapChecked.
const DefaultMaxBitmapBytes int64 = 512 << 20

// ErrBitmapTooLarge is returned when bitmap dimensions overflow or exceed the configured byte budget.
var ErrBitmapTooLarge = errors.New("splash: bitmap dimensions exceed maximum allowed bytes")

// Bitmap is the raster target buffer (SplashBitmap.h:49).
type Bitmap struct {
	width   int
	height  int
	rowSize int
	mode    ColorMode
	data    []byte
	alpha   []byte
}

func checkedBitmapBytes(width, height, bpp int, alpha bool) (dataBytes int, alphaBytes int, ok bool) {
	if width == 0 || height == 0 {
		return 0, 0, true
	}
	if width < 0 || height < 0 || bpp <= 0 {
		return 0, 0, false
	}
	maxInt64 := int64(math.MaxInt)
	w64 := int64(width)
	h64 := int64(height)
	if w64 > maxInt64/int64(bpp) {
		return 0, 0, false
	}
	rowSize64 := w64 * int64(bpp)
	if rowSize64 > maxInt64/h64 {
		return 0, 0, false
	}
	data64 := rowSize64 * h64
	var alpha64 int64
	if alpha {
		if w64 > maxInt64/h64 {
			return 0, 0, false
		}
		alpha64 = w64 * h64
		if data64 > maxInt64-alpha64 {
			return 0, 0, false
		}
	}
	return int(data64), int(alpha64), true
}

// NewBitmapChecked constructs a Bitmap after validating dimensions against integer
// overflow and an optional maxBytes budget (if maxBytes <= 0, DefaultMaxBitmapBytes is used).
func NewBitmapChecked(width, height int, mode ColorMode, alpha bool, maxBytes int64) (*Bitmap, error) {
	if width < 0 || height < 0 {
		return nil, ErrBadArg
	}
	bpp := bytesPerPixel(mode)
	dataBytes, alphaBytes, ok := checkedBitmapBytes(width, height, bpp, alpha)
	if !ok {
		return nil, ErrBitmapTooLarge
	}
	limit := maxBytes
	if limit <= 0 {
		limit = DefaultMaxBitmapBytes
	}
	if int64(dataBytes)+int64(alphaBytes) > limit {
		return nil, ErrBitmapTooLarge
	}
	b := &Bitmap{
		width:   width,
		height:  height,
		rowSize: width * bpp,
		mode:    mode,
	}
	if dataBytes > 0 {
		b.data = make([]byte, dataBytes)
		if alpha && alphaBytes > 0 {
			b.alpha = make([]byte, alphaBytes)
		}
	}
	return b, nil
}

// NewBitmap constructs a Bitmap (SplashBitmap.h:56, SplashBitmap.cc ctor).
//
// Guards against negative dimensions and integer multiplication overflow so
// malformed PDF MediaBox dimensions cannot trigger a makeslice panic.
func NewBitmap(width, height int, mode ColorMode, alpha bool) *Bitmap {
	bpp := bytesPerPixel(mode)
	if width <= 0 || height <= 0 {
		return &Bitmap{
			width:   width,
			height:  height,
			rowSize: width * bpp,
			mode:    mode,
		}
	}
	dataBytes, alphaBytes, ok := checkedBitmapBytes(width, height, bpp, alpha)
	if !ok {
		return &Bitmap{mode: mode}
	}
	b := &Bitmap{
		width:   width,
		height:  height,
		rowSize: width * bpp,
		mode:    mode,
		data:    make([]byte, dataBytes),
	}
	if alpha && alphaBytes > 0 {
		b.alpha = make([]byte, alphaBytes)
	}
	return b
}

// Width returns the pixel width (SplashBitmap.h:64).
func (b *Bitmap) Width() int { return b.width }

// Height returns the pixel height (SplashBitmap.h:65).
func (b *Bitmap) Height() int { return b.height }

// RowSize returns the byte stride of one row (SplashBitmap.h:66).
func (b *Bitmap) RowSize() int { return b.rowSize }

// Mode returns the pixel format (SplashBitmap.h).
func (b *Bitmap) Mode() ColorMode { return b.mode }

// Pixel returns the color at (x, y) (SplashBitmap.h:102).
func (b *Bitmap) Pixel(x, y int) Color { return Color{} }

// Clear fills the data plane with c and sets the alpha plane (if present)
// to 0xFF (opaque). Mirrors Splash::clear with an opaque alpha for the
// modes Phase 2 cares about (Mono8, RGB8, BGR8, XBGR8, CMYK8, DeviceN8).
func (b *Bitmap) Clear(c Color) {
	b.ClearWithAlpha(c, 0xFF)
}

// ClearWithAlpha fills the data plane with c and the alpha plane with alpha.
// Uses exponential doubling copy (matching SplashBitmap.cc) for byte-exact,
// high-throughput clears without per-pixel inner loops.
func (b *Bitmap) ClearWithAlpha(c Color, alpha byte) {
	if b == nil || len(b.data) == 0 {
		return
	}
	bpp := bytesPerPixel(b.mode)
	if bpp <= 0 || b.width <= 0 || b.height <= 0 {
		return
	}
	if b.rowSize == b.width*bpp && len(b.data) >= b.rowSize*b.height {
		row := b.data[:b.rowSize]
		if bpp == 1 {
			fillBitmapBytes(b.data[:b.rowSize*b.height], c[0])
		} else {
			copy(row[:bpp], c[:bpp])
			for n := bpp; n < b.rowSize; n *= 2 {
				copy(row[n:], row[:n])
			}
			total := b.rowSize * b.height
			for n := b.rowSize; n < total; n *= 2 {
				copy(b.data[n:total], b.data[:n])
			}
		}
	} else {
		for y := 0; y < b.height; y++ {
			off := y * b.rowSize
			for x := 0; x < b.width; x++ {
				for i := 0; i < bpp; i++ {
					b.data[off+i] = c[i]
				}
				off += bpp
			}
		}
	}
	if b.alpha != nil {
		fillBitmapBytes(b.alpha, alpha)
	}
}

// Data returns the raw pixel slice (SplashBitmap.h).
func (b *Bitmap) Data() []byte { return b.data }

// Alpha returns the alpha plane slice if present (SplashBitmap.h).
func (b *Bitmap) Alpha() []byte { return b.alpha }

// TakeData returns the data slice and zeros it (SplashBitmap.h:111).
func (b *Bitmap) TakeData() []byte {
	d := b.data
	b.data = nil
	return d
}

// fillBitmapBytes fills dst with value using doubling (SplashBitmap.cc:116).
func fillBitmapBytes(dst []byte, value byte) {
	if len(dst) == 0 {
		return
	}
	dst[0] = value
	for n := 1; n < len(dst); n *= 2 {
		copy(dst[n:], dst[:n])
	}
}
