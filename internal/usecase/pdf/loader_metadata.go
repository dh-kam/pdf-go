//go:build !pdfgo_slim

package pdf

import (
	"fmt"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	metadataparser "github.com/dh-kam/pdf-go/internal/infrastructure/metadata"
	pdfstream "github.com/dh-kam/pdf-go/internal/infrastructure/pdf/stream"
	"github.com/dh-kam/pdf-go/internal/infrastructure/pdf/xref"
)

// parseMetadata extracts and parses XMP metadata from the catalog.
func parseMetadata(doc *entity.Document) error {
	catalog := doc.Catalog()
	if catalog == nil {
		return nil // No catalog, no metadata
	}

	// Get /Metadata reference from catalog
	metadataRef := catalog.Get(entity.Name("/Metadata"))
	if metadataRef == nil {
		return nil // No metadata stream
	}

	var (
		streamData []byte
		err        error
	)

	switch v := metadataRef.(type) {
	case entity.Ref:
		// Get the xref table to extract stream data
		xrefTable, ok := doc.XRef().(*xref.Table)
		if !ok {
			return fmt.Errorf("xref is not a Table")
		}
		streamData, err = xrefTable.GetStreamData(v)
		if err != nil {
			return fmt.Errorf("get stream data: %w", err)
		}
	case *entity.Stream:
		infraStream := pdfstream.NewFromEntity(v)
		streamData, err = infraStream.Decode()
		if err != nil {
			return fmt.Errorf("decode metadata stream: %w", err)
		}
	default:
		// Unsupported metadata object type.
		return nil
	}

	// Parse XMP metadata
	parser := metadataparser.NewMetadataParser(string(streamData))
	meta, err := parser.Parse()
	if err != nil {
		return fmt.Errorf("parse metadata: %w", err)
	}

	// Save parsed metadata
	doc.SetParsedMetadata(meta)

	return nil
}
