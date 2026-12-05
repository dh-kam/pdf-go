package stream

import (
	"bytes"
	"fmt"
	"sync"

	djpeg "github.com/dh-kam/djpeg-go"
	"github.com/dh-kam/djpeg-go/codec"
)

func init() {
	RegisterDecoder(FilterDCT, &DCTFactory{})
}

// DCTFactory creates DCT (JPEG) decoders.
type DCTFactory struct{}

// CreateDecoder creates a new DCT decoder.
func (f *DCTFactory) CreateDecoder() (Decoder, error) {
	return &DCTDecoder{}, nil
}

// DCTDecoder implements DCTDecode (JPEG) decompression via djpeg-go/codec.
type DCTDecoder struct{}

var streamJPEGCodec = sync.OnceValue(func() codec.Decoder {
	dec, err := codec.NewDecoder(codec.Config{
		Backends: []codec.Backend{codec.BackendDjpeg, codec.BackendStdlib},
		Options: []djpeg.Option{
			djpeg.WithCompatibility(djpeg.CompatibilityPopplerPDF),
		},
	})
	if err != nil {
		panic("stream dct codec: " + err.Error())
	}
	return dec
})

// Decode decodes JPEG-compressed data to raw pixel bytes.
// The output format is determined by the decoded raster format.
func (d *DCTDecoder) Decode(data []byte) ([]byte, error) {
	raster, err := streamJPEGCodec().DecodeRaster(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("dct decode: %w", err)
	}
	if raster == nil {
		return nil, fmt.Errorf("dct decode: nil raster")
	}

	bounds := raster.Bounds()
	w, h := bounds.Dx(), bounds.Dy()

	switch raster.Format {
	case djpeg.PixelFormatGray8:
		buf := make([]byte, w*h)
		for y := 0; y < h; y++ {
			src := raster.Pix[y*raster.Stride : y*raster.Stride+w]
			copy(buf[y*w:], src)
		}
		return buf, nil
	case djpeg.PixelFormatRGB24:
		buf := make([]byte, w*h*3)
		for y := 0; y < h; y++ {
			src := raster.Pix[y*raster.Stride : y*raster.Stride+w*3]
			copy(buf[y*w*3:], src)
		}
		return buf, nil
	default:
		// Fall back through RGBA for uncommon layouts (CMYK, indexed, ...).
		img := raster.RGBA()
		buf := make([]byte, w*h*3)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				r, g, b, _ := img.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
				off := (y*w + x) * 3
				buf[off] = byte(r >> 8)
				buf[off+1] = byte(g >> 8)
				buf[off+2] = byte(b >> 8)
			}
		}
		return buf, nil
	}
}
