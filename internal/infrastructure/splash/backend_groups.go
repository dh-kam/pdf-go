package splash

import (
	"math"

	"github.com/dh-kam/pdf-go/internal/domain/renderer"
	"github.com/dh-kam/pdf-go/internal/infrastructure/splash/xpath"
)

// ClearSoftMask clears the active soft mask, matching SplashOutputDev::clearSoftMask.
func (c *splashCanvas) ClearSoftMask() {
	if c == nil || c.s == nil {
		return
	}
	c.s.SetSoftMask(nil)
	c.clearPendingSoftMask()
}

// HasSoftMask reports whether a soft mask is active on the current Splash state.
func (c *splashCanvas) HasSoftMask() bool {
	return c != nil && c.s != nil && c.s.state != nil && c.s.state.softMask != nil
}

// InNonIsolatedGroup reports whether the current Splash state is rendering inside
// a non-isolated transparency group (mirrors Splash's state->inNonIsolatedGroup).
func (c *splashCanvas) InNonIsolatedGroup() bool {
	return c != nil && c.s != nil && c.s.state != nil && c.s.state.inNonIsolatedGroup
}

// InKnockoutShapeGroup reports whether the topmost active transparency group
// carries a knockout backdrop snapshot (mirrors SplashOutputDev.cc:3838).
func (c *splashCanvas) InKnockoutShapeGroup() bool {
	if c == nil || c.s == nil || len(c.s.groupStack) == 0 {
		return false
	}
	return c.s.groupStack[len(c.s.groupStack)-1].shape != nil
}

// BeginTransparencyGroup starts a transparency group whose bbox is expressed in
// the evaluator's current user/device space. Form XObject rendering normally
// calls BeginTransparencyGroupDeviceBBox after pre-transforming the bbox.
func (c *splashCanvas) BeginTransparencyGroup(bbox [4]float64, isolated, knockout bool) error {
	if c == nil || c.s == nil {
		return ErrBadArg
	}
	return c.BeginTransparencyGroupDeviceBBox(c.transformBBoxToDevice(bbox), isolated, knockout)
}

// BeginTransparencyGroupDeviceBBox starts a transparency group from a device
// bbox whose Y axis is still PDF-style bottom-up. Splash group bitmaps are
// top-down, so convert the vertical interval before installing the group clip.
func (c *splashCanvas) BeginTransparencyGroupDeviceBBox(bbox [4]float64, isolated, knockout bool) error {
	if c == nil || c.s == nil {
		return ErrBadArg
	}
	if useFreshPatternAlphaInFormGroups() {
		c.s.freshPatternAlphaForNextGroup = true
	}
	splashBBox := c.deviceBBoxToSplash(bbox)
	return c.s.BeginTransparencyGroup(splashBBox, isolated, knockout, c.s.state.blendFunc)
}

// BeginTransparencyGroupCroppedDeviceBBox starts a Form transparency group using
// Poppler's cropped temporary-bitmap contract. It returns the top-left crop
// offset in Splash top-down device coordinates so the evaluator can shift the
// Form CTM before replay.
func (c *splashCanvas) BeginTransparencyGroupCroppedDeviceBBox(bbox [4]float64, isolated, knockout bool) (int, int, error) {
	if c == nil || c.s == nil {
		return 0, 0, ErrBadArg
	}
	if useFreshPatternAlphaInFormGroups() {
		c.s.freshPatternAlphaForNextGroup = true
	}
	splashBBox := c.deviceBBoxToSplash(bbox)
	return c.s.BeginCroppedTransparencyGroup(splashBBox, isolated, knockout, c.s.state.blendFunc)
}

// PaintTransparencyGroup composites the current group back to its parent.
func (c *splashCanvas) PaintTransparencyGroup() error {
	if c == nil || c.s == nil {
		return ErrBadArg
	}
	return c.s.PaintTransparencyGroup()
}

// DiscardTransparencyGroup drops the current group without compositing.
func (c *splashCanvas) DiscardTransparencyGroup() error {
	if c == nil || c.s == nil {
		return ErrBadArg
	}
	return c.s.EndTransparencyGroup()
}

// BeginSoftMaskGroup renders an ExtGState SMask Form into a temporary group.
func (c *splashCanvas) BeginSoftMaskGroup(bbox [4]float64, isolated, knockout bool) error {
	if c == nil || c.s == nil {
		return ErrBadArg
	}
	maskClip, maskClipOK := c.captureCurrentClipSnapshot()
	c.clearPendingSoftMask()
	if useFreshPatternAlphaInSoftMaskGroups() {
		c.s.freshPatternAlphaForNextGroup = true
	}
	deviceBBox := c.transformBBoxToDevice(bbox)
	splashBBox := c.deviceBBoxToSplash(deviceBBox)
	if err := c.s.BeginTransparencyGroup(splashBBox, isolated, knockout, nil); err != nil {
		return err
	}
	c.pushSoftMaskClip(maskClip, maskClipOK)
	c.s.markTopGroupForSoftMask()
	return nil
}

// BeginSoftMaskGroupDeviceBBox starts an ExtGState SMask group from an
// evaluator-computed device bbox. This mirrors the Form transparency group
// path and avoids re-transforming the mask bbox through Splash state.
func (c *splashCanvas) BeginSoftMaskGroupDeviceBBox(bbox [4]float64, isolated, knockout bool) error {
	if c == nil || c.s == nil {
		return ErrBadArg
	}
	maskClip, maskClipOK := c.captureCurrentClipSnapshot()
	c.clearPendingSoftMask()
	if useFreshPatternAlphaInSoftMaskGroups() {
		c.s.freshPatternAlphaForNextGroup = true
	}
	splashBBox := c.deviceBBoxToSplash(bbox)
	if err := c.s.BeginTransparencyGroup(splashBBox, isolated, knockout, nil); err != nil {
		return err
	}
	c.pushSoftMaskClip(maskClip, maskClipOK)
	c.s.markTopGroupForSoftMask()
	return nil
}

// BeginSoftMaskGroupCroppedDeviceBBox starts an ExtGState SMask group using
// Poppler's cropped temporary bitmap contract. It returns the top-left crop
// offset in Splash top-down device coordinates so the evaluator can apply the
// matching CTM shift before replaying the SMask form stream.
func (c *splashCanvas) BeginSoftMaskGroupCroppedDeviceBBox(bbox [4]float64, isolated, knockout bool) (int, int, error) {
	if c == nil || c.s == nil {
		return 0, 0, ErrBadArg
	}
	maskClip, maskClipOK := c.captureCurrentClipSnapshot()
	c.clearPendingSoftMask()
	if useFreshPatternAlphaInSoftMaskGroups() {
		c.s.freshPatternAlphaForNextGroup = true
	}
	splashBBox := c.deviceBBoxToSplash(bbox)
	tx, ty, err := c.s.BeginCroppedTransparencyGroup(splashBBox, isolated, knockout, nil)
	if err != nil {
		return tx, ty, err
	}
	c.pushSoftMaskClip(maskClip, maskClipOK)
	c.s.markTopGroupForSoftMask()
	return tx, ty, nil
}

// EndSoftMaskGroup converts the current group into a pending page-sized mask.
func (c *splashCanvas) EndSoftMaskGroup(alpha bool) error {
	return c.EndSoftMaskGroupWithOptions(renderer.SoftMaskOptions{Alpha: alpha})
}

// EndSoftMaskGroupWithOptions converts the current group into a pending
// page-sized mask using Poppler's soft-mask backdrop and transfer parameters.
func (c *splashCanvas) EndSoftMaskGroupWithOptions(options renderer.SoftMaskOptions) error {
	if c == nil || c.s == nil {
		return ErrBadArg
	}
	maskClip, maskClipOK := c.popSoftMaskClip()
	mask, err := c.s.EndTransparencyGroupAsSoftMaskWithOptions(options)
	if err != nil {
		return err
	}
	c.pendingSoftMask = mask
	c.pendingSoftMaskClip = maskClip
	c.pendingSoftMaskClipOK = maskClipOK
	return nil
}

// InstallPendingSoftMask installs the mask produced by EndSoftMaskGroup.
func (c *splashCanvas) InstallPendingSoftMask() error {
	if c == nil || c.s == nil {
		return ErrBadArg
	}
	if c.pendingSoftMask != nil {
		c.s.setSoftMaskWithClip(c.pendingSoftMask, c.pendingSoftMaskClip, c.pendingSoftMaskClipOK)
		c.clearPendingSoftMask()
	}
	return nil
}

func (c *splashCanvas) clearPendingSoftMask() {
	if c == nil {
		return
	}
	c.pendingSoftMask = nil
	c.pendingSoftMaskClip = clipBoundsSnapshot{}
	c.pendingSoftMaskClipOK = false
}

func (c *splashCanvas) pushSoftMaskClip(snapshot clipBoundsSnapshot, ok bool) {
	if c == nil {
		return
	}
	c.softMaskClipStack = append(c.softMaskClipStack, softMaskClipStackEntry{clip: snapshot, clipOK: ok})
}

func (c *splashCanvas) popSoftMaskClip() (clipBoundsSnapshot, bool) {
	if c == nil || len(c.softMaskClipStack) == 0 {
		return clipBoundsSnapshot{}, false
	}
	last := len(c.softMaskClipStack) - 1
	entry := c.softMaskClipStack[last]
	c.softMaskClipStack = c.softMaskClipStack[:last]
	return entry.clip, entry.clipOK
}

func (c *splashCanvas) transformBBoxToDevice(bbox [4]float64) [4]float64 {
	points := [4][2]float64{
		{bbox[0], bbox[1]},
		{bbox[0], bbox[3]},
		{bbox[2], bbox[1]},
		{bbox[2], bbox[3]},
	}
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	for _, p := range points {
		x, y := splashTransformPoint(c.s.state.matrix, p[0], p[1])
		if x < minX {
			minX = x
		}
		if x > maxX {
			maxX = x
		}
		if y < minY {
			minY = y
		}
		if y > maxY {
			maxY = y
		}
	}
	if !isFiniteBBox(minX, minY, maxX, maxY) {
		return [4]float64{}
	}
	return [4]float64{minX, minY, maxX, maxY}
}

func (c *splashCanvas) deviceBBoxToSplash(bbox [4]float64) [4]float64 {
	x0 := math.Min(bbox[0], bbox[2])
	x1 := math.Max(bbox[0], bbox[2])
	y0 := math.Min(bbox[1], bbox[3])
	y1 := math.Max(bbox[1], bbox[3])
	if c.yDownBase {
		return [4]float64{x0, y0, x1, y1}
	}
	return [4]float64{x0, c.flipY(y1), x1, c.flipY(y0)}
}

func isFiniteBBox(values ...float64) bool {
	for _, v := range values {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

func (c *splashCanvas) captureCurrentClipSnapshot() (clipBoundsSnapshot, bool) {
	if c == nil || c.s == nil {
		return clipBoundsSnapshot{}, false
	}
	offsetX, offsetY := c.croppedGroupOffset()
	return clipBoundsSnapshotFromClip(c.s.ensureClip(), offsetX, offsetY)
}

func clipBoundsSnapshotFromClip(clip *xpath.Clip, offsetX, offsetY int) (clipBoundsSnapshot, bool) {
	if clip == nil {
		return clipBoundsSnapshot{}, false
	}
	xMin, yMin, xMax, yMax, vectorOK := clip.VectorEffectiveBounds()
	effXMin, effYMin, effXMax, effYMax, effectiveOK := clip.EffectiveBounds()
	snapshot := clipBoundsSnapshot{
		vector:      [4]float64{xMin, yMin, xMax, yMax},
		vectorOK:    vectorOK,
		effective:   [4]float64{effXMin, effYMin, effXMax, effYMax},
		effectiveOK: effectiveOK,
		offsetX:     offsetX,
		offsetY:     offsetY,
	}
	return snapshot, vectorOK || effectiveOK
}

func (c *splashCanvas) croppedGroupOffset() (int, int) {
	if c == nil || c.s == nil {
		return 0, 0
	}
	offsetX, offsetY := 0, 0
	for _, group := range c.s.groupStack {
		if group != nil && group.cropped {
			offsetX += group.tx
			offsetY += group.ty
		}
	}
	return offsetX, offsetY
}

func (c *splashCanvas) hasCroppedTransparencyGroup() bool {
	if c == nil || c.s == nil {
		return false
	}
	for i := len(c.s.groupStack) - 1; i >= 0; i-- {
		if c.s.groupStack[i] != nil && c.s.groupStack[i].cropped {
			return true
		}
	}
	return false
}
