package postscript

import (
	"math"
	"testing"
)

func TestPostScriptEvaluatorGuardsInfiniteLoopAndBadJumps(t *testing.T) {
	// 1. Backward jump infinite loop: { 0 j }
	loopEval := NewEvaluator([]Operator{0.0, "j"})
	if _, err := loopEval.Execute(nil); err == nil {
		t.Fatalf("expected step budget error for infinite loop { 0 j }")
	}

	// 2. Negative jump target: { -1 j } must return error instead of slice OOB panic
	negJump := NewEvaluator([]Operator{-1.0, "j"})
	if _, err := negJump.Execute(nil); err == nil {
		t.Fatalf("expected error for negative jump target")
	}

	// 3. NaN / Inf / out-of-bounds jz target
	nanJump := NewEvaluator([]Operator{0.0, math.NaN(), "jz"})
	if _, err := nanJump.Execute(nil); err == nil {
		t.Fatalf("expected error for NaN jump target")
	}

	// 4. Oversized initial stack (> maxStackSize) must not panic in NewStack or Execute
	bigStack := make([]float64, maxStackSize+25)
	s := NewStack(bigStack)
	if len(s.ToSlice()) != maxStackSize {
		t.Fatalf("expected clamped stack len %d, got %d", maxStackSize, len(s.ToSlice()))
	}
	simpleEval := NewEvaluator([]Operator{1.0, "add"})
	if _, err := simpleEval.Execute(bigStack); err == nil {
		t.Fatalf("expected Execute to reject initial stack exceeding maxStackSize")
	}

	// 5. Extreme bitshift values must not shift by huge negative/overflow amount
	bsEval := NewEvaluator([]Operator{1.0, float64(math.MinInt32), "bitshift"})
	res, err := bsEval.Execute(nil)
	if err != nil || len(res) != 1 || res[0] != 0 {
		t.Fatalf("extreme bitshift = (%v, %v), want ([0], nil)", res, err)
	}

	// 6. Valid forward conditional & arithmetic non-regression
	validEval := NewEvaluator([]Operator{3.0, 4.0, "add", 2.0, "mul"})
	out, err := validEval.Execute(nil)
	if err != nil || len(out) != 1 || out[0] != 14 {
		t.Fatalf("valid program = (%v, %v), want ([14], nil)", out, err)
	}
}
