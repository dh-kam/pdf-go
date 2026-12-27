// Package pdf provides PDF loading use cases.
package pdf

import (
	"fmt"
	"io"
	"os"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/infrastructure/pdf/xref"
)

// Open opens a PDF document from a file path.
func Open(path string) (*entity.Document, error) {
	return OpenWithPassword(path, "")
}

// OpenWithPassword opens a PDF document from a file path with a password.
func OpenWithPassword(path, password string) (*entity.Document, error) {
	// Read entire file
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read file: %w", err)
	}

	return OpenBytesWithPassword(data, password)
}

// OpenBytes opens a PDF document from bytes.
func OpenBytes(data []byte) (*entity.Document, error) {
	return OpenBytesWithPassword(data, "")
}

// OpenBytesWithPassword opens a PDF document from bytes with a password.
func OpenBytesWithPassword(data []byte, password string) (*entity.Document, error) {
	// Create XRef table
	xrefTable := xref.NewTable(data)

	// Parse the PDF
	if err := xrefTable.Parse(); err != nil {
		return nil, fmt.Errorf("parse pdf: %w", err)
	}

	// Handle encryption
	if xrefTable.IsEncrypted() {
		if err := xrefTable.ParseEncryptionDict(password); err != nil {
			return nil, fmt.Errorf("parse encryption: %w", err)
		}

		// Check if authentication was successful
		if !xrefTable.IsAuthenticated() {
			return nil, fmt.Errorf("invalid password or unsupported encryption")
		}
	}

	// Create document
	doc := entity.NewDocument(xrefTable)

	// Set catalog from parsed trailer
	catalog, catalogErr := xrefTable.GetCatalog()
	if catalogErr == nil && catalog != nil {
		doc.SetCatalog(catalog)
	}

	// Resolve /Info dictionary from trailer.
	trailer, trailerErr := xrefTable.GetTrailer()
	if trailerErr == nil && trailer != nil {
		if infoObj := trailer.Get(entity.Name("/Info")); infoObj != nil {
			if infoDict, ok := infoObj.(*entity.Dict); ok {
				doc.SetInfo(infoDict)
			}
		}
	}

	// Set file size
	doc.SetFileSize(int64(len(data)))

	// Parse metadata if present
	if err := parseMetadata(doc); err != nil {
		// Non-fatal error - just log and continue
		// In a real implementation, you might want to log this
		_ = err
	}

	return doc, nil
}

// OpenReader opens a PDF document from an io.Reader.
func OpenReader(r io.Reader) (*entity.Document, error) {
	return OpenReaderWithPassword(r, "")
}

// OpenReaderWithPassword opens a PDF document from an io.Reader with a password.
func OpenReaderWithPassword(r io.Reader, password string) (*entity.Document, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read data: %w", err)
	}

	return OpenBytesWithPassword(data, password)
}
