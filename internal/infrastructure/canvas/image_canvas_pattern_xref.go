//go:build !pdfgo_slim

//revive:disable:exported
//nolint:unused
package canvas

import (
	"fmt"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

// patternXRef is a minimal XRef implementation for pattern content streams.
// Patterns don't have indirect references, so most methods return errors or nil.
type patternXRef struct{}

// Fetch is an exported API.
func (p *patternXRef) Fetch(ref entity.Ref) (entity.Object, error) {
	return nil, fmt.Errorf("patterns do not support indirect references")
}

func patternCellXRef(pattern *entity.TilingPattern) entity.XRef {
	if pattern != nil && pattern.XRef() != nil {
		return pattern.XRef()
	}
	return &patternXRef{}
}

// GetNumObjects returns the requested value.
func (p *patternXRef) GetNumObjects() int {
	return 0
}

// Parse is an exported API.
func (p *patternXRef) Parse() error {
	return nil
}

// GetTrailer returns the requested value.
func (p *patternXRef) GetTrailer() *entity.Dict {
	return nil
}

// GetCatalog returns the requested value.
func (p *patternXRef) GetCatalog() (entity.Object, error) {
	return nil, fmt.Errorf("patterns do not have catalog")
}
