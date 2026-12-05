//revive:disable:exported
//nolint:unused
package canvas

import (
	"fmt"
	"image"
	"image/draw"

	"math"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/domain/renderer"
)

func isFinitePositive(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0) && value > 0
}

func normalizePatternSpan(primary, fallback float64) (float64, error) {
	if isFinitePositive(primary) {
		return primary, nil
	}
	if isFinitePositive(fallback) {
		return fallback, nil
	}
	return 0, fmt.Errorf("invalid pattern span primary=%v fallback=%v", primary, fallback)
}

func patternCellBounds(bbox [4]float64, xStep, yStep float64) (image.Rectangle, error) {
	width, err := normalizePatternSpan(bbox[2]-bbox[0], xStep)
	if err != nil {
		return image.Rectangle{}, err
	}
	height, err := normalizePatternSpan(bbox[3]-bbox[1], yStep)
	if err != nil {
		return image.Rectangle{}, err
	}

	pixelWidth := int(math.Ceil(width))
	if pixelWidth < 1 {
		pixelWidth = 1
	}
	pixelHeight := int(math.Ceil(height))
	if pixelHeight < 1 {
		pixelHeight = 1
	}

	if pixelWidth > maxPatternCellSize || pixelHeight > maxPatternCellSize {
		return image.Rectangle{}, fmt.Errorf("pattern cell too large: %dx%d", pixelWidth, pixelHeight)
	}
	if pixelWidth > 0 && pixelHeight > maxPatternCellPixels/pixelWidth {
		return image.Rectangle{}, fmt.Errorf("pattern cell exceeds pixel budget: %dx%d", pixelWidth, pixelHeight)
	}

	return image.Rect(0, 0, pixelWidth, pixelHeight), nil
}

// DrawTilingPattern draws a tiling pattern to fill the specified bounding box.
func (c *ImageCanvas) DrawTilingPattern(pattern *entity.TilingPattern, bbox [4]float64) error {
	patternBBox := pattern.GetBBox()

	// Extract scale from the effective pattern matrix (already CTM × patternMatrix).
	// This converts pattern-space units to device-space (pixel) units.
	matrix := pattern.Matrix()
	scaleX := math.Hypot(matrix[0], matrix[1])
	scaleY := math.Hypot(matrix[2], matrix[3])
	if scaleX <= 0 {
		scaleX = 1
	}
	if scaleY <= 0 {
		scaleY = 1
	}

	rawXStep := math.Abs(pattern.GetXStep())
	rawYStep := math.Abs(pattern.GetYStep())
	rawCellW := math.Abs(patternBBox[2] - patternBBox[0])
	rawCellH := math.Abs(patternBBox[3] - patternBBox[1])

	var err error
	rawXStep, err = normalizePatternSpan(rawXStep, rawCellW)
	if err != nil {
		return fmt.Errorf("invalid tiling pattern x step: %w", err)
	}
	rawYStep, err = normalizePatternSpan(rawYStep, rawCellH)
	if err != nil {
		return fmt.Errorf("invalid tiling pattern y step: %w", err)
	}
	rawCellW, err = normalizePatternSpan(rawCellW, rawXStep)
	if err != nil {
		return fmt.Errorf("invalid tiling pattern width: %w", err)
	}
	rawCellH, err = normalizePatternSpan(rawCellH, rawYStep)
	if err != nil {
		return fmt.Errorf("invalid tiling pattern height: %w", err)
	}

	// Convert pattern-space step dimensions to device-space (pixel) dimensions.
	xStepPx := rawXStep * scaleX
	yStepPx := rawYStep * scaleY

	cellScaleX := scaleX
	cellScaleY := scaleY

	// Fill area in canvas Y-down space.
	fillXMin := bbox[0]
	fillXMax := bbox[2]
	fillYMin := bbox[1] // canvas Y top (smallest row index)
	fillYMax := bbox[3] // canvas Y bottom (largest row index)
	fillWidth := fillXMax - fillXMin
	fillHeight := fillYMax - fillYMin
	if math.IsNaN(fillWidth) || math.IsNaN(fillHeight) || math.IsInf(fillWidth, 0) || math.IsInf(fillHeight, 0) {
		return fmt.Errorf("invalid tiling fill bbox: %v", bbox)
	}
	if fillWidth <= 0 || fillHeight <= 0 {
		return nil
	}

	content := pattern.GetContent()
	resources := pattern.GetResources()

	// The pattern tiles from its origin (matrix translation in device Y-up space).
	originX := matrix[4]
	originYDev := matrix[5] // device Y-up

	// Convert fill bbox from canvas Y-down to device Y-up ranges.
	fillYDevMin := float64(c.height) - fillYMax // device Y of fill bottom edge
	fillYDevMax := float64(c.height) - fillYMin // device Y of fill top edge

	// Compute cell size in pixels (based on BBox dimensions).
	// Check this before tile range to catch oversized cells early.
	cellWPx := rawCellW * cellScaleX
	cellHPx := rawCellH * cellScaleY
	cellW_int := int(math.Ceil(cellWPx))
	cellH_int := int(math.Ceil(cellHPx))
	if cellW_int <= 0 {
		cellW_int = 1
	}
	if cellH_int <= 0 {
		cellH_int = 1
	}
	if cellW_int > maxPatternCellSize || cellH_int > maxPatternCellSize ||
		cellW_int*cellH_int > maxPatternCellPixels {
		return fmt.Errorf("tiling pattern cell too large: %dx%d", cellW_int, cellH_int)
	}

	// Tile indices that cover the fill area.
	// A tile at index i has content in device X range [tileX + bbox[0]*scaleX, tileX + bbox[2]*scaleX].
	// For content to intersect [fillXMin, fillXMax]:
	//   tileX + bbox[2]*scaleX > fillXMin  →  i > (fillXMin - bbox[2]*scaleX - originX) / xStepPx
	//   tileX + bbox[0]*scaleX < fillXMax  →  i < (fillXMax - bbox[0]*scaleX - originX) / xStepPx
	bboxX0Px := patternBBox[0] * scaleX
	bboxX2Px := patternBBox[2] * scaleX
	bboxY1Px := patternBBox[1] * scaleY // PDF Y-up: bottom of bbox
	bboxY3Px := patternBBox[3] * scaleY // PDF Y-up: top of bbox
	startI := int(math.Floor((fillXMin-bboxX2Px-originX)/xStepPx)) - 1
	endI := int(math.Ceil((fillXMax-bboxX0Px-originX)/xStepPx)) + 1
	startJ := int(math.Floor((fillYDevMin-bboxY3Px-originYDev)/yStepPx)) - 1
	endJ := int(math.Ceil((fillYDevMax-bboxY1Px-originYDev)/yStepPx)) + 1

	numX := endI - startI + 1
	numY := endJ - startJ + 1
	if numX <= 0 || numY <= 0 {
		return nil
	}
	const maxTiles = 16384
	if numX > maxTiles || numY > maxTiles || numX*numY > maxTiles*4 {
		return fmt.Errorf("too many pattern tiles: %dx%d", numX, numY)
	}

	if len(content) > 0 {
		parserEval := renderer.NewEvaluator(&patternXRef{})
		ops, err := parserEval.ParseContentOperators(content)
		if err != nil {
			return fmt.Errorf("parse tiling pattern tile content: %w", err)
		}
		if len(ops) == 0 {
			return nil
		}
		stepMismatch := tilingPatternStepMismatch(rawCellW, rawCellH, rawXStep, rawYStep)

		// Poppler's fallback path replays each tile as vector content. For very small
		// cells, pre-rendering one prototype and stamping it loses device-phase
		// information and measurably hurts parity on PGF dot patterns.
		if shouldReplayTilingPatternPerTile(ops, cellW_int, cellH_int, stepMismatch) {
			return c.drawTilingPatternByTileReplay(
				pattern,
				ops,
				resources,
				scaleX,
				scaleY,
				patternBBox,
				startI,
				endI,
				startJ,
				endJ,
				originX,
				originYDev,
				xStepPx,
				yStepPx,
			)
		}

		// Pre-render one cell canvas and stamp it at each tile position.
		// The cell canvas is sized to the pattern BBox in pixels (ceiling).
		// Pattern space → cell canvas via: [scaleX, 0, 0, scaleY, cellTX, cellTY].
		// Convention: bbox bottom (y=bbox[1]) aligns with cell bottom (row = cellH_int when using
		// float64(c.height) for Y-flip). Pattern (0,0) maps to cell row (cellH_int + bbox[1]*scaleY).
		// Stamp position accounts for bbox[3]*scaleY offset.
		cellTX := -patternBBox[0] * cellScaleX
		cellTY := -patternBBox[1] * cellScaleY

		cellImg := image.NewRGBA(image.Rect(0, 0, cellW_int, cellH_int))
		cellCanvas := NewImageCanvas(image.Rect(0, 0, cellW_int, cellH_int)).(*ImageCanvas)
		cellCanvas.img = cellImg
		cellCanvas.height = cellH_int
		cellCanvas.width = cellW_int
		cellCanvas.SetPageYOriginPx(cellHPx) // Use float cell height for precise glyph rendering

		cellEval := renderer.NewEvaluator(&patternXRef{})
		cellEval.SetCanvas(cellCanvas)
		setTilingPatternEvaluatorResources(cellEval, pattern, resources)
		if pattern.IsUncolored() {
			cellEval.SetFillColor(c.fillColor)
			cellEval.SetStrokeColor(c.fillColor)
		}
		cellEval.SetFillPattern(nil)
		cellEval.SetStrokePattern(nil)
		cellEval.SetInitialTransform([6]float64{cellScaleX, 0, 0, cellScaleY, cellTX, cellTY})
		cellEval.ExecuteOperators(ops)

		// Bbox corners in device pixels relative to tile origin.
		bboxLeftX := patternBBox[0] * cellScaleX
		bboxTopY := patternBBox[3] * cellScaleY

		cellSrcBounds := cellImg.Bounds()
		mainBounds := c.img.Bounds()

		for i := startI; i <= endI; i++ {
			tileX := originX + float64(i)*xStepPx
			cellDestX := int(math.Round(tileX + bboxLeftX))
			// X step clip: tile owns cols [ceil(tileX), ceil(tileX+xStepPx)).
			stepClipXMin := int(math.Ceil(tileX))
			stepClipXMax := int(math.Ceil(tileX + xStepPx))

			for j := startJ; j <= endJ; j++ {
				tileY := originYDev + float64(j)*yStepPx
				cellDestY := int(math.Ceil(float64(c.height) - tileY - bboxTopY))
				// Y step clip: tile owns rows [ceil(c.height-tileY-yStepPx), ceil(c.height-tileY)).
				stepClipYMin := int(math.Ceil(float64(c.height) - tileY - yStepPx))
				stepClipYMax := int(math.Ceil(float64(c.height) - tileY))

				dstRect := image.Rect(cellDestX, cellDestY, cellDestX+cellW_int, cellDestY+cellH_int)
				stepClip := image.Rect(stepClipXMin, stepClipYMin, stepClipXMax, stepClipYMax)
				clipped := dstRect.Intersect(mainBounds).Intersect(stepClip)
				if clipped.Empty() {
					// When step clip is entirely off-canvas (large bbox offset relative to step),
					// fall back to cell bounds clipping to paint the visible content.
					clipped = dstRect.Intersect(mainBounds)
					if clipped.Empty() {
						continue
					}
				}
				srcPt := cellSrcBounds.Min.Add(clipped.Min.Sub(dstRect.Min))
				draw.Draw(c.img, clipped, cellImg, srcPt, draw.Over)
			}
		}
	}

	return nil
}

func (c *ImageCanvas) drawTilingPatternByTileReplay(
	pattern *entity.TilingPattern,
	ops []renderer.Operator,
	resources *entity.Dict,
	scaleX float64,
	scaleY float64,
	patternBBox [4]float64,
	startI int,
	endI int,
	startJ int,
	endJ int,
	originX float64,
	originYDev float64,
	xStepPx float64,
	yStepPx float64,
) error {
	if len(ops) == 0 {
		return nil
	}

	mainBounds := c.img.Bounds()
	yOrigin := c.canvasYOrigin()
	bboxMinX := math.Min(patternBBox[0], patternBBox[2]) * scaleX
	bboxMaxX := math.Max(patternBBox[0], patternBBox[2]) * scaleX
	bboxMinYDev := math.Min(patternBBox[1], patternBBox[3]) * scaleY
	bboxMaxYDev := math.Max(patternBBox[1], patternBBox[3]) * scaleY

	for i := startI; i <= endI; i++ {
		tileX := originX + float64(i)*xStepPx
		for j := startJ; j <= endJ; j++ {
			tileYDev := originYDev + float64(j)*yStepPx

			tileMinX := int(math.Floor(tileX+bboxMinX)) - 2
			tileMaxX := int(math.Ceil(tileX+bboxMaxX)) + 2
			tileMinY := int(math.Floor(yOrigin-(tileYDev+bboxMaxYDev))) - 2
			tileMaxY := int(math.Ceil(yOrigin-(tileYDev+bboxMinYDev))) + 2

			tileBounds := image.Rect(tileMinX, tileMinY, tileMaxX, tileMaxY).Intersect(mainBounds)
			if tileBounds.Empty() {
				continue
			}

			tileCanvas := NewImageCanvas(tileBounds).(*ImageCanvas)
			tileCanvas.width = c.width
			tileCanvas.height = c.height
			tileCanvas.pageYOriginPx = yOrigin

			tileEval := renderer.NewEvaluator(patternCellXRef(pattern))
			tileEval.SetCanvas(tileCanvas)
			setTilingPatternEvaluatorResources(tileEval, pattern, resources)
			if pattern.IsUncolored() {
				tileEval.SetFillColor(c.fillColor)
				tileEval.SetStrokeColor(c.fillColor)
			}
			tileEval.SetFillPattern(nil)
			tileEval.SetStrokePattern(nil)
			tileEval.SetInitialTransform([6]float64{scaleX, 0, 0, scaleY, tileX, tileYDev})
			tileEval.ExecuteOperators(ops)

			draw.Draw(c.img, tileBounds, tileCanvas.img, tileBounds.Min, draw.Over)
		}
	}

	return nil
}

func setTilingPatternEvaluatorResources(eval *renderer.Evaluator, pattern *entity.TilingPattern, resources *entity.Dict) {
	if eval == nil {
		return
	}
	if pattern != nil {
		if stack := pattern.GetResourceStack(); len(stack) > 0 {
			eval.SetResourceStack(stack)
			return
		}
	}
	if resources != nil {
		eval.SetResources(resources)
	}
}
