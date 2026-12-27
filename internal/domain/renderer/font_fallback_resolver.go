package renderer

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/infrastructure/font/truetype"
)

type fontFallbackResolver interface {
	ResolveMissingCandidate(evaluator *Evaluator, dict *entity.Dict, subtype, baseFont string) (entity.Font, error)
	ResolveNonRenderableCandidate(evaluator *Evaluator, dict *entity.Dict, subtype, baseFont string, current entity.Font) (entity.Font, bool)
}

type defaultFontFallbackResolver struct{}

func (defaultFontFallbackResolver) ResolveMissingCandidate(evaluator *Evaluator, dict *entity.Dict, subtype, baseFont string) (entity.Font, error) {
	if font := resolveMissingSystemTrueTypeFont(evaluator, dict, subtype, baseFont); font != nil {
		return font, nil
	}
	return evaluator.getDefaultFont(baseFont)
}

func (defaultFontFallbackResolver) ResolveNonRenderableCandidate(evaluator *Evaluator, _ *entity.Dict, _ string, baseFont string, _ entity.Font) (entity.Font, bool) {
	font, err := evaluator.getDefaultFont(baseFont)
	if err != nil || font == nil {
		return nil, false
	}
	return font, true
}

const (
	maxFCMatchCacheEntries = 512
	maxSysTTFCacheEntries  = 64
)

type fcMatchFlight struct {
	done chan struct{}
	path string
}

type sysTTFFlight struct {
	done chan struct{}
	font *truetype.Font
}

var (
	fcMatchCacheMu       sync.Mutex
	fcMatchCache         = make(map[string]string, maxFCMatchCacheEntries)
	fcMatchCacheOrder    = make([]string, 0, maxFCMatchCacheEntries)
	fcMatchCacheInflight = make(map[string]*fcMatchFlight)

	sysTTFCacheMu       sync.Mutex
	sysTTFCache         = make(map[string]*truetype.Font, maxSysTTFCacheEntries)
	sysTTFCacheOrder    = make([]string, 0, maxSysTTFCacheEntries)
	sysTTFCacheInflight = make(map[string]*sysTTFFlight)
)

// popplerBase14FontMap mirrors Poppler's base14FontMap (GfxFont.cc:86-154).
var popplerBase14FontMap = map[string]string{
	"Arial":                        "Helvetica",
	"Arial,Bold":                   "Helvetica-Bold",
	"Arial,BoldItalic":             "Helvetica-BoldOblique",
	"Arial,Italic":                 "Helvetica-Oblique",
	"Arial-Bold":                   "Helvetica-Bold",
	"Arial-BoldItalic":             "Helvetica-BoldOblique",
	"Arial-BoldItalicMT":           "Helvetica-BoldOblique",
	"Arial-BoldMT":                 "Helvetica-Bold",
	"Arial-Italic":                 "Helvetica-Oblique",
	"Arial-ItalicMT":               "Helvetica-Oblique",
	"ArialMT":                      "Helvetica",
	"Courier":                      "Courier",
	"Courier,Bold":                 "Courier-Bold",
	"Courier,BoldItalic":           "Courier-BoldOblique",
	"Courier,Italic":               "Courier-Oblique",
	"Courier-Bold":                 "Courier-Bold",
	"Courier-BoldOblique":          "Courier-BoldOblique",
	"Courier-Oblique":              "Courier-Oblique",
	"CourierNew":                   "Courier",
	"CourierNew,Bold":              "Courier-Bold",
	"CourierNew,BoldItalic":        "Courier-BoldOblique",
	"CourierNew,Italic":            "Courier-Oblique",
	"CourierNew-Bold":              "Courier-Bold",
	"CourierNew-BoldItalic":        "Courier-BoldOblique",
	"CourierNew-Italic":            "Courier-Oblique",
	"CourierNewPS-BoldItalicMT":    "Courier-BoldOblique",
	"CourierNewPS-BoldMT":          "Courier-Bold",
	"CourierNewPS-ItalicMT":        "Courier-Oblique",
	"CourierNewPSMT":               "Courier",
	"Helvetica":                    "Helvetica",
	"Helvetica,Bold":               "Helvetica-Bold",
	"Helvetica,BoldItalic":         "Helvetica-BoldOblique",
	"Helvetica,Italic":             "Helvetica-Oblique",
	"Helvetica-Bold":               "Helvetica-Bold",
	"Helvetica-BoldItalic":         "Helvetica-BoldOblique",
	"Helvetica-BoldOblique":        "Helvetica-BoldOblique",
	"Helvetica-Italic":             "Helvetica-Oblique",
	"Helvetica-Oblique":            "Helvetica-Oblique",
	"Symbol":                       "Symbol",
	"Symbol,Bold":                  "Symbol",
	"Symbol,BoldItalic":            "Symbol",
	"Symbol,Italic":                "Symbol",
	"SymbolMT":                     "Symbol",
	"SymbolMT,Bold":                "Symbol",
	"SymbolMT,BoldItalic":          "Symbol",
	"SymbolMT,Italic":              "Symbol",
	"Times-Bold":                   "Times-Bold",
	"Times-BoldItalic":             "Times-BoldItalic",
	"Times-Italic":                 "Times-Italic",
	"Times-Roman":                  "Times-Roman",
	"TimesNewRoman":                "Times-Roman",
	"TimesNewRoman,Bold":           "Times-Bold",
	"TimesNewRoman,BoldItalic":     "Times-BoldItalic",
	"TimesNewRoman,Italic":         "Times-Italic",
	"TimesNewRoman-Bold":           "Times-Bold",
	"TimesNewRoman-BoldItalic":     "Times-BoldItalic",
	"TimesNewRoman-Italic":         "Times-Italic",
	"TimesNewRomanPS":              "Times-Roman",
	"TimesNewRomanPS-Bold":         "Times-Bold",
	"TimesNewRomanPS-BoldItalic":   "Times-BoldItalic",
	"TimesNewRomanPS-BoldItalicMT": "Times-BoldItalic",
	"TimesNewRomanPS-BoldMT":       "Times-Bold",
	"TimesNewRomanPS-Italic":       "Times-Italic",
	"TimesNewRomanPS-ItalicMT":     "Times-Italic",
	"TimesNewRomanPSMT":            "Times-Roman",
	"TimesNewRomanPSMT,Bold":       "Times-Bold",
	"TimesNewRomanPSMT,BoldItalic": "Times-BoldItalic",
	"TimesNewRomanPSMT,Italic":     "Times-Italic",
	"ZapfDingbats":                 "ZapfDingbats",
}

// resolveMissingSystemTrueTypeFont mirrors Poppler's GfxFont::locateFont
// (GfxFont.cc:694-728) and GlobalParams::buildFcPattern (GlobalParams.cc:703-856)
// for non-embedded TrueType and CIDFontType2 fonts via Fontconfig.
func resolveMissingSystemTrueTypeFont(evaluator *Evaluator, dict *entity.Dict, subtype, baseFont string) entity.Font {
	if subtype != "TrueType" && subtype != "CIDFontType2" {
		return nil
	}
	pattern := buildPopplerFcPattern(evaluator, dict, subtype, baseFont)
	if pattern == "" {
		return nil
	}
	path, ok := fontConfigMatchPattern(pattern)
	if !ok {
		return nil
	}
	// Only load TrueType (.ttf) system fonts through the TrueType parser;
	// OpenType CFF (.otf) Base-14 matches (e.g. URW NimbusSans/NimbusRoman)
	// fall through to standard.GetFont which already loads URW Base35 OTF.
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".ttf" {
		return nil
	}
	return loadCachedSystemTrueTypeFont(path)
}

// buildPopplerFcPattern constructs a Fontconfig pattern string following
// Poppler's GlobalParams::buildFcPattern (GlobalParams.cc:703-856) and
// GfxFont::readFontDescriptor (GfxFont.cc:470-546).
func buildPopplerFcPattern(evaluator *Evaluator, dict *entity.Dict, subtype, baseFont string) string {
	cleanBase := strings.TrimSpace(strings.TrimPrefix(baseFont, "/"))
	if cleanBase == "" {
		return ""
	}

	isCID := subtype == "CIDFontType2"
	fontName := stripSubsetPrefix(cleanBase)
	if !isCID {
		// GfxFont.cc:965-987 removes spaces when checking base14FontMap.
		noSpaces := strings.ReplaceAll(cleanBase, " ", "")
		if base14, ok := popplerBase14FontMap[noSpaces]; ok {
			fontName = base14
		}
	}

	modStart := strings.IndexByte(fontName, ',')
	if modStart < 0 {
		modStart = strings.IndexByte(fontName, '-')
	}
	// GlobalParams.cc:723 replaces '-' with ' ' for Fontconfig compatibility.
	fontName = strings.ReplaceAll(fontName, "-", " ")

	weight := -1
	slant := -1
	width := -1
	spacing := -1

	start := -1
	findMod := func(modifier string) bool {
		if modStart < 0 || modStart >= len(fontName) {
			return false
		}
		idx := strings.Index(fontName[modStart:], modifier)
		if idx < 0 {
			return false
		}
		match := modStart + idx
		if start < 0 || match < start {
			start = match
		}
		return true
	}

	findMod("Regular")
	findMod("Roman")
	if findMod("Oblique") {
		slant = 110 // FC_SLANT_OBLIQUE
	}
	if findMod("Italic") {
		slant = 100 // FC_SLANT_ITALIC
	}
	if findMod("Bold") {
		weight = 200 // FC_WEIGHT_BOLD
	}
	if findMod("Light") {
		weight = 50 // FC_WEIGHT_LIGHT
	}
	if findMod("Medium") {
		weight = 100 // FC_WEIGHT_MEDIUM
	}
	if findMod("Condensed") {
		width = 75 // FC_WIDTH_CONDENSED
	}

	family := fontName
	if start >= 0 && modStart >= 0 {
		family = fontName[:modStart]
	}

	if fd := resolveFontDescriptorDict(evaluator, dict); fd != nil {
		if flagsObj := fd.Get(entity.Name("/Flags")); flagsObj != nil {
			if flagsNum, err := getNumberOperand(flagsObj); err == nil {
				flags := int(flagsNum)
				if flags&(1<<0) != 0 { // fontFixedWidth
					spacing = 100 // FC_MONO
				}
				if flags&(1<<18) != 0 { // fontBold
					weight = 200 // FC_WEIGHT_BOLD
				}
				if flags&(1<<6) != 0 { // fontItalic
					slant = 100 // FC_SLANT_ITALIC
				}
			}
		}

		// GlobalParams.cc:769-771: FontDescriptor /FontFamily overrides family.
		if famObj := fd.Get(entity.Name("/FontFamily")); famObj != nil {
			if famStr := extractFontDescriptorString(famObj); famStr != "" {
				family = famStr
			}
		}

		// GlobalParams.cc:774-804: FontDescriptor /FontWeight overrides weight.
		if wObj := fd.Get(entity.Name("/FontWeight")); wObj != nil {
			if wNum, err := getNumberOperand(wObj); err == nil {
				switch int(wNum) {
				case 100:
					weight = 40 // FC_WEIGHT_EXTRALIGHT
				case 200:
					weight = 50 // FC_WEIGHT_LIGHT
				case 300:
					weight = 75 // FC_WEIGHT_BOOK
				case 400:
					weight = 80 // FC_WEIGHT_NORMAL
				case 500:
					weight = 100 // FC_WEIGHT_MEDIUM
				case 600:
					weight = 180 // FC_WEIGHT_DEMIBOLD
				case 700:
					weight = 200 // FC_WEIGHT_BOLD
				case 800:
					weight = 205 // FC_WEIGHT_EXTRABOLD
				case 900:
					weight = 210 // FC_WEIGHT_BLACK
				}
			}
		}

		// GlobalParams.cc:807-837: FontDescriptor /FontStretch overrides width.
		if stObj := fd.Get(entity.Name("/FontStretch")); stObj != nil {
			if stName, ok := stObj.(entity.Name); ok {
				switch stName.Value() {
				case "UltraCondensed":
					width = 50
				case "ExtraCondensed":
					width = 63
				case "Condensed":
					width = 75
				case "SemiCondensed":
					width = 87
				case "Normal":
					width = 100
				case "SemiExpanded":
					width = 113
				case "Expanded":
					width = 125
				case "ExtraExpanded":
					width = 150
				case "UltraExpanded":
					width = 200
				}
			}
		}
	}

	family = strings.TrimSpace(family)
	if family == "" {
		return ""
	}

	lang := "xx"
	if isCID && dict != nil {
		lang = getPopplerCIDFontLang(evaluator, dict)
	}

	var b strings.Builder
	b.WriteString(escapeFcPatternValue(family))
	b.WriteString(":lang=")
	b.WriteString(lang)
	if slant != -1 {
		fmt.Fprintf(&b, ":slant=%d", slant)
	}
	if weight != -1 {
		fmt.Fprintf(&b, ":weight=%d", weight)
	}
	if width != -1 {
		fmt.Fprintf(&b, ":width=%d", width)
	}
	if spacing != -1 {
		fmt.Fprintf(&b, ":spacing=%d", spacing)
	}
	return b.String()
}

func resolveFontDescriptorDict(evaluator *Evaluator, dict *entity.Dict) *entity.Dict {
	if dict == nil {
		return nil
	}
	fdObj := dict.Get(pdfNameFontDescriptor)
	if fdObj == nil {
		return nil
	}
	if ref, ok := fdObj.(entity.Ref); ok && evaluator != nil && evaluator.xref != nil {
		resolved, err := evaluator.xref.Fetch(ref)
		if err != nil {
			return nil
		}
		fdObj = resolved
	}
	fd, _ := fdObj.(*entity.Dict)
	return fd
}

func extractFontDescriptorString(obj entity.Object) string {
	switch v := obj.(type) {
	case *entity.String:
		if v != nil {
			return strings.TrimSpace(v.Value())
		}
	case entity.Name:
		return strings.TrimSpace(v.Value())
	}
	return ""
}

func getPopplerCIDFontLang(evaluator *Evaluator, dict *entity.Dict) string {
	csiObj := dict.Get(entity.Name("/CIDSystemInfo"))
	if csiObj == nil {
		return "xx"
	}
	if ref, ok := csiObj.(entity.Ref); ok && evaluator != nil && evaluator.xref != nil {
		resolved, err := evaluator.xref.Fetch(ref)
		if err != nil {
			return "xx"
		}
		csiObj = resolved
	}
	csi, ok := csiObj.(*entity.Dict)
	if !ok || csi == nil {
		return "xx"
	}
	reg := extractFontDescriptorString(csi.Get(entity.Name("/Registry")))
	ord := extractFontDescriptorString(csi.Get(entity.Name("/Ordering")))
	if reg == "" || ord == "" {
		return "xx"
	}
	switch reg + "-" + ord {
	case "Adobe-GB1":
		return "zh-cn"
	case "Adobe-CNS1":
		return "zh-tw"
	case "Adobe-Japan1", "Adobe-Japan2":
		return "ja"
	case "Adobe-Korea1":
		return "ko"
	default:
		return "xx"
	}
}

func escapeFcPatternValue(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch == '\\' || ch == ':' || ch == '-' || ch == ',' || ch == '=' {
			b.WriteByte('\\')
		}
		b.WriteByte(ch)
	}
	return b.String()
}

func isNarrowSystemFontFallback(baseFont string) bool {
	name := stripSubsetPrefix(baseFont)
	switch strings.TrimSpace(name) {
	case "Ubuntu", "Ubuntu-Regular":
		return true
	default:
		return false
	}
}

func fontConfigMatchFile(baseFont string) (string, bool) {
	name := stripSubsetPrefix(baseFont)
	if strings.TrimSpace(name) == "" {
		return "", false
	}
	return fontConfigMatchPattern(name)
}

func fontConfigMatchPattern(pattern string) (string, bool) {
	if strings.TrimSpace(pattern) == "" {
		return "", false
	}
	fcMatchCacheMu.Lock()
	if cached, ok := fcMatchCache[pattern]; ok {
		touchStringLRUOrderLocked(fcMatchCacheOrder, pattern)
		fcMatchCacheMu.Unlock()
		return cached, cached != ""
	}
	if flight, ok := fcMatchCacheInflight[pattern]; ok {
		fcMatchCacheMu.Unlock()
		<-flight.done
		return flight.path, flight.path != ""
	}
	flight := &fcMatchFlight{done: make(chan struct{})}
	fcMatchCacheInflight[pattern] = flight
	fcMatchCacheMu.Unlock()

	out, err := exec.Command("fc-match", "-f", "%{file}", pattern).Output()
	path := ""
	if err == nil {
		path = strings.TrimSpace(string(out))
	}

	fcMatchCacheMu.Lock()
	delete(fcMatchCacheInflight, pattern)
	if existing, ok := fcMatchCache[pattern]; ok {
		path = existing
	} else {
		if len(fcMatchCacheOrder) >= maxFCMatchCacheEntries {
			evict := fcMatchCacheOrder[0]
			copy(fcMatchCacheOrder, fcMatchCacheOrder[1:])
			fcMatchCacheOrder = fcMatchCacheOrder[:len(fcMatchCacheOrder)-1]
			delete(fcMatchCache, evict)
		}
		fcMatchCache[pattern] = path
		fcMatchCacheOrder = append(fcMatchCacheOrder, pattern)
	}
	flight.path = path
	close(flight.done)
	fcMatchCacheMu.Unlock()
	return path, path != ""
}

func loadCachedSystemTrueTypeFont(path string) *truetype.Font {
	sysTTFCacheMu.Lock()
	if cached, ok := sysTTFCache[path]; ok {
		touchStringLRUOrderLocked(sysTTFCacheOrder, path)
		sysTTFCacheMu.Unlock()
		return cached
	}
	if flight, ok := sysTTFCacheInflight[path]; ok {
		sysTTFCacheMu.Unlock()
		<-flight.done
		return flight.font
	}
	flight := &sysTTFFlight{done: make(chan struct{})}
	sysTTFCacheInflight[path] = flight
	sysTTFCacheMu.Unlock()

	font, err := truetype.NewFont(path)
	if err != nil {
		font = nil
	}

	sysTTFCacheMu.Lock()
	delete(sysTTFCacheInflight, path)
	if existing, ok := sysTTFCache[path]; ok {
		font = existing
	} else {
		if len(sysTTFCacheOrder) >= maxSysTTFCacheEntries {
			evict := sysTTFCacheOrder[0]
			copy(sysTTFCacheOrder, sysTTFCacheOrder[1:])
			sysTTFCacheOrder = sysTTFCacheOrder[:len(sysTTFCacheOrder)-1]
			delete(sysTTFCache, evict)
		}
		sysTTFCache[path] = font
		sysTTFCacheOrder = append(sysTTFCacheOrder, path)
	}
	flight.font = font
	close(flight.done)
	sysTTFCacheMu.Unlock()
	return font
}

func touchStringLRUOrderLocked(order []string, key string) {
	n := len(order)
	if n > 0 && order[n-1] == key {
		return
	}
	for i := n - 2; i >= 0; i-- {
		if order[i] == key {
			copy(order[i:], order[i+1:])
			order[n-1] = key
			return
		}
	}
}
