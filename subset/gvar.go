package subset

import (
	"encoding/binary"

	"github.com/boxesandglue/textshape/ot"
)

// gvarHeaderSize is gvar_GVAR::min_size: version, axisCount,
// sharedTupleCount, sharedTuples offset, glyphCount, flags and the offset
// to the glyph variation data.
const gvarHeaderSize = 20

// tupleVariationDataMinSize is TupleVariationData::min_size
// (tupleVarCount and the offset to the serialized data).
const tupleVariationDataMinSize = 4

// gvarTable is the part of a source gvar table the subsetter reads.
type gvarTable struct {
	data             []byte
	axisCount        uint16
	sharedTupleCount uint16
	sharedTuples     uint32
	glyphCount       int
	longOffsets      bool
	dataOffset       uint32
}

// parseGvarTable reads the gvar header and checks the offset array, like
// gvar_GVAR::sanitize_shallow; nil if the table is not usable.
// HarfBuzz equivalent: hb-ot-var-gvar-table.hh:316-326 (sanitize_shallow)
func parseGvarTable(data []byte, numGlyphs int) *gvarTable {
	if len(data) < gvarHeaderSize || binary.BigEndian.Uint16(data) != 1 {
		return nil
	}
	g := &gvarTable{
		data:             data,
		axisCount:        binary.BigEndian.Uint16(data[4:]),
		sharedTupleCount: binary.BigEndian.Uint16(data[6:]),
		sharedTuples:     binary.BigEndian.Uint32(data[8:]),
		longOffsets:      binary.BigEndian.Uint16(data[14:])&1 != 0,
		dataOffset:       binary.BigEndian.Uint32(data[16:]),
	}
	sharedSize := 2 * int(g.axisCount) * int(g.sharedTupleCount)
	if g.sharedTuples != 0 && int(g.sharedTuples)+sharedSize > len(data) {
		return nil
	}
	entry := 2
	if g.longOffsets {
		entry = 4
	}
	if gvarHeaderSize+(numGlyphs+1)*entry > len(data) {
		return nil
	}
	// version.to_int () is never 0 here, so glyph_count is the glyph count
	// of the font.
	g.glyphCount = numGlyphs
	return g
}

// offset returns the i-th entry of the offset array.
// HarfBuzz equivalent: hb-ot-var-gvar-table.hh:562-568 (get_offset)
func (g *gvarTable) offset(i int) uint32 {
	if i > g.glyphCount {
		return 0
	}
	if g.longOffsets {
		return binary.BigEndian.Uint32(g.data[gvarHeaderSize+4*i:])
	}
	return 2 * uint32(binary.BigEndian.Uint16(g.data[gvarHeaderSize+2*i:]))
}

// glyphVarData returns the glyph variation data of a glyph, or nil if it
// is shorter than a TupleVariationData header.
// HarfBuzz equivalent: hb-ot-var-gvar-table.hh:549-558 (get_glyph_var_data_bytes)
func (g *gvarTable) glyphVarData(gid ot.GlyphID) []byte {
	start, end := g.offset(int(gid)), g.offset(int(gid)+1)
	if end < start {
		return nil
	}
	// hb_bytes_t::sub_array clamps to the table.
	from := uint64(g.dataOffset) + uint64(start)
	if from > uint64(len(g.data)) {
		return nil
	}
	to := from + uint64(end-start)
	if to > uint64(len(g.data)) {
		to = uint64(len(g.data))
	}
	b := g.data[from:to]
	if len(b) < tupleVariationDataMinSize {
		return nil
	}
	return b
}

// subsetGvar writes gvar for the retained glyphs without instancing: the
// glyph variation data is copied unchanged under the new glyph IDs, the
// shared tuples are copied as they are. Offsets are short (data size / 2,
// each glyph's data padded to an even length) when the padded data fits
// in 0x1FFFE bytes. The .notdef glyph has no data unless
// FlagNotdefOutline is set, as its outline is emptied.
// HarfBuzz equivalent: hb-ot-var-gvar-table.hh:428-546 (gvar_GVAR::subset,
// without the avar2 culling and the instancing branch)
func (p *Plan) subsetGvar(src []byte) []byte {
	g := parseGvarTable(src, p.source.NumGlyphs())
	if g == nil {
		return nil
	}
	glyphs := p.newToOldGIDs()
	if len(glyphs) > 0 && glyphs[0].newGID == 0 && p.input.Flags&FlagNotdefOutline == 0 {
		glyphs = glyphs[1:]
	}

	subsetDataSize, paddingSize := 0, 0
	for _, sg := range glyphs {
		n := len(g.glyphVarData(sg.oldGID))
		if n%2 != 0 {
			n++
			paddingSize++
		}
		subsetDataSize += n
	}
	// With short offsets the stored value is offset / 2, so the data may
	// be at most 2 * 0xFFFF bytes.
	longOffset := subsetDataSize > 0x1FFFE
	if longOffset {
		subsetDataSize -= paddingSize
	}

	numGlyphs := p.numOutputGlyphs
	entry := 2
	if longOffset {
		entry = 4
	}
	offsetsSize := entry * (numGlyphs + 1)
	sharedSize := 0
	if g.sharedTupleCount != 0 && g.sharedTuples != 0 {
		sharedSize = 2 * int(g.axisCount) * int(g.sharedTupleCount)
	}

	out := make([]byte, gvarHeaderSize+offsetsSize+sharedSize+subsetDataSize)
	binary.BigEndian.PutUint16(out[0:], 1) // version 1.0
	binary.BigEndian.PutUint16(out[4:], g.axisCount)
	binary.BigEndian.PutUint16(out[6:], g.sharedTupleCount)
	binary.BigEndian.PutUint16(out[12:], uint16(min(numGlyphs, 0xFFFF)))
	if longOffset {
		binary.BigEndian.PutUint16(out[14:], 1)
	}
	sharedOff := gvarHeaderSize + offsetsSize
	if sharedSize > 0 {
		binary.BigEndian.PutUint32(out[8:], uint32(sharedOff))
		copy(out[sharedOff:], g.data[g.sharedTuples:int(g.sharedTuples)+sharedSize])
	}
	dataOff := sharedOff + sharedSize
	binary.BigEndian.PutUint32(out[16:], uint32(dataOff))

	putOffset := func(i, glyphOffset int) {
		if longOffset {
			binary.BigEndian.PutUint32(out[gvarHeaderSize+4*i:], uint32(glyphOffset))
		} else {
			binary.BigEndian.PutUint16(out[gvarHeaderSize+2*i:], uint16(glyphOffset/2))
		}
	}
	glyphOffset := 0
	last := 0
	for _, sg := range glyphs {
		gid := int(sg.newGID)
		for ; last < gid; last++ {
			putOffset(last+1, glyphOffset)
		}
		b := g.glyphVarData(sg.oldGID)
		copy(out[dataOff+glyphOffset:], b)
		glyphOffset += len(b)
		if !longOffset && len(b)%2 != 0 {
			glyphOffset++ // zero padding byte
		}
		putOffset(gid+1, glyphOffset)
		last++
	}
	for ; last < numGlyphs; last++ {
		putOffset(last+1, glyphOffset)
	}
	return out
}
