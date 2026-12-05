package renderer

import (
	"fmt"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/domain/errors"
	domainimage "github.com/dh-kam/pdf-go/internal/domain/image"
	"github.com/dh-kam/pdf-go/internal/infrastructure/pdf/stream"
)

// Inline Image Operators

// beginInlineImage begins an inline image - 'BI' operator.
func (e *Evaluator) beginInlineImage() error {
	// Mark that we're parsing an inline image
	e.inInlineImage = true
	e.inlineImageDict = entity.NewDict()
	e.inlineImageData = nil
	return nil
}

// endInlineImageData ends the inline image data - 'EI' operator.
func (e *Evaluator) endInlineImage() error {
	if !e.inInlineImage {
		return fmt.Errorf("EI operator without corresponding BI")
	}
	// Process the inline image (unless suppressed by Optional Content, Gfx.cc:4311)
	if !e.ocHidden() && e.inlineImageDict != nil && len(e.inlineImageData) > 0 {
		if err := e.renderInlineImage(); err != nil {
			return fmt.Errorf("failed to render inline image: %w", err)
		}
	}

	// Reset inline image state
	e.inInlineImage = false
	e.inlineImageDict = nil
	e.inlineImageData = nil

	return nil
}

func (e *Evaluator) executeInlineImageOperator(op Operator) error {
	if op.InlineImage == nil || op.InlineImage.Dict == nil {
		return nil
	}

	prevInInlineImage := e.inInlineImage
	prevInlineImageDict := e.inlineImageDict
	prevInlineImageData := e.inlineImageData
	defer func() {
		e.inInlineImage = prevInInlineImage
		e.inlineImageDict = prevInlineImageDict
		e.inlineImageData = prevInlineImageData
	}()

	e.inInlineImage = true
	e.inlineImageDict = op.InlineImage.Dict
	e.inlineImageData = op.InlineImage.Data
	return e.endInlineImage()
}

// renderInlineImage renders an inline image to the canvas.
func (e *Evaluator) renderInlineImage() error {
	dict := e.inlineImageDict

	// Get image dimensions
	widthVal := dict.GetTry(pdfNameW, pdfNameWidth)
	if widthVal == nil {
		return fmt.Errorf("inline image has no Width")
	}
	width, err := getNumberOperand(widthVal)
	if err != nil {
		return fmt.Errorf("inline image: invalid Width: %w", err)
	}

	heightVal := dict.GetTry(pdfNameH, pdfNameHeight)
	if heightVal == nil {
		return fmt.Errorf("inline image has no Height")
	}
	height, err := getNumberOperand(heightVal)
	if err != nil {
		return fmt.Errorf("inline image: invalid Height: %w", err)
	}

	bpcObj := dict.GetTry(pdfNameBPC, pdfNameBitsPerComponent)
	bpc := getImageBitsPerComponent(bpcObj)
	filterObj := dict.GetTry(pdfNameFilter, pdfNameF)
	imageFilter, useEncodedData := resolveXObjectImageFilter(filterObj)
	data := e.inlineImageData
	if !useEncodedData {
		infraStream := stream.NewFromEntity(entity.NewStream(normalizeInlineImageStreamDict(dict), data))
		decoded, err := infraStream.Decode()
		if err != nil {
			return errors.Invalid("decode_inline_image", err)
		}
		data = decoded
		imageFilter = domainimage.FilterNone
	}

	imageMask := isImageMaskDictValue(dict.Get(pdfNameImageMask))
	if !imageMask {
		imageMask = isImageMaskDictValue(dict.Get(pdfNameIM))
	}
	if imageMask && bpcObj == nil {
		bpc = 1
	}
	if imageMask {
		interpolate, interpolateExplicit := resolveImageInterpolateOption(dict.Get(pdfNameI), false)
		if !interpolateExplicit {
			interpolate, interpolateExplicit = resolveImageInterpolateOption(dict.Get(pdfNameInterpolate), false)
		}
		decode := e.resolveImageDecodeArray(dict.Get(pdfNameDecode))
		paintBitOne := resolveImageMaskPaintBit(decode)
		if e.canvas != nil {
			if err := e.renderImageMaskToCanvas(
				data,
				width,
				height,
				bpc,
				resolveXObjectImageSourceFilter(filterObj),
				paintBitOne,
				interpolate,
				interpolateExplicit,
			); err != nil {
				e.renderPlaceholderImage(width, height)
			}
		}
		return nil
	}

	colorSpaceVal := dict.GetTry(pdfNameCS, pdfNameColorSpace)
	colorSpace, ok := e.resolveImageColorSpace(colorSpaceVal)
	if !ok {
		return nil
	}
	colorMapper, ok := e.resolveImageColorMapper(colorSpace, colorSpaceVal)
	if !ok {
		return nil
	}

	indexedBase := ""
	indexedLookup := []byte{}
	if colorSpace == "Indexed" {
		base, lookup, indexedOK := e.resolveIndexedColorSpace(colorSpaceVal, 0)
		if !indexedOK {
			return nil
		}
		indexedBase = base
		indexedLookup = lookup
	}

	// If canvas is set, render the image
	if e.canvas != nil {
		interpolate, interpolateExplicit := resolveImageInterpolateOption(dict.Get(pdfNameI), false)
		if !interpolateExplicit {
			interpolate, interpolateExplicit = resolveImageInterpolateOption(dict.Get(pdfNameInterpolate), false)
		}
		sourceICCBased := e.isICCBasedColorSpace(colorSpaceVal)
		var iccProfile []byte
		iccComponents := 0
		if sourceICCBased {
			iccProfile, _ = e.resolveICCBasedProfile(colorSpaceVal, 0)
			iccComponents = e.resolveICCBasedComponentCount(colorSpaceVal)
		}
		decode := e.resolveImageDecodeArray(dict.GetTry(pdfNameDecode, pdfNameD))
		smaskObj := dict.Get(pdfNameSMask)
		softMask := e.resolveSoftMaskDetails(smaskObj)
		mask := softMask.mask
		maskMatte := softMask.matte
		maskInterpolate := false
		if mask != nil {
			maskInterpolate = e.resolveImageMaskInterpolate(smaskObj)
		}
		if mask == nil {
			maskObj := dict.Get(pdfNameMask)
			// Inline image masks follow the same Poppler default as XObject masks:
			// mask interpolation is false unless the mask image explicitly opts in.
			softMask = e.resolveSoftMaskDetails(maskObj)
			mask = softMask.mask
			maskMatte = softMask.matte
			if mask != nil {
				maskInterpolate = e.resolveImageMaskInterpolate(maskObj)
			}
		}
		colorKeyMask := e.resolveColorKeyMask(dict.Get(pdfNameMask), colorSpace)
		if mask != nil {
			// When soft mask is present, favor SMask alpha and ignore color-key masking.
			colorKeyMask = nil
		}
		e.renderImageToCanvas(
			nil,
			data,
			width,
			height,
			colorSpace,
			colorMapper,
			sourceICCBased,
			iccProfile,
			iccComponents,
			indexedBase,
			indexedLookup,
			bpc,
			imageFilter,
			resolveXObjectImageSourceFilter(filterObj),
			e.resolveImageDecodeParms(dict.GetTry(pdfNameDecodeParms, pdfNameDP), 0),
			decode,
			mask,
			maskMatte,
			softMask.stream,
			false,
			maskInterpolate,
			colorKeyMask,
			interpolate,
			interpolateExplicit,
		)
	}

	return nil
}

func normalizeInlineImageStreamDict(dict *entity.Dict) *entity.Dict {
	if dict == nil {
		return entity.NewDict()
	}

	normalized := entity.NewDict()
	for _, key := range dict.Keys() {
		normalized.Set(key, dict.GetRaw(key))
	}

	if filter := dict.GetTry(pdfNameFilter, pdfNameF); filter != nil {
		normalized.Set(pdfNameFilter, normalizeInlineImageFilterObject(filter))
	}
	if decodeParms := dict.GetTry(pdfNameDecodeParms, pdfNameDP); decodeParms != nil {
		normalized.Set(pdfNameDecodeParms, decodeParms)
	}

	return normalized
}

func normalizeInlineImageFilterObject(filter entity.Object) entity.Object {
	switch v := filter.(type) {
	case entity.Name:
		return entity.Name(normalizeImageFilterName(string(v)))
	case *entity.Array:
		items := make([]entity.Object, 0, v.Len())
		for i := 0; i < v.Len(); i++ {
			item := v.Get(i)
			if name, ok := item.(entity.Name); ok {
				items = append(items, entity.Name(normalizeImageFilterName(string(name))))
				continue
			}
			items = append(items, item)
		}
		return entity.NewArray(items...)
	default:
		return filter
	}
}
