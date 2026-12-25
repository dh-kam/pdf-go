// Package truetype provides TrueType/OpenType font parsing and rendering.
package truetype

import (
	"encoding/binary"
	"fmt"
	"io"

	"github.com/dh-kam/pdf-go/internal/domain/errors"
)

// TableEntry represents a table entry in the font file.
type TableEntry struct {
	Tag    string
	Check  uint32
	Offset uint32
	Length uint32
}

// FontFile represents a TrueType/OpenType font file.
type FontFile struct {
	Head        *HeadTable
	Hhea        *HheaTable
	Maxp        *MaxpTable
	Loca        *LocaTable
	Glyf        *GlyfTable
	Cmap        *CmapTable
	Hmtx        *HmtxTable
	Name        *NameTable
	Post        *PostTable
	OS2         *OS2Table
	Tables      []TableEntry
	SFNTVersion uint32
}

// HeadTable represents the head table (font header).
type HeadTable struct {
	FontRevision       uint32
	ChecksumAdjustment uint32
	MagicNumber        uint32
	Flags              uint16
	UnitsPerEm         uint16
	Created            [2]uint32
	Modified           [2]uint32
	MacStyle           uint16
	MinX               int16
	MinY               int16
	MaxX               int16
	MaxY               int16
	IndexToLocFormat   uint16
	GlyphDataFormat    uint16
}

// HheaTable represents the horizontal header table.
type HheaTable struct {
	TableVersionNumber  uint32
	Ascender            int16
	Descender           int16
	LineGap             int16
	AdvanceWidthMax     uint16
	MinLeftSideBearing  int16
	MinRightSideBearing int16
	XMaxExtent          int16
	CaretSlopeRise      int16
	CaretSlopeRun       int16
	CaretOffset         int16
	Reserved0           int16
	Reserved1           int16
	Reserved2           int16
	Reserved3           int16
	MetricDataFormat    int16
	NumberOfHMetrics    uint16
}

// MaxpTable represents the maximum profile table.
type MaxpTable struct {
	Version               uint32
	NumGlyphs             uint16
	MaxPoints             uint16
	MaxContours           uint16
	MaxCompositePoints    uint16
	MaxCompositeContours  uint16
	MaxZones              uint16
	MaxTwilightPoints     uint16
	MaxStorage            uint16
	MaxFunctionDefs       uint16
	MaxInstructionDefs    uint16
	MaxStackElements      uint16
	MaxSizeOfInstructions uint16
	MaxComponentElements  uint16
	MaxComponentDepth     uint16
}

// LocaTable represents the index to location table.
type LocaTable struct {
	Offsets []uint32
}

// Glyph represents a single glyph.
type Glyph struct {
	Instructions     []byte
	NumberOfContours int16
	XMin             int16
	YMin             int16
	XMax             int16
	YMax             int16
}

// GlyfTable represents the glyph data table.
type GlyfTable struct {
	Glyphs []Glyph
}

// CmapEncoding represents a character encoding in the cmap table.
type CmapEncoding struct {
	Mapping    map[uint16]uint16
	PlatformID uint16
	EncodingID uint16
}

// CmapTable represents the character to glyph mapping table.
type CmapTable struct {
	Encodings []CmapEncoding
}

// HorizontalMetric represents a horizontal metric.
type HorizontalMetric struct {
	AdvanceWidth    uint16
	LeftSideBearing int16
}

// HmtxTable represents the horizontal metrics table.
type HmtxTable struct {
	Metrics          []HorizontalMetric
	LeftSideBearings []int16
}

// NameTable represents the naming table.
type NameTable struct {
	Names map[uint16]string
}

// PostTable represents the PostScript table.
type PostTable struct {
	GlyphNames         []string
	FormatType         uint32
	ItalicAngle        uint32
	IsFixedPitch       uint32
	MinMemType42       uint32
	MaxMemType42       uint32
	UnderlinePosition  int16
	UnderlineThickness int16
}

// OS2Table represents the OS/2 and Windows metrics table.
type OS2Table struct {
	UnicodeRange1       [4]uint32
	UnicodeRange4       [4]uint32
	UnicodeRange3       [4]uint32
	UnicodeRange2       [4]uint32
	WinLineGap          uint32
	Selection           [2]uint16
	XAvgCharWidth       int16
	SubscriptYSize      int16
	YSubscriptYOffset   int16
	YSuperscriptXSize   int16
	YSuperscriptYSize   int16
	TypoDescender       int16
	YSuperscriptYOffset int16
	YStrikeoutSize      int16
	YStrikeoutPosition  int16
	FamilyClass         int16
	StrikeoutPosition   int16
	FsType              uint16
	WidthClass          uint16
	WeightClass         uint16
	FirstCharIndex      uint16
	StrikeoutSize       int16
	YSubscriptXSize     int16
	YSubscriptYSize     int16
	YSubscriptXOffset   int16
	TypoAscender        int16
	YSuperscriptXOffset int16
	LastCharIndex       uint16
	WinAscent           uint16
	WinDescent          uint16
	Version             uint16
	USWeight            uint16
	USWidthClass        uint16
	SubscriptXSize      int16
	TypoLineGap         int16
	SubscriptXOffset    int16
	SubscriptYOffset    int16
	SuperscriptXSize    int16
	SuperscriptYSize    int16
	SuperscriptXOffset  int16
	SuperscriptYOffset  int16
	Panose              [10]uint8
	VendorID            [4]uint8
}

// ParseFontFile parses a TrueType/OpenType font file.
func ParseFontFile(r io.ReadSeeker) (*FontFile, error) {
	font := &FontFile{}

	// Read SFNT version
	var sfntVersion uint32
	if err := binary.Read(r, binary.BigEndian, &sfntVersion); err != nil {
		return nil, errors.Invalid("truetype_header", err)
	}
	font.SFNTVersion = sfntVersion

	// Validate SFNT version
	// 0x00010000 = TrueType, 0x74727565 = "true" (1.0), 0x4F54544F = "OTTO" (OpenType with CFF),
	// 0x74746363 = "ttcf" (TrueType Collection)
	if sfntVersion != 0x00010000 && sfntVersion != 0x74727565 &&
		sfntVersion != 0x4F54544F &&
		sfntVersion != 0x74746363 {
		return nil, errors.Invalid("truetype_version", fmt.Errorf("unsupported SFNT version: 0x%X", sfntVersion))
	}

	// Read number of tables
	var numTables uint16
	if err := binary.Read(r, binary.BigEndian, &numTables); err != nil {
		return nil, errors.Invalid("truetype_header", err)
	}

	// Read search range, entry selector, range shift
	var searchRange uint16
	var entrySelector uint16
	var rangeShift uint16
	if err := binary.Read(r, binary.BigEndian, &searchRange); err != nil {
		return nil, errors.Invalid("truetype_header", err)
	}
	if err := binary.Read(r, binary.BigEndian, &entrySelector); err != nil {
		return nil, errors.Invalid("truetype_header", err)
	}
	if err := binary.Read(r, binary.BigEndian, &rangeShift); err != nil {
		return nil, errors.Invalid("truetype_header", err)
	}
	// Read table directory
	font.Tables = make([]TableEntry, numTables)
	for i := uint16(0); i < numTables; i++ {
		var tag [4]byte
		if _, err := io.ReadFull(r, tag[:]); err != nil {
			return nil, errors.Invalid("truetype_table", err)
		}

		entry := TableEntry{Tag: string(tag[:])}
		if err := binary.Read(r, binary.BigEndian, &entry.Check); err != nil {
			return nil, errors.Invalid("truetype_table", err)
		}
		if err := binary.Read(r, binary.BigEndian, &entry.Offset); err != nil {
			return nil, errors.Invalid("truetype_table", err)
		}
		if err := binary.Read(r, binary.BigEndian, &entry.Length); err != nil {
			return nil, errors.Invalid("truetype_table", err)
		}

		font.Tables[i] = entry
	}

	// Parse required tables
	if err := font.parseTables(r); err != nil {
		return nil, err
	}

	return font, nil
}

// parseTables parses the font tables in dependency order.
// head and maxp must be parsed before loca, and loca before glyf.
func (f *FontFile) parseTables(r io.ReadSeeker) error {
	tableMap := make(map[string]TableEntry, len(f.Tables))
	for _, table := range f.Tables {
		tableMap[table.Tag] = table
	}

	// Parse in dependency order: head, maxp, hhea first, then loca, then glyf, then rest
	parseOrder := []string{"head", "maxp", "hhea", "loca", "hmtx", "cmap", "name", "glyf"}
	parsed := make(map[string]bool)

	for _, tag := range parseOrder {
		table, ok := tableMap[tag]
		if !ok {
			continue
		}
		if err := f.parseOneTable(r, table); err != nil {
			return err
		}
		parsed[tag] = true
	}

	// Parse remaining tables not in the explicit order
	for _, table := range f.Tables {
		if parsed[table.Tag] {
			continue
		}
		if err := f.parseOneTable(r, table); err != nil {
			return err
		}
	}

	return nil
}

func (f *FontFile) parseOneTable(r io.ReadSeeker, table TableEntry) error {
	if _, err := r.Seek(int64(table.Offset), io.SeekStart); err != nil {
		return fmt.Errorf("seek to table %s: %w", table.Tag, err)
	}

	switch table.Tag {
	case "head":
		if err := f.parseHeadTable(r, table); err != nil {
			return err
		}
	case "hhea":
		if err := f.parseHheaTable(r, table); err != nil {
			return err
		}
	case "maxp":
		if err := f.parseMaxpTable(r, table); err != nil {
			return err
		}
	case "loca":
		if err := f.parseLocaTable(r, table); err != nil {
			return err
		}
	case "glyf":
		if err := f.parseGlyfTable(r, table); err != nil {
			return err
		}
	case "cmap":
		if err := f.parseCmapTable(r, table); err != nil {
			return err
		}
	case "hmtx":
		if err := f.parseHmtxTable(r, table); err != nil {
			return err
		}
	case "name":
		// Optional metadata table (Poppler FoFiTrueType::parse, FoFiTrueType.cc:1504):
		// subsetters (e.g. WeasyPrint/Cairo/fontTools) frequently emit zero-length
		// optional tables at EOF; ignore empty or malformed optional tables instead
		// of aborting the entire embedded TrueType font.
		if table.Length == 0 {
			return nil
		}
		_ = f.parseNameTable(r, table)
	case "post":
		if table.Length == 0 {
			return nil
		}
		_ = f.parsePostTable(r, table)
	case "OS/2":
		if table.Length == 0 {
			return nil
		}
		_ = f.parseOS2Table(r, table)
	}

	return nil
}

// parseHeadTable parses the head table.
func (f *FontFile) parseHeadTable(r io.Reader, entry TableEntry) error {
	table := &HeadTable{}

	// Skip version
	var version uint32
	if err := binary.Read(r, binary.BigEndian, &version); err != nil {
		return err
	}
	// Read rest of table
	if err := binary.Read(r, binary.BigEndian, &table.FontRevision); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.ChecksumAdjustment); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MagicNumber); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.Flags); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.UnitsPerEm); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.Created[0]); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.Created[1]); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.Modified[0]); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.Modified[1]); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MinX); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MinY); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MaxX); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MaxY); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MacStyle); err != nil {
		return err
	}
	// Skip lowestRecPPEM and fontDirectionHint (2 bytes each)
	var skip uint32
	if err := binary.Read(r, binary.BigEndian, &skip); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.IndexToLocFormat); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.GlyphDataFormat); err != nil {
		return err
	}
	f.Head = table
	return nil
}

// parseHheaTable parses the hhea table.
func (f *FontFile) parseHheaTable(r io.Reader, entry TableEntry) error {
	table := &HheaTable{}

	if err := binary.Read(r, binary.BigEndian, &table.TableVersionNumber); err != nil {

		return err

	}
	if err := binary.Read(r, binary.BigEndian, &table.Ascender); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.Descender); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.LineGap); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.AdvanceWidthMax); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MinLeftSideBearing); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MinRightSideBearing); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.XMaxExtent); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.CaretSlopeRise); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.CaretSlopeRun); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.CaretOffset); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.Reserved0); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.Reserved1); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.Reserved2); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.Reserved3); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MetricDataFormat); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.NumberOfHMetrics); err != nil {
		return err
	}
	f.Hhea = table
	return nil
}

// parseMaxpTable parses the maxp table.
func (f *FontFile) parseMaxpTable(r io.Reader, entry TableEntry) error {
	table := &MaxpTable{}

	if err := binary.Read(r, binary.BigEndian, &table.Version); err != nil {

		return err

	}
	if err := binary.Read(r, binary.BigEndian, &table.NumGlyphs); err != nil {
		return err
	}
	// OpenType CFF/OTTO maxp v0.5 (0x00005000) is only 6 bytes.
	if table.Version == 0x00005000 {
		f.Maxp = table
		return nil
	}
	if err := binary.Read(r, binary.BigEndian, &table.MaxPoints); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MaxContours); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MaxCompositePoints); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MaxCompositeContours); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MaxZones); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MaxTwilightPoints); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MaxStorage); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MaxFunctionDefs); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MaxInstructionDefs); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MaxStackElements); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MaxSizeOfInstructions); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MaxComponentElements); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MaxComponentDepth); err != nil {
		return err
	}
	f.Maxp = table
	return nil
}

// parseLocaTable parses the loca table.
func (f *FontFile) parseLocaTable(r io.Reader, entry TableEntry) error {
	table := &LocaTable{
		Offsets: make([]uint32, 0),
	}

	if f.Head == nil {
		return errors.Invalid("truetype_loca", nil)
	}

	// Number of glyphs is in maxp table
	if f.Maxp == nil {
		return errors.Invalid("truetype_loca", nil)
	}
	numEntries := int(f.Maxp.NumGlyphs) + 1

	// Read offsets based on IndexToLocFormat
	if f.Head.IndexToLocFormat == 0 {
		// Short offsets (16-bit)
		raw := make([]byte, numEntries*2)
		if _, err := io.ReadFull(r, raw); err != nil {
			return err
		}
		table.Offsets = make([]uint32, numEntries)
		for i := 0; i < numEntries; i++ {
			table.Offsets[i] = uint32(binary.BigEndian.Uint16(raw[i*2:i*2+2])) * 2
		}
	} else {
		// Long offsets (32-bit)
		raw := make([]byte, numEntries*4)
		if _, err := io.ReadFull(r, raw); err != nil {
			return err
		}
		table.Offsets = make([]uint32, numEntries)
		for i := 0; i < numEntries; i++ {
			table.Offsets[i] = binary.BigEndian.Uint32(raw[i*4 : i*4+4])
		}
	}

	f.Loca = table
	return nil
}

// parseGlyfTable parses the glyf table.
func (f *FontFile) parseGlyfTable(r io.ReadSeeker, entry TableEntry) error {
	if f.Maxp == nil || f.Loca == nil {
		return errors.Invalid("truetype_glyf", nil)
	}

	numGlyphs := int(f.Maxp.NumGlyphs)
	if len(f.Loca.Offsets) < numGlyphs+1 {
		return errors.Invalid("truetype_glyf", fmt.Errorf("loca table has %d offsets, need %d", len(f.Loca.Offsets), numGlyphs+1))
	}

	table := &GlyfTable{
		Glyphs: make([]Glyph, 0, numGlyphs),
	}

	// Read each glyph
	var hdr [10]byte
	for i := 0; i < numGlyphs; i++ {
		offset := f.Loca.Offsets[i]
		nextOffset := f.Loca.Offsets[i+1]

		// Empty glyph
		if nextOffset == offset {
			table.Glyphs = append(table.Glyphs, Glyph{})
			continue
		}
		if nextOffset < offset || (entry.Length > 0 && nextOffset > entry.Length) {
			return errors.Invalid("truetype_glyf", fmt.Errorf("invalid glyf range [%d..%d] for glyph %d", offset, nextOffset, i))
		}
		span := nextOffset - offset
		if span < 10 {
			table.Glyphs = append(table.Glyphs, Glyph{})
			continue
		}

		// Seek to glyph position
		if _, err := r.Seek(int64(entry.Offset)+int64(offset), io.SeekStart); err != nil {
			return err
		}

		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return err
		}
		glyph := Glyph{
			NumberOfContours: int16(binary.BigEndian.Uint16(hdr[0:2])),
			XMin:             int16(binary.BigEndian.Uint16(hdr[2:4])),
			YMin:             int16(binary.BigEndian.Uint16(hdr[4:6])),
			XMax:             int16(binary.BigEndian.Uint16(hdr[6:8])),
			YMax:             int16(binary.BigEndian.Uint16(hdr[8:10])),
		}
		// Read remaining glyph body (instructions + contours/components)
		glyphDataSize := span - 10
		if glyphDataSize > 0 {
			const maxGlyphBytes = 32 << 20
			if glyphDataSize > maxGlyphBytes {
				return errors.Invalid("truetype_glyf", fmt.Errorf("glyph %d size %d exceeds limit", i, glyphDataSize))
			}
			glyph.Instructions = make([]byte, glyphDataSize)
			if _, err := io.ReadFull(r, glyph.Instructions); err != nil {
				return err
			}
		}

		table.Glyphs = append(table.Glyphs, glyph)
	}

	f.Glyf = table
	return nil
}

// parseCmapTable parses the cmap table.
func (f *FontFile) parseCmapTable(r io.ReadSeeker, entry TableEntry) error {
	table := &CmapTable{
		Encodings: make([]CmapEncoding, 0),
	}

	// Read cmap header
	var version uint16
	var numTables uint16
	if err := binary.Read(r, binary.BigEndian, &version); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &numTables); err != nil {
		return err
	}
	// Read encoding records
	for i := uint16(0); i < numTables; i++ {
		var platformID uint16
		var encodingID uint16
		var subtableOffset uint32

		if err := binary.Read(r, binary.BigEndian, &platformID); err != nil {

			return err

		}
		if err := binary.Read(r, binary.BigEndian, &encodingID); err != nil {
			return err
		}
		if err := binary.Read(r, binary.BigEndian, &subtableOffset); err != nil {
			return err
		}
		// Parse Unicode cmaps plus Mac Roman subset cmaps used by some PDF
		// embedded 8-bit TrueType fonts. Poppler builds its Splash codeToGID
		// table from FoFiTrueType for these fonts before rendering.
		isWindowsUnicode := platformID == 3 && (encodingID == 1 || encodingID == 0)
		isUnicodePlatform := platformID == 0
		isMacRoman := platformID == 1 && encodingID == 0
		if isWindowsUnicode || isUnicodePlatform || isMacRoman {
			// Remember current position
			currentPos, err := r.Seek(0, io.SeekCurrent)
			if err != nil {
				return err
			}

			// Seek to subtable
			if _, err := r.Seek(int64(entry.Offset+subtableOffset), io.SeekStart); err != nil {
				return err
			}

			subtableStart := int64(entry.Offset + subtableOffset)

			// Read subtable
			var format uint16
			var length uint16
			var language uint16
			if err := binary.Read(r, binary.BigEndian, &format); err != nil {
				return err
			}
			if err := binary.Read(r, binary.BigEndian, &length); err != nil {
				return err
			}
			if err := binary.Read(r, binary.BigEndian, &language); err != nil {
				return err
			}
			switch format {
			case 0:
				mapping := make(map[uint16]uint16, 256)
				for code := 0; code < 256; code++ {
					var glyphID uint8
					if err := binary.Read(r, binary.BigEndian, &glyphID); err != nil {
						return err
					}
					mapping[uint16(code)] = uint16(glyphID)
				}
				table.Encodings = append(table.Encodings, CmapEncoding{
					PlatformID: platformID,
					EncodingID: encodingID,
					Mapping:    mapping,
				})

			case 4:
				// Format 4: Segment mapping to delta values
				var segCountX2 uint16
				var searchRange uint16
				var entrySelector uint16
				var rangeShift uint16
				if err := binary.Read(r, binary.BigEndian, &segCountX2); err != nil {
					return err
				}
				if err := binary.Read(r, binary.BigEndian, &searchRange); err != nil {
					return err
				}
				if err := binary.Read(r, binary.BigEndian, &entrySelector); err != nil {
					return err
				}
				if err := binary.Read(r, binary.BigEndian, &rangeShift); err != nil {
					return err
				}
				segCount := segCountX2 / 2

				// Read end codes
				endCodes := make([]uint16, segCount)
				for i := uint16(0); i < segCount; i++ {
					if err := binary.Read(r, binary.BigEndian, &endCodes[i]); err != nil {
						return err
					}
				}

				// Skip reserved pad
				var pad uint16
				if err := binary.Read(r, binary.BigEndian, &pad); err != nil {
					return err
				}
				// Read start codes
				startCodes := make([]uint16, segCount)
				for i := uint16(0); i < segCount; i++ {
					if err := binary.Read(r, binary.BigEndian, &startCodes[i]); err != nil {
						return err
					}
				}

				// Read idDeltas
				idDeltas := make([]int16, segCount)
				for i := uint16(0); i < segCount; i++ {
					if err := binary.Read(r, binary.BigEndian, &idDeltas[i]); err != nil {
						return err
					}
				}

				// Read idRangeOffsets
				idRangeOffsets := make([]uint16, segCount)
				idRangeOffsetStart, err := r.Seek(0, io.SeekCurrent)
				if err != nil {
					return err
				}
				for i := uint16(0); i < segCount; i++ {
					if err := binary.Read(r, binary.BigEndian, &idRangeOffsets[i]); err != nil {
						return err
					}
				}

				// Build glyph mapping
				mapping := make(map[uint16]uint16)
				for i := uint16(0); i < segCount; i++ {
					start := startCodes[i]
					end := endCodes[i]
					delta := idDeltas[i]
					rangeOffset := idRangeOffsets[i]
					rangeOffsetAddr := idRangeOffsetStart + int64(i)*2

					// Use uint32 to avoid uint16 wrap-around when end==0xFFFF.
					for c := uint32(start); c <= uint32(end); c++ {
						if rangeOffset == 0 {
							mapping[uint16(c)] = uint16(int16(c) + delta)
							continue
						}

						glyphAddr := rangeOffsetAddr + int64(rangeOffset) + int64(c-uint32(start))*2
						if length > 0 && (glyphAddr < subtableStart || glyphAddr+2 > subtableStart+int64(length)) {
							continue
						}
						if _, err := r.Seek(glyphAddr, io.SeekStart); err != nil {
							return err
						}
						var glyphID uint16
						if err := binary.Read(r, binary.BigEndian, &glyphID); err != nil {
							return err
						}
						if glyphID != 0 {
							glyphID = uint16(int32(glyphID) + int32(delta))
						}
						mapping[uint16(c)] = glyphID
					}
				}

				table.Encodings = append(table.Encodings, CmapEncoding{
					PlatformID: platformID,
					EncodingID: encodingID,
					Mapping:    mapping,
				})

			case 6:
				var firstCode uint16
				var entryCount uint16
				if err := binary.Read(r, binary.BigEndian, &firstCode); err != nil {
					return err
				}
				if err := binary.Read(r, binary.BigEndian, &entryCount); err != nil {
					return err
				}
				mapping := make(map[uint16]uint16, entryCount)
				for j := uint16(0); j < entryCount; j++ {
					var glyphID uint16
					if err := binary.Read(r, binary.BigEndian, &glyphID); err != nil {
						return err
					}
					mapping[firstCode+j] = glyphID
				}
				table.Encodings = append(table.Encodings, CmapEncoding{
					PlatformID: platformID,
					EncodingID: encodingID,
					Mapping:    mapping,
				})
			}

			// Restore position
			if _, err := r.Seek(currentPos, io.SeekStart); err != nil {
				return err
			}
		}
	}

	f.Cmap = table
	return nil
}

// parseHmtxTable parses the hmtx table.
// Matches FreeType (ttmtx.c:tt_face_load_hmtx) and Poppler (FoFiTrueType.cc):
// subsetted TrueType fonts (e.g. Hancom/ePapyrus/Quartz CJK subsets) commonly
// truncate trailing leftSideBearings past the last subsetted glyph while
// keeping maxp.numGlyphs at the original glyph count. Read strictly within
// entry.Length and tolerate truncated trailing entries rather than reading into
// subsequent tables or failing with EOF.
func (f *FontFile) parseHmtxTable(r io.Reader, entry TableEntry) error {
	if f.Maxp == nil || f.Hhea == nil {
		return errors.Invalid("truetype_hmtx", nil)
	}

	numGlyphs := int(f.Maxp.NumGlyphs)
	numHMetrics := int(f.Hhea.NumberOfHMetrics)

	const maxTablePayloadBytes = 64 << 20
	var limit int64 = maxTablePayloadBytes
	if entry.Length > 0 {
		if entry.Length > maxTablePayloadBytes {
			return fmt.Errorf("hmtx table payload length %d exceeds safety limit", entry.Length)
		}
		limit = int64(entry.Length)
	}
	raw, err := io.ReadAll(io.LimitReader(r, limit))
	if err != nil {
		return err
	}

	origNumHMetrics := numHMetrics
	availMetrics := len(raw) / 4
	if numHMetrics > availMetrics {
		numHMetrics = availMetrics
	}
	table := &HmtxTable{
		Metrics:          make([]HorizontalMetric, numHMetrics),
		LeftSideBearings: make([]int16, 0),
	}

	// Read long hor metrics
	for i := 0; i < numHMetrics; i++ {
		off := i * 4
		table.Metrics[i] = HorizontalMetric{
			AdvanceWidth:    binary.BigEndian.Uint16(raw[off : off+2]),
			LeftSideBearing: int16(binary.BigEndian.Uint16(raw[off+2 : off+4])),
		}
	}

	// Read left side bearings for remaining glyphs present within table bounds.
	// Only interpret trailing bytes as leftSideBearings if all declared
	// longHorMetrics were present; otherwise any leftover bytes belong to a
	// truncated longHorMetric record.
	if numHMetrics == origNumHMetrics && numGlyphs > numHMetrics {
		rem := raw[numHMetrics*4:]
		lsbCount := numGlyphs - numHMetrics
		if availLSB := len(rem) / 2; lsbCount > availLSB {
			lsbCount = availLSB
		}
		if lsbCount > 0 {
			table.LeftSideBearings = make([]int16, lsbCount)
			for i := 0; i < lsbCount; i++ {
				off := i * 2
				table.LeftSideBearings[i] = int16(binary.BigEndian.Uint16(rem[off : off+2]))
			}
		}
	}

	f.Hmtx = table
	return nil
}

// parseNameTable parses the name table.
func (f *FontFile) parseNameTable(r io.ReadSeeker, entry TableEntry) error {
	table := &NameTable{
		Names: make(map[uint16]string),
	}

	// Read header
	var format uint16
	var count uint16
	var stringOffset uint16
	if err := binary.Read(r, binary.BigEndian, &format); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &count); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &stringOffset); err != nil {
		return err
	}
	if format != 0 {
		// Only format 0 is supported
		return nil
	}

	// Read name records
	for i := uint16(0); i < count; i++ {
		var platformID uint16
		var encodingID uint16
		var languageID uint16
		var nameID uint16
		var length uint16
		var offset uint16

		if err := binary.Read(r, binary.BigEndian, &platformID); err != nil {

			return err

		}
		if err := binary.Read(r, binary.BigEndian, &encodingID); err != nil {
			return err
		}
		if err := binary.Read(r, binary.BigEndian, &languageID); err != nil {
			return err
		}
		if err := binary.Read(r, binary.BigEndian, &nameID); err != nil {
			return err
		}
		if err := binary.Read(r, binary.BigEndian, &length); err != nil {
			return err
		}
		if err := binary.Read(r, binary.BigEndian, &offset); err != nil {
			return err
		}
		// Only read names for platform 1 (Mac) or 3 (Windows)
		if platformID == 1 || platformID == 3 {
			// Remember current position
			currentPos, err := r.Seek(0, io.SeekCurrent)
			if err != nil {
				return err
			}

			// Seek to string
			if _, err := r.Seek(int64(entry.Offset)+int64(stringOffset)+int64(offset), io.SeekStart); err != nil {
				return err
			}

			// Read string
			nameBytes := make([]byte, length)
			if _, err := io.ReadFull(r, nameBytes); err != nil {
				return err
			}
			table.Names[nameID] = string(nameBytes)

			// Restore position
			if _, err := r.Seek(currentPos, io.SeekStart); err != nil {
				return err
			}
		}
	}

	f.Name = table
	return nil
}

// parsePostTable parses the post table.
func (f *FontFile) parsePostTable(r io.ReadSeeker, entry TableEntry) error {
	table := &PostTable{
		GlyphNames: make([]string, 0),
	}

	// Read format
	var format uint32
	if err := binary.Read(r, binary.BigEndian, &format); err != nil {
		return err
	}
	table.FormatType = format

	// Read common fields
	if err := binary.Read(r, binary.BigEndian, &table.ItalicAngle); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.UnderlinePosition); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.UnderlineThickness); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.IsFixedPitch); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MinMemType42); err != nil {
		return err
	}
	if err := binary.Read(r, binary.BigEndian, &table.MaxMemType42); err != nil {
		return err
	}
	if format == 0x00020000 {
		// Format 2: glyph names are not consumed yet; validate count header only.
		var numGlyphs uint16
		if err := binary.Read(r, binary.BigEndian, &numGlyphs); err != nil {
			return err
		}
	}

	f.Post = table
	return nil
}

// parseOS2Table parses the OS/2 table.
func (f *FontFile) parseOS2Table(r io.Reader, entry TableEntry) error {
	table := &OS2Table{}

	data, err := readTablePayload(r, entry.Length)
	if err != nil {
		return err
	}
	if len(data) < 10 {
		return io.ErrUnexpectedEOF
	}

	u16 := func(off int) (uint16, bool) {
		if off+2 > len(data) {
			return 0, false
		}
		return binary.BigEndian.Uint16(data[off : off+2]), true
	}
	i16 := func(off int) (int16, bool) {
		v, ok := u16(off)
		return int16(v), ok
	}
	u32 := func(off int) (uint32, bool) {
		if off+4 > len(data) {
			return 0, false
		}
		return binary.BigEndian.Uint32(data[off : off+4]), true
	}

	table.Version = binary.BigEndian.Uint16(data[0:2])
	table.XAvgCharWidth = int16(binary.BigEndian.Uint16(data[2:4]))
	table.WeightClass = binary.BigEndian.Uint16(data[4:6])
	table.WidthClass = binary.BigEndian.Uint16(data[6:8])
	table.FsType = binary.BigEndian.Uint16(data[8:10])

	if v, ok := i16(10); ok {
		table.YSubscriptXSize = v
	}
	if v, ok := i16(12); ok {
		table.YSubscriptYSize = v
	}
	if v, ok := i16(14); ok {
		table.YSubscriptXOffset = v
	}
	if v, ok := i16(16); ok {
		table.YSubscriptYOffset = v
	}
	if v, ok := i16(18); ok {
		table.YSuperscriptXSize = v
	}
	if v, ok := i16(20); ok {
		table.YSuperscriptYSize = v
	}
	if v, ok := i16(22); ok {
		table.YSuperscriptXOffset = v
	}
	if v, ok := i16(24); ok {
		table.YSuperscriptYOffset = v
	}
	if v, ok := i16(26); ok {
		table.YStrikeoutSize = v
	}
	if v, ok := i16(28); ok {
		table.YStrikeoutPosition = v
	}
	if v, ok := i16(30); ok {
		table.FamilyClass = v
	}
	if len(data) >= 42 {
		copy(table.Panose[:], data[32:42])
	}
	if v, ok := u32(42); ok {
		table.UnicodeRange1[0] = v
	}
	if v, ok := u32(46); ok {
		table.UnicodeRange2[0] = v
	}
	if v, ok := u32(50); ok {
		table.UnicodeRange3[0] = v
	}
	if v, ok := u32(54); ok {
		table.UnicodeRange4[0] = v
	}
	if len(data) >= 62 {
		copy(table.VendorID[:], data[58:62])
	}
	if v, ok := u16(62); ok {
		table.Selection[0] = v
	}
	if v, ok := u16(64); ok {
		table.FirstCharIndex = v
	}
	if v, ok := u16(66); ok {
		table.LastCharIndex = v
	}
	if v, ok := i16(68); ok {
		table.TypoAscender = v
	}
	if v, ok := i16(70); ok {
		table.TypoDescender = v
	}
	if v, ok := i16(72); ok {
		table.TypoLineGap = v
	}
	if v, ok := u16(74); ok {
		table.WinAscent = v
	}
	if v, ok := u16(76); ok {
		table.WinDescent = v
	}
	if v, ok := i16(86); ok {
		table.SubscriptXSize = v
	}
	if v, ok := i16(88); ok {
		table.SubscriptYSize = v
	}
	if v, ok := i16(90); ok {
		table.SubscriptXOffset = v
	}
	if v, ok := i16(92); ok {
		table.SubscriptYOffset = v
	}
	if v, ok := u16(94); ok {
		table.USWidthClass = v
	}

	f.OS2 = table
	return nil
}

func readTablePayload(r io.Reader, length uint32) ([]byte, error) {
	const maxTablePayloadBytes = 64 << 20
	if length == 0 {
		data, err := io.ReadAll(io.LimitReader(r, maxTablePayloadBytes+1))
		if err != nil {
			return nil, err
		}
		if len(data) > maxTablePayloadBytes {
			return nil, fmt.Errorf("table payload exceeds safety limit (%d bytes)", maxTablePayloadBytes)
		}
		return data, nil
	}
	if length > maxTablePayloadBytes {
		return nil, fmt.Errorf("table payload length %d exceeds safety limit", length)
	}
	buf := make([]byte, length)
	_, err := io.ReadFull(r, buf)
	if err != nil {
		return nil, err
	}
	return buf, nil
}

// GetGlyphData returns the glyph data for a given glyph ID.
func (f *FontFile) GetGlyphData(glyphID uint16) (*Glyph, error) {
	if f.Glyf == nil || int(glyphID) >= len(f.Glyf.Glyphs) {
		return nil, errors.NotFoundf("glyph", "glyph ID %d not found", glyphID)
	}
	return &f.Glyf.Glyphs[glyphID], nil
}

// CharCodeToGlyph maps a character code to a glyph ID.
func (f *FontFile) CharCodeToGlyph(charCode uint16) (uint16, bool) {
	if f.Cmap == nil {
		return 0, false
	}

	// Try each encoding
	for _, encoding := range f.Cmap.Encodings {
		if glyphID, ok := encoding.Mapping[charCode]; ok {
			return glyphID, true
		}
	}

	return 0, false
}

// HasUnicodeCmap reports whether the font contains a Unicode cmap subtable
// (platform 3 encoding 1 or platform 0, matching Poppler GfxFont.cc:1572).
func (f *FontFile) HasUnicodeCmap() bool {
	if f == nil || f.Cmap == nil {
		return false
	}
	for _, encoding := range f.Cmap.Encodings {
		if (encoding.PlatformID == 3 && encoding.EncodingID == 1) || encoding.PlatformID == 0 {
			return true
		}
	}
	return false
}

// UnicodeToGlyph maps a Unicode code point through a Unicode cmap subtable
// (platform 3 encoding 1 or platform 0).
func (f *FontFile) UnicodeToGlyph(u rune) (uint16, bool) {
	if f == nil || f.Cmap == nil || u < 0 || u > 0xFFFF {
		return 0, false
	}
	code := uint16(u)
	for _, encoding := range f.Cmap.Encodings {
		if (encoding.PlatformID == 3 && encoding.EncodingID == 1) || encoding.PlatformID == 0 {
			if glyphID, ok := encoding.Mapping[code]; ok && glyphID != 0 {
				return glyphID, true
			}
		}
	}
	return 0, false
}

// MacRomanToGlyph maps a MacRoman character code through a MacRoman (1,0) cmap subtable.
func (f *FontFile) MacRomanToGlyph(code uint16) (uint16, bool) {
	if f == nil || f.Cmap == nil {
		return 0, false
	}
	for _, encoding := range f.Cmap.Encodings {
		if encoding.PlatformID == 1 && encoding.EncodingID == 0 {
			if glyphID, ok := encoding.Mapping[code]; ok && glyphID != 0 {
				return glyphID, true
			}
		}
	}
	return 0, false
}

// GetGlyphWidth returns the advance width for a glyph.
func (f *FontFile) GetGlyphWidth(glyphID uint16) (uint16, error) {
	if f.Hmtx == nil {
		return 0, errors.Invalid("truetype_metrics", nil)
	}

	if int(glyphID) < len(f.Hmtx.Metrics) {
		return f.Hmtx.Metrics[glyphID].AdvanceWidth, nil
	}

	// Use last metric for remaining glyphs
	if len(f.Hmtx.Metrics) == 0 {
		return 0, errors.Invalid("truetype_metrics", nil)
	}
	return f.Hmtx.Metrics[len(f.Hmtx.Metrics)-1].AdvanceWidth, nil
}

// UnitsPerEm returns the units per em value.
func (f *FontFile) UnitsPerEm() uint16 {
	if f.Head == nil {
		return 1000 // Default value
	}
	return f.Head.UnitsPerEm
}

// GetGlyphBoundingBox returns the bounding box for a glyph.
func (f *FontFile) GetGlyphBoundingBox(glyphID uint16) (xMin, yMin, xMax, yMax int16, err error) {
	glyph, err := f.GetGlyphData(glyphID)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	return glyph.XMin, glyph.YMin, glyph.XMax, glyph.YMax, nil
}

// GetFontName returns the font name.
func (f *FontFile) GetFontName() string {
	if f.Name == nil {
		return ""
	}
	// Name ID 1 is the Font Family name
	if name, ok := f.Name.Names[1]; ok {
		return name
	}
	return ""
}
