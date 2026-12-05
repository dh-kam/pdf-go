package image

import (
	"bytes"
	stdimage "image"
	"image/color"
	"image/jpeg"
	"testing"

	"github.com/dh-kam/djpeg-go/codec"
	"github.com/stretchr/testify/require"
)

func TestJPEGDecoder_DefaultUsesDjpegThenStdlib(t *testing.T) {
	t.Setenv(jpegBackendsEnv, "")
	t.Setenv(enableDjpegGoJPEGEnv, "")
	t.Setenv(disableImageMagickJPEGEnv, "")

	require.Equal(t, []codec.Backend{codec.BackendDjpeg, codec.BackendStdlib}, jpegBackendsFromEnv())
}

func TestJPEGDecoder_PureGoBackends(t *testing.T) {
	t.Setenv(jpegBackendsEnv, "")
	t.Setenv(enableDjpegGoJPEGEnv, "1")
	t.Setenv(disableImageMagickJPEGEnv, "1")

	require.Equal(t, []codec.Backend{codec.BackendDjpeg}, jpegBackendsFromEnv())
}

func TestJPEGDecoder_StdlibOnlyBackends(t *testing.T) {
	t.Setenv(jpegBackendsEnv, "")
	t.Setenv(enableDjpegGoJPEGEnv, "0")

	require.Equal(t, []codec.Backend{codec.BackendStdlib}, jpegBackendsFromEnv())
}

func TestJPEGDecoder_ExplicitBackendsEnv(t *testing.T) {
	t.Setenv(jpegBackendsEnv, "stdlib,djpeg")

	require.Equal(t, []codec.Backend{codec.BackendStdlib, codec.BackendDjpeg}, jpegBackendsFromEnv())
}

func TestJPEGDecoder_DecodeRoundTrip(t *testing.T) {
	t.Setenv(jpegBackendsEnv, "djpeg,stdlib")

	img := stdimage.NewRGBA(stdimage.Rect(0, 0, 8, 6))
	for y := 0; y < img.Bounds().Dy(); y++ {
		for x := 0; x < img.Bounds().Dx(); x++ {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(x * 31),
				G: uint8(y * 37),
				B: uint8(64 + x + y),
				A: 255,
			})
		}
	}

	var buf bytes.Buffer
	require.NoError(t, jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}))

	decoded, err := NewJPEGDecoder().Decode(buf.Bytes())
	require.NoError(t, err)
	require.NotNil(t, decoded)
	require.Equal(t, img.Bounds(), decoded.Bounds())
}
