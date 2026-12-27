//go:build !pdfgo_slim

package freetype

import (
	ftapi "github.com/dh-kam/freetype-go/api"
	ftcore "github.com/dh-kam/freetype-go/core"
	fthelper "github.com/dh-kam/freetype-go/helper"
)

func freeTypeGoStream(fontData []byte) ftapi.Stream {
	var stream ftapi.Stream = ftcore.NewMemoryStream(fontData)
	if decoded, err := fthelper.DecodeWOFFIfNeeded(stream); err == nil {
		return decoded
	}
	return stream
}
