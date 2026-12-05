package renderer

import (
	"testing"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEvaluateFormXObjectIsolatesUnbalancedRestoreAndExcessSave(t *testing.T) {
	// Form contains extra Q operators before painting and an unclosed q at the end.
	// Poppler Gfx::drawForm isolates the form state stack so unbalanced Q cannot
	// pop the form's Matrix/BBox or caller graphics state, and excess q is unwound.
	formDict := entity.NewDict()
	formDict.Set(entity.Name("Type"), entity.Name("XObject"))
	formDict.Set(entity.Name("Subtype"), entity.Name("Form"))
	formDict.Set(entity.Name("BBox"), entity.NewArray(
		entity.NewReal(0), entity.NewReal(0), entity.NewReal(100), entity.NewReal(100),
	))
	formDict.Set(entity.Name("Matrix"), entity.NewArray(
		entity.NewReal(1), entity.NewReal(0), entity.NewReal(0), entity.NewReal(1),
		entity.NewReal(50), entity.NewReal(60),
	))
	form := entity.NewStream(formDict, []byte("Q Q Q q 2 0 0 2 0 0 cm q"))

	eval := NewEvaluator(nil)
	eval.SetInitialTransform([6]float64{1, 0, 0, 1, 10, 20})
	// Push one caller state so len(stateStack) == 1 before form execution.
	require.NoError(t, eval.saveState())
	eval.graphics.lineWidth = 7.5

	require.NoError(t, eval.EvaluateFormXObject(form, entity.Name("Fm0")))

	// Caller state and stack depth must remain intact.
	assert.Equal(t, 1, len(eval.stateStack))
	assert.Equal(t, 0, eval.stateStackFloor)
	assert.InDelta(t, 7.5, eval.graphics.lineWidth, 1e-9)
	assert.Equal(t, [6]float64{1, 0, 0, 1, 10, 20}, eval.graphics.transform)
}
