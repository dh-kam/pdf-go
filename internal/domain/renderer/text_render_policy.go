package renderer

import "github.com/dh-kam/pdf-go/internal/domain/entity"

type textRenderPolicy interface {
	ShouldSkipAllText() bool
	ShouldSkipTextFont(debugName string, font entity.Font) bool
	ShouldUseFastPathTextRenderMode() bool
	HasSkippedTextCodes(debugName string, font entity.Font) bool
	ShouldSkipTextCode(debugName string, font entity.Font, code uint32) bool
}

type defaultTextRenderPolicy struct{}

func newDefaultTextRenderPolicy() defaultTextRenderPolicy {
	return defaultTextRenderPolicy{}
}

func (defaultTextRenderPolicy) ShouldSkipAllText() bool {
	return false
}

func (defaultTextRenderPolicy) ShouldSkipTextFont(string, entity.Font) bool {
	return false
}

func (defaultTextRenderPolicy) ShouldUseFastPathTextRenderMode() bool {
	return false
}

func (defaultTextRenderPolicy) HasSkippedTextCodes(string, entity.Font) bool {
	return false
}

func (defaultTextRenderPolicy) ShouldSkipTextCode(string, entity.Font, uint32) bool {
	return false
}
