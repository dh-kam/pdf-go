//go:build pdfgo_slim

// Package canvas provides canvas implementations for PDF rendering.
package canvas

import (
	domaincanvas "github.com/dh-kam/pdf-go/internal/domain/canvas"
	"github.com/dh-kam/pdf-go/internal/infrastructure/splash"
)

// Backend identifiers for NewCanvas.
const (
	BackendImageCanvas = "image-canvas"
	BackendSplash      = "splash"
)

// NewCanvas returns the Splash rendering backend in pdfgo_slim (WASM) builds
// without linking the legacy ImageCanvas rasterizer.
func NewCanvas(width, height int, _ string) domaincanvas.Canvas {
	return splash.NewBackend(width, height)
}
