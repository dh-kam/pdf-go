package renderer

import (
	"testing"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

func TestEvaluatorGuardsFormRecursionType3RecursionAndGStateDepth(t *testing.T) {
	// 1. Self-recursive Form XObject: /F1 Do invoking itself
	formDict := entity.NewDict()
	formDict.Set(entity.Name("Type"), entity.Name("XObject"))
	formDict.Set(entity.Name("Subtype"), entity.Name("Form"))
	formDict.Set(entity.Name("BBox"), entity.NewArray(
		entity.NewInteger(0), entity.NewInteger(0), entity.NewInteger(100), entity.NewInteger(100),
	))
	formStream := entity.NewStream(formDict, []byte("/F1 Do"))
	xobjDict := entity.NewDict()
	xobjDict.Set(entity.Name("F1"), formStream)
	resDict := entity.NewDict()
	resDict.Set(entity.Name("XObject"), xobjDict)
	formDict.Set(entity.Name("Resources"), resDict)

	ev := NewEvaluator(nil)
	ev.resources = resDict
	// Calling evaluateFormXObject directly triggers the inner /F1 Do, which must detect the cycle and stop
	_ = ev.evaluateFormXObject(formStream, entity.Name("F1"))
	if ev.formDepth != 0 || len(ev.activeForms) != 0 {
		t.Fatalf("expected clean form recursion state after cycle guard, got depth=%d active=%d", ev.formDepth, len(ev.activeForms))
	}

	// 2. Type3 cyclic charproc guard
	charProc := entity.NewStream(entity.NewDict(), []byte("BT /T3 12 Tf (A) Tj ET"))
	t3Font := entity.NewType3Font(
		"T3",
		[6]float64{0.001, 0, 0, 0.001, 0, 0},
		map[string]*entity.Stream{"A": charProc},
		map[uint32]string{65: "A"},
		map[uint32]float64{65: 500},
		65, 65,
		[4]float64{0, 0, 1000, 1000},
	)
	ev2 := NewEvaluator(nil)
	ev2.activeType3Procs = map[*entity.Stream]struct{}{charProc: {}}
	if err := ev2.renderType3Glyph(t3Font, 65, 0, 0, 12); err == nil {
		t.Fatalf("expected cyclic type3 charproc error")
	}

	// 3. Unbounded q (saveState) stack depth guard
	ev3 := NewEvaluator(nil)
	for i := 0; i < maxGraphicsStateDepth; i++ {
		if err := ev3.saveState(); err != nil {
			t.Fatalf("unexpected saveState error at depth %d: %v", i, err)
		}
	}
	if err := ev3.saveState(); err == nil {
		t.Fatalf("expected saveState to fail once maxGraphicsStateDepth (%d) is reached", maxGraphicsStateDepth)
	}
}
