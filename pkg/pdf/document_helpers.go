package pdf

type legacyStreamState struct {
	data   []byte
	offset int
}

// PgPts converts pixel coordinates to PDF point coordinates for the given zoom factor.
func (d *Document) PgPts(_ int, zoom float64, points []int) []float64 {
	if zoom <= 0 {
		zoom = 1
	}
	out := make([]float64, len(points))
	for i, value := range points {
		out[i] = float64(value) / zoom
	}
	return out
}

func (d *Document) pageMediaBoxOverride(sourceIndex int) ([4]float64, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	box, ok := d.pageMediaBoxes[sourceIndex]
	return box, ok
}

func (d *Document) pageCropBoxOverride(sourceIndex int) ([4]float64, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	box, ok := d.pageCropBoxes[sourceIndex]
	return box, ok
}

func (d *Document) pageRotationOverride(sourceIndex int) (int, bool) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	rotation, ok := d.pageRotations[sourceIndex]
	return rotation, ok
}
