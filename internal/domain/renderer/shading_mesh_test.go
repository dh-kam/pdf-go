package renderer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

func TestQuantizeMeshColorComponentUsesPopplerFixedPointTruncation(t *testing.T) {
	value := (42.9 / 65536.0)

	assert.Equal(t, 42.0/65536.0, quantizeMeshColorComponent(value))
	assert.Equal(t, 1.0, quantizeMeshColorComponent(1))
}

func TestBuildCoonsPatchComputesInteriorControlPoints(t *testing.T) {
	// Unit square Coons patch (flag 0): boundary points along [0,1]x[0,1].
	pts := [][2]float64{
		{0, 0}, {0, 1.0 / 3}, {0, 2.0 / 3}, {0, 1},
		{1.0 / 3, 1}, {2.0 / 3, 1}, {1, 1}, {1, 2.0 / 3},
		{1, 1.0 / 3}, {1, 0}, {2.0 / 3, 0}, {1.0 / 3, 0},
	}
	cols := [][]float64{{0}, {0.25}, {0.75}, {1}}
	p, err := buildCoonsPatch(0, pts, cols, nil)
	require.NoError(t, err)
	assert.InDelta(t, 1.0/3, p.X[1][1], 1e-9)
	assert.InDelta(t, 1.0/3, p.Y[1][1], 1e-9)
	assert.InDelta(t, 1.0/3, p.X[1][2], 1e-9)
	assert.InDelta(t, 2.0/3, p.Y[1][2], 1e-9)
	assert.InDelta(t, 2.0/3, p.X[2][1], 1e-9)
	assert.InDelta(t, 1.0/3, p.Y[2][1], 1e-9)
	assert.InDelta(t, 2.0/3, p.X[2][2], 1e-9)
	assert.InDelta(t, 2.0/3, p.Y[2][2], 1e-9)
	assert.Equal(t, []float64{0.75}, p.Colors[1][1])
}

type shadingMatrixRecordingCanvas struct {
	*testCanvas
	gotMatrix [6]float64
}

func (c *shadingMatrixRecordingCanvas) DrawShadingPattern(p *entity.ShadingPattern, _ [4]float64) error {
	c.gotMatrix = p.Matrix()
	return nil
}

func TestRenderShadingWithNamePassesCTMToPatchMeshShading(t *testing.T) {
	e := NewEvaluator(nil)
	canvas := &shadingMatrixRecordingCanvas{testCanvas: newRecordingCanvas()}
	e.SetCanvas(canvas)
	e.graphics.transform = [6]float64{2, 0, 0, -2, 10, 20}

	sh := entity.NewShading(entity.ShadingTensorProductPatch, "DeviceCMYK")
	require.NoError(t, e.renderShadingWithName(sh, "Sh0"))
	assert.Equal(t, [6]float64{2, 0, 0, -2, 10, 20}, canvas.gotMatrix)
}
