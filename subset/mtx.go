package subset

import (
	"encoding/binary"

	"github.com/boxesandglue/textshape/ot"
)

// hmtx/vmtx subsetting, ported from HarfBuzz' hb-ot-hmtx-table.hh
// (hmtxvmtx::subset) and the head, maxp tables.

// mtxMetric returns the advance and side bearing of an old glyph ID.
type mtxMetric func(oldGID ot.GlyphID) (advance uint16, sb int16)

// subsetMtx writes a hmtx or vmtx table and returns it with the number of
// long metrics: trailing glyphs with the advance of the glyph before them
// are written as side bearings only. Glyph IDs without a glyph (holes with
// FlagRetainGIDs) have advance and side bearing 0.
// HarfBuzz equivalent: hb-ot-hmtx-table.hh:173-202 (serialize),
// hb-ot-hmtx-table.hh:204-260 (subset), hb-ot-hmtx-table.hh:396-406
// (get_new_gid_advance_unscaled)
func (p *Plan) subsetMtx(metric mtxMetric) (data []byte, numLongMetrics int) {
	advanceOfNew := func(newGID int) uint16 {
		oldGID, ok := p.reverseMap[ot.GlyphID(newGID)]
		if !ok {
			return 0
		}
		adv, _ := metric(oldGID)
		return adv
	}

	numLongMetrics = min(p.numOutputGlyphs, 0xFFFF)
	if numLongMetrics > 0 {
		lastAdvance := advanceOfNew(numLongMetrics - 1)
		for numLongMetrics > 1 && lastAdvance == advanceOfNew(numLongMetrics-2) {
			numLongMetrics--
		}
	}

	data = make([]byte, numLongMetrics*4+(p.numOutputGlyphs-numLongMetrics)*2)
	for newGID := 0; newGID < p.numOutputGlyphs; newGID++ {
		oldGID, ok := p.reverseMap[ot.GlyphID(newGID)]
		if !ok {
			continue
		}
		adv, sb := metric(oldGID)
		if newGID < numLongMetrics {
			binary.BigEndian.PutUint16(data[newGID*4:], adv)
			binary.BigEndian.PutUint16(data[newGID*4+2:], uint16(sb))
		} else {
			binary.BigEndian.PutUint16(data[numLongMetrics*4+(newGID-numLongMetrics)*2:], uint16(sb))
		}
	}
	return data, numLongMetrics
}

// subsetMtxHeader copies hhea or vhea with the new number of long
// metrics.
// HarfBuzz equivalent: hb-ot-hmtx-table.hh:74-89 (subset_update_header);
// the instancing branch (MVAR deltas, recomputed extents) is not ported.
func (p *Plan) subsetMtxHeader(builder *FontBuilder, tag ot.Tag, numLongMetrics int) error {
	data, err := p.source.TableData(tag)
	if err != nil || len(data) < 36 {
		return ErrMissingTable
	}
	out := append([]byte(nil), data...)
	binary.BigEndian.PutUint16(out[34:], uint16(numLongMetrics))
	builder.AddTable(tag, out)
	return nil
}

// subsetHmtx writes hmtx and hhea. When axes are pinned, the advances
// come from the instanced advances (HVAR deltas applied).
func (p *Plan) subsetHmtx(builder *FontBuilder) error {
	if p.hmtx == nil {
		return ErrMissingTable
	}
	data, n := p.subsetMtx(func(oldGID ot.GlyphID) (uint16, int16) {
		adv, lsb := p.hmtx.GetMetrics(oldGID)
		if p.IsInstanced() {
			adv = p.GetInstancedAdvance(oldGID)
		}
		return adv, lsb
	})
	builder.AddTable(ot.TagHmtx, data)
	return p.subsetMtxHeader(builder, ot.TagHhea, n)
}

// subsetVmtx writes vmtx and vhea if the font has both.
func (p *Plan) subsetVmtx(builder *FontBuilder) error {
	if p.input.ShouldDropTable(ot.TagVmtx) || !p.source.HasTable(ot.TagVmtx) || !p.source.HasTable(ot.TagVhea) {
		return nil
	}
	vhea, err := p.source.TableData(ot.TagVhea)
	if err != nil || len(vhea) < 36 {
		return nil
	}
	data, err := p.source.TableData(ot.TagVmtx)
	if err != nil {
		return nil
	}
	vmtx, err := ot.ParseVmtx(data, int(binary.BigEndian.Uint16(vhea[34:])), p.source.NumGlyphs())
	if err != nil {
		return nil
	}
	out, n := p.subsetMtx(func(oldGID ot.GlyphID) (uint16, int16) {
		return vmtx.GetAdvanceHeight(oldGID), vmtx.GetTsb(oldGID)
	})
	builder.AddTable(ot.TagVmtx, out)
	if p.input.ShouldDropTable(ot.TagVhea) {
		return nil
	}
	return p.subsetMtxHeader(builder, ot.TagVhea, n)
}

// subsetHead copies head. For a font with glyf, indexToLocFormat is set to
// the format of the new loca table.
// HarfBuzz equivalent: OT/glyf/glyf-helpers.hh:54-84
// (_add_head_and_set_loca_version), hb-ot-head-table.hh (head::subset);
// the instancing branch (bounding box and flags from the instanced
// glyphs) is not ported.
func (p *Plan) subsetHead(builder *FontBuilder, hasGlyf, useShortLoca bool) error {
	data, err := p.source.TableData(ot.TagHead)
	if err != nil || len(data) < 54 {
		return ErrMissingTable
	}
	out := append([]byte(nil), data...)
	if hasGlyf {
		var format uint16 = 1
		if useShortLoca {
			format = 0
		}
		binary.BigEndian.PutUint16(out[50:], format)
	}
	builder.AddTable(ot.TagHead, out)
	return nil
}

// subsetMaxp copies maxp with the new number of glyphs. With FlagNoHinting
// the hinting fields of a version 1.0 table are reset.
// HarfBuzz equivalent: hb-ot-maxp-table.hh:96-117 (maxp::subset),
// hb-ot-maxp-table.hh:129-138 (drop_hint_fields); the instancing branch
// (instancing_update_fields) is not ported.
func (p *Plan) subsetMaxp(builder *FontBuilder) error {
	data, err := p.source.TableData(ot.TagMaxp)
	if err != nil || len(data) < 6 {
		return ErrMissingTable
	}
	out := append([]byte(nil), data...)
	binary.BigEndian.PutUint16(out[4:], uint16(min(p.numOutputGlyphs, 0xFFFF)))
	if binary.BigEndian.Uint16(out) == 1 && len(out) >= 32 && p.input.Flags&FlagNoHinting != 0 {
		binary.BigEndian.PutUint16(out[14:], 1) // maxZones
		for off := 16; off <= 26; off += 2 {
			// maxTwilightPoints, maxStorage, maxFunctionDefs,
			// maxInstructionDefs, maxStackElements, maxSizeOfInstructions
			binary.BigEndian.PutUint16(out[off:], 0)
		}
	}
	builder.AddTable(ot.TagMaxp, out)
	return nil
}
