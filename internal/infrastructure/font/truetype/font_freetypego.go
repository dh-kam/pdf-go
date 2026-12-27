package truetype

import (
	"fmt"
	"os"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	ftcgo "github.com/dh-kam/pdf-go/internal/infrastructure/font/freetype"
)

// RenderGlyph renders a glyph to a path using our pure-Go TrueType parser.
func (f *Font) RenderGlyph(glyph uint32, size float64) (result *entity.GlyphPath, resultErr error) {
	defer func() {
		if r := recover(); r != nil {
			result = nil
			resultErr = fmt.Errorf("glyph render panic: %v", r)
		}
	}()

	return f.renderGlyphGoParser(glyph, size)
}

func (f *Font) freeTypeFace() *ftcgo.FaceHandle {
	if f == nil || len(f.data) == 0 {
		return nil
	}
	f.ftFaceOnce.Do(func() {
		f.ftFace = ftcgo.OpenFace(f.data)
	})
	return f.ftFace
}

// RenderGlyphBitmap renders the glyph as a grayscale bitmap through the pure Go FreeType adapter.
func (f *Font) RenderGlyphBitmap(glyph uint32, sizePt float64, dpi int) ([]byte, int, int, int, int, error) {
	if !freeTypeGoBitmapAdapterEnabled() || len(f.data) == 0 || !ftcgo.IsAvailable() {
		return nil, 0, 0, 0, 0, fmt.Errorf("truetype: pure Go FreeType adapter not available")
	}
	if face := f.freeTypeFace(); face != nil {
		return face.RenderGlyphBitmapByIndex(glyph, sizePt, dpi)
	}
	return ftcgo.RenderGlyphBitmapByIndex(f.data, glyph, sizePt, dpi)
}

// RenderGlyphBitmapPhased renders the glyph with sub-pixel phase through the pure Go FreeType adapter.
func (f *Font) RenderGlyphBitmapPhased(glyph uint32, sizePt float64, dpi int, phaseX, phaseY float64) ([]byte, int, int, int, int, error) {
	if !freeTypeGoBitmapAdapterEnabled() || len(f.data) == 0 || !ftcgo.IsAvailable() {
		return nil, 0, 0, 0, 0, fmt.Errorf("truetype: pure Go FreeType adapter not available for phased rendering")
	}
	if face := f.freeTypeFace(); face != nil {
		return face.RenderGlyphBitmapByIndexPhased(glyph, sizePt, dpi, phaseX, phaseY)
	}
	return ftcgo.RenderGlyphBitmapByIndexPhased(f.data, glyph, sizePt, dpi, phaseX, phaseY)
}

// RenderGlyphBitmapTransformedPhased renders the glyph with axis-aligned transform scaling.
func (f *Font) RenderGlyphBitmapTransformedPhased(glyph uint32, sizePt, scaleX, scaleY, phaseX, phaseY float64) ([]byte, int, int, int, int, error) {
	if !freeTypeGoBitmapAdapterEnabled() || len(f.data) == 0 || !ftcgo.IsAvailable() {
		return nil, 0, 0, 0, 0, fmt.Errorf("truetype: pure Go FreeType adapter not available for transformed rendering")
	}
	if face := f.freeTypeFace(); face != nil {
		return face.RenderGlyphBitmapByIndexTransformedPhased(glyph, sizePt, scaleX, scaleY, phaseX, phaseY)
	}
	return ftcgo.RenderGlyphBitmapByIndexTransformedPhased(f.data, glyph, sizePt, scaleX, scaleY, phaseX, phaseY)
}

// RenderGlyphBitmapMatrixPhased renders the glyph with the full 2x2 glyph transform matrix.
func (f *Font) RenderGlyphBitmapMatrixPhased(glyph uint32, sizePt float64, matrix [4]float64, phaseX, phaseY float64) ([]byte, int, int, int, int, error) {
	if !freeTypeGoBitmapAdapterEnabled() || len(f.data) == 0 || !ftcgo.IsAvailable() {
		return nil, 0, 0, 0, 0, fmt.Errorf("truetype: pure Go FreeType adapter not available for matrix rendering")
	}
	if face := f.freeTypeFace(); face != nil {
		return face.RenderGlyphBitmapByIndexMatrixPhased(glyph, sizePt, matrix, phaseX, phaseY)
	}
	return ftcgo.RenderGlyphBitmapByIndexMatrixPhased(f.data, glyph, sizePt, matrix, phaseX, phaseY)
}

// RenderGlyphPathMatrix renders a glyph outline with Poppler's FreeType
// pixel-size and transform normalization.
func (f *Font) RenderGlyphPathMatrix(glyph uint32, sizePt float64, matrix [4]float64) (*entity.GlyphPath, error) {
	if !freeTypeGoBitmapAdapterEnabled() || len(f.data) == 0 || !ftcgo.IsAvailable() {
		return nil, fmt.Errorf("truetype: pure Go FreeType adapter not available for matrix path rendering")
	}
	return ftcgo.RenderGlyphPathByIndexMatrix(f.data, glyph, sizePt, matrix)
}

// RenderGlyphPathTextMatrix renders a glyph outline in Poppler callback text
// coordinates so Splash can apply the final device matrix during path setup.
func (f *Font) RenderGlyphPathTextMatrix(glyph uint32, sizePt float64, matrix [4]float64) (*entity.GlyphPath, error) {
	if !freeTypeGoBitmapAdapterEnabled() || len(f.data) == 0 || !ftcgo.IsAvailable() {
		return nil, fmt.Errorf("truetype: pure Go FreeType adapter not available for text-matrix path rendering")
	}
	return ftcgo.RenderGlyphPathByIndexTextMatrix(f.data, glyph, sizePt, matrix)
}

var ttFreeTypeGoBitmapAdapterEnabled = func() bool {
	switch os.Getenv("PDF_FREETYPE_GO") {
	case "0", "false", "FALSE", "no", "NO", "off", "OFF":
		return false
	case "1", "true", "TRUE", "yes", "YES", "on", "ON":
		return true
	default:
		return true
	}
}()

func freeTypeGoBitmapAdapterEnabled() bool {
	return ttFreeTypeGoBitmapAdapterEnabled
}
