package renderer

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

type ocTestXRef struct {
	objects map[entity.Ref]entity.Object
	catalog *entity.Dict
}

func (x *ocTestXRef) Fetch(ref entity.Ref) (entity.Object, error) {
	if obj, ok := x.objects[ref]; ok {
		return obj, nil
	}
	return nil, nil
}

func (x *ocTestXRef) GetCatalog() (*entity.Dict, error) {
	return x.catalog, nil
}

func TestOptionalContent_OCG_OCMD_And_VisibilityExpressions(t *testing.T) {
	refOn := entity.NewRef(10, 0)
	refOff := entity.NewRef(11, 0)
	refAllOff := entity.NewRef(20, 0)
	refAllOn := entity.NewRef(21, 0)
	refAnyOn := entity.NewRef(22, 0)
	refAnyOff := entity.NewRef(23, 0)
	refVE := entity.NewRef(24, 0)

	ocgOn := entity.NewDict()
	ocgOn.Set(entity.Name("Type"), entity.Name("OCG"))
	ocgOff := entity.NewDict()
	ocgOff.Set(entity.Name("Type"), entity.Name("OCG"))

	makeOCMD := func(policy string, refs ...entity.Ref) *entity.Dict {
		d := entity.NewDict()
		d.Set(entity.Name("Type"), entity.Name("OCMD"))
		d.Set(entity.Name("P"), entity.Name(policy))
		objs := make([]entity.Object, len(refs))
		for i, r := range refs {
			objs[i] = r
		}
		d.Set(entity.Name("OCGs"), entity.NewArray(objs...))
		return d
	}

	ocmdVE := entity.NewDict()
	ocmdVE.Set(entity.Name("Type"), entity.Name("OCMD"))
	ocmdVE.Set(entity.Name("VE"), entity.NewArray(
		entity.Name("And"),
		refOn,
		entity.NewArray(entity.Name("Not"), refOff),
	))

	dCfg := entity.NewDict()
	dCfg.Set(entity.Name("BaseState"), entity.Name("ON"))
	dCfg.Set(entity.Name("OFF"), entity.NewArray(refOff))

	ocProps := entity.NewDict()
	ocProps.Set(entity.Name("OCGs"), entity.NewArray(refOn, refOff))
	ocProps.Set(entity.Name("D"), dCfg)

	catalog := entity.NewDict()
	catalog.Set(entity.Name("Type"), entity.Name("Catalog"))
	catalog.Set(entity.Name("OCProperties"), ocProps)

	xref := &ocTestXRef{
		catalog: catalog,
		objects: map[entity.Ref]entity.Object{
			refOn:     ocgOn,
			refOff:    ocgOff,
			refAllOff: makeOCMD("AllOff", refOn),
			refAllOn:  makeOCMD("AllOn", refOn, refOff),
			refAnyOn:  makeOCMD("AnyOn", refOn, refOff),
			refAnyOff: makeOCMD("AnyOff", refOn, refOff),
			refVE:     ocmdVE,
		},
	}

	eval := NewEvaluator(xref)
	assert.True(t, eval.isOptionalContentVisible(refOn))
	assert.False(t, eval.isOptionalContentVisible(refOff))
	assert.False(t, eval.isOptionalContentVisible(refAllOff))
	assert.False(t, eval.isOptionalContentVisible(refAllOn))
	assert.True(t, eval.isOptionalContentVisible(refAnyOn))
	assert.True(t, eval.isOptionalContentVisible(refAnyOff))
	assert.True(t, eval.isOptionalContentVisible(refVE))
}

func TestOptionalContent_BDC_OC_SuppressesPaintingUntilEMC(t *testing.T) {
	refOff := entity.NewRef(11, 0)
	ocgOff := entity.NewDict()
	ocgOff.Set(entity.Name("Type"), entity.Name("OCG"))

	dCfg := entity.NewDict()
	dCfg.Set(entity.Name("BaseState"), entity.Name("OFF"))

	ocProps := entity.NewDict()
	ocProps.Set(entity.Name("OCGs"), entity.NewArray(refOff))
	ocProps.Set(entity.Name("D"), dCfg)

	catalog := entity.NewDict()
	catalog.Set(entity.Name("OCProperties"), ocProps)

	props := entity.NewDict()
	props.Set(entity.Name("MC0"), refOff)
	resources := entity.NewDict()
	resources.Set(entity.Name("Properties"), props)

	eval := NewEvaluator(&ocTestXRef{
		catalog: catalog,
		objects: map[entity.Ref]entity.Object{refOff: ocgOff},
	})
	eval.SetResources(resources)

	assert.False(t, eval.ocHidden())
	require.NoError(t, eval.beginMarkedContent(Operator{
		Opcode:   "BDC",
		Operands: []entity.Object{entity.Name("/OC"), entity.Name("/MC0")},
	}))
	assert.True(t, eval.ocHidden())
	assert.False(t, eval.shouldPaintFillPath())
	assert.False(t, eval.shouldPaintStrokePath())

	require.NoError(t, eval.endMarkedContent())
	assert.False(t, eval.ocHidden())
	assert.True(t, eval.shouldPaintFillPath())
}
