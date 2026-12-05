package renderer

import (
	"strings"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

const (
	pdfNameOC           entity.Name = "/OC"
	pdfNameOCProperties entity.Name = "/OCProperties"
	pdfNameOCGs         entity.Name = "/OCGs"
	pdfNameBaseState    entity.Name = "/BaseState"
	pdfNameON           entity.Name = "/ON"
	pdfNameOFF          entity.Name = "/OFF"
	pdfNameVE           entity.Name = "/VE"
	pdfNameP            entity.Name = "/P"
	pdfNameProperties   entity.Name = "/Properties"
)

const ocVisibilityExprRecursionLimit = 50

// optionalContentConfig implements ISO 32000-1 §8.11 Optional Content visibility
// evaluation matching Poppler OCGs (tmp/poppler-26.01.0/poppler/OptionalContent.cc).
type optionalContentConfig struct {
	groups map[entity.Ref]bool // true = ON, false = OFF
}

type catalogProviderXRef interface {
	GetCatalog() (*entity.Dict, error)
}

type trailerProviderXRef interface {
	GetTrailer() (*entity.Dict, error)
}

func (e *Evaluator) ensureOptionalContentConfig() *optionalContentConfig {
	if e.ocConfigLoaded {
		return e.ocConfig
	}
	e.ocConfigLoaded = true
	if e.xref == nil {
		return nil
	}
	var catalog *entity.Dict
	if cp, ok := e.xref.(catalogProviderXRef); ok {
		if cat, err := cp.GetCatalog(); err == nil && cat != nil {
			catalog = cat
		}
	}
	if catalog == nil {
		if tp, ok := e.xref.(trailerProviderXRef); ok {
			if trailer, err := tp.GetTrailer(); err == nil && trailer != nil {
				if rootObj, ok := e.resolveResourceEntryObject(trailer.Get(entity.Name("Root")), 0).(*entity.Dict); ok {
					catalog = rootObj
				}
			}
		}
	}
	if catalog == nil {
		return nil
	}
	ocPropsObj := e.resolveResourceEntryObject(catalog.Get(pdfNameOCProperties), 0)
	ocProps, ok := ocPropsObj.(*entity.Dict)
	if !ok || ocProps == nil {
		return nil
	}
	e.ocConfig = e.parseOptionalContentConfig(ocProps)
	return e.ocConfig
}

// parseOptionalContentConfig parses Catalog /OCProperties matching Poppler
// OCGs::OCGs (OptionalContent.cc:34-115).
func (e *Evaluator) parseOptionalContentConfig(ocProps *entity.Dict) *optionalContentConfig {
	if ocProps == nil {
		return nil
	}
	ocgListObj := e.resolveResourceEntryObject(ocProps.Get(pdfNameOCGs), 0)
	ocgList, ok := ocgListObj.(*entity.Array)
	if !ok || ocgList == nil {
		return nil
	}

	groups := make(map[entity.Ref]bool, ocgList.Len())
	for i := 0; i < ocgList.Len(); i++ {
		rawItem := ocgList.Get(i)
		ref, ok := rawItem.(entity.Ref)
		if !ok {
			break
		}
		resolved := e.resolveResourceEntryObject(rawItem, 0)
		if _, isDict := resolved.(*entity.Dict); !isDict {
			break
		}
		// Default state is ON (OptionalContent.cc:59).
		groups[ref] = true
	}

	defaultCfgObj := e.resolveResourceEntryObject(ocProps.Get(pdfNameD), 0)
	defaultCfg, ok := defaultCfgObj.(*entity.Dict)
	if !ok || defaultCfg == nil {
		return nil
	}

	if baseState, ok := defaultCfg.Get(pdfNameBaseState).(entity.Name); ok {
		if strings.TrimPrefix(baseState.Value(), "/") == "OFF" {
			for ref := range groups {
				groups[ref] = false
			}
		}
	}

	if onArr, ok := e.resolveResourceEntryObject(defaultCfg.Get(pdfNameON), 0).(*entity.Array); ok && onArr != nil {
		for i := 0; i < onArr.Len(); i++ {
			ref, ok := onArr.Get(i).(entity.Ref)
			if !ok {
				break
			}
			if _, exists := groups[ref]; !exists {
				break
			}
			groups[ref] = true
		}
	}

	if offArr, ok := e.resolveResourceEntryObject(defaultCfg.Get(pdfNameOFF), 0).(*entity.Array); ok && offArr != nil {
		for i := 0; i < offArr.Len(); i++ {
			ref, ok := offArr.Get(i).(entity.Ref)
			if !ok {
				break
			}
			if _, exists := groups[ref]; !exists {
				break
			}
			groups[ref] = false
		}
	}

	if len(groups) == 0 {
		return nil
	}
	return &optionalContentConfig{groups: groups}
}

// isOptionalContentVisible evaluates an /OC reference or dictionary (OCG or OCMD)
// matching Poppler OCGs::optContentIsVisible (OptionalContent.cc:128-185).
func (e *Evaluator) isOptionalContentVisible(ocObj entity.Object) bool {
	if ocObj == nil {
		return true
	}
	if _, isNull := ocObj.(*entity.Null); isNull {
		return true
	}
	cfg := e.ensureOptionalContentConfig()
	if cfg == nil {
		return true
	}

	if ref, ok := ocObj.(entity.Ref); ok {
		if state, found := cfg.groups[ref]; found {
			return state
		}
	}

	resolved := e.resolveResourceEntryObject(ocObj, 0)
	dict, ok := resolved.(*entity.Dict)
	if !ok || dict == nil {
		return true
	}

	dictType := ""
	if typeName, ok := dict.Get(pdfNameType).(entity.Name); ok {
		dictType = strings.TrimPrefix(typeName.Value(), "/")
	}

	switch dictType {
	case "OCMD":
		if veArr, ok := e.resolveResourceEntryObject(dict.Get(pdfNameVE), 0).(*entity.Array); ok && veArr != nil {
			return e.evalOCVisibilityExpr(cfg, veArr, 0)
		}
		rawOCGs := dict.GetRaw(pdfNameOCGs)
		if rawOCGs == nil {
			return true
		}
		if ref, ok := rawOCGs.(entity.Ref); ok {
			if state, found := cfg.groups[ref]; found {
				return state
			}
			// Could also be an indirect array of OCGs.
			rawOCGs = e.resolveResourceEntryObject(rawOCGs, 0)
		}
		if ocgArr, ok := rawOCGs.(*entity.Array); ok && ocgArr != nil {
			policy := "AnyOn"
			if pName, ok := dict.Get(pdfNameP).(entity.Name); ok {
				policy = strings.TrimPrefix(pName.Value(), "/")
			}
			switch policy {
			case "AllOn":
				return cfg.allOn(ocgArr)
			case "AllOff":
				return cfg.allOff(ocgArr)
			case "AnyOff":
				return cfg.anyOff(ocgArr)
			default:
				return cfg.anyOn(ocgArr)
			}
		}
		return true

	case "OCG":
		if ref, ok := ocObj.(entity.Ref); ok {
			if state, found := cfg.groups[ref]; found {
				return state
			}
		}
		return true
	}

	return true
}

func (e *Evaluator) evalOCVisibilityExpr(cfg *optionalContentConfig, expr entity.Object, depth int) bool {
	if depth > ocVisibilityExprRecursionLimit || expr == nil {
		return true
	}
	if ref, ok := expr.(entity.Ref); ok {
		if state, found := cfg.groups[ref]; found {
			return state
		}
	}
	resolved := e.resolveResourceEntryObject(expr, 0)
	arr, ok := resolved.(*entity.Array)
	if !ok || arr == nil || arr.Len() < 1 {
		return true
	}
	opName, ok := arr.Get(0).(entity.Name)
	if !ok {
		return true
	}
	switch strings.TrimPrefix(opName.Value(), "/") {
	case "Not":
		if arr.Len() == 2 {
			return !e.evalOCVisibilityExpr(cfg, arr.Get(1), depth+1)
		}
		return true
	case "And":
		for i := 1; i < arr.Len(); i++ {
			if !e.evalOCVisibilityExpr(cfg, arr.Get(i), depth+1) {
				return false
			}
		}
		return true
	case "Or":
		for i := 1; i < arr.Len(); i++ {
			if e.evalOCVisibilityExpr(cfg, arr.Get(i), depth+1) {
				return true
			}
		}
		return false
	default:
		return true
	}
}

func (c *optionalContentConfig) allOn(arr *entity.Array) bool {
	for i := 0; i < arr.Len(); i++ {
		if ref, ok := arr.Get(i).(entity.Ref); ok {
			if state, found := c.groups[ref]; found && !state {
				return false
			}
		}
	}
	return true
}

func (c *optionalContentConfig) allOff(arr *entity.Array) bool {
	for i := 0; i < arr.Len(); i++ {
		if ref, ok := arr.Get(i).(entity.Ref); ok {
			if state, found := c.groups[ref]; found && state {
				return false
			}
		}
	}
	return true
}

func (c *optionalContentConfig) anyOn(arr *entity.Array) bool {
	for i := 0; i < arr.Len(); i++ {
		if ref, ok := arr.Get(i).(entity.Ref); ok {
			if state, found := c.groups[ref]; found && state {
				return true
			}
		}
	}
	return false
}

func (c *optionalContentConfig) anyOff(arr *entity.Array) bool {
	for i := 0; i < arr.Len(); i++ {
		if ref, ok := arr.Get(i).(entity.Ref); ok {
			if state, found := c.groups[ref]; found && !state {
				return true
			}
		}
	}
	return false
}

func (e *Evaluator) ocHidden() bool {
	for _, suppressed := range e.mcOCSuppressed {
		if suppressed {
			return true
		}
	}
	return false
}

func (e *Evaluator) lookupRawResourceProperty(name entity.Name) entity.Object {
	for _, resources := range e.resourceFramesForLookup() {
		if resources == nil {
			continue
		}
		propsObj := e.resolveResourceEntryObject(resources.Get(pdfNameProperties), 0)
		propsDict, ok := propsObj.(*entity.Dict)
		if !ok || propsDict == nil {
			continue
		}
		if raw := propsDict.GetRaw(name); raw != nil {
			return raw
		}
	}
	return nil
}

// beginMarkedContent handles BMC and BDC operators, tracking /OC visibility
// matching Poppler Gfx::opBeginMarkedContent (Gfx.cc:5074-5133).
func (e *Evaluator) beginMarkedContent(op Operator) error {
	suppressed := false
	if len(op.Operands) >= 2 {
		if tag, ok := op.Operands[0].(entity.Name); ok && strings.TrimPrefix(tag.Value(), "/") == "OC" {
			if e.ensureOptionalContentConfig() != nil {
				switch prop := op.Operands[1].(type) {
				case entity.Name:
					if rawObj := e.lookupRawResourceProperty(prop); rawObj != nil {
						suppressed = !e.isOptionalContentVisible(rawObj)
					}
				case *entity.Dict:
					suppressed = !e.isOptionalContentVisible(prop)
				}
			}
		}
	}
	e.mcOCSuppressed = append(e.mcOCSuppressed, suppressed)
	return nil
}

// endMarkedContent handles the EMC operator matching Poppler Gfx::opEndMarkedContent (Gfx.cc:5135).
func (e *Evaluator) endMarkedContent() error {
	if len(e.mcOCSuppressed) > 0 {
		e.mcOCSuppressed = e.mcOCSuppressed[:len(e.mcOCSuppressed)-1]
	}
	return nil
}
