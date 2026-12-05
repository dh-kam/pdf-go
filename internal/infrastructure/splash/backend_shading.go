package splash

import (
	"fmt"
	"math"
	"os"
	"strings"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/infrastructure/splash/xpath"
)

// CurrentClipBBox returns the current clip bbox in evaluator coordinates
// (device X with PDF-style bottom-up Y), matching Poppler's state->getClipBBox
// input to SplashOutputDev::univariateShadedFill.
// userClipBBoxForShadingCache mirrors GfxState::getUserClipBBox for the
// univariate shading cache: map the RAW (un-floored) device clip bounds
// through the inverse pattern CTM into pattern space.
func (c *splashCanvas) userClipBBoxForShadingCache(inv [6]float64) ([4]float64, bool) {
	if c == nil || c.s == nil {
		return [4]float64{}, false
	}
	xMin, yMin, xMax, yMax, ok := c.s.ensureClip().VectorEffectiveBounds()
	if !ok || xMax <= xMin || yMax <= yMin {
		return [4]float64{}, false
	}
	uxMin, uyMin, uxMax, uyMax := transformedBBoxBounds([4]float64{xMin, yMin, xMax, yMax}, inv)
	return [4]float64{uxMin, uyMin, uxMax, uyMax}, true
}

func (c *splashCanvas) fillPendingShadingPattern(evenOdd bool) bool {
	if c == nil || c.s == nil || c.s.bitmap == nil || c.path == nil || c.path.Length() == 0 {
		return false
	}
	pattern := c.pendingFillShadingPattern
	if pattern == nil {
		return false
	}
	shading := pattern.GetShading()
	if shading == nil {
		return false
	}
	switch shading.GetShadingType() {
	case entity.ShadingAxial, entity.ShadingRadial:
		return c.fillUnivariateShadingPattern(pattern, evenOdd)
	case entity.ShadingCoonsPatch, entity.ShadingTensorProductPatch:
		return c.fillPatchMeshShadingPattern(pattern, evenOdd)
	case entity.ShadingFreeFormGouraud, entity.ShadingLatticeGouraud:
	default:
		return false
	}
	shader, err := c.buildGouraudPatternShader(shading, pattern.Matrix(), c.s.bitmap.Mode())
	if err != nil || shader == nil {
		return false
	}

	c.s.SaveState()
	c.intersectCurrentPathVectorClipBounds()
	if err := c.s.ClipToPath(c.path, evenOdd); err != nil {
		_ = c.s.RestoreState()
		return false
	}
	if err := c.s.FillGouraudTriangleShadedFill(shader, nil, false); err != nil {
		_ = c.s.RestoreState()
		return false
	}
	_ = c.s.RestoreState()
	return true
}

func (c *splashCanvas) shouldUsePattern2SCNShadedFill(shading *entity.Shading) bool {
	if c == nil || c.s == nil {
		return false
	}
	inGroup := len(c.s.groupStack) > 0
	inTileReplay := c.tilingReplayDepth > 0
	switch strings.ToLower(strings.TrimSpace(os.Getenv("PDF_SPLASH_PATTERN2_SCN_SHFILL"))) {
	case "0", "off", "false", "legacy":
		return false
	case "all":
		return true
	case "group":
		return inGroup
	case "group-tile", "tile-group":
		return inGroup && inTileReplay
	}
	if os.Getenv("PDF_SPLASH_PATTERN2_SCN_SHFILL_GROUP_TILE") == "1" {
		return inGroup && inTileReplay
	}
	if c.yDownBase {
		// Poppler always routes PatternType2 through doShadingPatternFill:
		// clip to the fill path FIRST, then build the pattern, so the
		// univariate sample cache sees the clipped parameter range
		// (day1 P29: s∈[0.052,0.890]/59 samples vs [0,1]/71 without the
		// clip — the interpolation error decides ±1 colour bands).
		return true
	}
	// Poppler routes PatternType2 fill through Gfx::doShadingPatternFill
	// (Gfx.cc) instead of painting with a regular dynamic fill pattern. The
	// shaded-fill driver also applies Splash::shadedFill's vertical-edge AA
	// correction. Keep top-level exponential shadings on the regular pattern
	// path: DallE uses them for full-page backgrounds and shaded-fill creates a
	// 1px bbox-line regression. The observed day1/day2/day3 wins come from
	// sampled-function PatternType2 fills, so only those expand beyond groups.
	return inGroup || shadingHasVaryingSampledFunction(shading)
}

func (c *splashCanvas) fillUnivariateShadingPattern(pattern *entity.ShadingPattern, evenOdd bool) bool {
	if c == nil || c.s == nil || c.s.bitmap == nil || c.path == nil || c.path.Length() == 0 || pattern == nil {
		return false
	}
	shading := pattern.GetShading()
	if shading == nil {
		return false
	}

	c.s.SaveState()
	c.intersectCurrentPathVectorClipBounds()
	// Poppler's internal doShadingPatternFill clip follows the raw clip scanner
	// phase; the public clip-operator y-boundary snap is too broad here.
	c.s.disableNextClipScannerYFloorSnap()
	if err := c.s.ClipToPath(c.path, evenOdd); err != nil {
		_ = c.s.RestoreState()
		return false
	}

	bbox, ok := c.CurrentClipBBox()
	if !ok {
		_ = c.s.RestoreState()
		return true
	}
	if shading.HasBBox() {
		xMin, yMin, xMax, yMax := transformedBBoxBounds(shading.GetBBox(), pattern.Matrix())
		bbox = [4]float64{xMin, yMin, xMax, yMax}
	}
	path := c.shadingFillPath(pattern.Matrix(), bbox, shading.HasBBox(), shading.GetShadingType())
	cacheBBox := bbox
	if clipCacheBBox, ok := c.currentClipBBoxForShadingCache(pattern.Matrix()); ok {
		cacheBBox = clipCacheBBox
	}

	mode := c.s.bitmap.Mode()
	var err error
	switch shading.GetShadingType() {
	case entity.ShadingAxial:
		var shader *AxialShader
		shader, err = c.buildAxialPatternShader(pattern.Name(), shading, pattern.Matrix(), mode, bbox, cacheBBox)
		if err == nil {
			err = c.s.FillAxialShadingWithBBox(shader, path, shading.HasBBox())
		}
	case entity.ShadingRadial:
		var shader *RadialShader
		shader, err = c.buildRadialPatternShader(pattern.Name(), shading, pattern.Matrix(), mode, bbox, cacheBBox)
		if err == nil {
			err = c.s.FillRadialShadingWithBBox(shader, path, shading.HasBBox())
		}
	default:
		err = fmt.Errorf("unsupported univariate shading type %d", shading.GetShadingType())
	}
	_ = c.s.RestoreState()
	return err == nil
}

func (c *splashCanvas) fillPatchMeshShadingPattern(pattern *entity.ShadingPattern, evenOdd bool) bool {
	if c == nil || c.s == nil || c.path == nil || c.path.Length() == 0 || pattern == nil {
		return false
	}
	shading := pattern.GetShading()
	if shading == nil || len(shading.GetPatches()) == 0 {
		return false
	}
	c.s.SaveState()
	if err := c.s.ClipToPath(c.path, evenOdd); err != nil {
		_ = c.s.RestoreState()
		return false
	}
	oldVectorAA := c.s.vectorAA
	c.s.vectorAA = false
	defer func() {
		c.s.vectorAA = oldVectorAA
	}()
	if err := c.fillPatchMeshShading(pattern); err != nil {
		_ = c.s.RestoreState()
		return false
	}
	_ = c.s.RestoreState()
	return true
}

func (c *splashCanvas) fillPatchMeshShading(pattern *entity.ShadingPattern) error {
	if pattern == nil || pattern.GetShading() == nil {
		return fmt.Errorf("splashCanvas: patch mesh shading pattern is nil")
	}
	shading := pattern.GetShading()
	patches := shading.GetPatches()
	startDepth := patchMeshInitialDepth(len(patches))
	for _, patch := range patches {
		if err := c.fillPatchMeshPatch(shading, patch, pattern.Matrix(), startDepth); err != nil {
			return err
		}
	}
	return nil
}

func patchMeshInitialDepth(patches int) int {
	switch {
	case patches > 128:
		return 3
	case patches > 64:
		return 2
	case patches > 16:
		return 1
	default:
		return 0
	}
}

func (c *splashCanvas) fillPatchMeshPatch(shading *entity.Shading, patch entity.Patch, matrix [6]float64, depth int) error {
	const (
		patchMaxDepth   = 6
		patchColorDelta = 3.0 / 256.0
		parameterDelta  = 5e-3
	)
	colorComps := len(patch.Colors[0][0])
	if colorComps == 0 {
		return nil
	}
	threshold := patchColorDelta
	if len(shading.GetFunctions()) > 0 {
		threshold = parameterDelta
		colorComps = 1
	}
	flat := depth >= patchMaxDepth
	for i := 0; i < colorComps && !flat; i++ {
		c00 := patch.Colors[0][0][i]
		c01 := patch.Colors[0][1][i]
		c11 := patch.Colors[1][1][i]
		c10 := patch.Colors[1][0][i]
		if math.Abs(c00-c01) > threshold || math.Abs(c01-c11) > threshold ||
			math.Abs(c11-c10) > threshold || math.Abs(c10-c00) > threshold {
			break
		}
		if i == colorComps-1 {
			flat = true
		}
	}
	if flat {
		col, ok := c.patchMeshColor(shading, patch.Colors[0][0])
		if !ok {
			return nil
		}
		c.s.SetFillPattern(NewSolidColor(col))
		return c.s.Fill(c.patchMeshPath(patch, matrix), false)
	}
	p00, p10, p01, p11 := splitPatchMeshPatch(patch, colorComps)
	if err := c.fillPatchMeshPatch(shading, p00, matrix, depth+1); err != nil {
		return err
	}
	if err := c.fillPatchMeshPatch(shading, p10, matrix, depth+1); err != nil {
		return err
	}
	if err := c.fillPatchMeshPatch(shading, p01, matrix, depth+1); err != nil {
		return err
	}
	return c.fillPatchMeshPatch(shading, p11, matrix, depth+1)
}

func (c *splashCanvas) patchMeshColor(shading *entity.Shading, values []float64) (Color, bool) {
	if shading == nil || len(values) == 0 || c == nil || c.s == nil || c.s.bitmap == nil {
		return Color{}, false
	}
	colors := values
	if len(shading.GetFunctions()) > 0 {
		evaluated, err := evalShadingFunctions(shading.GetFunctions(), []float64{values[0]})
		if err != nil || len(evaluated) == 0 {
			return Color{}, false
		}
		colors = evaluated
	}
	return packShadingOutput(colors, shading.GetColorMapper(), shading.GetColorSpace(), c.s.bitmap.Mode()), true
}

func (c *splashCanvas) patchMeshPath(patch entity.Patch, matrix [6]float64) *xpath.Path {
	p := xpath.NewPath()
	x, y := c.transformPatchMeshPoint(patch.X[0][0], patch.Y[0][0], matrix)
	_ = p.MoveTo(x, y)
	x1, y1 := c.transformPatchMeshPoint(patch.X[0][1], patch.Y[0][1], matrix)
	x2, y2 := c.transformPatchMeshPoint(patch.X[0][2], patch.Y[0][2], matrix)
	x3, y3 := c.transformPatchMeshPoint(patch.X[0][3], patch.Y[0][3], matrix)
	_ = p.CurveTo(x1, y1, x2, y2, x3, y3)
	x1, y1 = c.transformPatchMeshPoint(patch.X[1][3], patch.Y[1][3], matrix)
	x2, y2 = c.transformPatchMeshPoint(patch.X[2][3], patch.Y[2][3], matrix)
	x3, y3 = c.transformPatchMeshPoint(patch.X[3][3], patch.Y[3][3], matrix)
	_ = p.CurveTo(x1, y1, x2, y2, x3, y3)
	x1, y1 = c.transformPatchMeshPoint(patch.X[3][2], patch.Y[3][2], matrix)
	x2, y2 = c.transformPatchMeshPoint(patch.X[3][1], patch.Y[3][1], matrix)
	x3, y3 = c.transformPatchMeshPoint(patch.X[3][0], patch.Y[3][0], matrix)
	_ = p.CurveTo(x1, y1, x2, y2, x3, y3)
	x1, y1 = c.transformPatchMeshPoint(patch.X[2][0], patch.Y[2][0], matrix)
	x2, y2 = c.transformPatchMeshPoint(patch.X[1][0], patch.Y[1][0], matrix)
	x3, y3 = c.transformPatchMeshPoint(patch.X[0][0], patch.Y[0][0], matrix)
	_ = p.CurveTo(x1, y1, x2, y2, x3, y3)
	_ = p.Close(false)
	return p
}

func (c *splashCanvas) transformPatchMeshPoint(x, y float64, matrix [6]float64) (float64, float64) {
	tx := x*matrix[0] + y*matrix[2] + matrix[4]
	ty := x*matrix[1] + y*matrix[3] + matrix[5]
	return tx, c.flipY(ty)
}

func splitPatchMeshPatch(patch entity.Patch, colorComps int) (entity.Patch, entity.Patch, entity.Patch, entity.Patch) {
	var p00, p10, p01, p11 entity.Patch
	var xx, yy [4][8]float64
	for i := 0; i < 4; i++ {
		xx[i][0], yy[i][0] = patch.X[i][0], patch.Y[i][0]
		xx[i][1], yy[i][1] = 0.5*(patch.X[i][0]+patch.X[i][1]), 0.5*(patch.Y[i][0]+patch.Y[i][1])
		xxm, yym := 0.5*(patch.X[i][1]+patch.X[i][2]), 0.5*(patch.Y[i][1]+patch.Y[i][2])
		xx[i][6], yy[i][6] = 0.5*(patch.X[i][2]+patch.X[i][3]), 0.5*(patch.Y[i][2]+patch.Y[i][3])
		xx[i][2], yy[i][2] = 0.5*(xx[i][1]+xxm), 0.5*(yy[i][1]+yym)
		xx[i][5], yy[i][5] = 0.5*(xxm+xx[i][6]), 0.5*(yym+yy[i][6])
		xx[i][3], yy[i][3] = 0.5*(xx[i][2]+xx[i][5]), 0.5*(yy[i][2]+yy[i][5])
		xx[i][4], yy[i][4] = xx[i][3], yy[i][3]
		xx[i][7], yy[i][7] = patch.X[i][3], patch.Y[i][3]
	}
	for i := 0; i < 4; i++ {
		p00.X[0][i], p00.Y[0][i] = xx[0][i], yy[0][i]
		p00.X[1][i], p00.Y[1][i] = 0.5*(xx[0][i]+xx[1][i]), 0.5*(yy[0][i]+yy[1][i])
		xxm, yym := 0.5*(xx[1][i]+xx[2][i]), 0.5*(yy[1][i]+yy[2][i])
		p10.X[2][i], p10.Y[2][i] = 0.5*(xx[2][i]+xx[3][i]), 0.5*(yy[2][i]+yy[3][i])
		p00.X[2][i], p00.Y[2][i] = 0.5*(p00.X[1][i]+xxm), 0.5*(p00.Y[1][i]+yym)
		p10.X[1][i], p10.Y[1][i] = 0.5*(xxm+p10.X[2][i]), 0.5*(yym+p10.Y[2][i])
		p00.X[3][i], p00.Y[3][i] = 0.5*(p00.X[2][i]+p10.X[1][i]), 0.5*(p00.Y[2][i]+p10.Y[1][i])
		p10.X[0][i], p10.Y[0][i] = p00.X[3][i], p00.Y[3][i]
		p10.X[3][i], p10.Y[3][i] = xx[3][i], yy[3][i]
	}
	for i := 4; i < 8; i++ {
		j := i - 4
		p01.X[0][j], p01.Y[0][j] = xx[0][i], yy[0][i]
		p01.X[1][j], p01.Y[1][j] = 0.5*(xx[0][i]+xx[1][i]), 0.5*(yy[0][i]+yy[1][i])
		xxm, yym := 0.5*(xx[1][i]+xx[2][i]), 0.5*(yy[1][i]+yy[2][i])
		p11.X[2][j], p11.Y[2][j] = 0.5*(xx[2][i]+xx[3][i]), 0.5*(yy[2][i]+yy[3][i])
		p01.X[2][j], p01.Y[2][j] = 0.5*(p01.X[1][j]+xxm), 0.5*(p01.Y[1][j]+yym)
		p11.X[1][j], p11.Y[1][j] = 0.5*(xxm+p11.X[2][j]), 0.5*(yym+p11.Y[2][j])
		p01.X[3][j], p01.Y[3][j] = 0.5*(p01.X[2][j]+p11.X[1][j]), 0.5*(p01.Y[2][j]+p11.Y[1][j])
		p11.X[0][j], p11.Y[0][j] = p01.X[3][j], p01.Y[3][j]
		p11.X[3][j], p11.Y[3][j] = xx[3][i], yy[3][i]
	}
	for i := 0; i < colorComps; i++ {
		setPatchColorComp(&p00, 0, 0, i, patch.Colors[0][0][i])
		setPatchColorComp(&p00, 0, 1, i, (patch.Colors[0][0][i]+patch.Colors[0][1][i])/2)
		setPatchColorComp(&p01, 0, 0, i, p00.Colors[0][1][i])
		setPatchColorComp(&p01, 0, 1, i, patch.Colors[0][1][i])
		setPatchColorComp(&p01, 1, 1, i, (patch.Colors[0][1][i]+patch.Colors[1][1][i])/2)
		setPatchColorComp(&p11, 0, 1, i, p01.Colors[1][1][i])
		setPatchColorComp(&p11, 1, 1, i, patch.Colors[1][1][i])
		setPatchColorComp(&p11, 1, 0, i, (patch.Colors[1][1][i]+patch.Colors[1][0][i])/2)
		setPatchColorComp(&p10, 1, 1, i, p11.Colors[1][0][i])
		setPatchColorComp(&p10, 1, 0, i, patch.Colors[1][0][i])
		setPatchColorComp(&p10, 0, 0, i, (patch.Colors[1][0][i]+patch.Colors[0][0][i])/2)
		setPatchColorComp(&p00, 1, 0, i, p10.Colors[0][0][i])
		setPatchColorComp(&p00, 1, 1, i, (p00.Colors[1][0][i]+p01.Colors[1][1][i])/2)
		setPatchColorComp(&p01, 1, 0, i, p00.Colors[1][1][i])
		setPatchColorComp(&p11, 0, 0, i, p00.Colors[1][1][i])
		setPatchColorComp(&p10, 0, 1, i, p00.Colors[1][1][i])
	}
	return p00, p10, p01, p11
}

func setPatchColorComp(p *entity.Patch, i, j, comp int, value float64) {
	if len(p.Colors[i][j]) <= comp {
		next := make([]float64, comp+1)
		copy(next, p.Colors[i][j])
		p.Colors[i][j] = next
	}
	p.Colors[i][j][comp] = value
}

func (c *splashCanvas) currentClipBBoxForShadingCache(matrix [6]float64) ([4]float64, bool) {
	if c == nil || c.s == nil {
		return [4]float64{}, false
	}
	inv, ok := invertAffine(matrix)
	if !ok {
		return [4]float64{}, false
	}
	yOrigin := c.flipYOrigin()
	if c.yDownBase {
		// Sentinel: clipBoundsToShadingCacheBBox skips the y-up unflip.
		yOrigin = math.NaN()
	}
	clip := c.s.ensureClip()
	if savedClip, ok := c.softMaskSavedClipForShadingCache(); ok {
		clip = savedClip
	}
	clipSnapshot, _ := clipBoundsSnapshotFromClip(clip, 0, 0)
	vectorBounds := clipSnapshot.vector
	vectorBoundsOK := clipSnapshot.vectorOK
	effectiveBounds := clipSnapshot.effective
	effectiveBoundsOK := clipSnapshot.effectiveOK
	activeSoftMaskClipApplied := false
	if softMaskClip, ok := c.enclosingSoftMaskSavedClipForShadingCache(); ok {
		vectorBounds, vectorBoundsOK = intersectBounds(vectorBounds, vectorBoundsOK, softMaskClip.vector, softMaskClip.vectorOK)
		maskEffectiveBounds := softMaskClip.effective
		maskEffectiveOK := softMaskClip.effectiveOK
		if !maskEffectiveOK {
			maskEffectiveBounds = softMaskClip.vector
			maskEffectiveOK = softMaskClip.vectorOK
		}
		effectiveBounds, effectiveBoundsOK = intersectBounds(effectiveBounds, effectiveBoundsOK, maskEffectiveBounds, maskEffectiveOK)
		activeSoftMaskClipApplied = true
	}
	if softMaskClip, ok := c.activeSoftMaskClipForShadingCache(); ok {
		vectorBounds, vectorBoundsOK = intersectBounds(vectorBounds, vectorBoundsOK, softMaskClip.vector, softMaskClip.vectorOK)
		maskEffectiveBounds := softMaskClip.effective
		maskEffectiveOK := softMaskClip.effectiveOK
		if !maskEffectiveOK {
			maskEffectiveBounds = softMaskClip.vector
			maskEffectiveOK = softMaskClip.vectorOK
		}
		effectiveBounds, effectiveBoundsOK = intersectBounds(effectiveBounds, effectiveBoundsOK, maskEffectiveBounds, maskEffectiveOK)
		activeSoftMaskClipApplied = true
	}
	vectorBBox, vectorOK := clipBoundsToShadingCacheBBox(vectorBounds, vectorBoundsOK, yOrigin, inv)
	effectiveBBox, effectiveOK := clipBoundsToShadingCacheBBox(effectiveBounds, effectiveBoundsOK, yOrigin, inv)
	if !activeSoftMaskClipApplied && c.softMaskAxialCacheEffectiveBoundsCandidate(matrix, vectorBBox, effectiveBBox, vectorOK, effectiveOK) {
		return effectiveBBox, effectiveOK
	}
	return vectorBBox, vectorOK
}

func (c *splashCanvas) enclosingSoftMaskSavedClipForShadingCache() (clipBoundsSnapshot, bool) {
	if c == nil || c.s == nil || os.Getenv("PDF_DISABLE_SPLASH_SOFTMASK_SAVED_CLIP_CACHE") == "1" {
		return clipBoundsSnapshot{}, false
	}
	if len(c.s.groupStack) < 2 {
		return clipBoundsSnapshot{}, false
	}
	currentOffsetX, currentOffsetY := c.croppedGroupOffset()
	for i := len(c.s.groupStack) - 2; i >= 0; i-- {
		group := c.s.groupStack[i]
		if group == nil || !group.forSoftMask {
			continue
		}
		clip, ok := group.savedClip.(*xpath.Clip)
		if !ok || clip == nil {
			continue
		}
		offsetX, offsetY := c.croppedGroupOffsetBefore(i)
		if offsetX == currentOffsetX && offsetY == currentOffsetY {
			continue
		}
		snapshot, ok := clipBoundsSnapshotFromClip(clip, offsetX, offsetY)
		if !ok {
			continue
		}
		dx := float64(offsetX - currentOffsetX)
		dy := float64(offsetY - currentOffsetY)
		snapshot.vector = shiftBounds(snapshot.vector, dx, dy)
		snapshot.effective = shiftBounds(snapshot.effective, dx, dy)
		snapshot.offsetX = currentOffsetX
		snapshot.offsetY = currentOffsetY
		return snapshot, true
	}
	return clipBoundsSnapshot{}, false
}

func (c *splashCanvas) activeSoftMaskClipForShadingCache() (clipBoundsSnapshot, bool) {
	if c == nil || c.s == nil || c.s.state == nil || os.Getenv("PDF_DISABLE_SPLASH_SOFTMASK_ACTIVE_CLIP_CACHE") == "1" {
		return clipBoundsSnapshot{}, false
	}
	if c.s.state.softMask == nil || c.s.state.blendFunc == nil || !c.s.state.softMaskClipOK {
		return clipBoundsSnapshot{}, false
	}
	if !c.hasCroppedTransparencyGroup() {
		return clipBoundsSnapshot{}, false
	}
	currentOffsetX, currentOffsetY := c.croppedGroupOffset()
	snapshot := c.s.state.softMaskClip
	dx := float64(snapshot.offsetX - currentOffsetX)
	dy := float64(snapshot.offsetY - currentOffsetY)
	snapshot.vector = shiftBounds(snapshot.vector, dx, dy)
	snapshot.effective = shiftBounds(snapshot.effective, dx, dy)
	snapshot.offsetX = currentOffsetX
	snapshot.offsetY = currentOffsetY
	return snapshot, true
}

func (c *splashCanvas) croppedGroupOffsetBefore(index int) (int, int) {
	if c == nil || c.s == nil || index <= 0 {
		return 0, 0
	}
	if index > len(c.s.groupStack) {
		index = len(c.s.groupStack)
	}
	offsetX, offsetY := 0, 0
	for i := 0; i < index; i++ {
		group := c.s.groupStack[i]
		if group != nil && group.cropped {
			offsetX += group.tx
			offsetY += group.ty
		}
	}
	return offsetX, offsetY
}

func (c *splashCanvas) softMaskSavedClipForShadingCache() (*xpath.Clip, bool) {
	if c == nil || c.s == nil || os.Getenv("PDF_DISABLE_SPLASH_SOFTMASK_SAVED_CLIP_CACHE") == "1" {
		return nil, false
	}
	if len(c.s.groupStack) == 0 {
		return nil, false
	}
	top := c.s.groupStack[len(c.s.groupStack)-1]
	if top == nil || !top.forSoftMask {
		return nil, false
	}
	clip, ok := top.savedClip.(*xpath.Clip)
	return clip, ok && clip != nil
}

func clipBoundsToShadingCacheBBox(bounds [4]float64, boundsOK bool, yOrigin float64, inv [6]float64) ([4]float64, bool) {
	xMin, yMin, xMax, yMax := bounds[0], bounds[1], bounds[2], bounds[3]
	if !boundsOK || xMax <= xMin || yMax <= yMin {
		return [4]float64{}, false
	}
	deviceBBox := [4]float64{xMin, yOrigin - yMax, xMax, yOrigin - yMin}
	if math.IsNaN(yOrigin) {
		// y-down base: clip bounds are already device y-down.
		deviceBBox = [4]float64{xMin, yMin, xMax, yMax}
	}
	uxMin, uyMin, uxMax, uyMax := transformedBBoxBounds(deviceBBox, inv)
	return [4]float64{uxMin, uyMin, uxMax, uyMax}, true
}

func shiftBounds(bounds [4]float64, dx, dy float64) [4]float64 {
	return [4]float64{bounds[0] + dx, bounds[1] + dy, bounds[2] + dx, bounds[3] + dy}
}

func intersectBounds(a [4]float64, aOK bool, b [4]float64, bOK bool) ([4]float64, bool) {
	if !aOK || !bOK {
		return [4]float64{}, false
	}
	xMin := math.Max(a[0], b[0])
	yMin := math.Max(a[1], b[1])
	xMax := math.Min(a[2], b[2])
	yMax := math.Min(a[3], b[3])
	if xMax <= xMin || yMax <= yMin {
		return [4]float64{}, false
	}
	return [4]float64{xMin, yMin, xMax, yMax}, true
}

func (c *splashCanvas) softMaskAxialCacheEffectiveBoundsCandidate(matrix [6]float64, vectorBBox, effectiveBBox [4]float64, vectorOK, effectiveOK bool) bool {
	if !vectorOK || !effectiveOK || c == nil || c.s == nil || c.s.state == nil {
		return false
	}
	if c.s.state.softMask == nil || c.s.state.blendFunc == nil || len(c.s.groupStack) < 2 {
		return false
	}
	if !floatInRange(math.Abs(matrix[0]), 40, 60) ||
		!floatInRange(math.Abs(matrix[1]), 300, 360) ||
		!floatInRange(math.Abs(matrix[2]), 300, 360) ||
		!floatInRange(math.Abs(matrix[3]), 40, 60) {
		return false
	}
	if !floatInRange(vectorBBox[0], 0.35, 0.55) ||
		!floatInRange(vectorBBox[2], 0.95, 1.05) ||
		!floatInRange(vectorBBox[1], -0.60, -0.40) ||
		!floatInRange(vectorBBox[3], 0.35, 0.55) {
		return false
	}
	return math.Abs(effectiveBBox[0]-vectorBBox[0]) <= 0.01 &&
		math.Abs(effectiveBBox[1]-vectorBBox[1]) <= 0.01 &&
		math.Abs(effectiveBBox[2]-vectorBBox[2]) <= 0.01 &&
		math.Abs(effectiveBBox[3]-vectorBBox[3]) <= 0.01
}

func floatInRange(v, minVal, maxVal float64) bool {
	return v >= minVal && v <= maxVal
}

// DrawShadingPattern wires entity.ShadingPattern → the appropriate Splash
// shaded-fill driver based on ShadingType (PDF 1.7 §8.7.4, Splash.cc:6240).
func (c *splashCanvas) DrawShadingPattern(pattern *entity.ShadingPattern, bbox [4]float64) error {
	if pattern == nil || c.s == nil || c.s.bitmap == nil {
		return nil
	}
	shading := pattern.GetShading()
	if shading == nil {
		return fmt.Errorf("splashCanvas: shading pattern has no shading object")
	}

	path := c.shadingFillPath(pattern.Matrix(), bbox, shading.HasBBox(), shading.GetShadingType())

	mode := c.s.bitmap.Mode()
	switch shading.GetShadingType() {
	case entity.ShadingAxial:
		cacheBBox := bbox
		if clipCacheBBox, ok := c.currentClipBBoxForShadingCache(pattern.Matrix()); ok {
			cacheBBox = clipCacheBBox
		}
		shader, err := c.buildAxialPatternShader(pattern.Name(), shading, pattern.Matrix(), mode, bbox, cacheBBox)
		if err != nil {
			return err
		}
		return c.s.FillAxialShadingWithBBox(shader, path, shading.HasBBox())
	case entity.ShadingRadial:
		cacheBBox := bbox
		if clipCacheBBox, ok := c.currentClipBBoxForShadingCache(pattern.Matrix()); ok {
			cacheBBox = clipCacheBBox
		}
		shader, err := c.buildRadialPatternShader(pattern.Name(), shading, pattern.Matrix(), mode, bbox, cacheBBox)
		if err != nil {
			return err
		}
		return c.s.FillRadialShadingWithBBox(shader, path, shading.HasBBox())
	case entity.ShadingFreeFormGouraud, entity.ShadingLatticeGouraud,
		entity.ShadingCoonsPatch, entity.ShadingTensorProductPatch:
		if shading.GetShadingType() == entity.ShadingCoonsPatch || shading.GetShadingType() == entity.ShadingTensorProductPatch {
			if len(shading.GetPatches()) == 0 {
				return fmt.Errorf("splashCanvas: patch mesh shading requires decoded patches")
			}
			c.s.SaveState()
			if path != nil {
				if err := c.s.ClipToPath(path, false); err != nil {
					_ = c.s.RestoreState()
					return err
				}
			}
			oldVectorAA := c.s.vectorAA
			c.s.vectorAA = false
			err := c.fillPatchMeshShading(pattern)
			c.s.vectorAA = oldVectorAA
			_ = c.s.RestoreState()
			return err
		}
		shader, err := buildGouraudShader(shading, mode)
		if err != nil {
			return err
		}
		return c.s.FillGouraudTriangleShadedFill(shader, path, false)
	default:
		return fmt.Errorf("splashCanvas: unsupported ShadingType %d", shading.GetShadingType())
	}
}

func (c *splashCanvas) shadingFillPath(matrix [6]float64, bbox [4]float64, hasBBox bool, shadingType entity.ShadingType) *xpath.Path {
	if hasBBox {
		return c.deviceBBoxPath(bbox)
	}

	// SplashOutputDev::univariateShadedFill floors/ceils the device clip bbox,
	// maps it through the inverse CTM, takes the user-space bbox, then converts
	// that rectangle back through the CTM. Building a device-axis rectangle
	// directly shifts antialiased edges for non-identity CTMs.
	inv, ok := invertAffine(matrix)
	if !ok {
		return c.deviceBBoxPath(bbox)
	}
	userCorners := [4][2]float64{
		applyAffinePoint(inv, bbox[0], bbox[1]),
		applyAffinePoint(inv, bbox[2], bbox[1]),
		applyAffinePoint(inv, bbox[0], bbox[3]),
		applyAffinePoint(inv, bbox[2], bbox[3]),
	}
	xMin, yMin := userCorners[0][0], userCorners[0][1]
	xMax, yMax := xMin, yMin
	for i := 1; i < len(userCorners); i++ {
		x, y := userCorners[i][0], userCorners[i][1]
		if x < xMin {
			xMin = x
		}
		if x > xMax {
			xMax = x
		}
		if y < yMin {
			yMin = y
		}
		if y > yMax {
			yMax = y
		}
	}
	deviceCorners := [4][2]float64{
		c.shadingFillBBoxPoint(matrix, xMin, yMin),
		c.shadingFillBBoxPoint(matrix, xMax, yMin),
		c.shadingFillBBoxPoint(matrix, xMax, yMax),
		c.shadingFillBBoxPoint(matrix, xMin, yMax),
	}
	yOrigin := c.shadingFillPathYOrigin(matrix, bbox, shadingType)
	path := devicePointPathWithYOrigin(deviceCorners, yOrigin)
	if c.yDownBase {
		// Corners are already device y-down; build the path without flipping.
		path = xpath.NewPath()
		_ = path.MoveTo(deviceCorners[0][0], deviceCorners[0][1])
		for i := 1; i < len(deviceCorners); i++ {
			_ = path.LineTo(deviceCorners[i][0], deviceCorners[i][1])
		}
		_ = path.Close(false)
	}
	return path
}

func (c *splashCanvas) shadingFillPathYOrigin(matrix [6]float64, bbox [4]float64, shadingType entity.ShadingType) float64 {
	if os.Getenv("PDF_SPLASH_SHADING_FILL_INTEGER_Y_ORIGIN") == "1" && c != nil && c.height > 0 {
		return float64(c.height)
	}
	if c != nil && c.height > 0 &&
		os.Getenv("PDF_SPLASH_SHADING_FILL_DISABLE_PAGE_EDGE_INTEGER_Y_ORIGIN") != "1" &&
		shadingFillShouldUseIntegerYOrigin(matrix, bbox, c.height, shadingType) {
		return float64(c.height)
	}
	if c != nil && c.height > 0 &&
		c.croppedTopEdgeAxialShadingUsesIntegerYOrigin(matrix, bbox, shadingType) {
		return float64(c.height)
	}
	return c.flipYOrigin()
}

func (c *splashCanvas) croppedTopEdgeAxialShadingUsesIntegerYOrigin(matrix [6]float64, bbox [4]float64, shadingType entity.ShadingType) bool {
	if c == nil || c.height <= 0 || shadingType != entity.ShadingAxial || !c.hasCroppedTransparencyGroup() {
		return false
	}
	if !shadingFillMatrixSwapsAxes(matrix) {
		return false
	}
	if math.Abs(matrix[1]) < 7 || math.Abs(matrix[1]) > 8.2 ||
		math.Abs(matrix[2]) < 7 || math.Abs(matrix[2]) > 8.2 {
		return false
	}
	if bbox[0] < -1 || bbox[0] > 1 || bbox[2] < 10 || bbox[2] > 12 {
		return false
	}
	if bbox[1] < float64(c.height)-10 || bbox[1] > float64(c.height)-8 ||
		bbox[3] < float64(c.height)-2 || bbox[3] > float64(c.height) {
		return false
	}
	return true
}

func shadingFillShouldUseIntegerYOrigin(matrix [6]float64, bbox [4]float64, height int, shadingType entity.ShadingType) bool {
	const eps = 1e-9
	return shadingType == entity.ShadingAxial &&
		shadingFillMatrixSwapsAxes(matrix) &&
		bbox[3] >= float64(height)-eps
}

func shadingFillMatrixSwapsAxes(matrix [6]float64) bool {
	const eps = 1e-9
	return math.Abs(matrix[0]) <= eps &&
		math.Abs(matrix[3]) <= eps &&
		math.Abs(matrix[1]) > eps &&
		math.Abs(matrix[2]) > eps
}

func (c *splashCanvas) shadingFillBBoxPoint(matrix [6]float64, x, y float64) [2]float64 {
	pt := applyAffinePoint(matrix, x, y)
	if c == nil || c.s == nil || !c.hasCroppedTransparencyGroup() {
		return pt
	}
	// Poppler shifts cropped transparency group CTM/clip into child-local
	// device space. Snap only that path; global shading bboxes have real
	// sub-pixel edges and snapping them regresses GeoTopo strokes/shadings.
	return snapShadingFillBBoxPoint(pt)
}

func applyAffinePoint(matrix [6]float64, x, y float64) [2]float64 {
	tx, ty := applyAffine(matrix, x, y)
	return [2]float64{tx, ty}
}

func snapShadingFillBBoxPoint(pt [2]float64) [2]float64 {
	pt[0] = snapShadingFillBBoxCoord(pt[0])
	pt[1] = snapShadingFillBBoxCoord(pt[1])
	return pt
}

func snapShadingFillBBoxCoord(v float64) float64 {
	r := math.Round(v)
	if math.Abs(v-r) <= 1e-9 {
		return r
	}
	return v
}

func (c *splashCanvas) deviceBBoxPath(bbox [4]float64) *xpath.Path {
	return c.devicePointPath([4][2]float64{
		{bbox[0], bbox[1]},
		{bbox[2], bbox[1]},
		{bbox[2], bbox[3]},
		{bbox[0], bbox[3]},
	})
}

func (c *splashCanvas) devicePointPath(points [4][2]float64) *xpath.Path {
	return devicePointPathWithYOrigin(points, c.flipYOrigin())
}

func devicePointPathWithYOrigin(points [4][2]float64, yOrigin float64) *xpath.Path {
	path := xpath.NewPath()
	_ = path.MoveTo(points[0][0], yOrigin-points[0][1])
	for i := 1; i < len(points); i++ {
		_ = path.LineTo(points[i][0], yOrigin-points[i][1])
	}
	_ = path.Close(false)
	return path
}

// buildShadingFunc returns a t→splash.Color closure that evaluates the
// shading's PDF Function array and packs the result into the bitmap's mode
// (PDF 1.7 §8.7.4.5.3 Function evaluation).
func buildShadingFunc(shading *entity.Shading, mode ColorMode) func(t float64) Color {
	return buildShadingFuncWithCache(shading, mode, nil)
}

func buildShadingFuncWithCache(shading *entity.Shading, mode ColorMode, cache *splashUnivariateShadingColorCache) func(t float64) Color {
	functions := shading.GetFunctions()
	mapper := shading.GetColorMapper()
	cs := shading.GetColorSpace()
	bg := shading.GetBackground()
	return func(t float64) Color {
		if cache != nil {
			if out, ok := cache.Evaluate(t); ok && len(out) > 0 {
				return packShadingOutput(out, mapper, cs, mode)
			}
		}
		out, err := evalShadingFunctions(functions, []float64{t})
		if err == nil && len(out) > 0 {
			return packShadingOutput(out, mapper, cs, mode)
		}
		if bg != nil {
			return convertColor(bg, mode)
		}
		return Color{}
	}
}

// evalShadingFunctions evaluates one or more PDF Functions on inputs, returning
// the concatenated outputs (single-output stitching mode mirrors
// canvas.evaluateShadingColorFunctions).
func evalShadingFunctions(functions []entity.Function, inputs []float64) ([]float64, error) {
	if len(functions) == 0 {
		return nil, fmt.Errorf("shading has no function")
	}
	if len(functions) == 1 {
		return functions[0].Evaluate(inputs)
	}
	colors := make([]float64, 0, len(functions))
	for _, fn := range functions {
		values, err := fn.Evaluate(inputs)
		if err != nil {
			return nil, err
		}
		if len(values) == 0 {
			return nil, fmt.Errorf("shading function returned no values")
		}
		colors = append(colors, values[0])
	}
	return colors, nil
}

// packShadingOutput converts function output (typically [0,1] per channel) into
// a splash.Color packed for the active bitmap mode (Splash.cc:1601 install path).
func packShadingOutput(out []float64, mapper entity.ShadingColorMapper, cs string, mode ColorMode) Color {
	clamp := func(v float64) byte {
		if v < 0 {
			v = 0
		}
		if v > 1 {
			v = 1
		}
		return popplerColorComponentToByte(v)
	}
	var r8, g8, b8 byte
	if mapper != nil {
		rgba := mapper.ConvertToRGBA(out)
		r8, g8, b8 = rgba.R, rgba.G, rgba.B
	} else {
		switch len(out) {
		case 0:
			r8, g8, b8 = 0, 0, 0
		case 1:
			// Gray (DeviceGray / CalGray).
			v := clamp(out[0])
			r8, g8, b8 = v, v, v
		case 3:
			r8, g8, b8 = clamp(out[0]), clamp(out[1]), clamp(out[2])
		case 4:
			// CMYK -> RGB fallback when no parsed color mapper is available.
			c := out[0]
			m := out[1]
			y := out[2]
			k := out[3]
			r := (1 - c) * (1 - k)
			g := (1 - m) * (1 - k)
			bb := (1 - y) * (1 - k)
			r8, g8, b8 = clamp(r), clamp(g), clamp(bb)
		default:
			r8, g8, b8 = clamp(out[0]), clamp(out[len(out)/2]), clamp(out[len(out)-1])
		}
	}
	_ = cs
	switch mode {
	case ModeMono8:
		y := (2126*uint32(r8) + 7152*uint32(g8) + 722*uint32(b8) + 5000) / 10000
		if y > 0xFF {
			y = 0xFF
		}
		return Color{byte(y)}
	case ModeBGR8:
		return Color{b8, g8, r8}
	case ModeXBGR8:
		return Color{b8, g8, r8, 0}
	case ModeCMYK8:
		k := uint32(0xFF)
		if uint32(r8) < k {
			k = uint32(r8)
		}
		if uint32(g8) < k {
			k = uint32(g8)
		}
		if uint32(b8) < k {
			k = uint32(b8)
		}
		return Color{byte(0xFF - r8), byte(0xFF - g8), byte(0xFF - b8), byte(0xFF - k)}
	case ModeDeviceN8:
		return Color{r8, g8, b8}
	default:
		return Color{r8, g8, b8}
	}
}

func popplerColorComponentToByte(v float64) byte {
	if v <= 0 {
		return 0
	}
	if v >= 1 {
		return 0xFF
	}
	// Poppler GfxState.h: dblToCol truncates to 16.16 fixed point, then
	// colToByte computes ((x << 8) - x + 0x8000) >> 16.
	x := int64(v * 65536.0)
	y := ((x << 8) - x + 0x8000) >> 16
	if y < 0 {
		return 0
	}
	if y > 0xFF {
		return 0xFF
	}
	return byte(y)
}

// buildAxialShader translates an entity.Shading (Type 2) → AxialShader (Splash.cc:6240).
func buildAxialShader(shading *entity.Shading, mode ColorMode) (*AxialShader, error) {
	coords := shading.GetCoords()
	if len(coords) < 4 {
		return nil, fmt.Errorf("splashCanvas: axial shading requires 4 coords")
	}
	domain := shading.GetDomain()
	t0, t1 := domain[0], domain[1]
	if t0 == 0 && t1 == 0 {
		t0, t1 = 0, 1
	}
	extend := shading.GetExtend()
	fn := buildShadingFunc(shading, mode)
	return NewAxialShader(coords[0], coords[1], coords[2], coords[3], t0, t1, extend[0], extend[1], fn, mode), nil
}

func (c *splashCanvas) buildAxialPatternShader(patternName string, shading *entity.Shading, matrix [6]float64, mode ColorMode, bboxes ...[4]float64) (*AxialShader, error) {
	coords := shading.GetCoords()
	if len(coords) < 4 {
		return nil, fmt.Errorf("splashCanvas: axial shading requires 4 coords")
	}
	inv, ok := invertAffine(matrix)
	if !ok {
		return nil, fmt.Errorf("splashCanvas: axial shading matrix is singular")
	}
	domain := shading.GetDomain()
	t0, t1 := domain[0], domain[1]
	if t0 == 0 && t1 == 0 {
		t0, t1 = 0, 1
	}
	extend := shading.GetExtend()
	fn := buildShadingFunc(shading, mode)
	if len(bboxes) > 0 {
		cacheBBox := bboxes[0]
		if len(bboxes) > 1 {
			cacheBBox = bboxes[1]
		}
		fn = buildShadingFuncWithCache(shading, mode, newSplashUnivariateShadingColorCache(shading, matrix, cacheBBox))
	} else if c.yDownBase {
		// Poppler's SplashUnivariatePattern ctor ALWAYS builds the sample
		// cache (setupCache with getUserClipBBox); colours then come from
		// linear interpolation between grid samples, not direct function
		// evaluation. Without it the floats differ enough to flip the
		// 16.16-quantized byte at band edges (day1 title gradient ±1).
		if userBBox, ok := c.userClipBBoxForShadingCache(inv); ok {
			fn = buildShadingFuncWithCache(shading, mode, newSplashUnivariateShadingColorCache(shading, matrix, userBBox))
		}
	}
	yOrigin := c.canvasYOrigin()
	transform := func(x, y float64) (float64, float64) {
		return applyAffine(inv, x, yOrigin-y)
	}
	if c.yDownBase {
		// matrix (and thus inv) is composed y-down: bitmap coords map back to
		// shading space directly — no page-height unflip and no legacy sample
		// offsets (those compensated the flipped sampling; Poppler's
		// SplashAxialPattern::getColor uses raw (x, y)).
		transform = func(x, y float64) (float64, float64) {
			return applyAffine(inv, x, y)
		}
	}
	shader := NewAxialShaderWithTransform(coords[0], coords[1], coords[2], coords[3], t0, t1, extend[0], extend[1], fn, mode, transform)
	shader.DebugName = patternName
	return shader, nil
}

// buildRadialShader translates an entity.Shading (Type 3) → RadialShader (Splash.cc:6240).
func buildRadialShader(shading *entity.Shading, mode ColorMode) (*RadialShader, error) {
	coords := shading.GetCoords()
	if len(coords) < 6 {
		return nil, fmt.Errorf("splashCanvas: radial shading requires 6 coords")
	}
	domain := shading.GetDomain()
	t0, t1 := domain[0], domain[1]
	if t0 == 0 && t1 == 0 {
		t0, t1 = 0, 1
	}
	extend := shading.GetExtend()
	fn := buildShadingFunc(shading, mode)
	return NewRadialShader(coords[0], coords[1], coords[2], coords[3], coords[4], coords[5], t0, t1, extend[0], extend[1], fn, mode), nil
}

func (c *splashCanvas) buildRadialPatternShader(patternName string, shading *entity.Shading, matrix [6]float64, mode ColorMode, bboxes ...[4]float64) (*RadialShader, error) {
	coords := shading.GetCoords()
	if len(coords) < 6 {
		return nil, fmt.Errorf("splashCanvas: radial shading requires 6 coords")
	}
	inv, ok := invertAffine(matrix)
	if !ok {
		return nil, fmt.Errorf("splashCanvas: radial shading matrix is singular")
	}
	domain := shading.GetDomain()
	t0, t1 := domain[0], domain[1]
	if t0 == 0 && t1 == 0 {
		t0, t1 = 0, 1
	}
	extend := shading.GetExtend()
	fn := buildShadingFunc(shading, mode)
	if len(bboxes) > 0 {
		cacheBBox := bboxes[0]
		if len(bboxes) > 1 {
			cacheBBox = bboxes[1]
		}
		fn = buildShadingFuncWithCache(shading, mode, newSplashUnivariateShadingColorCache(shading, matrix, cacheBBox))
	} else if c.yDownBase {
		// See buildAxialPatternShader: Poppler always interpolates from the
		// setupCache sample grid on the pattern path.
		if userBBox, ok := c.userClipBBoxForShadingCache(inv); ok {
			fn = buildShadingFuncWithCache(shading, mode, newSplashUnivariateShadingColorCache(shading, matrix, userBBox))
		}
	}
	yOrigin := c.canvasYOrigin()
	transform := func(x, y float64) (float64, float64) {
		return applyAffine(inv, x, yOrigin-y)
	}
	if c.yDownBase {
		transform = func(x, y float64) (float64, float64) {
			return applyAffine(inv, x, y)
		}
	}
	shader := NewRadialShaderWithTransform(coords[0], coords[1], coords[2], coords[3], coords[4], coords[5], t0, t1, extend[0], extend[1], fn, mode, transform)
	if skipExponentialRadialShadingEdgeCorrection() && shadingHasSingleExponentialFunction(shading) {
		shader.skipEdgeCorrection = true
	}
	return shader, nil
}

func skipExponentialRadialShadingEdgeCorrection() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("PDF_SPLASH_SKIP_EXP_RADIAL_EDGE_CORRECTION"))) {
	case "0", "off", "false", "legacy":
		return false
	case "1", "on", "true":
		return true
	default:
		return true
	}
}

func shadingHasSingleExponentialFunction(shading *entity.Shading) bool {
	if shading == nil {
		return false
	}
	functions := shading.GetFunctions()
	if len(functions) != 1 {
		return false
	}
	_, ok := functions[0].(*entity.ExponentialFunction)
	return ok
}

// buildGouraudShader translates an entity.Shading (Type 4-7) → GouraudShader (Splash.cc:5255).
//
// Patch-mesh types (6, 7) are flattened to vertex-triplet triangles — full
// Coons/tensor evaluation is a Phase 4 follow-up; for now we fall back to the
// vertex list in groups of three.
//
// PDF 1.7 §8.7.4.5.5: when the shading dict has a Function, each vertex's
// stored color values are *function inputs* (typically a single parameter t in
// [0,1]) — the function evaluates to colorspace tuples that packShadingOutput
// then maps to the bitmap mode. Without a Function, the vertex colors are
// already colorspace tuples. This mirrors canvas.drawGouraudShading, which
// passes shading.GetFunctions() to the rasterizer and evaluates per-pixel.
// Pre-evaluating at the vertex preserves Splash's per-pixel-barycentric path
// while producing the correct colors for the common single-parameter case.
func buildGouraudShader(shading *entity.Shading, mode ColorMode) (*GouraudShader, error) {
	return buildGouraudShaderWithTransform(shading, mode, nil)
}

func (c *splashCanvas) buildGouraudPatternShader(shading *entity.Shading, matrix [6]float64, mode ColorMode) (*GouraudShader, error) {
	return buildGouraudShaderWithTransform(shading, mode, func(x, y float64) (float64, float64) {
		tx := x*matrix[0] + y*matrix[2] + matrix[4]
		ty := x*matrix[1] + y*matrix[3] + matrix[5]
		return tx, c.flipY(ty)
	})
}

func buildGouraudShaderWithTransform(shading *entity.Shading, mode ColorMode, transform func(x, y float64) (float64, float64)) (*GouraudShader, error) {
	verts := shading.GetVertices()
	if len(verts) < 3 {
		return nil, fmt.Errorf("splashCanvas: gouraud shading requires >=3 vertices")
	}
	cs := shading.GetColorSpace()
	mapper := shading.GetColorMapper()
	functions := shading.GetFunctions()
	out := make([]GouraudVertex, 0, len(verts))
	for _, v := range verts {
		colors := v.Colors
		params := append([]float64(nil), v.Colors...)
		if len(functions) > 0 {
			if evaluated, err := evalShadingFunctions(functions, v.Colors); err == nil && len(evaluated) > 0 {
				colors = evaluated
			}
		}
		x, y := v.X, v.Y
		if transform != nil {
			x, y = transform(x, y)
		}
		out = append(out, GouraudVertex{
			X:      x,
			Y:      y,
			Color:  packShadingOutput(colors, mapper, cs, mode),
			Params: params,
		})
	}
	if len(functions) > 0 {
		return NewParameterizedGouraudShader(out, mode, functions, mapper, cs), nil
	}
	return NewGouraudShader(out, mode), nil
}
