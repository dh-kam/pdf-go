package renderer

import (
	"image"
	"image/color"
	"math"
	"strings"
	"testing"

	domaincanvas "github.com/dh-kam/pdf-go/internal/domain/canvas"
	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/infrastructure/canvas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnnotationDocumentNeedAppearances(t *testing.T) {
	doc := entity.NewDocument(nil)
	page := entity.NewPage(doc, entity.NewDict(), entity.Ref{}, 0)

	assert.False(t, annotationDocumentNeedAppearances(page))

	acroForm := entity.NewDict()
	acroForm.Set(entity.Name("NeedAppearances"), entity.NewBoolean(true))
	catalog := entity.NewDict()
	catalog.Set(entity.Name("AcroForm"), acroForm)
	doc.SetCatalog(catalog)

	assert.True(t, annotationDocumentNeedAppearances(page))

	acroForm.Set(entity.Name("NeedAppearances"), entity.NewBoolean(false))

	assert.False(t, annotationDocumentNeedAppearances(page))
}

func TestAnnotationWidgetUsesGeneratedAppearanceMatchesPopplerGate(t *testing.T) {
	doc := entity.NewDocument(nil)
	acroForm := entity.NewDict()
	acroForm.Set(entity.Name("NeedAppearances"), entity.NewBoolean(true))
	catalog := entity.NewDict()
	catalog.Set(entity.Name("AcroForm"), acroForm)
	doc.SetCatalog(catalog)
	page := entity.NewPage(doc, entity.NewDict(), entity.Ref{}, 0)

	assert.True(t, annotationWidgetUsesGeneratedAppearance(page, false))
	assert.True(t, annotationWidgetUsesGeneratedAppearance(page, true))

	acroForm.Set(entity.Name("NeedAppearances"), entity.NewBoolean(false))

	assert.True(t, annotationWidgetUsesGeneratedAppearance(page, false))
	assert.False(t, annotationWidgetUsesGeneratedAppearance(page, true))
}

func TestAnnotationExistingAppearanceUsesAnySubtypeNormalAppearance(t *testing.T) {
	doc := entity.NewDocument(nil)
	page := entity.NewPage(doc, entity.NewDict(), entity.Ref{}, 0)
	appearanceDict := entity.NewDict()
	appearanceDict.Set(entity.Name("BBox"), entity.NewArray(
		entity.NewReal(0),
		entity.NewReal(0),
		entity.NewReal(10),
		entity.NewReal(10),
	))
	appearance := entity.NewStream(appearanceDict, []byte("q Q"))
	ap := entity.NewDict()
	ap.Set(entity.Name("N"), appearance)
	dict := entity.NewDict()
	dict.Set(entity.Name("Subtype"), entity.Name("Highlight"))
	dict.Set(entity.Name("Rect"), entity.NewArray(
		entity.NewReal(10),
		entity.NewReal(20),
		entity.NewReal(30),
		entity.NewReal(40),
	))
	dict.Set(entity.Name("AP"), ap)

	gotAppearance, rect, ok := annotationExistingAppearance(page, dict)

	assert.True(t, ok)
	assert.Same(t, appearance, gotAppearance)
	assert.Equal(t, [4]float64{10, 20, 30, 40}, rect)
}

func TestAnnotationExistingAppearanceRequiresRectAndNormalAppearance(t *testing.T) {
	doc := entity.NewDocument(nil)
	page := entity.NewPage(doc, entity.NewDict(), entity.Ref{}, 0)
	dict := entity.NewDict()
	dict.Set(entity.Name("Subtype"), entity.Name("Highlight"))

	_, _, ok := annotationExistingAppearance(page, dict)

	assert.False(t, ok)

	dict.Set(entity.Name("Rect"), entity.NewArray(
		entity.NewReal(10),
		entity.NewReal(20),
		entity.NewReal(30),
		entity.NewReal(40),
	))

	_, _, ok = annotationExistingAppearance(page, dict)

	assert.False(t, ok)
}

func TestAnnotationTextNoteAppearanceStreamUsesPopplerFormBBox(t *testing.T) {
	stream := annotationTextNoteAppearanceStream(color.RGBA{R: 255, G: 128, B: 0, A: 255})
	dict := stream.Dict()

	assert.Equal(t, entity.Name("XObject"), dict.Get(entity.Name("Type")))
	assert.Equal(t, entity.Name("Form"), dict.Get(entity.Name("Subtype")))
	assert.Equal(t, int64(1), dict.Get(entity.Name("FormType")).(*entity.Integer).Value())

	bbox, ok := annotationNumberArray(dict.Get(entity.Name("BBox")))
	assert.True(t, ok)
	assert.Equal(t, []float64{0, 0, 24, 24}, bbox)
	assert.NotNil(t, dict.Get(entity.Name("Resources")))
	assert.Contains(t, string(stream.RawBytes()), "1.00000 0.50196 0.00000 rg")
}

func TestAnnotationBorderWidthHonorsBSBeforeBorder(t *testing.T) {
	dict := entity.NewDict()
	bs := entity.NewDict()
	bs.Set(entity.Name("W"), entity.NewInteger(0))
	dict.Set(entity.Name("BS"), bs)
	dict.Set(entity.Name("Border"), entity.NewArray(
		entity.NewInteger(0),
		entity.NewInteger(0),
		entity.NewInteger(3),
	))

	assert.Equal(t, 0.0, annotationBorderWidth(dict))

	dict = entity.NewDict()
	dict.Set(entity.Name("Border"), entity.NewArray(
		entity.NewInteger(0),
		entity.NewInteger(0),
		entity.NewReal(2.5),
	))

	assert.Equal(t, 2.5, annotationBorderWidth(dict))
	assert.Equal(t, 1.0, annotationBorderWidth(entity.NewDict()))
}

type linkBorderRecordingCanvas struct {
	domaincanvas.Canvas
	points [][2]float64
}

func (c *linkBorderRecordingCanvas) MoveTo(x, y float64) {
	c.points = append(c.points, [2]float64{x, y})
	c.Canvas.MoveTo(x, y)
}

func (c *linkBorderRecordingCanvas) LineTo(x, y float64) {
	c.points = append(c.points, [2]float64{x, y})
	c.Canvas.LineTo(x, y)
}

func TestRenderLinkAnnotationPreservesExactFloat64RectEndpoints(t *testing.T) {
	doc := entity.NewDocument(nil)
	page := entity.NewPage(doc, entity.NewDict(), entity.Ref{}, 0)

	// Reproduces doc_027 p59/p72 link rects whose Poppler-parsed float64
	// coordinates must not undergo %.4f truncation or x1+(x2-x1) drift.
	x1 := 338.02599999999995
	y1 := 675.32399999999996
	x2 := 345.0
	y2 := 687.28000000000009
	dict := entity.NewDict()
	dict.Set(entity.Name("Subtype"), entity.Name("Link"))
	dict.Set(entity.Name("Rect"), entity.NewArray(
		entity.NewReal(x1),
		entity.NewReal(y1),
		entity.NewReal(x2),
		entity.NewReal(y2),
	))
	dict.Set(entity.Name("Border"), entity.NewArray(
		entity.NewInteger(0),
		entity.NewInteger(0),
		entity.NewInteger(1),
	))
	dict.Set(entity.Name("C"), entity.NewArray(
		entity.NewInteger(1),
		entity.NewInteger(0),
		entity.NewInteger(0),
	))

	rec := &linkBorderRecordingCanvas{Canvas: canvas.NewImageCanvas(image.Rect(0, 0, 800, 800))}
	annot := entity.NewAnnotation(dict)
	require.NoError(t, renderLinkAnnotation(page, rec, [6]float64{1, 0, 0, 1, 0, 0}, annot))
	require.Len(t, rec.points, 4)

	assert.Equal(t, math.Float64bits(x1), math.Float64bits(rec.points[0][0]))
	assert.Equal(t, math.Float64bits(y1), math.Float64bits(rec.points[0][1]))
	assert.Equal(t, math.Float64bits(x2), math.Float64bits(rec.points[1][0]))
	assert.Equal(t, math.Float64bits(y1), math.Float64bits(rec.points[1][1]))
	assert.Equal(t, math.Float64bits(x2), math.Float64bits(rec.points[2][0]))
	assert.Equal(t, math.Float64bits(y2), math.Float64bits(rec.points[2][1]))
	assert.Equal(t, math.Float64bits(x1), math.Float64bits(rec.points[3][0]))
	assert.Equal(t, math.Float64bits(y2), math.Float64bits(rec.points[3][1]))
}

func TestAnnotationIconAppearancesAndBBox(t *testing.T) {
	assert.Equal(t, annotationTextNoteAppearance, annotationTextIconAppearance(""))
	assert.Equal(t, annotationTextNoteAppearance, annotationTextIconAppearance("Note"))
	assert.Equal(t, annotationTextCommentAppearance, annotationTextIconAppearance("Comment"))
	assert.Equal(t, annotationTextKeyAppearance, annotationTextIconAppearance("Key"))
	assert.Empty(t, annotationTextIconAppearance("UnknownIcon"))

	assert.Equal(t, annotationFileAttachmentPushPinAppearance, annotationFileAttachmentIconAppearance(""))
	assert.Equal(t, annotationFileAttachmentPushPinAppearance, annotationFileAttachmentIconAppearance("PushPin"))
	assert.Equal(t, annotationFileAttachmentPaperclipAppearance, annotationFileAttachmentIconAppearance("Paperclip"))
	assert.Equal(t, annotationFileAttachmentGraphAppearance, annotationFileAttachmentIconAppearance("Graph"))
	assert.Equal(t, annotationFileAttachmentTagAppearance, annotationFileAttachmentIconAppearance("Tag"))
	assert.Empty(t, annotationFileAttachmentIconAppearance("UnknownAttachment"))

	bbox := newAnnotationAppearanceBBox([4]float64{10, 20, 30, 50})
	bbox.extendTo(-2, 35)
	bbox.setBorderWidth(3)
	assert.Equal(t, [4]float64{-5, -3, 23, 38}, bbox.bboxRect())
	assert.Equal(t, [4]float64{5, 17, 33, 58}, bbox.pageRect())
}

func TestRenderGeneratedAnnotationsWithoutAppearance(t *testing.T) {
	doc := entity.NewDocument(nil)
	page := entity.NewPage(doc, entity.NewDict(), entity.Ref{}, 0)
	initial := [6]float64{1, 0, 0, 1, 0, 0}

	cases := []struct {
		name  string
		build func() (*entity.Dict, func(c domaincanvas.Canvas, a *entity.Annotation) error)
	}{
		{
			name: "Text Comment",
			build: func() (*entity.Dict, func(c domaincanvas.Canvas, a *entity.Annotation) error) {
				d := entity.NewDict()
				d.Set(entity.Name("Subtype"), entity.Name("Text"))
				d.Set(entity.Name("Name"), entity.Name("Comment"))
				d.Set(entity.Name("Rect"), entity.NewArray(entity.NewReal(10), entity.NewReal(10), entity.NewReal(34), entity.NewReal(34)))
				d.Set(entity.Name("C"), entity.NewArray(entity.NewReal(1), entity.NewReal(0.9), entity.NewReal(0.6)))
				return d, func(c domaincanvas.Canvas, a *entity.Annotation) error {
					return renderTextAnnotation(page, c, initial, a)
				}
			},
		},
		{
			name: "FileAttachment PushPin",
			build: func() (*entity.Dict, func(c domaincanvas.Canvas, a *entity.Annotation) error) {
				d := entity.NewDict()
				d.Set(entity.Name("Subtype"), entity.Name("FileAttachment"))
				d.Set(entity.Name("Rect"), entity.NewArray(entity.NewReal(10), entity.NewReal(10), entity.NewReal(37), entity.NewReal(37)))
				return d, func(c domaincanvas.Canvas, a *entity.Annotation) error {
					return renderFileAttachmentAnnotation(page, c, initial, a)
				}
			},
		},
		{
			name: "Polygon",
			build: func() (*entity.Dict, func(c domaincanvas.Canvas, a *entity.Annotation) error) {
				d := entity.NewDict()
				d.Set(entity.Name("Subtype"), entity.Name("Polygon"))
				d.Set(entity.Name("Rect"), entity.NewArray(entity.NewReal(10), entity.NewReal(10), entity.NewReal(50), entity.NewReal(50)))
				d.Set(entity.Name("Vertices"), entity.NewArray(
					entity.NewReal(15), entity.NewReal(15),
					entity.NewReal(45), entity.NewReal(15),
					entity.NewReal(30), entity.NewReal(45),
				))
				d.Set(entity.Name("C"), entity.NewArray(entity.NewReal(0), entity.NewReal(0), entity.NewReal(0.75)))
				return d, func(c domaincanvas.Canvas, a *entity.Annotation) error {
					return renderPolygonAnnotation(page, c, initial, false, a)
				}
			},
		},
		{
			name: "PolyLine",
			build: func() (*entity.Dict, func(c domaincanvas.Canvas, a *entity.Annotation) error) {
				d := entity.NewDict()
				d.Set(entity.Name("Subtype"), entity.Name("PolyLine"))
				d.Set(entity.Name("Rect"), entity.NewArray(entity.NewReal(10), entity.NewReal(10), entity.NewReal(60), entity.NewReal(60)))
				d.Set(entity.Name("Vertices"), entity.NewArray(
					entity.NewReal(15), entity.NewReal(15),
					entity.NewReal(35), entity.NewReal(45),
					entity.NewReal(55), entity.NewReal(20),
				))
				d.Set(entity.Name("C"), entity.NewArray(entity.NewReal(0), entity.NewReal(0), entity.NewReal(0.75)))
				return d, func(c domaincanvas.Canvas, a *entity.Annotation) error {
					return renderPolygonAnnotation(page, c, initial, true, a)
				}
			},
		},
		{
			name: "Underline",
			build: func() (*entity.Dict, func(c domaincanvas.Canvas, a *entity.Annotation) error) {
				d := entity.NewDict()
				d.Set(entity.Name("Subtype"), entity.Name("Underline"))
				d.Set(entity.Name("Rect"), entity.NewArray(entity.NewReal(10), entity.NewReal(20), entity.NewReal(80), entity.NewReal(32)))
				d.Set(entity.Name("QuadPoints"), entity.NewArray(
					entity.NewReal(10), entity.NewReal(32), entity.NewReal(80), entity.NewReal(32),
					entity.NewReal(10), entity.NewReal(20), entity.NewReal(80), entity.NewReal(20),
				))
				d.Set(entity.Name("C"), entity.NewArray(entity.NewReal(0), entity.NewReal(0.6), entity.NewReal(0)))
				return d, func(c domaincanvas.Canvas, a *entity.Annotation) error {
					return renderTextMarkupAnnotation(page, c, initial, "Underline", a)
				}
			},
		},
		{
			name: "Ink",
			build: func() (*entity.Dict, func(c domaincanvas.Canvas, a *entity.Annotation) error) {
				d := entity.NewDict()
				d.Set(entity.Name("Subtype"), entity.Name("Ink"))
				d.Set(entity.Name("Rect"), entity.NewArray(entity.NewReal(10.5), entity.NewReal(10.5), entity.NewReal(50.5), entity.NewReal(50.5)))
				d.Set(entity.Name("InkList"), entity.NewArray(entity.NewArray(
					entity.NewReal(12), entity.NewReal(12),
					entity.NewReal(48), entity.NewReal(48),
				)))
				d.Set(entity.Name("C"), entity.NewArray(entity.NewReal(0), entity.NewReal(0), entity.NewReal(0)))
				return d, func(c domaincanvas.Canvas, a *entity.Annotation) error {
					return renderInkAnnotation(page, c, initial, a)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, fn := tc.build()
			rec := &linkBorderRecordingCanvas{Canvas: canvas.NewImageCanvas(image.Rect(0, 0, 120, 120))}
			require.NoError(t, fn(rec, entity.NewAnnotation(d)))
			assert.NotEmpty(t, rec.points)
		})
	}
}

func TestRenderWidgetAnnotationDrawsBorderAndAcroFormDRAndListBox(t *testing.T) {
	doc := entity.NewDocument(nil)
	helvDict := entity.NewDict()
	helvDict.Set(entity.Name("Type"), entity.Name("Font"))
	helvDict.Set(entity.Name("Subtype"), entity.Name("Type1"))
	helvDict.Set(entity.Name("BaseFont"), entity.Name("Helvetica"))
	fontsDict := entity.NewDict()
	fontsDict.Set(entity.Name("Helv"), helvDict)
	drDict := entity.NewDict()
	drDict.Set(entity.Name("Font"), fontsDict)
	acroForm := entity.NewDict()
	acroForm.Set(entity.Name("DR"), drDict)
	acroForm.Set(entity.Name("NeedAppearances"), entity.NewBoolean(true))
	catalog := entity.NewDict()
	catalog.Set(entity.Name("AcroForm"), acroForm)
	doc.SetCatalog(catalog)
	page := entity.NewPage(doc, entity.NewDict(), entity.Ref{}, 0)

	// Text widget with /MK border + background and font in AcroForm /DR.
	txDict := entity.NewDict()
	txDict.Set(entity.Name("Subtype"), entity.Name("Widget"))
	txDict.Set(entity.Name("FT"), entity.Name("Tx"))
	txDict.Set(entity.Name("Rect"), entity.NewArray(entity.NewReal(10), entity.NewReal(10), entity.NewReal(100), entity.NewReal(30)))
	bs := entity.NewDict()
	bs.Set(entity.Name("W"), entity.NewInteger(1))
	bs.Set(entity.Name("S"), entity.Name("S"))
	txDict.Set(entity.Name("BS"), bs)
	mk := entity.NewDict()
	mk.Set(entity.Name("BC"), entity.NewArray(entity.NewInteger(1), entity.NewInteger(0), entity.NewInteger(0)))
	mk.Set(entity.Name("BG"), entity.NewArray(entity.NewInteger(1), entity.NewInteger(1), entity.NewInteger(1)))
	txDict.Set(entity.Name("MK"), mk)
	txDict.Set(entity.Name("DA"), entity.NewString("/Helv 10 Tf 0 0 0 rg"))
	txDict.Set(entity.Name("V"), entity.NewString("bar"))

	rec := &linkBorderRecordingCanvas{Canvas: canvas.NewImageCanvas(image.Rect(0, 0, 150, 100))}
	require.NoError(t, renderWidgetAnnotation(page, rec, [6]float64{1, 0, 0, 1, 0, 0}, entity.NewAnnotation(txDict)))
	assert.NotEmpty(t, rec.points)
	assert.NotNil(t, annotationWidgetResources(page, txDict, nil))

	// ListBox widget (/FT /Ch without Combo flag).
	chDict := entity.NewDict()
	chDict.Set(entity.Name("Subtype"), entity.Name("Widget"))
	chDict.Set(entity.Name("FT"), entity.Name("Ch"))
	chDict.Set(entity.Name("Rect"), entity.NewArray(entity.NewReal(10), entity.NewReal(10), entity.NewReal(120), entity.NewReal(80)))
	chDict.Set(entity.Name("DA"), entity.NewString("/Helv 12 Tf 0 0 0 rg"))
	chDict.Set(entity.Name("Opt"), entity.NewArray(entity.NewString("Item1"), entity.NewString("Item2")))

	var buf strings.Builder
	ok := annotationAppendWidgetChoice(&buf, page, chDict, "/Helv 12 Tf 0 0 0 rg", 110, 70, 0)
	assert.True(t, ok)
	assert.Contains(t, buf.String(), "(Item1) Tj")
	assert.Contains(t, buf.String(), "(Item2) Tj")
}
