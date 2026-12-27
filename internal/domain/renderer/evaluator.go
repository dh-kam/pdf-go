// Package renderer provides PDF content stream evaluation and rendering.
//
//revive:disable:exported
//nolint:errcheck,govet,ineffassign
package renderer

import (
	"fmt"
	stdimage "image"
	"image/color"
	"os"
	"strings"
	"sync"

	"github.com/dh-kam/pdf-go/internal/domain/canvas"
	"github.com/dh-kam/pdf-go/internal/domain/colorspace"
	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/domain/errors"
	"github.com/dh-kam/pdf-go/internal/domain/graphics"
	domainimage "github.com/dh-kam/pdf-go/internal/domain/image"
	"github.com/dh-kam/pdf-go/internal/infrastructure/image"
	"github.com/dh-kam/pdf-go/internal/infrastructure/pdf/stream"
)

// gsPool recycles GraphicsState objects to reduce heap allocations in save/restore.
var gsPool = sync.Pool{
	New: func() interface{} { return new(GraphicsState) },
}

var graphicsStatePool = sync.Pool{
	New: func() interface{} { return new(graphics.State) },
}

// Evaluator evaluates PDF content streams and builds an operator list.
type Evaluator struct {
	xref                         entity.XRef
	canvas                       canvas.Canvas
	fontResolver                 fontCandidateResolver
	fontFallback                 fontFallbackResolver
	textPolicy                   textRenderPolicy
	textPlacement                textPlacement
	textRenderer                 textRenderer
	graphics                     *GraphicsState
	type3PendingTemp             *type3PendingTemp
	initialTransform             [6]float64
	textMatrix                   [6]float64
	textLineMatrix               [6]float64
	textBaseMatrix               [6]float64
	textLineX                    float64
	textLineY                    float64
	textCurrentX                 float64
	textCurrentY                 float64
	textUserCurrentX             float64
	textUserCurrentY             float64
	resources                    *entity.Dict
	resourceStack                []*entity.Dict
	inlineImageDict              *entity.Dict
	textBuffer                   strings.Builder
	operators                    []Operator
	recordOperators              bool
	extractText                  bool
	stateStack                   []*GraphicsState
	stateStackFloor              int // Poppler Gfx::saveStateStack boundary for Form XObjects/Annots
	inlineImageData              []byte
	formOperatorCache            map[*entity.Stream][]Operator
	formStreamUseCount           map[*entity.Stream]int
	charProcCache                map[*entity.Stream][]Operator
	decodedStreamCache           map[*entity.Stream][]byte
	softMaskDetailsCache         map[*entity.Stream]softMaskDetails
	rawRGBMatteCache             map[packedRawRGBMatteImageCacheKey]stdimage.Image
	imageDecoder                 *image.Decoder
	fontCache                    map[*entity.Dict]entity.Font
	type1FontCache               map[embeddedFontCacheKey]entity.Font
	trueTypeFontCache            map[embeddedFontCacheKey]entity.Font
	sharedFormCache              FormOperatorCache
	docCache                     *DocumentRenderCache
	parsedCSCache                map[entity.Object]colorspace.ColorSpace
	everUsedTransfer             bool
	canvasSync                   canvasColorSyncSnapshot
	imageSamplingMode            string
	debugDocumentID              string
	debugPageNumber              int
	debugImageSampling           bool
	textCodeUnitScratch          []textCodeUnit
	inInlineImage                bool
	textCurrentValid             bool
	textUserCurrentValid         bool
	formDepth                    int
	activeForms                  map[*entity.Stream]struct{}
	type3Depth                   int
	activeType3Procs             map[*entity.Stream]struct{}
	ocConfig                     *optionalContentConfig
	ocConfigLoaded               bool
	mcOCSuppressed               []bool
	envPopplerOrderStroke        bool
	envPopplerOrderFill          bool
	envExtGStateSoftMask         bool
	envExtGStateSoftMaskCropped  bool
	envFormTransparencyGroup     bool
	envFormTransparencyGroupCrop bool
	envType3TempBitmap           bool
}

type textCodeUnit struct {
	code uint32
	raw  string
}

type embeddedFontCacheKey struct {
	hash uint64
	head [8]byte
	tail [8]byte
	size int
}

var deviceCMYKColorSpace = colorspace.NewDeviceCMYK()

// Keep repeated medium streams cached during one page render, but avoid retaining page-sized decoded images.
const (
	maxCachedDecodedStreamBytes = 2 << 20
	maxFormRecursionDepth       = 64
	maxType3RecursionDepth      = 32
	maxGraphicsStateDepth       = 1024
)

// NewEvaluator creates a new content stream evaluator.
func NewEvaluator(xref entity.XRef) *Evaluator {
	identity := [6]float64{1, 0, 0, 1, 0, 0}
	return &Evaluator{
		xref:                         xref,
		fontResolver:                 defaultFontCandidateResolver{},
		fontFallback:                 defaultFontFallbackResolver{},
		textPolicy:                   newDefaultTextRenderPolicy(),
		textPlacement:                defaultTextPlacement{},
		textRenderer:                 defaultTextRenderer{},
		recordOperators:              true,
		extractText:                  true,
		graphics:                     NewGraphicsState(),
		initialTransform:             identity,
		textMatrix:                   identity,
		textLineMatrix:               identity,
		textBaseMatrix:               identity,
		imageSamplingMode:            ImageSamplingModeLegacy,
		envPopplerOrderStroke:        os.Getenv("PDF_DISABLE_SPLASH_POPPLER_ORDER_STROKE_PATH") != "1",
		envPopplerOrderFill:          os.Getenv("PDF_DISABLE_SPLASH_POPPLER_ORDER_FILL_PATH") != "1",
		envExtGStateSoftMask:         enableExtGStateSoftMask(),
		envExtGStateSoftMaskCropped:  enableExtGStateSoftMaskCroppedGroup(),
		envFormTransparencyGroup:     enableFormTransparencyGroup(),
		envFormTransparencyGroupCrop: enableFormTransparencyGroupCropped(),
		envType3TempBitmap:           os.Getenv("PDF_TYPE3_TEMPBITMAP") != "0",
	}
}

func (e *Evaluator) ensureFormOperatorCache() map[*entity.Stream][]Operator {
	if e.formOperatorCache == nil {
		e.formOperatorCache = make(map[*entity.Stream][]Operator)
	}
	return e.formOperatorCache
}

func (e *Evaluator) ensureCharProcCache() map[*entity.Stream][]Operator {
	if e.charProcCache == nil {
		e.charProcCache = make(map[*entity.Stream][]Operator)
	}
	return e.charProcCache
}

func (e *Evaluator) ensureDecodedStreamCache() map[*entity.Stream][]byte {
	if e.decodedStreamCache == nil {
		e.decodedStreamCache = make(map[*entity.Stream][]byte)
	}
	return e.decodedStreamCache
}

func (e *Evaluator) ensureSoftMaskDetailsCache() map[*entity.Stream]softMaskDetails {
	if e.softMaskDetailsCache == nil {
		e.softMaskDetailsCache = make(map[*entity.Stream]softMaskDetails)
	}
	return e.softMaskDetailsCache
}

func (e *Evaluator) ensureRawRGBMatteCache() map[packedRawRGBMatteImageCacheKey]stdimage.Image {
	if e.rawRGBMatteCache == nil {
		e.rawRGBMatteCache = make(map[packedRawRGBMatteImageCacheKey]stdimage.Image)
	}
	return e.rawRGBMatteCache
}

func (e *Evaluator) ensureFontCache() map[*entity.Dict]entity.Font {
	if e.fontCache == nil {
		e.fontCache = make(map[*entity.Dict]entity.Font)
	}
	return e.fontCache
}

func (e *Evaluator) ensureType1FontCache() map[embeddedFontCacheKey]entity.Font {
	if e.type1FontCache == nil {
		e.type1FontCache = make(map[embeddedFontCacheKey]entity.Font)
	}
	return e.type1FontCache
}

func (e *Evaluator) ensureTrueTypeFontCache() map[embeddedFontCacheKey]entity.Font {
	if e.trueTypeFontCache == nil {
		e.trueTypeFontCache = make(map[embeddedFontCacheKey]entity.Font)
	}
	return e.trueTypeFontCache
}

func (e *Evaluator) decodeEntityStream(entityStream *entity.Stream) ([]byte, error) {
	return e.decodeEntityStreamWithSizeHint(entityStream, 0)
}

func (e *Evaluator) decodeImageData(data *domainimage.ImageData) (domainimage.Image, error) {
	if e.imageDecoder == nil {
		e.imageDecoder = image.NewDecoder()
	}
	return e.imageDecoder.Decode(data)
}

func (e *Evaluator) decodeEntityStreamWithSizeHint(entityStream *entity.Stream, sizeHint int) ([]byte, error) {
	if entityStream == nil {
		return nil, errors.Invalid("decode_stream", fmt.Errorf("nil stream"))
	}
	if e.decodedStreamCache != nil {
		if data, ok := e.decodedStreamCache[entityStream]; ok {
			return data, nil
		}
	}
	cacheInDoc := e.docCache != nil && streamHasFilter(entityStream)
	if cacheInDoc {
		if data, ok := e.docCache.GetStream(entityStream.CacheID()); ok {
			if len(data) <= maxCachedDecodedStreamBytes {
				e.ensureDecodedStreamCache()[entityStream] = data
			}
			return data, nil
		}
	}
	infra := stream.NewFromEntity(entityStream)
	if sizeHint > 0 {
		infra.SetDecodeSizeHint(sizeHint)
	}
	decoded, err := infra.Decode()
	if err != nil {
		return nil, err
	}
	decoded = decoded[:len(decoded):len(decoded)]
	if len(decoded) <= maxCachedDecodedStreamBytes {
		e.ensureDecodedStreamCache()[entityStream] = decoded
		if cacheInDoc {
			e.docCache.SetStream(entityStream.CacheID(), decoded)
		}
	}
	return decoded, nil
}

// ColorSpace represents a color with its color space.
type ColorSpace struct {
	Color interface{} // Can be *Color, *Pattern, etc.
}

// Color represents a color value.
type Color struct {
	Hex         string // e.g., "FF0000" for red
	opaqueColor color.Color
	r, g, b     uint8
	hasRGB      bool
}

// Operator represents a PDF graphics operator.
type Operator struct {
	Opcode      string
	Operands    []entity.Object
	DebugIndex  int
	InlineImage *InlineImageOperator
}

// InlineImageOperator stores the uncommon BI image payload out-of-line so the
// common cached Operator stays compact on large Form streams.
type InlineImageOperator struct {
	Dict *entity.Dict
	Data []byte
}

type popplerOrderStrokeCanvas interface {
	StrokePathWithCTM(elements []PathElement, ctm [6]float64, lineWidth float64, dash []float64, phase float64)
}

type popplerOrderStrokePathCanvas interface {
	StrokePathObjectWithCTM(path *Path, ctm [6]float64, lineWidth float64, dash []float64, phase float64)
}

type popplerOrderFillCanvas interface {
	FillPathWithCTM(elements []PathElement, ctm [6]float64, evenOdd bool)
}

type popplerOrderFillPathCanvas interface {
	FillPathObjectWithCTM(path *Path, ctm [6]float64, evenOdd bool)
}

func isContentOperatorKeyword(keyword string) bool {
	switch len(keyword) {
	case 1:
		switch keyword[0] {
		case '"', '\'', 'B', 'F', 'G', 'J', 'K', 'M', 'Q', 'S', 'W', 'b', 'c', 'd', 'f', 'g', 'h', 'i', 'j', 'k', 'l', 'm', 'n', 'q', 's', 'v', 'w', 'y':
			return true
		}
	case 2:
		switch keyword {
		case "B*", "BI", "BT", "BX", "CS", "DP", "Do", "EI", "ET", "EX", "ID", "MP", "RG", "SC", "TD", "TJ", "TL", "T*", "Tc", "Td", "Tf", "Tj", "Tm", "Tr", "Ts", "Tw", "Tz", "W*", "b*", "cm", "cs", "d0", "d1", "f*", "gs", "re", "rg", "ri", "sc", "sh":
			return true
		}
	case 3:
		switch keyword {
		case "BDC", "BMC", "EMC", "SCN", "scn":
			return true
		}
	}
	return false
}

// Evaluate evaluates the content stream(s) for a page.
// Per ISO 32000-1 §7.7.3.3 and upstream Poppler Gfx::display / Lexer (Gfx.cc:607,
// Lexer.cc), when /Contents is an array of streams, the division between streams
// may occur between any lexical tokens (even mid-operator or mid-dictionary), so
// all streams must be parsed as a single logical stream separated by whitespace.
func (e *Evaluator) Evaluate(contents []entity.Object) error {
	if len(contents) == 0 {
		return nil
	}
	if len(contents) == 1 {
		entityStream, ok := contents[0].(*entity.Stream)
		if !ok {
			return nil
		}
		data, err := e.decodeEntityStream(entityStream)
		if err != nil {
			raw := entityStream.RawBytes()
			if len(raw) > 0 {
				_ = e.parseOperators(raw)
			}
			return nil
		}
		return e.parseOperators(data)
	}

	decoded := make([][]byte, 0, len(contents))
	totalLen := 0
	for _, content := range contents {
		entityStream, ok := content.(*entity.Stream)
		if !ok {
			continue
		}
		data, err := e.decodeEntityStream(entityStream)
		if err != nil {
			raw := entityStream.RawBytes()
			if len(raw) == 0 {
				continue
			}
			data = raw
		}
		if len(data) == 0 {
			continue
		}
		decoded = append(decoded, data)
		totalLen += len(data) + 1
	}
	if len(decoded) == 0 {
		return nil
	}
	if len(decoded) == 1 {
		return e.parseOperators(decoded[0])
	}

	combined := make([]byte, 0, totalLen)
	for i, chunk := range decoded {
		if i > 0 {
			combined = append(combined, '\n')
		}
		combined = append(combined, chunk...)
	}
	return e.parseOperators(combined)
}

func (e *Evaluator) executeCachedOperators(ops []Operator) {
	for _, op := range ops {
		if err := e.executeOperator(op); err != nil {
			continue
		}
	}
}

// executeOperator executes a single graphics operator.
func (e *Evaluator) executeOperator(op Operator) error {
	switch op.Opcode {
	case "q":
		// Save graphics state
		return e.saveState()
	case "Q":
		// Restore graphics state, clamped to the current Form/Annot boundary
		// per Poppler Gfx::saveStateStack/restoreStateStack (Gfx.cc:5431-5450).
		if len(e.stateStack) <= e.stateStackFloor {
			return nil
		}
		return e.restoreState()
	case "BT":
		// Begin text object
		e.beginTextObject()
	case "ET":
		// End text object
		e.endTextObject()
		if e.extractText && e.textBuffer.Len() > 0 && !strings.HasSuffix(e.textBuffer.String(), "\n") {
			e.textBuffer.WriteByte('\n')
		}
	case "Tj":
		// Show text
		return e.showText(op)
	case "TJ":
		// Show text with individual glyph positioning
		return e.showTextArray(op)
	case "Td":
		// Move to next line
		return e.moveText(op)
	case "TD":
		// Move to next line with leading
		return e.moveTextSetLeading(op)
	case "T*":
		// Move to start of next line using current leading
		return e.moveTextNextLine()
	case "'":
		// Move to next line and show text
		return e.moveTextNextLineAndShowText(op)
	case "\"":
		// Set word/char spacing, move to next line, and show text
		return e.setSpacingMoveTextNextLineAndShowText(op)
	case "Tm":
		// Set text matrix
		return e.setTextMatrix(op)
	case "Tc":
		// Set character spacing
		return e.setCharSpacing(op)
	case "Tw":
		// Set word spacing
		return e.setWordSpacing(op)
	case "Tz":
		// Set horizontal scaling
		return e.setHorizScaling(op)
	case "TL":
		// Set text leading
		return e.setTextLeading(op)
	case "Tf":
		// Set text font
		return e.setFont(op)
	case "Tr":
		// Set text rendering mode
		return e.setTextRenderMode(op)
	case "Ts":
		// Set text rise
		return e.setTextRise(op)
	case "BMC", "BDC":
		return e.beginMarkedContent(op)
	case "EMC":
		return e.endMarkedContent()
	case "MP", "DP", "BX", "EX":
		// Marked-content point and compatibility-section operators do not affect
		// raster output directly.
		return nil
	case "w":
		// Set line width
		return e.setLineWidth(op)
	case "J":
		// Set line join style
		return e.setLineCap(op)
	case "j":
		// Set line cap style
		return e.setLineJoin(op)
	case "M":
		// Miter limit
		return e.setMiterLimit(op)
	case "d":
		// Set line dash pattern
		return e.setDashPattern(op)
	case "L":
		// Append straight line segment (same as l)
		return e.lineTo(op)
	case "C":
		// Append curved line segment (same as c)
		return e.curveTo(op)
	case "c":
		// Append curved line segment (cubic Bézier)
		return e.curveTo(op)
	case "v":
		// Append curved line segment (cubic Bézier, initial point replicated)
		return e.curveToNoFirstControl(op)
	case "y":
		// Append curved line segment (cubic Bézier, final point replicated)
		return e.curveToNoLastControl(op)
	case "Y":
		// Append curved line segment (cubic Bézier, initial and final points replicated)
		return e.curveToNoLastControl(op)
	case "H":
		// Close subpath (same as h)
		return e.closePath(op)
	case "h":
		// Close subpath
		return e.closePath(op)
	case "l":
		// Append straight line segment
		return e.lineTo(op)
	case "m":
		// Move to current point
		return e.moveTo(op)
	case "re":
		// Append rectangle to path
		return e.rectangle(op)
	case "f":
		// Fill path using nonzero winding rule
		return e.fillPath()
	case "F":
		// Fill path using nonzero winding rule (obsolete)
		return e.fillPath()
	case "f*":
		// Fill path using even-odd rule
		return e.fillPathEvenOdd()
	case "B":
		// Fill and stroke path using nonzero winding rule
		return e.fillAndStrokePath()
	case "B*":
		// Fill and stroke path using even-odd rule
		return e.fillAndStrokePathEvenOdd()
	case "b":
		// Close, fill, and stroke path using nonzero winding rule
		return e.closeFillAndStrokePath()
	case "S":
		// Stroke path
		return e.strokePath()
	case "s":
		// Close and stroke path
		return e.strokeAndClosePath()
	case "b*":
		// Close, fill, and stroke path using even-odd rule
		return e.closeFillAndStrokePathEvenOdd()
	case "n":
		// End path without filling or stroking
		return e.endPath()
	case "W":
		// Set clipping path using nonzero winding rule
		return e.setClipPath()
	case "W*":
		// Set clipping path using even-odd rule
		return e.setClipPathEvenOdd()
	case "CS":
		// Set color space for stroking operations
		return e.setStrokeColorSpace(op)
	case "cs":
		// Set color space for filling operations
		return e.setFillColorSpace(op)
	case "SC":
		// Set color for stroking operations
		return e.setStrokeColorBySpace(op)
	case "SCN":
		// Set color for stroking operations (ICCBased/patterns)
		return e.setStrokeColorBySpace(op)
	case "sc":
		// Set color for filling operations
		return e.setFillColorBySpace(op)
	case "scn":
		// Set color for filling operations (ICCBased/patterns)
		return e.setFillColorBySpace(op)
	case "G":
		// Set gray color for stroking operations
		return e.setGrayStroke(op)
	case "g":
		// Set gray color for filling operations
		return e.setGrayFill(op)
	case "RG":
		// Set RGB color for stroking operations
		return e.setRGBStroke(op)
	case "rg":
		// Set RGB color for filling operations
		return e.setRGBFill(op)
	case "K":
		// Set CMYK color for stroking operations
		return e.setCMYKStroke(op)
	case "k":
		// Set CMYK color for filling operations
		return e.setCMYKFill(op)
	case "sh":
		// Paint shading pattern
		return e.paintShading(op)
	case "gs":
		// Set graphics state parameter
		return e.applyGraphicsStateParameters(op)
	case "Do":
		// Invoke named XObject
		return e.invokeXObject(op)
	case "BI":
		// Begin inline image
		if op.InlineImage != nil {
			return e.executeInlineImageOperator(op)
		}
		return e.beginInlineImage()
	case "ID":
		// Begin inline image data
		// ID is handled specially by the lexer
		// The data between ID and EI is collected as raw bytes
		return nil
	case "EI":
		// End inline image
		return e.endInlineImage()
	case "cm":
		// Concatenate matrix to current transformation matrix
		return e.concatenateMatrix(op)
	case "d0":
		// Type3 font: set width and displacement (no bbox)
		return e.executeD0(op)
	case "d1":
		// Type3 font: set width, bbox, and displacement
		return e.executeD1(op)
	default:
		// Unknown operator - ignore for now
	}

	return nil
}

// Save saves the current graphics state.
func (g *GraphicsState) Save() {
	// Delegate save/restore semantics to the embedded graphics state stack
	// so callers that rely on this API can preserve nested text/state changes.
	if g == nil || g.currentState == nil {
		return
	}
	g.currentState = g.currentState.Save()
}

// Restore restores the last saved graphics state.
func (g *GraphicsState) Restore() {
	if g == nil || g.currentState == nil {
		return
	}
	g.currentState = g.currentState.Restore()
}

// saveState saves the current graphics state (for 'q' operator).
func (e *Evaluator) saveState() error {
	if len(e.stateStack) >= maxGraphicsStateDepth {
		return fmt.Errorf("graphics state stack depth (%d) exceeded", maxGraphicsStateDepth)
	}
	if e.canvas != nil {
		e.canvas.Save()
	}
	e.invalidateCanvasSync()

	// Recycle GraphicsState from pool to reduce heap allocations.
	stateCopy := gsPool.Get().(*GraphicsState)
	*stateCopy = *e.graphics
	stateCopy.textMatrix = e.textMatrix
	stateCopy.textLine = e.textLineMatrix
	stateCopy.textBaseMatrix = e.textBaseMatrix
	stateCopy.textLineX = e.textLineX
	stateCopy.textLineY = e.textLineY
	stateCopy.textUserCurrentX = e.textUserCurrentX
	stateCopy.textUserCurrentY = e.textUserCurrentY
	stateCopy.textUserCurrentValid = e.textUserCurrentValid
	stateCopy.currentState = cloneCurrentState(e.graphics.currentState)

	// Push onto stack (pre-allocated with capacity to reduce growslice).
	e.stateStack = append(e.stateStack, stateCopy)
	return nil
}

func (e *Evaluator) preserveNonEmptyCallerPathOnSavedState() {
	if e == nil || e.graphics == nil || len(e.stateStack) == 0 {
		return
	}
	saved := e.stateStack[len(e.stateStack)-1]
	if e.graphics.path != nil && !e.graphics.path.IsEmpty() {
		saved.path = e.graphics.path.Clone()
	}
	if e.graphics.rawPath != nil && !e.graphics.rawPath.IsEmpty() {
		saved.rawPath = e.graphics.rawPath.Clone()
	}
}

// restoreState restores the last saved graphics state (for 'Q' operator).
func (e *Evaluator) restoreState() error {
	if len(e.stateStack) == 0 {
		return fmt.Errorf("graphics state stack is empty")
	}

	currentState := e.graphics.currentState

	// Pop from stack
	state := e.stateStack[len(e.stateStack)-1]
	e.stateStack[len(e.stateStack)-1] = nil // Clear reference for GC
	e.stateStack = e.stateStack[:len(e.stateStack)-1]

	// Restore graphics state
	e.graphics.transform = state.transform
	e.graphics.baseTransform = state.baseTransform
	e.graphics.lineWidth = state.lineWidth
	e.graphics.fillAlpha = state.fillAlpha
	e.graphics.strokeAlpha = state.strokeAlpha
	e.graphics.blendMode = state.blendMode
	e.graphics.alphaIsShape = state.alphaIsShape
	e.graphics.transferRed = state.transferRed
	e.graphics.transferGreen = state.transferGreen
	e.graphics.transferBlue = state.transferBlue
	e.graphics.transferGray = state.transferGray
	e.graphics.transferActive = state.transferActive
	e.graphics.fillColor = state.fillColor
	e.graphics.strokeColor = state.strokeColor
	e.graphics.fillPattern = state.fillPattern
	e.graphics.strokePattern = state.strokePattern
	e.graphics.fillCS = state.fillCS
	e.graphics.strokeCS = state.strokeCS
	e.graphics.fillParsedCS = state.fillParsedCS
	e.graphics.strokeParsedCS = state.strokeParsedCS
	e.graphics.fillPatternBaseCS = state.fillPatternBaseCS
	e.graphics.strokePatternBaseCS = state.strokePatternBaseCS
	e.graphics.font = state.font
	e.graphics.fontDebugName = state.fontDebugName
	e.graphics.fontSize = state.fontSize
	restoredCurrentState := state.currentState
	e.graphics.currentState = restoredCurrentState
	e.graphics.strokeAdjust = state.strokeAdjust
	e.syncTextMatricesState(state.textMatrix, state.textLine)
	e.textBaseMatrix = state.textBaseMatrix
	e.textLineX = state.textLineX
	e.textLineY = state.textLineY
	e.textUserCurrentX = state.textUserCurrentX
	e.textUserCurrentY = state.textUserCurrentY
	e.textUserCurrentValid = state.textUserCurrentValid
	e.graphics.path = state.path
	e.graphics.rawPath = state.rawPath
	e.graphics.pathClip = state.pathClip
	e.graphics.clipMode = state.clipMode
	e.graphics.pendingClip = state.pendingClip
	e.graphics.pendingClipMode = state.pendingClipMode

	// Return state to pool for reuse.
	*state = GraphicsState{}
	gsPool.Put(state)
	if currentState != restoredCurrentState {
		releaseCurrentState(currentState)
	}

	if e.canvas != nil {
		e.canvas.Restore()
	}
	e.invalidateCanvasSync()

	return nil
}

// concatenateMatrix concatenates a matrix to the current transformation matrix.
func (e *Evaluator) concatenateMatrix(op Operator) error {
	if len(op.Operands) < 6 {
		return fmt.Errorf("cm operator requires 6 operands")
	}

	// Get matrix operands
	var matrix [6]float64
	for i := 0; i < 6; i++ {
		num, err := getNumberOperand(op.Operands[i])
		if err != nil {
			// Be permissive for malformed content streams and continue rendering.
			return nil
		}
		matrix[i] = num
	}

	// Concatenate with current transform.
	// PDF cm semantics: newCTM = currentCTM × matrix.
	e.graphics.transform = multiplyMatrix(e.graphics.transform, matrix)

	return nil
}

// multiplyMatrix multiplies two 3x2 matrices (represented as 6-element arrays)
func multiplyMatrix(a, b [6]float64) [6]float64 {
	return [6]float64{
		a[0]*b[0] + a[2]*b[1],
		a[1]*b[0] + a[3]*b[1],
		a[0]*b[2] + a[2]*b[3],
		a[1]*b[2] + a[3]*b[3],
		a[0]*b[4] + a[2]*b[5] + a[4],
		a[1]*b[4] + a[3]*b[5] + a[5],
	}
}

func transformPointWithMatrix(m [6]float64, x, y float64) (float64, float64) {
	tx := m[0]*x + m[2]*y + m[4]
	ty := m[1]*x + m[3]*y + m[5]
	return tx, ty
}

func (e *Evaluator) currentImageTransform() [6]float64 {
	return e.graphics.transform
}

func cloneCurrentState(src *graphics.State) *graphics.State {
	if src == nil {
		return graphics.NewStateWithoutCurrentPath()
	}

	// Value copy captures all scalar fields; only slices/pointers need deep copy.
	dst := graphicsStatePool.Get().(*graphics.State)
	*dst = *src

	if dash := src.GetDashArray(); len(dash) > 0 {
		copiedDash := append([]float64(nil), dash...)
		dst.SetDashArray(copiedDash, src.GetDashPhase())
	}
	// Renderer path/clip state is tracked on GraphicsState itself; the embedded
	// graphics.State path fields are legacy content-operator state and are not
	// consulted by this evaluator.
	dst.SetCurrentPath(nil)
	dst.SetClipPath(nil)

	return dst
}

func releaseCurrentState(state *graphics.State) {
	if state == nil {
		return
	}
	*state = graphics.State{}
	graphicsStatePool.Put(state)
}

func (e *Evaluator) releaseSavedGraphicsStates() {
	for i, state := range e.stateStack {
		if state == nil {
			continue
		}
		releaseCurrentState(state.currentState)
		*state = GraphicsState{}
		gsPool.Put(state)
		e.stateStack[i] = nil
	}
	e.stateStack = e.stateStack[:0]
}

// concatenateMatrixToCTM concatenates a matrix to the current transformation matrix.
func (e *Evaluator) concatenateMatrixToCTM(matrix [6]float64) {
	e.graphics.transform = multiplyMatrix(e.graphics.transform, matrix)
}

// setLineWidth sets the line width - 'w' operator.
func (e *Evaluator) setLineWidth(op Operator) error {
	if len(op.Operands) < 1 {
		return fmt.Errorf("w operator requires 1 operand")
	}

	width, err := getNumberOperand(op.Operands[0])
	if err != nil {
		return fmt.Errorf("w operator: invalid width value: %w", err)
	}

	// Line width must be positive
	if width < 0 {
		width = 0
	}

	e.graphics.lineWidth = width
	e.graphics.currentState.SetLineWidth(width)

	return nil
}

// setLineCap sets the line cap style - 'J' operator.
func (e *Evaluator) setLineCap(op Operator) error {
	if len(op.Operands) < 1 {
		return fmt.Errorf("j operator requires 1 operand")
	}

	// Store line cap style in currentState
	if styleVal, ok := op.Operands[0].(*entity.Integer); ok {
		e.graphics.currentState.SetLineCap(int(styleVal.Value()))
	}

	return nil
}

// setLineJoin sets the line join style - 'j' operator.
func (e *Evaluator) setLineJoin(op Operator) error {
	if len(op.Operands) < 1 {
		return fmt.Errorf("j operator requires 1 operand")
	}

	// Store line join style in currentState
	if styleVal, ok := op.Operands[0].(*entity.Integer); ok {
		e.graphics.currentState.SetLineJoin(int(styleVal.Value()))
	}

	return nil
}

// setMiterLimit sets the miter limit - 'M' operator.
func (e *Evaluator) setMiterLimit(op Operator) error {
	if len(op.Operands) < 1 {
		return fmt.Errorf("m operator requires 1 operand")
	}

	limit, err := getNumberOperand(op.Operands[0])
	if err != nil {
		return fmt.Errorf("m operator: invalid limit value: %w", err)
	}

	// Store miter limit in the graphics state
	// The miter limit is used when stroke rendering with miter joins
	// If the miter length would exceed the miter limit, a bevel join is used instead
	e.graphics.currentState.SetMiterLimit(limit)

	return nil
}

// setDashPattern sets the line dash pattern - 'd' operator.
func (e *Evaluator) setDashPattern(op Operator) error {
	if len(op.Operands) < 2 {
		return fmt.Errorf("d operator requires 2 operands")
	}

	dashArrayObj, ok := op.Operands[0].(*entity.Array)
	if !ok {
		return fmt.Errorf("d operator: first operand must be an array")
	}

	phase, err := getNumberOperand(op.Operands[1])
	if err != nil {
		return fmt.Errorf("d operator: invalid phase value: %w", err)
	}

	dashArray := make([]float64, 0, dashArrayObj.Len())
	for i := 0; i < dashArrayObj.Len(); i++ {
		value, numErr := getNumberOperand(dashArrayObj.Get(i))
		if numErr != nil {
			return fmt.Errorf("d operator: invalid dash value at index %d: %w", i, numErr)
		}
		dashArray = append(dashArray, value)
	}

	e.graphics.currentState.SetDashArray(dashArray, phase)
	return nil
}
