package renderer

import (
	"image/color"
	"strings"

	"github.com/dh-kam/pdf-go/internal/domain/canvas"
	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

// transformPoint applies the current transform matrix to a point.
func (e *Evaluator) transformPoint(x, y float64) (float64, float64) {
	m := e.graphics.transform
	return transformPointWithMatrix(m, x, y)
}

// GetOperators returns the parsed operators.
func (e *Evaluator) GetOperators() []Operator {
	return e.operators
}

// SetOperatorRecording controls whether Evaluate/EvaluateContent retains parsed operators for GetOperators.
func (e *Evaluator) SetOperatorRecording(enabled bool) {
	e.recordOperators = enabled
	if !enabled {
		e.operators = e.operators[:0]
	}
}

// SetTextExtraction controls whether text operators accumulate extracted text
// into the evaluator's textBuffer (default true; disabled during raster rendering).
func (e *Evaluator) SetTextExtraction(enabled bool) {
	e.extractText = enabled
}

// SetDocumentCache attaches a bounded document-scoped render cache to reuse
// resolved fonts and decoded streams across pages of the same document.
func (e *Evaluator) SetDocumentCache(cache *DocumentRenderCache) {
	e.docCache = cache
}

// GetGraphicsState returns the current graphics state.
func (e *Evaluator) GetGraphicsState() *GraphicsState {
	return e.graphics
}

// ExtractedText returns text collected while evaluating content streams.
func (e *Evaluator) ExtractedText() string {
	return strings.TrimSpace(e.textBuffer.String())
}

// SetResources sets the resource dictionary for the evaluator.
func (e *Evaluator) SetResources(resources *entity.Dict) {
	if resources == nil {
		e.replaceResourceStack(nil)
		return
	}
	e.replaceResourceStack([]*entity.Dict{resources})
}

// SetResourceStack sets the evaluator resource lookup chain, with the first
// dictionary searched before later parent dictionaries.
func (e *Evaluator) SetResourceStack(resources []*entity.Dict) {
	e.replaceResourceStack(resources)
}

// SetCanvas sets the canvas for rendering output.
func (e *Evaluator) SetCanvas(c canvas.Canvas) {
	e.canvas = c
	e.invalidateCanvasSync()
}

// SetFormOperatorCache sets the shared Form XObject operator cache.
func (e *Evaluator) SetFormOperatorCache(cache FormOperatorCache) {
	e.sharedFormCache = cache
}

// SetInitialTransform sets the initial CTM used before parsing page operators.
func (e *Evaluator) SetInitialTransform(matrix [6]float64) {
	e.initialTransform = matrix
	e.graphics.transform = matrix
	e.graphics.baseTransform = matrix
	e.invalidateCanvasSync()
}

// ResetForTilingPatternTile restores volatile rendering state before replaying a pattern tile.
func (e *Evaluator) ResetForTilingPatternTile(matrix [6]float64) {
	if e == nil {
		return
	}
	identity := [6]float64{1, 0, 0, 1, 0, 0}
	e.releaseSavedGraphicsStates()
	if e.graphics == nil {
		e.graphics = NewGraphicsState()
	} else {
		e.graphics.ResetForReuse()
	}
	e.initialTransform = matrix
	e.graphics.transform = matrix
	e.graphics.baseTransform = matrix
	e.textMatrix = identity
	e.textLineMatrix = identity
	e.textBaseMatrix = identity
	e.textLineX = 0
	e.textLineY = 0
	e.textCurrentX = 0
	e.textCurrentY = 0
	e.textUserCurrentX = 0
	e.textUserCurrentY = 0
	e.textCurrentValid = false
	e.textUserCurrentValid = false
	e.resetInlineImageState()
	e.operators = e.operators[:0]
	e.textBuffer.Reset()
	e.invalidateCanvasSync()
}

// SetImageSamplingDebug toggles image sampling trace output.
func (e *Evaluator) SetImageSamplingDebug(enabled bool, documentID string, pageNumber int) {
	e.debugImageSampling = enabled
	e.debugDocumentID = documentID
	e.debugPageNumber = pageNumber
}

// SetImageSamplingMode configures automatic image sampling mode.
func (e *Evaluator) SetImageSamplingMode(mode string) {
	e.imageSamplingMode = normalizeImageSamplingMode(mode)
}

// SetFillColor sets the current fill color for evaluator-rendered content.
func (e *Evaluator) SetFillColor(c color.Color) {
	if c == nil {
		e.graphics.fillColor = defaultBlackColorSpace
		e.graphics.fillAlpha = 1.0
		e.graphics.fillCS = "DeviceRGB"
		e.graphics.fillParsedCS = nil
		return
	}

	r, g, b, a := c.RGBA()
	e.graphics.fillColor = colorSpaceForRGBBytes(uint8(r>>8), uint8(g>>8), uint8(b>>8))
	e.graphics.fillAlpha = float64(a) / 65535.0
	e.graphics.fillCS = "DeviceRGB"
	e.graphics.fillParsedCS = nil
}

// SetStrokeColor sets the current stroke color for evaluator-rendered content.
func (e *Evaluator) SetStrokeColor(c color.Color) {
	if c == nil {
		e.graphics.strokeColor = defaultBlackColorSpace
		e.graphics.strokeAlpha = 1.0
		e.graphics.strokeCS = "DeviceRGB"
		e.graphics.strokeParsedCS = nil
		return
	}

	r, g, b, a := c.RGBA()
	e.graphics.strokeColor = colorSpaceForRGBBytes(uint8(r>>8), uint8(g>>8), uint8(b>>8))
	e.graphics.strokeAlpha = float64(a) / 65535.0
	e.graphics.strokeCS = "DeviceRGB"
	e.graphics.strokeParsedCS = nil
}

// SetFillPattern sets the current fill pattern for evaluator-rendered content.
func (e *Evaluator) SetFillPattern(pattern entity.Pattern) {
	e.graphics.fillPattern = pattern
}

// SetStrokePattern sets the current stroke pattern for evaluator-rendered content.
func (e *Evaluator) SetStrokePattern(pattern entity.Pattern) {
	e.graphics.strokePattern = pattern
}

// SetLineWidthValue sets the line width without allocating a synthetic operator.
func (e *Evaluator) SetLineWidthValue(width float64) {
	if e == nil || e.graphics == nil || e.graphics.currentState == nil {
		return
	}
	if width < 0 {
		width = 0
	}
	e.graphics.lineWidth = width
	e.graphics.currentState.SetLineWidth(width)
}

// EvaluateContent evaluates raw content stream bytes (for pattern cells).
func (e *Evaluator) EvaluateContent(data []byte) error {
	// Parse operators from raw bytes
	return e.parseOperators(data)
}

// ParseContentOperators parses PDF content stream bytes into a list of operators
// without executing them. Useful for pre-parsing pattern cells that are tiled many times.
func (e *Evaluator) ParseContentOperators(data []byte) ([]Operator, error) {
	return e.parseOperatorsOnly(data)
}

// ExecuteOperators executes a pre-parsed list of operators.
// Used to replay pattern tile content with per-tile transforms.
func (e *Evaluator) ExecuteOperators(ops []Operator) {
	e.executeCachedOperators(ops)
}

// Text operator methods - public wrappers for internal operators

// ShowText displays a text string (Tj operator).
func (e *Evaluator) ShowText(op Operator) error {
	return e.showText(op)
}

// ShowTextArray displays a text array with spacing adjustments (TJ operator).
func (e *Evaluator) ShowTextArray(op Operator) error {
	return e.showTextArray(op)
}

// MoveText moves the text position (Td operator).
func (e *Evaluator) MoveText(op Operator) error {
	return e.moveText(op)
}

// MoveTextSetLeading moves text position and sets leading (TD operator).
func (e *Evaluator) MoveTextSetLeading(op Operator) error {
	return e.moveTextSetLeading(op)
}

// SetTextMatrix sets the text matrix (Tm operator).
func (e *Evaluator) SetTextMatrix(op Operator) error {
	return e.setTextMatrix(op)
}

// SetFont sets the current font (Tf operator).
func (e *Evaluator) SetFont(op Operator) error {
	return e.setFont(op)
}

// SaveState saves the current graphics state (q operator).
func (e *Evaluator) SaveState() error {
	return e.saveState()
}

// RestoreState restores the last saved graphics state (Q operator).
func (e *Evaluator) RestoreState() error {
	return e.restoreState()
}

// Path operator methods - public wrappers for internal operators

// MoveTo begins a new subpath by moving to (x, y) - 'm' operator.
func (e *Evaluator) MoveTo(op Operator) error {
	return e.moveTo(op)
}

// LineTo appends a straight line segment from the current point to (x, y) - 'l' operator.
func (e *Evaluator) LineTo(op Operator) error {
	return e.lineTo(op)
}

// CurveTo appends a cubic Bézier curve - 'c' operator.
func (e *Evaluator) CurveTo(op Operator) error {
	return e.curveTo(op)
}

// Rectangle appends a rectangle to the path - 're' operator.
func (e *Evaluator) Rectangle(op Operator) error {
	return e.rectangle(op)
}

// ClosePath closes the current subpath - 'h' operator.
func (e *Evaluator) ClosePath(op Operator) error {
	return e.closePath(op)
}

// StrokePath strokes the current path - 'S' operator.
func (e *Evaluator) StrokePath() error {
	return e.strokePath()
}

// FillPath fills the current path using nonzero winding rule - 'f' operator.
func (e *Evaluator) FillPath() error {
	return e.fillPath()
}

// FillPathEvenOdd fills the current path using even-odd rule - 'f*' operator.
func (e *Evaluator) FillPathEvenOdd() error {
	return e.fillPathEvenOdd()
}

// EndPath ends the current path without filling or stroking - 'n' operator.
func (e *Evaluator) EndPath() error {
	return e.endPath()
}

// InvokeXObject invokes a named XObject - 'Do' operator.
func (e *Evaluator) InvokeXObject(op Operator) error {
	return e.invokeXObject(op)
}

// Color operator methods - public wrappers for internal operators

// SetGrayStroke sets the gray color for stroking - 'G' operator.
func (e *Evaluator) SetGrayStroke(op Operator) error {
	return e.setGrayStroke(op)
}

// SetGrayFill sets the gray color for filling - 'g' operator.
func (e *Evaluator) SetGrayFill(op Operator) error {
	return e.setGrayFill(op)
}

// SetRGBStroke sets the RGB color for stroking - 'RG' operator.
func (e *Evaluator) SetRGBStroke(op Operator) error {
	return e.setRGBStroke(op)
}

// SetRGBFill sets the RGB color for filling - 'rg' operator.
func (e *Evaluator) SetRGBFill(op Operator) error {
	return e.setRGBFill(op)
}

// SetCMYKStroke sets the CMYK color for stroking - 'K' operator.
func (e *Evaluator) SetCMYKStroke(op Operator) error {
	return e.setCMYKStroke(op)
}

// SetCMYKFill sets the CMYK color for filling - 'k' operator.
func (e *Evaluator) SetCMYKFill(op Operator) error {
	return e.setCMYKFill(op)
}

// SetLineWidth sets the line width - 'w' operator.
func (e *Evaluator) SetLineWidth(op Operator) error {
	return e.setLineWidth(op)
}

// SetLineCap sets the line cap style - 'J' operator.
func (e *Evaluator) SetLineCap(op Operator) error {
	return e.setLineCap(op)
}

// SetLineJoin sets the line join style - 'j' operator.
func (e *Evaluator) SetLineJoin(op Operator) error {
	return e.setLineJoin(op)
}

// SetMiterLimit sets the miter limit - 'M' operator.
func (e *Evaluator) SetMiterLimit(op Operator) error {
	return e.setMiterLimit(op)
}
