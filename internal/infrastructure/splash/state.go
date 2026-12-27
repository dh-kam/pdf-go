package splash

import (
	"sync"

	"github.com/dh-kam/pdf-go/internal/infrastructure/splash/xpath"
)

var splashStatePool sync.Pool

const (
	blendKindNormal uint8 = iota
	blendKindMultiply
	blendKindOther
)

// state mirrors SplashState (SplashState.h:53-129).
type state struct {
	matrix               [6]float64
	strokePattern        Pattern
	fillPattern          Pattern
	strokeAlpha          float64
	fillAlpha            float64
	patternStrokeAlpha   float64
	patternFillAlpha     float64
	multiplyPatternAlpha bool
	lineWidth            float64
	miterLimit           float64
	flatness             float64
	lineDashPhase        float64
	lineCap              int
	lineJoin             int
	lineDash             []float64
	strokeAdjust         bool
	clip                 any // TODO(phase2): retype to *xpath.Clip once xpath subpkg lands.
	clipShared           bool
	next                 *state
	*transferTables
	// blendFunc mirrors SplashState::blendFunc (SplashState.h:117). Per-pixel
	// blend formula installed by SetBlendFunc; nil means default Normal blend.
	blendFunc BlendFunc
	blendKind uint8
	// softMask mirrors SplashState::softMask (SplashState.h:121, Splash.cc:475-485).
	// Single-channel (ModeMono8) alpha bitmap multiplied into aSrc per pixel.
	softMask       *Bitmap
	softMaskClip   clipBoundsSnapshot
	softMaskClipOK bool
	// inNonIsolatedGroup mirrors SplashState::inNonIsolatedGroup. When true,
	// pipeRun folds the saved backdrop alpha into alphaI/alphaIm1.
	inNonIsolatedGroup bool
}

type clipBoundsSnapshot struct {
	vector      [4]float64
	vectorOK    bool
	effective   [4]float64
	effectiveOK bool
	offsetX     int
	offsetY     int
}

type softMaskStateSnapshot struct {
	mask   *Bitmap
	clip   clipBoundsSnapshot
	clipOK bool
}

// copy returns a shallow clone of s (SplashState.h:61).
func (s *state) copy() *state {
	if s == nil {
		return nil
	}
	c := *s
	if c.transferTables == nil {
		c.transferTables = &identityTransferTables
	}
	c.next = nil
	c.clipShared = false
	if clip, ok := s.clip.(*xpath.Clip); ok && clip != nil {
		c.clip = clip.Clone()
	}
	if s.lineDash != nil {
		c.lineDash = append([]float64(nil), s.lineDash...)
	}
	return &c
}

// copyPooledCoW returns a pooled shallow clone of s that shares s.clip via
// copy-on-write until a clip mutation clones it. Used by SaveState/RestoreState.
func (s *state) copyPooledCoW() *state {
	if s == nil {
		return nil
	}
	var c *state
	if v := splashStatePool.Get(); v != nil {
		c = v.(*state)
	} else {
		c = new(state)
	}
	*c = *s
	if c.transferTables == nil {
		c.transferTables = &identityTransferTables
	}
	c.next = nil
	if c.clip != nil {
		s.clipShared = true
		c.clipShared = true
	}
	if s.lineDash != nil {
		c.lineDash = append([]float64(nil), s.lineDash...)
	}
	return c
}

func releaseSplashState(s *state) {
	if s == nil {
		return
	}
	*s = state{}
	splashStatePool.Put(s)
}

type transferTables struct {
	grayTransfer    [256]byte
	rgbTransferR    [256]byte
	rgbTransferG    [256]byte
	rgbTransferB    [256]byte
	cmykTransferC   [256]byte
	cmykTransferM   [256]byte
	cmykTransferY   [256]byte
	cmykTransferK   [256]byte
	deviceNTransfer [splashMaxColorComps][256]byte
}

var identityTransferTables = func() transferTables {
	var t transferTables
	for i := 0; i < 256; i++ {
		v := byte(i)
		t.rgbTransferR[i] = v
		t.rgbTransferG[i] = v
		t.rgbTransferB[i] = v
		t.grayTransfer[i] = v
		t.cmykTransferC[i] = v
		t.cmykTransferM[i] = v
		t.cmykTransferY[i] = v
		t.cmykTransferK[i] = v
		for cp := range t.deviceNTransfer {
			t.deviceNTransfer[cp][i] = v
		}
	}
	return t
}()

func (s *state) resetTransfer() {
	if s == nil {
		return
	}
	s.transferTables = &identityTransferTables
}

func (s *state) setTransfer(red, green, blue, gray [256]byte) {
	if s == nil {
		return
	}
	base := &identityTransferTables
	if s.transferTables != nil {
		base = s.transferTables
	}
	t := *base
	// Mirrors SplashState::setTransfer, including the subtractive tables being
	// derived from the currently installed RGB/gray tables before replacement.
	for i := 0; i < 256; i++ {
		t.cmykTransferC[i] = 255 - base.rgbTransferR[255-i]
		t.cmykTransferM[i] = 255 - base.rgbTransferG[255-i]
		t.cmykTransferY[i] = 255 - base.rgbTransferB[255-i]
		t.cmykTransferK[i] = 255 - base.grayTransfer[255-i]
	}
	for i := 0; i < 256; i++ {
		t.deviceNTransfer[0][i] = 255 - base.rgbTransferR[255-i]
		t.deviceNTransfer[1][i] = 255 - base.rgbTransferG[255-i]
		t.deviceNTransfer[2][i] = 255 - base.rgbTransferB[255-i]
		t.deviceNTransfer[3][i] = 255 - base.grayTransfer[255-i]
	}
	t.rgbTransferR = red
	t.rgbTransferG = green
	t.rgbTransferB = blue
	t.grayTransfer = gray
	s.transferTables = &t
}
