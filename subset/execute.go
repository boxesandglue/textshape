package subset

import (
	"encoding/binary"
	"fmt"
	"sort"

	"github.com/boxesandglue/textshape/ot"
)

// cmapMapping is used for cmap construction
type cmapMapping struct {
	cp  rune
	gid ot.GlyphID
}

// Execute performs the subsetting operation and returns the new font data.
func (p *Plan) Execute() ([]byte, error) {
	builder := NewFontBuilder()

	// glyf/loca before head: head gets the format of the new loca
	// table (HarfBuzz writes head from the glyf subsetter).
	hasGlyf := p.source.HasTable(ot.TagGlyf)
	useShortLoca := false
	if hasGlyf {
		var err error
		if useShortLoca, err = p.subsetGlyf(builder); err != nil {
			return nil, err
		}
	}
	if err := p.subsetHead(builder, hasGlyf, useShortLoca); err != nil {
		return nil, err
	}
	if err := p.subsetMaxp(builder); err != nil {
		return nil, err
	}
	if err := p.subsetHmtx(builder); err != nil {
		return nil, err
	}
	if err := p.subsetVmtx(builder); err != nil {
		return nil, err
	}

	// Subset CFF if present (OpenType/CFF). A CFF table that cannot be
	// parsed or subset fails the whole subset, like in HarfBuzz: without
	// it the font has no outlines, and text set with it is invisible.
	// HarfBuzz equivalent: hb_subset_plan_execute_or_fail in
	// hb-subset.cc:442 (a failing _subset_table returns nullptr)
	if p.source.HasTable(ot.TagCFF) {
		if p.cff == nil {
			return nil, fmt.Errorf("subset: CFF table: %w", p.cffErr)
		}
		cffData, err := p.subsetCFF()
		if err != nil {
			return nil, fmt.Errorf("subset: CFF table: %w", err)
		}
		builder.AddTable(ot.TagCFF, cffData)
	}

	// CFF2 is subset like CFF, its blends and ItemVariationStore stay; a
	// full instance gets flattened CharStrings without variations, with
	// FlagDowngradeCFF2 as a CFF table.
	// HarfBuzz equivalent: OT::cff2::accelerator_subset_t::subset in
	// hb-subset-cff2.cc:1928-1968
	if p.source.HasTable(ot.TagCFF2) && !p.input.ShouldDropTable(ot.TagCFF2) {
		if p.input.ShouldPassThrough(ot.TagCFF2) {
			p.copyTable(builder, ot.TagCFF2)
		} else {
			if p.cff2 == nil {
				return nil, fmt.Errorf("subset: CFF2 table: %w", p.cff2Err)
			}
			cff2Data, err := p.subsetCFF2()
			if err != nil {
				return nil, fmt.Errorf("subset: CFF2 table: %w", err)
			}
			if p.downgradeCFF2() {
				builder.AddTable(ot.TagCFF, cff2Data)
			} else {
				builder.AddTable(ot.TagCFF2, cff2Data)
			}
		}
	}

	// Subset cmap
	if err := p.subsetCmap(builder); err != nil {
		return nil, err
	}

	// Subset GSUB/GPOS/GDEF unless FlagDropLayoutTables is set
	// (For PDF embedding, these tables are not needed since shaping is already done)
	if p.input.Flags&FlagDropLayoutTables == 0 {
		// Subset GSUB (with glyph ID remapping)
		if p.gsub != nil {
			if gsubData, err := p.subsetGSUB(); err == nil && gsubData != nil {
				builder.AddTable(ot.TagGSUB, gsubData)
			}
		}

		// Subset GDEF before GPOS: the GPOS value records depend on
		// whether GDEF keeps its variation store.
		if p.gdef != nil {
			if gdefData, err := p.subsetGDEF(); err == nil && gdefData != nil {
				builder.AddTable(ot.TagGDEF, gdefData)
			}
		}

		// Subset GPOS (with glyph ID remapping)
		if p.gpos != nil {
			if gposData, err := p.subsetGPOS(); err == nil && gposData != nil {
				builder.AddTable(ot.TagGPOS, gposData)
			}
		}
	}

	// Copy or subset optional tables
	p.handleOptionalTables(builder)

	// A table in the drop set is never written, whatever wrote it above.
	// HarfBuzz equivalent: hb-subset.cc:194-197 (_should_drop_table)
	for tag := range builder.tables {
		if p.input.ShouldDropTable(tag) {
			delete(builder.tables, tag)
		}
	}

	return builder.Build()
}

// subsetCmap subsets the cmap table.
func (p *Plan) subsetCmap(builder *FontBuilder) error {
	if p.cmap == nil || len(p.unicodeMap) == 0 {
		return nil
	}

	// Build a simple format 4 cmap for BMP characters
	// and format 12 for characters outside BMP

	// Collect mappings
	var mappings []cmapMapping
	for cp, gid := range p.unicodeMap {
		mappings = append(mappings, cmapMapping{cp, gid})
	}
	sort.Slice(mappings, func(i, j int) bool { return mappings[i].cp < mappings[j].cp })

	// Check if we need format 12 (characters > 0xFFFF)
	needsFormat12 := false
	for _, m := range mappings {
		if m.cp > 0xFFFF {
			needsFormat12 = true
			break
		}
	}

	var cmapData []byte

	if needsFormat12 {
		// Build format 12 cmap
		cmapData = p.buildCmapFormat12(mappings)
	} else {
		// Build format 4 cmap (simpler, sufficient for BMP)
		cmapData = p.buildCmapFormat4(mappings)
	}

	builder.AddTable(ot.TagCmap, cmapData)
	return nil
}

// buildCmapFormat4 builds a format 4 cmap subtable for BMP characters.
func (p *Plan) buildCmapFormat4(mappings []cmapMapping) []byte {
	// Group consecutive mappings with same delta
	type segment struct {
		startCode uint16
		endCode   uint16
		delta     int16
		idOffset  uint16
	}

	var segments []segment
	var glyphIDs []uint16

	i := 0
	for i < len(mappings) {
		start := mappings[i]
		if start.cp > 0xFFFF {
			i++
			continue
		}

		// Try to build a segment with constant delta
		delta := int(start.gid) - int(start.cp)
		end := start

		j := i + 1
		for j < len(mappings) {
			next := mappings[j]
			if next.cp > 0xFFFF {
				break
			}
			if int(next.gid)-int(next.cp) != delta || int(next.cp) != int(end.cp)+1 {
				break
			}
			end = next
			j++
		}

		segments = append(segments, segment{
			startCode: uint16(start.cp),
			endCode:   uint16(end.cp),
			delta:     int16(delta),
			idOffset:  0,
		})

		i = j
	}

	// Add terminating segment
	segments = append(segments, segment{
		startCode: 0xFFFF,
		endCode:   0xFFFF,
		delta:     1,
		idOffset:  0,
	})

	segCount := len(segments)
	segCountX2 := segCount * 2

	// Calculate search params
	searchRange := 2
	entrySelector := 0
	for searchRange*2 <= segCountX2 {
		searchRange *= 2
		entrySelector++
	}
	rangeShift := segCountX2 - searchRange

	// Build format 4 subtable
	headerLen := 16 + segCount*8 + len(glyphIDs)*2
	subtableLen := headerLen

	subtable := make([]byte, subtableLen)
	binary.BigEndian.PutUint16(subtable[0:], 4)                      // format
	binary.BigEndian.PutUint16(subtable[2:], uint16(subtableLen))    // length
	binary.BigEndian.PutUint16(subtable[4:], 0)                      // language
	binary.BigEndian.PutUint16(subtable[6:], uint16(segCountX2))     // segCountX2
	binary.BigEndian.PutUint16(subtable[8:], uint16(searchRange))    // searchRange
	binary.BigEndian.PutUint16(subtable[10:], uint16(entrySelector)) // entrySelector
	binary.BigEndian.PutUint16(subtable[12:], uint16(rangeShift))    // rangeShift

	// endCode array
	off := 14
	for _, seg := range segments {
		binary.BigEndian.PutUint16(subtable[off:], seg.endCode)
		off += 2
	}

	// reservedPad
	binary.BigEndian.PutUint16(subtable[off:], 0)
	off += 2

	// startCode array
	for _, seg := range segments {
		binary.BigEndian.PutUint16(subtable[off:], seg.startCode)
		off += 2
	}

	// idDelta array
	for _, seg := range segments {
		binary.BigEndian.PutUint16(subtable[off:], uint16(seg.delta))
		off += 2
	}

	// idRangeOffset array
	for _, seg := range segments {
		binary.BigEndian.PutUint16(subtable[off:], seg.idOffset)
		off += 2
	}

	// Build cmap header
	cmapLen := 4 + 8 + len(subtable) // header + 1 encoding record + subtable
	cmap := make([]byte, cmapLen)

	binary.BigEndian.PutUint16(cmap[0:], 0) // version
	binary.BigEndian.PutUint16(cmap[2:], 1) // numTables

	// Encoding record (platform 3, encoding 1 = Windows Unicode BMP)
	binary.BigEndian.PutUint16(cmap[4:], 3)  // platformID
	binary.BigEndian.PutUint16(cmap[6:], 1)  // encodingID
	binary.BigEndian.PutUint32(cmap[8:], 12) // offset to subtable

	// Copy subtable
	copy(cmap[12:], subtable)

	return cmap
}

// buildCmapFormat12 builds a format 12 cmap subtable.
func (p *Plan) buildCmapFormat12(mappings []cmapMapping) []byte {
	// Group consecutive mappings
	type group struct {
		startChar  uint32
		endChar    uint32
		startGlyph uint32
	}

	var groups []group

	i := 0
	for i < len(mappings) {
		start := mappings[i]
		startGlyph := uint32(start.gid)
		endChar := start.cp

		j := i + 1
		for j < len(mappings) {
			next := mappings[j]
			if int(next.cp) != int(endChar)+1 || uint32(next.gid) != startGlyph+uint32(j-i) {
				break
			}
			endChar = next.cp
			j++
		}

		groups = append(groups, group{
			startChar:  uint32(start.cp),
			endChar:    uint32(endChar),
			startGlyph: startGlyph,
		})

		i = j
	}

	// Build format 12 subtable
	subtableLen := 16 + len(groups)*12

	subtable := make([]byte, subtableLen)
	binary.BigEndian.PutUint16(subtable[0:], 12)                   // format
	binary.BigEndian.PutUint16(subtable[2:], 0)                    // reserved
	binary.BigEndian.PutUint32(subtable[4:], uint32(subtableLen))  // length
	binary.BigEndian.PutUint32(subtable[8:], 0)                    // language
	binary.BigEndian.PutUint32(subtable[12:], uint32(len(groups))) // numGroups

	off := 16
	for _, g := range groups {
		binary.BigEndian.PutUint32(subtable[off:], g.startChar)
		binary.BigEndian.PutUint32(subtable[off+4:], g.endChar)
		binary.BigEndian.PutUint32(subtable[off+8:], g.startGlyph)
		off += 12
	}

	// Build cmap header
	cmapLen := 4 + 8 + len(subtable)
	cmap := make([]byte, cmapLen)

	binary.BigEndian.PutUint16(cmap[0:], 0) // version
	binary.BigEndian.PutUint16(cmap[2:], 1) // numTables

	// Encoding record (platform 3, encoding 10 = Windows Unicode full)
	binary.BigEndian.PutUint16(cmap[4:], 3)  // platformID
	binary.BigEndian.PutUint16(cmap[6:], 10) // encodingID
	binary.BigEndian.PutUint32(cmap[8:], 12) // offset to subtable

	copy(cmap[12:], subtable)

	return cmap
}

// handleOptionalTables copies or drops optional tables.
func (p *Plan) handleOptionalTables(builder *FontBuilder) {
	// Hinting tables - required by PDF spec for TrueType fonts.
	// Copy by default unless FlagNoHinting is set.
	if p.input.Flags&FlagNoHinting == 0 {
		// HarfBuzz equivalent: hb-subset.cc:204-209 (_should_drop_table,
		// hint tables). hdmx is not ported (HarfBuzz subsets it).
		hintingTables := []ot.Tag{
			ot.TagCvt,
			ot.TagFpgm,
			ot.TagPrep,
			tagVDMX,
		}
		for _, tag := range hintingTables {
			p.copyTable(builder, tag)
		}
	}

	p.subsetOS2(builder)

	// Variation tables. Without instancing (no axis in
	// user_axes_location), fvar, avar, MVAR, cvar and STAT are copied
	// unchanged; cvar is a hint table and goes with FlagNoHinting. With
	// instancing, textshape pins every axis (all_axes_pinned), so fvar,
	// avar, MVAR and cvar are dropped; STAT is subset by HarfBuzz then,
	// which is not ported yet (textshape#8), so it is dropped as well.
	// HarfBuzz equivalent: hb-subset.cc:194-235 (_should_drop_table),
	// hb-subset-table-var.cc (fvar, avar, cvar, MVAR),
	// hb-subset.cc:291-293 (STAT)
	if !p.input.HasPinnedAxes() {
		for _, tag := range []ot.Tag{ot.TagFvar, ot.TagAvar, ot.TagMvar, ot.TagSTAT} {
			p.copyTable(builder, tag)
		}
		if p.input.Flags&FlagNoHinting == 0 {
			p.copyTable(builder, ot.TagCvar)
		}
	}
	// gvar is subset to the retained glyphs; dropped when instancing
	// (all_axes_pinned).
	// HarfBuzz equivalent: hb-subset-table-var.cc (gvar),
	// hb-ot-var-gvar-table.hh:428-436 (gvar_GVAR::subset)
	if !p.IsInstanced() && !p.input.ShouldDropTable(ot.TagGvar) && p.source.HasTable(ot.TagGvar) {
		if p.input.ShouldPassThrough(ot.TagGvar) {
			p.copyTable(builder, ot.TagGvar)
		} else if src, err := p.source.TableData(ot.TagGvar); err == nil {
			if out := p.subsetGvar(src); out != nil {
				builder.AddTable(ot.TagGvar, out)
			}
		}
	}
	// HVAR and VVAR are subset to the retained glyphs; dropped when
	// instancing (all_axes_pinned).
	// HarfBuzz equivalent: hb-subset-table-var.cc (HVAR, VVAR)
	if !p.IsInstanced() {
		for _, t := range []struct {
			tag      ot.Tag
			vertical bool
		}{{ot.TagHvar, false}, {ot.TagVvar, true}} {
			if p.input.ShouldDropTable(t.tag) || !p.source.HasTable(t.tag) {
				continue
			}
			if p.input.ShouldPassThrough(t.tag) {
				p.copyTable(builder, t.tag)
			} else if src, err := p.source.TableData(t.tag); err == nil {
				if out := p.subsetHVARVVAR(src, t.vertical); out != nil {
					builder.AddTable(t.tag, out)
				}
			}
		}
	}

	// gasp is copied unchanged, also without hinting; name and post are
	// subset. PassThroughTable copies any of them unchanged.
	// HarfBuzz equivalent: hb-subset-input.cc:68-73 (default_no_subset_tables),
	// hb-subset.cc:265-269 (_subset_table) and hb-subset-table-other.cc:19,28
	p.copyTable(builder, ot.TagGasp)
	for _, t := range []struct {
		tag    ot.Tag
		subset func() []byte
	}{{ot.TagName, p.subsetName}, {ot.TagPost, p.subsetPost}} {
		if p.input.ShouldDropTable(t.tag) || !p.source.HasTable(t.tag) {
			continue
		}
		if p.input.ShouldPassThrough(t.tag) {
			p.copyTable(builder, t.tag)
			continue
		}
		if data := t.subset(); data != nil {
			builder.AddTable(t.tag, data)
		}
	}

	// GPOS and GDEF are now subsetted with glyph remapping in Execute()
}

// tagVDMX is the tag of the vertical device metrics table.
var tagVDMX = ot.MakeTag('V', 'D', 'M', 'X')

// copyTable copies a table unchanged unless it is dropped or absent
// (_hb_subset_table_passthrough).
func (p *Plan) copyTable(builder *FontBuilder, tag ot.Tag) {
	if p.input.ShouldDropTable(tag) || !p.source.HasTable(tag) {
		return
	}
	if data, err := p.source.TableData(tag); err == nil {
		builder.AddTable(tag, data)
	}
}

// Subset is a convenience function that subsets a font for given codepoints.
func Subset(font *ot.Font, codepoints []rune) ([]byte, error) {
	input := NewInput()
	for _, cp := range codepoints {
		input.AddUnicode(cp)
	}

	plan, err := CreatePlan(font, input)
	if err != nil {
		return nil, err
	}

	return plan.Execute()
}

// SubsetString is a convenience function that subsets a font for a string.
func SubsetString(font *ot.Font, text string) ([]byte, error) {
	input := NewInput()
	input.AddString(text)

	plan, err := CreatePlan(font, input)
	if err != nil {
		return nil, err
	}

	return plan.Execute()
}
