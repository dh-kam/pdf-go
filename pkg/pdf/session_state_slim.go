//go:build pdfgo_slim

package pdf

type sessionAttachmentState struct{}
type signatureFieldSnapshot struct{}

// Outline placeholder type for pdfgo_slim builds.
type Outline struct{}

func (d *Document) applyEmbeddedSessionState() {}

// PageOrder returns the custom page order (empty in pdfgo_slim builds).
func (d *Document) PageOrder() []int { return nil }
