package subset

// Conformance harness against the HarfBuzz subset test suite.
//
// The suite lives in a HarfBuzz checkout (test/subset/data). Point
// HB_SUBSET_DATA at that directory; the default is
// ~/tmp/harfbuzz/test/subset/data. The test is skipped when the directory
// or python3 with fontTools is missing.
//
// Each case is checked twice:
//
//   - layout: GSUB, GPOS and GDEF of our subset are dumped with fontTools
//     and compared with the dump of HarfBuzz's expected font. Glyphs are
//     named glyph00000, glyph00001, ... so that differing post tables do
//     not matter.
//   - name, post: the tables of our subset must be byte-identical to
//     those of HarfBuzz's expected font.
//   - CFF: the CFF table is dumped with fontTools (charset, FDArray,
//     FDSelect, Private DICTs, decompiled CharStrings and subroutines) and
//     compared like the layout tables, also for suites with no_fonttools
//     (HarfBuzz' run-tests.py compares the ttx dump regardless of it).
//     It is counted separately, see hbSubsetCFFKnownFailures.
//   - tables: the tables of hbSubsetFontTables (variation tables and the
//     tables that instancing changes, head, hhea, hmtx, maxp-dependent
//     glyf, OS/2, ...) are dumped and compared the same way, counted
//     separately in hbSubsetTablesKnownFailures.
//
// Suites with INSTANCES: run one case per instance (and IUP option), with
// the instance applied like hb-subset --instance; the shape check shapes
// the source font at the instance location.
//   - shape: the subset text is shaped with the source font and with our
//     subset; glyphs (mapped to new GIDs), clusters and positions must match.
//     When they differ but our subset shapes like HarfBuzz's expected font,
//     the difference is HarfBuzz's (for example a decomposition or dotted
//     circle whose glyph is not in the subset) and does not count.
//
// Environment:
//
//	HB_SUBSET_DATA=dir        HarfBuzz test/subset/data directory
//	HB_SUBSET_TEST=name       only run tests/<name>.tests
//	HB_SUBSET_DIFF_DIR=dir    write expected/actual dumps of failing cases
//	                          (name and post as raw .bin tables)
//	HB_SUBSET_PLAN=1          log plan mismatches (glyph, lookup, feature counts)
//	HB_TABLE_OUTPUT=1         print a per-file result table
//
// HarfBuzz equivalent: test/subset/run-tests.py (ttx comparison of
// hb-subset output against test/subset/data/expected).

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/boxesandglue/textshape/ot"
)

// hbSubsetTestFiles are the suites from test/subset/data/tests that cover
// layout subsetting, the name and post tables, CFF and variable fonts.
var hbSubsetTestFiles = []string{
	"basics",
	"cff-full-font",
	"cff-japanese",
	"cff.notoserifmyanmar",
	"collect_name_ids",
	"glyph_names",
	"layout",
	"layout.context",
	"layout.context_format2",
	"layout.drop_feature",
	"layout.duplicate_features",
	"layout.empty_ligature_offset",
	"layout.gdef",
	"layout.gdef-attachlist",
	"layout.gdef-varstore",
	"layout.gdef.glyphset",
	"layout.gpos",
	"layout.gpos2",
	"layout.gpos3",
	"layout.gpos4",
	"layout.gpos5",
	"layout.gpos6",
	"layout.gpos8",
	"layout.gpos8.amiri",
	"layout.gpos9",
	"layout.gsub3",
	"layout.gsub5",
	"layout.gsub5_format2",
	"layout.gsub6",
	"layout.gsub8",
	"layout.khmer",
	"layout.markfilteringset",
	"layout.notonastaliqurdu",
	"layout.tinos",
	"layout.unsorted_featurelist",
	"no_layout_closure",
	"post",

	// Variable fonts: subsetting without instancing (textshape#7), CFF2
	// (textshape#6) and full and partial instancing (textshape#8). The
	// COLR suites are left out, textshape does not subset COLR.
	"32bit_var_store",
	"apply_cvar_delta",
	"avar2_full_instance",
	"avar2_null_varstore_partial_instance",
	"downgrade_cff2",
	"empty_region_vardata",
	"feature_variation_instance_collect_lookups",
	"feature_variations_partial_instance",
	"full-font",
	"full_instance",
	"gdef_partial_instance",
	"glyf_partial_instancing",
	"glyf_partial_instancing_iup",
	"hvar_partial_instance_implicit_map",
	"iftb_requirements",
	"instance_comp_glyph_empty_child",
	"instance_feature_variations",
	"instance_no_double_free",
	"instantiate_base",
	"instantiate_cff2",
	"instantiate_cff2_partial",
	"instantiate_cff2_tsb",
	"instantiate_cff2_update_metrics",
	"instantiate_glyf",
	"instantiate_gvar_padding",
	"mvar_full_instance",
	"mvar_partial_instance",
	"pin_all_at_default",
	"post_apply_mvar_delta",
	"retain-num-glyphs",
	"subset_gvar_padding",
	"sync_vmetrics",
	"update_def_wght",
	"value_format_partial_instance",
	"variable",
}

// hbSubsetKnownFailures lists the number of failing cases per suite.
// A suite with more failures than listed fails the test (regression);
// fewer failures are logged so the number can be lowered.
//
// Baseline 2026-11-26 (HarfBuzz b45e6c7): GSUB/GPOS written from the layout
// plan, leaf and context subtables, GDEF and its ItemVariationStore
// ported. notonastaliqurdu "*" overflows 16-bit offsets: all lookups
// become Extension lookups, where HarfBuzz's repacker promotes only some.
//
// Baseline 2026-11-28 for the variable font suites (textshape#6-#8):
// FeatureVariations are not instanced (feature_variation*,
// instance_feature_variations), layout deltas of pinned axes only for full
// instances (gdef/value_format_partial_instance, instantiate_gvar_padding),
// name is not updated for instances (STAT/fvar name IDs).
// post_apply_mvar_delta passes since MVAR is applied (2026-11-28).
var hbSubsetKnownFailures = map[string]int{
	"empty_region_vardata":                       1,
	"feature_variation_instance_collect_lookups": 1,
	"feature_variations_partial_instance":        2,
	"gdef_partial_instance":                      1,
	"instance_feature_variations":                1,
	"instantiate_cff2_partial":                   4,
	"instantiate_gvar_padding":                   1,
	"layout.notonastaliqurdu":                    4,
	"value_format_partial_instance":              2,
}

// hbSubsetPlanKnownFailures lists the number of cases per suite whose plan
// (glyph count, GSUB/GPOS lookup and feature counts) differs from the
// expected font. It is checked like hbSubsetKnownFailures.
//
// Baseline 2026-11-27: layout.gsub3 "*" misses the cmap 14 variation
// selector glyphs (cmap 14 closure not ported).
//
// Baseline 2026-11-28: instance_feature_variations wght=400 misses the
// glyphs of the FeatureVariations substitutions at the instance.
var hbSubsetPlanKnownFailures = map[string]int{
	"instance_feature_variations": 1,
	"layout.gsub3":                1,
}

// hbSubsetCFFKnownFailures lists the number of cases per suite whose CFF
// dump differs from the expected font. It is checked like
// hbSubsetKnownFailures but does not count as a failed case, so the
// layout baseline of suites with CFF fonts stays as it is.
//
// Baseline 2026-11-27 (HarfBuzz b45e6c7): DICTs are copied operator by
// operator, CID-keyed fonts keep ROS, FDArray, FDSelect and the local
// subrs per Font DICT; 239 of the 251 CFF tables are byte-identical. The
// drop-hints profiles differ because FlagNoHinting is ignored for CFF
// (cff-full-font, cff-japanese). layout.gsub3 "*" misses the cmap 14
// variation selector glyphs (see hbSubsetPlanKnownFailures), which
// renumbers the subrs, with and without retain-gids.
//
// Since 2026-11-28 the expected files are those of HarfBuzz main
// (d7964c5c1): the .notdef CharString keeps only its width without
// FlagNotdefOutline, full CFF2 instances round absolute coordinates,
// the charset takes the smallest format; downgrade_cff2 matches with
// the corrected specializer of main.
var hbSubsetCFFKnownFailures = map[string]int{
	"cff-full-font": 6,
	"cff-japanese":  4,
	"layout.gsub3":  2,
}

// hbSubsetLayoutTables are the tables compared in the layout check.
var hbSubsetLayoutTables = []string{"GDEF", "GSUB", "GPOS"}

// hbSubsetFontTables are the tables compared in the tables check: the
// variation tables and the tables that subsetting and instancing change. HarfBuzz' run-tests.py compares the ttx dump of the
// whole font; this is the part of it the variation work touches.
// checkSumAdjustment and modified are removed from the head dump (see
// stripHBSubsetHeadDump), checkSumAdjustment depends on every table.
var hbSubsetFontTables = []string{
	"fvar", "avar", "STAT", "MVAR", "HVAR", "VVAR", "gvar", "cvar",
	"glyf", "CFF2", "hmtx", "vmtx", "hhea", "vhea", "OS/2", "head", "BASE",
}

// hbSubsetTablesKnownFailures lists the number of cases per suite whose
// tables check fails. It is checked like hbSubsetCFFKnownFailures and
// does not count as a failed case either.
//
// Baseline 2026-11-28 (HarfBuzz b45e6c7, from the same day on main
// d7964c5c1 with unchanged counts): glyf, loca, head, maxp,
// hmtx/hhea, vmtx/vhea and OS/2 follow hb-subset for fonts that are not
// instanced, fvar, avar, STAT, MVAR and cvar are copied like hb-subset
// does without instancing, gvar, HVAR and VVAR are subset, and so is
// CFF2 (2026-11-28, all CFF2 tables byte-identical). Full instances of
// CFF2 fonts (2026-11-28): CFF2 flattened, hmtx/vmtx/hhea/vhea/head/OS/2
// from the instanced glyphs, MVAR deltas in OS/2, hhea, vhea and post;
// the instantiate_cff2* suites fail only on STAT, and so do the two
// cases of downgrade_cff2 (2026-11-28, HarfBuzz main d7964c5c1: hhea and
// vhea from the outline bounds of the instance).
// Remaining: CFF2 of
// partial instances, the instancing branches of fvar/avar/STAT (partial
// instances, STAT of full instances) and of glyf (bounding boxes, side
// bearings, maxp) are not ported (textshape#8), and layout.gsub3 "*"
// misses the cmap 14 glyphs (see hbSubsetPlanKnownFailures).
var hbSubsetTablesKnownFailures = map[string]int{
	"apply_cvar_delta":                           4,
	"avar2_full_instance":                        1,
	"empty_region_vardata":                       1,
	"feature_variation_instance_collect_lookups": 1,
	"feature_variations_partial_instance":        2,
	"full_instance":                              4,
	"gdef_partial_instance":                      1,
	"instance_comp_glyph_empty_child":            1,
	"instance_feature_variations":                2,
	"instance_no_double_free":                    2,
	"downgrade_cff2":                             2,
	"instantiate_base":                           1,
	"instantiate_cff2":                           1,
	"instantiate_cff2_partial":                   4,
	"instantiate_cff2_tsb":                       1,
	"instantiate_cff2_update_metrics":            2,
	"instantiate_glyf":                           4,
	"instantiate_gvar_padding":                   1,
	"layout.gsub3":                               2,
	"mvar_full_instance":                         2,
	"pin_all_at_default":                         2,
	"post_apply_mvar_delta":                      1,
	"value_format_partial_instance":              2,
}

// stripHBSubsetHeadDump removes checkSumAdjustment and modified from a
// fontTools dump of the head table.
func stripHBSubsetHeadDump(dump string) string {
	var sb strings.Builder
	for _, line := range strings.SplitAfter(dump, "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "<checkSumAdjustment ") || strings.HasPrefix(l, "<modified ") {
			continue
		}
		sb.WriteString(line)
	}
	return sb.String()
}

// hbSubsetRawTables are the tables compared byte by byte.
var hbSubsetRawTables = []ot.Tag{ot.TagName, ot.TagPost}

// hbSubsetDumpScript dumps tables of fonts with fontTools. It reads a
// manifest of "font<TAB>dump<TAB>tags" lines, tags comma separated.
// The layout tables are dumped with glyphs named glyph00000, ... The CFF
// table is dumped from a second, unrenamed font: it keeps the glyph names
// of its charset (CIDs for a CID-keyed font), so the charset is part of
// the comparison without leaking into the layout dumps.
const hbSubsetDumpScript = `
import io, sys
from fontTools.ttLib import TTFont
from fontTools.misc.xmlWriter import XMLWriter
for line in open(sys.argv[1], encoding="utf-8"):
    src, dst, tags = line.rstrip("\n").split("\t")
    out = io.StringIO()
    try:
        f = TTFont(src)
        n = f["maxp"].numGlyphs
        f.setGlyphOrder(["glyph%05d" % i for i in range(n)])
        for tag in tags.split(","):
            out.write("=== %s\n" % tag)
            if tag not in f:
                out.write("absent\n")
                continue
            # A table fontTools cannot read fails only its own section.
            try:
                g = TTFont(src) if tag == "CFF " else f
                buf = io.BytesIO()
                w = XMLWriter(buf, newlinestr="\n")
                g[tag].toXML(w, g)
                w.close()
                out.write(buf.getvalue().decode("utf-8"))
            except Exception as e:
                out.write("ERROR %s: %s\n" % (type(e).__name__, e))
            out.write("\n")
    except Exception as e:
        out = io.StringIO()
        out.write("ERROR %s: %s\n" % (type(e).__name__, e))
    with open(dst, "w", encoding="utf-8") as fp:
        fp.write(out.getvalue())
`

// hbSubsetSuite is one parsed .tests file.
type hbSubsetSuite struct {
	name     string
	fonts    []string
	profiles []string
	subsets  []string
	options  []string
	// instances and iupOptions are the INSTANCES: and IUP_OPTIONS:
	// sections.
	instances  []string
	iupOptions []string
}

// hbSubsetCase is one font × profile × subset combination.
type hbSubsetCase struct {
	suite    string
	font     string // path
	profile  string // path
	subset   string
	expected string // path of the expected font
	instance string // hb-subset --instance value, empty without instancing
	iupOpt   bool   // --optimize (IUP_OPTIONS: Yes)

	skip     string // reason, empty if the case runs
	noDump   bool   // no_fonttools: no layout dump comparison
	err      string // subsetting error
	outFont  string // path of our subset
	expDump  string
	actDump  string
	badTabs  []string
	rawBad   []ot.Tag // tables of hbSubsetRawTables that differ
	cffBad   bool     // CFF dump differs
	tabBad   []string // tables of hbSubsetFontTables whose dumps differ
	cffBytes bool     // CFF table byte-identical to the expected one
	shapeErr string
	planErr  string
}

func (c *hbSubsetCase) failed() bool {
	return c.err != "" || len(c.badTabs) > 0 || len(c.rawBad) > 0 || c.shapeErr != ""
}

// compareHBSubsetRawTables compares the tables of hbSubsetRawTables of
// our subset with those of the expected font, byte by byte. With diffDir
// set, differing tables are written there as prefix.<tag>.{expected,actual}.bin.
func compareHBSubsetRawTables(out []byte, expected, diffDir, prefix string) ([]ot.Tag, error) {
	expData, err := os.ReadFile(expected)
	if err != nil {
		return nil, err
	}
	expFont, err := ot.ParseFont(expData, 0)
	if err != nil {
		return nil, err
	}
	actFont, err := ot.ParseFont(out, 0)
	if err != nil {
		return nil, err
	}
	var bad []ot.Tag
	for _, tag := range hbSubsetRawTables {
		e, errE := expFont.TableData(tag)
		a, errA := actFont.TableData(tag)
		if (errE == nil) == (errA == nil) && bytes.Equal(e, a) {
			continue
		}
		bad = append(bad, tag)
		if diffDir != "" {
			name := strings.TrimSpace(tag.String())
			_ = os.WriteFile(prefix+"."+name+".expected.bin", e, 0o644)
			_ = os.WriteFile(prefix+"."+name+".actual.bin", a, 0o644)
		}
	}
	return bad, nil
}

// sameHBSubsetCFFBytes reports whether our subset and the expected font
// both have a CFF or a CFF2 table and the two are byte-identical.
func sameHBSubsetCFFBytes(out []byte, expected string) bool {
	expData, err := os.ReadFile(expected)
	if err != nil {
		return false
	}
	expFont, err1 := ot.ParseFont(expData, 0)
	actFont, err2 := ot.ParseFont(out, 0)
	if err1 != nil || err2 != nil {
		return false
	}
	for _, tag := range []ot.Tag{ot.TagCFF, ot.TagCFF2} {
		e, errE := expFont.TableData(tag)
		if errE != nil {
			continue
		}
		a, errA := actFont.TableData(tag)
		return errA == nil && bytes.Equal(e, a)
	}
	return false
}

func (c *hbSubsetCase) label() string {
	l := fmt.Sprintf("%s %s %s %s", c.suite, filepath.Base(c.font),
		strings.TrimSuffix(filepath.Base(c.profile), ".txt"), hbSubsetUnicodeName(c.subset))
	return l + hbSubsetInstanceName(c.instance, c.iupOpt)
}

// hbSubsetInstanceName returns the instance part of the expected file
// name: the first six axes with ":" replaced by "-".
// HarfBuzz equivalent: test/subset/subset_test_suite.py (Test.instance_name)
func hbSubsetInstanceName(instance string, iupOpt bool) string {
	if instance == "" {
		return ""
	}
	axes := strings.Split(strings.ReplaceAll(instance, ":", "-"), ",")
	if len(axes) > 6 {
		axes = axes[:6]
	}
	s := "." + strings.Join(axes, ",")
	if iupOpt {
		s += ".iup_optimize"
	}
	return s
}

// parseHBSubsetSuite parses a .tests file.
// HarfBuzz equivalent: test/subset/subset_test_suite.py (SubsetTestSuite._parse)
func parseHBSubsetSuite(path string) (*hbSubsetSuite, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	s := &hbSubsetSuite{name: strings.TrimSuffix(filepath.Base(path), ".tests")}
	var dest *[]string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		switch line {
		case "FONTS:":
			dest = &s.fonts
		case "PROFILES:":
			dest = &s.profiles
		case "SUBSETS:":
			dest = &s.subsets
		case "OPTIONS:":
			dest = &s.options
		case "INSTANCES:":
			dest = &s.instances
		case "IUP_OPTIONS:":
			dest = &s.iupOptions
		default:
			if dest == nil {
				return nil, fmt.Errorf("%s: line outside a section: %q", path, line)
			}
			*dest = append(*dest, line)
		}
	}
	return s, sc.Err()
}

// hbSubsetUnicodeName returns the unicodes part of the expected file name.
// HarfBuzz equivalent: test/subset/subset_test_suite.py (Test.unicodes, Test.get_font_name)
func hbSubsetUnicodeName(subset string) string {
	switch {
	case subset == "*":
		return "all"
	case subset == "no-unicodes":
		return "no-unicodes"
	case strings.HasPrefix(subset, "U+"):
		return strings.ReplaceAll(subset, "U+", "")
	}
	parts := make([]string, 0, len(subset))
	for _, r := range subset {
		parts = append(parts, fmt.Sprintf("%X", r))
	}
	return strings.Join(parts, ",")
}

// hbSubsetRunes returns the codepoints of a subset line (nil for "*").
func hbSubsetRunes(subset string) ([]rune, error) {
	switch {
	case subset == "*":
		return nil, nil
	case subset == "no-unicodes":
		return []rune{}, nil
	case strings.HasPrefix(subset, "U+"):
		var rs []rune
		for _, p := range strings.Split(subset, ",") {
			// hb-subset --unicodes reads strtoul (s, 16), which accepts 0x.
			h := strings.TrimPrefix(strings.TrimSpace(p), "U+")
			h = strings.TrimPrefix(strings.TrimPrefix(h, "0x"), "0X")
			v, err := strconv.ParseUint(h, 16, 32)
			if err != nil {
				return nil, err
			}
			rs = append(rs, rune(v))
		}
		return rs, nil
	}
	return []rune(subset), nil
}

// hbSubsetRunTestsFlags are the flags test/subset/run-tests.py passes
// before the profile.
// HarfBuzz equivalent: test/subset/run-tests.py (run_test, cli_args)
var hbSubsetRunTestsFlags = []string{"--drop-tables+=DSIG,BASE", "--drop-tables-=sbix"}

// applyHBSubsetProfile maps hb-subset command line flags to an Input.
// It returns the first flag that has no equivalent yet.
//
// --drop-tables+= and --drop-tables-= change a set of tables that starts
// empty; the tables left in it are dropped with DropTable. textshape has
// no default drop list like hb-subset (default_drop_tables), so removing
// a table that is not in the set is a no-op.
func applyHBSubsetProfile(input *Input, flags []string) (unsupported string) {
	drop := make(map[ot.Tag]bool)
	defer func() {
		for tag := range drop {
			input.DropTable(tag)
		}
	}()
	for _, flag := range flags {
		name, value, _ := strings.Cut(flag, "=")
		switch name {
		case "--notdef-outline":
			input.Flags |= FlagNotdefOutline
		case "--retain-gids":
			input.Flags |= FlagRetainGIDs
		case "--no-hinting":
			input.Flags |= FlagNoHinting
		case "--no-prune-unicode-ranges":
			input.Flags |= FlagNoPruneUnicodeRanges
		case "--downgrade-cff2":
			input.Flags |= FlagDowngradeCFF2
		case "--glyph-names":
			input.Flags |= FlagGlyphNames
		case "--no-layout-closure":
			input.Flags |= FlagNoLayoutClosure
		case "--no-bidi-closure":
			// textshape has no bidi closure.
		case "--drop-tables+", "--drop-tables-":
			// HarfBuzz equivalent: util/hb-subset.cc (parse_drop_tables)
			tags, ok := hbSubsetTags(value)
			if !ok {
				return flag
			}
			for _, tag := range tags {
				if name == "--drop-tables+" {
					drop[tag] = true
				} else {
					delete(drop, tag)
				}
			}
		case "--layout-features", "--layout-features+", "--layout-features-",
			"--layout-scripts":
			if value == "*" {
				switch name {
				case "--layout-features":
					input.KeepAllFeatures()
				case "--layout-scripts":
					input.KeepAllScripts()
				default:
					return flag
				}
				continue
			}
			tags, ok := hbSubsetTags(value)
			if !ok {
				return flag
			}
			switch name {
			case "--layout-features":
				input.SetLayoutFeatures(tags...)
			case "--layout-features+":
				for _, tag := range tags {
					input.KeepFeature(tag)
				}
			case "--layout-features-":
				for _, tag := range tags {
					input.DropFeature(tag)
				}
			case "--layout-scripts":
				input.SetLayoutScripts(tags...)
			}
		case "--name-legacy":
			input.Flags |= FlagNameLegacy
		case "--name-IDs", "--name-languages":
			if value == "*" {
				if name == "--name-IDs" {
					input.KeepAllNameIDs()
				} else {
					input.KeepAllNameLanguages()
				}
				continue
			}
			var ids []uint16
			for _, v := range strings.Split(value, ",") {
				n, err := strconv.ParseUint(v, 10, 16)
				if err != nil {
					return flag
				}
				ids = append(ids, uint16(n))
			}
			if name == "--name-IDs" {
				input.SetNameIDs(ids...)
			} else {
				input.SetNameLanguages(ids...)
			}
		case "--gids":
			for _, g := range strings.Split(value, ",") {
				v, err := strconv.Atoi(g)
				if err != nil {
					return flag
				}
				input.AddGlyph(ot.GlyphID(v))
			}
		default:
			return flag
		}
	}
	return ""
}

// hbSubsetTags parses a comma separated tag list; short tags are padded
// with spaces like hb_tag_from_string.
func hbSubsetTags(value string) ([]ot.Tag, bool) {
	var tags []ot.Tag
	for _, s := range strings.Split(value, ",") {
		if s == "" || len(s) > 4 {
			return nil, false
		}
		s += strings.Repeat(" ", 4-len(s))
		tags = append(tags, ot.MakeTag(s[0], s[1], s[2], s[3]))
	}
	return tags, true
}

// applyHBSubsetInstance maps the value of hb-subset --instance to an
// Input. It returns the variations at which the source font has to be
// shaped to match the instance, or the part of the spec that has no
// equivalent yet.
// HarfBuzz equivalent: util/helper-subset.hh (parse_instancing_spec),
// hb-subset-input.cc (hb_subset_axis_range_from_string)
func applyHBSubsetInstance(input *Input, font *ot.Font, spec string) (vars []ot.Variation, unsupported string, err error) {
	for _, part := range strings.FieldsFunc(spec, func(r rune) bool { return r == ',' || r == ' ' }) {
		name, value, ok := strings.Cut(part, "=")
		if !ok {
			return nil, "", fmt.Errorf("value not specified for axis %q", part)
		}
		if name == "*" {
			if value != "drop" {
				return nil, "", fmt.Errorf("failed parsing axis position at %q", value)
			}
			if !input.PinAllAxesToDefault(font) {
				return nil, "", fmt.Errorf("failed pinning all axes to default")
			}
			continue
		}
		tags, ok := hbSubsetTags(name)
		if !ok {
			return nil, "", fmt.Errorf("failed parsing axis tag at %q", name)
		}
		tag := tags[0]
		if value == "drop" {
			if !input.PinAxisToDefault(font, tag) {
				return nil, "", fmt.Errorf("cannot pin axis %q, not present in fvar", name)
			}
			continue
		}
		if strings.Contains(value, ":") {
			// hb_subset_input_set_axis_range with min < max.
			return nil, part, nil
		}
		v, err := strconv.ParseFloat(value, 32)
		if err != nil {
			return nil, "", fmt.Errorf("axis %q: %v", name, err)
		}
		input.PinAxisLocation(tag, float32(v))
		vars = append(vars, ot.Variation{Tag: tag, Value: float32(v)})
	}
	return vars, "", nil
}

func readHBProfile(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var flags []string
	for _, l := range strings.Split(string(data), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			flags = append(flags, l)
		}
	}
	return flags, nil
}

// runHBSubsetCase subsets the font of c into dir and runs the shape check.
func runHBSubsetCase(c *hbSubsetCase, dir string, index int) {
	defer func() {
		if r := recover(); r != nil {
			c.err = fmt.Sprintf("panic: %v", r)
		}
	}()

	flags, err := readHBProfile(c.profile)
	if err != nil {
		c.skip = err.Error()
		return
	}
	data, err := os.ReadFile(c.font)
	if err != nil {
		c.skip = err.Error()
		return
	}
	font, err := ot.ParseFont(data, 0)
	if err != nil {
		c.skip = "parse source: " + err.Error()
		return
	}

	input := NewInput()
	if f := applyHBSubsetProfile(input, append(append([]string(nil), hbSubsetRunTestsFlags...), flags...)); f != "" {
		c.skip = "unsupported flag " + f
		return
	}
	var vars []ot.Variation
	if c.instance != "" {
		var unsupported string
		vars, unsupported, err = applyHBSubsetInstance(input, font, c.instance)
		if err != nil {
			c.err = "instance: " + err.Error()
			return
		}
		if unsupported != "" {
			c.skip = "unsupported instance " + unsupported
			return
		}
	}
	if c.iupOpt {
		c.skip = "unsupported flag --optimize"
		return
	}
	runes, err := hbSubsetRunes(c.subset)
	if err != nil {
		c.skip = "subset line: " + err.Error()
		return
	}
	if runes == nil { // "*"
		if cmapData, err := font.TableData(ot.TagCmap); err == nil {
			if cmap, err := ot.ParseCmap(cmapData); err == nil {
				for r := range cmap.CollectMapping() {
					input.AddUnicode(r)
				}
			}
		}
	}
	for _, r := range runes {
		input.AddUnicode(r)
	}

	plan, err := CreatePlan(font, input)
	if err != nil {
		c.err = "plan: " + err.Error()
		return
	}
	c.planErr = checkHBSubsetPlan(plan, c.expected)
	out, err := plan.Execute()
	if err != nil {
		c.err = "execute: " + err.Error()
		return
	}
	c.outFont = filepath.Join(dir, fmt.Sprintf("case%04d%s", index, filepath.Ext(c.font)))
	if err := os.WriteFile(c.outFont, out, 0o644); err != nil {
		c.err = err.Error()
		return
	}
	diffPrefix := ""
	if d := os.Getenv("HB_SUBSET_DIFF_DIR"); d != "" {
		if err := os.MkdirAll(d, 0o755); err == nil {
			diffPrefix = filepath.Join(d, fmt.Sprintf("%s.%04d", c.suite, index))
		}
	}
	if c.rawBad, err = compareHBSubsetRawTables(out, c.expected, os.Getenv("HB_SUBSET_DIFF_DIR"), diffPrefix); err != nil {
		c.err = "raw tables: " + err.Error()
		return
	}
	c.cffBytes = sameHBSubsetCFFBytes(out, c.expected)

	// The shape check needs text; skip it for "*", "no-unicodes" and
	// explicit glyph lists.
	if len(runes) == 0 || input.Flags&FlagNoLayoutClosure != 0 {
		return
	}
	sub, err := ot.ParseFont(out, 0)
	if err != nil {
		c.shapeErr = "parse subset: " + err.Error()
		return
	}
	c.shapeErr = compareHBSubsetShaping(font, sub, plan, string(runes), vars)
	if c.shapeErr != "" && sameAsHBSubsetShaping(sub, c.expected, string(runes)) {
		c.shapeErr = ""
	}
}

// shapeHBSubsetText shapes text with f, at vars if f is variable.
func shapeHBSubsetText(f *ot.Font, text string, vars ...ot.Variation) (*ot.Buffer, error) {
	s, err := ot.NewShaper(f)
	if err != nil {
		return nil, err
	}
	if len(vars) > 0 {
		s.SetVariations(vars)
	}
	b := ot.NewBuffer()
	b.AddString(text)
	b.GuessSegmentProperties()
	s.Shape(b, nil)
	return b, nil
}

// sameAsHBSubsetShaping reports whether text shapes the same with our
// subset and with HarfBuzz's expected font.
func sameAsHBSubsetShaping(sub *ot.Font, expected, text string) bool {
	data, err := os.ReadFile(expected)
	if err != nil {
		return false
	}
	exp, err := ot.ParseFont(data, 0)
	if err != nil {
		return false
	}
	a, err1 := shapeHBSubsetText(exp, text)
	b, err2 := shapeHBSubsetText(sub, text)
	if err1 != nil || err2 != nil || len(a.Info) != len(b.Info) {
		return false
	}
	for i := range a.Info {
		if a.Info[i].GlyphID != b.Info[i].GlyphID || a.Info[i].Cluster != b.Info[i].Cluster || a.Pos[i] != b.Pos[i] {
			return false
		}
	}
	return true
}

// checkHBSubsetPlan compares the plan with HarfBuzz's expected font: glyph
// count and the number of GSUB/GPOS lookups and features. Empty lookups
// are kept by HarfBuzz, so the lookup count equals the size of the lookup
// map; duplicate features are merged, so the feature count equals the
// size of the feature map.
func checkHBSubsetPlan(plan *Plan, expected string) string {
	data, err := os.ReadFile(expected)
	if err != nil {
		return ""
	}
	exp, err := ot.ParseFont(data, 0)
	if err != nil {
		return ""
	}
	var diffs []string
	if n := exp.NumGlyphs(); n != plan.numOutputGlyphs {
		diffs = append(diffs, fmt.Sprintf("glyphs %d, want %d", plan.numOutputGlyphs, n))
	}
	for _, tt := range []struct {
		tag ot.Tag
		lp  *layoutPlan
	}{{ot.TagGSUB, plan.gsubPlan}, {ot.TagGPOS, plan.gposPlan}} {
		var lookups, features int
		if tt.lp != nil {
			lookups, features = len(tt.lp.lookups), len(tt.lp.features)
		}
		var t *layoutTable
		if exp.HasTable(tt.tag) {
			if d, err := exp.TableData(tt.tag); err == nil {
				t = parseLayoutTable(tt.tag, d)
			}
		}
		if t == nil {
			if lookups > 0 {
				diffs = append(diffs, fmt.Sprintf("%s: %d lookups, want no table", tt.tag, lookups))
			}
			continue
		}
		if lookups != t.lookupCount {
			diffs = append(diffs, fmt.Sprintf("%s lookups %d, want %d", tt.tag, lookups, t.lookupCount))
		}
		if features != len(t.features) {
			diffs = append(diffs, fmt.Sprintf("%s features %d, want %d", tt.tag, features, len(t.features)))
		}
	}
	return strings.Join(diffs, ", ")
}

// compareHBSubsetShaping shapes text with the source font at vars (the
// instance location) and with the subset font at its default and reports
// the first difference.
func compareHBSubsetShaping(src, sub *ot.Font, plan *Plan, text string, vars []ot.Variation) string {
	a, err := shapeHBSubsetText(src, text, vars...)
	if err != nil {
		return "shaper source: " + err.Error()
	}
	b, err := shapeHBSubsetText(sub, text)
	if err != nil {
		return "shaper subset: " + err.Error()
	}
	if len(a.Info) != len(b.Info) {
		return fmt.Sprintf("glyph count: source %d, subset %d", len(a.Info), len(b.Info))
	}
	for i := range a.Info {
		want, ok := plan.MapGlyph(a.Info[i].GlyphID)
		if !ok {
			return fmt.Sprintf("glyph %d: source gid %d not in subset", i, a.Info[i].GlyphID)
		}
		if b.Info[i].GlyphID != want {
			return fmt.Sprintf("glyph %d: source gid %d (new %d), subset gid %d",
				i, a.Info[i].GlyphID, want, b.Info[i].GlyphID)
		}
		if a.Info[i].Cluster != b.Info[i].Cluster {
			return fmt.Sprintf("glyph %d: cluster %d vs %d", i, a.Info[i].Cluster, b.Info[i].Cluster)
		}
		if a.Pos[i] != b.Pos[i] {
			return fmt.Sprintf("glyph %d: position %+v vs %+v", i, a.Pos[i], b.Pos[i])
		}
	}
	return ""
}

// splitHBDump splits a dump into its per-table sections.
func splitHBDump(dump string) map[string]string {
	sections := make(map[string]string)
	if strings.HasPrefix(dump, "ERROR") {
		for _, t := range hbSubsetLayoutTables {
			sections[t] = dump
		}
		for _, t := range hbSubsetFontTables {
			sections[t] = dump
		}
		sections["CFF"] = dump
		return sections
	}
	var cur string
	var sb strings.Builder
	for _, line := range strings.SplitAfter(dump, "\n") {
		if strings.HasPrefix(line, "=== ") {
			if cur != "" {
				sections[cur] = sb.String()
			}
			cur = strings.TrimSpace(line[4:])
			sb.Reset()
			continue
		}
		sb.WriteString(line)
	}
	if cur != "" {
		sections[cur] = sb.String()
	}
	return sections
}

func hbSubsetDataDir(t *testing.T) string {
	dir := os.Getenv("HB_SUBSET_DATA")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			t.Skip("HB_SUBSET_DATA not set")
		}
		dir = filepath.Join(home, "tmp", "harfbuzz", "test", "subset", "data")
	}
	if _, err := os.Stat(filepath.Join(dir, "tests")); err != nil {
		t.Skipf("HarfBuzz subset test data not found in %s (set HB_SUBSET_DATA)", dir)
	}
	return dir
}

func TestHarfBuzzSubsetTests(t *testing.T) {
	dataDir := hbSubsetDataDir(t)
	if err := exec.Command("python3", "-I", "-c", "import fontTools").Run(); err != nil {
		t.Skip("python3 with fontTools not available")
	}

	names := hbSubsetTestFiles
	if only := os.Getenv("HB_SUBSET_TEST"); only != "" {
		names = []string{only}
	}

	// Collect cases.
	var cases []*hbSubsetCase
	for _, name := range names {
		suite, err := parseHBSubsetSuite(filepath.Join(dataDir, "tests", name+".tests"))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		noDump := false
		for _, o := range suite.options {
			if o == "no_fonttools" {
				// The expected font differs from fontTools' subsetter or
				// is not readable by it: only the byte comparison and the
				// shape check run.
				noDump = true
			}
		}
		for _, font := range suite.fonts {
			ext := filepath.Ext(font)
			base := strings.TrimSuffix(font, ext)
			for _, profile := range suite.profiles {
				prof := strings.TrimSuffix(profile, filepath.Ext(profile))
				for _, subset := range suite.subsets {
					// HarfBuzz equivalent: test/subset/subset_test_suite.py
					// (SubsetTestSuite.tests): one case per instance and
					// IUP option, a single case without instances.
					type inst struct {
						spec string
						iup  bool
					}
					insts := []inst{{}}
					if len(suite.instances) > 0 {
						insts = insts[:0]
						for _, spec := range suite.instances {
							if len(suite.iupOptions) == 0 {
								insts = append(insts, inst{spec: spec})
							}
							for _, o := range suite.iupOptions {
								insts = append(insts, inst{spec: spec, iup: o == "Yes"})
							}
						}
					}
					for _, in := range insts {
						cases = append(cases, &hbSubsetCase{
							suite:   name,
							font:    filepath.Join(dataDir, "fonts", font),
							profile: filepath.Join(dataDir, "profiles", profile),
							subset:  subset,
							expected: filepath.Join(dataDir, "expected", name,
								fmt.Sprintf("%s.%s.%s%s%s", base, prof, hbSubsetUnicodeName(subset),
									hbSubsetInstanceName(in.spec, in.iup), ext)),
							instance: in.spec,
							iupOpt:   in.iup,
							noDump:   noDump,
						})
					}
				}
			}
		}
	}

	// Subset and shape.
	tmp := t.TempDir()
	var manifest strings.Builder
	for i, c := range cases {
		if c.skip != "" {
			continue
		}
		if _, err := os.Stat(c.expected); err != nil {
			c.skip = "expected file missing"
			continue
		}
		runHBSubsetCase(c, tmp, i)
		if c.skip != "" || c.outFont == "" {
			continue
		}
		tags := "CFF "
		if !c.noDump {
			tags = strings.Join(hbSubsetLayoutTables, ",") + "," + tags
		}
		tags += "," + strings.Join(hbSubsetFontTables, ",")
		c.expDump = filepath.Join(tmp, fmt.Sprintf("case%04d.expected.txt", i))
		c.actDump = filepath.Join(tmp, fmt.Sprintf("case%04d.actual.txt", i))
		fmt.Fprintf(&manifest, "%s\t%s\t%s\n%s\t%s\t%s\n", c.expected, c.expDump, tags, c.outFont, c.actDump, tags)
	}

	// Dump layout tables of all fonts in one python run.
	manifestPath := filepath.Join(tmp, "manifest.txt")
	if err := os.WriteFile(manifestPath, []byte(manifest.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("python3", "-I", "-c", hbSubsetDumpScript, manifestPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("fontTools dump failed: %v\n%s", err, out)
	}

	diffDir := os.Getenv("HB_SUBSET_DIFF_DIR")
	if diffDir != "" {
		if err := os.MkdirAll(diffDir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Compare.
	type stats struct {
		total, passed, failed, skipped, layout, shape, errs, plan int
		cff, cffBytes, tabCases                                   int
		tables                                                    map[string]int
	}
	perFile := make(map[string]*stats)
	for _, name := range names {
		perFile[name] = &stats{tables: make(map[string]int)}
	}
	for i, c := range cases {
		st := perFile[c.suite]
		st.total++
		if c.skip != "" {
			st.skipped++
			if os.Getenv("HB_SUBSET_SKIPS") == "1" {
				t.Logf("SKIP %s: %s", c.label(), c.skip)
			}
			continue
		}
		if c.planErr != "" {
			st.plan++
			if os.Getenv("HB_SUBSET_PLAN") == "1" {
				t.Logf("PLAN %s: %s", c.label(), c.planErr)
			}
		}
		if c.actDump != "" {
			exp, err1 := os.ReadFile(c.expDump)
			act, err2 := os.ReadFile(c.actDump)
			if err1 != nil || err2 != nil {
				c.err = "dump missing"
			} else {
				es, as := splitHBDump(string(exp)), splitHBDump(string(act))
				if !c.noDump {
					for _, tag := range hbSubsetLayoutTables {
						if es[tag] != as[tag] {
							c.badTabs = append(c.badTabs, tag)
						}
					}
				}
				c.cffBad = es["CFF"] != as["CFF"]
				if c.cffBad {
					st.cff++
					t.Logf("CFF %s: dump differs", c.label())
				}
				if c.cffBytes {
					st.cffBytes++
				}
				for _, tag := range hbSubsetFontTables {
					e, a := es[tag], as[tag]
					if tag == "head" {
						e, a = stripHBSubsetHeadDump(e), stripHBSubsetHeadDump(a)
					}
					if e != a {
						c.tabBad = append(c.tabBad, tag)
						st.tables[tag]++
					}
				}
				if len(c.tabBad) > 0 {
					st.tabCases++
					t.Logf("TABLES %s: %s differ", c.label(), strings.Join(c.tabBad, ","))
				}
				if (len(c.badTabs) > 0 || c.cffBad || len(c.tabBad) > 0) && diffDir != "" {
					prefix := filepath.Join(diffDir, fmt.Sprintf("%s.%04d", c.suite, i))
					_ = os.WriteFile(prefix+".expected.txt", exp, 0o644)
					_ = os.WriteFile(prefix+".actual.txt", act, 0o644)
				}
			}
		}
		if !c.failed() {
			st.passed++
			continue
		}
		st.failed++
		if c.err != "" {
			st.errs++
		}
		if len(c.badTabs) > 0 {
			st.layout++
			for _, tag := range c.badTabs {
				st.tables[tag]++
			}
		}
		for _, tag := range c.rawBad {
			st.tables[strings.TrimSpace(tag.String())]++
		}
		if c.shapeErr != "" {
			st.shape++
		}
		var why []string
		if c.err != "" {
			why = append(why, c.err)
		}
		if len(c.badTabs) > 0 {
			why = append(why, "layout differs: "+strings.Join(c.badTabs, ","))
		}
		if len(c.rawBad) > 0 {
			var tags []string
			for _, tag := range c.rawBad {
				tags = append(tags, strings.TrimSpace(tag.String()))
			}
			why = append(why, "tables differ: "+strings.Join(tags, ","))
		}
		if c.shapeErr != "" {
			why = append(why, "shape: "+c.shapeErr)
		}
		t.Logf("FAIL %s: %s", c.label(), strings.Join(why, "; "))
	}

	sorted := append([]string(nil), names...)
	sort.Strings(sorted)

	if os.Getenv("HB_TABLE_OUTPUT") == "1" {
		all := stats{tables: make(map[string]int)}
		t.Logf("\n| Suite | Cases | Passed | Failed | Layout | GSUB | GPOS | GDEF | name | post | Shape | Error | Skipped | Plan | CFF | CFF bytes | Tables |")
		t.Logf("|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|")
		for _, name := range sorted {
			st := perFile[name]
			all.total += st.total
			all.passed += st.passed
			all.failed += st.failed
			all.layout += st.layout
			all.shape += st.shape
			all.errs += st.errs
			all.skipped += st.skipped
			all.plan += st.plan
			all.cff += st.cff
			all.cffBytes += st.cffBytes
			all.tabCases += st.tabCases
			for tag, n := range st.tables {
				all.tables[tag] += n
			}
			t.Logf("| %s | %d | %d | %d | %d | %d | %d | %d | %d | %d | %d | %d | %d | %d | %d | %d | %d |", name,
				st.total, st.passed, st.failed, st.layout, st.tables["GSUB"], st.tables["GPOS"], st.tables["GDEF"],
				st.tables["name"], st.tables["post"], st.shape, st.errs, st.skipped, st.plan, st.cff, st.cffBytes, st.tabCases)
		}
		t.Logf("| **total** | %d | %d | %d | %d | %d | %d | %d | %d | %d | %d | %d | %d | %d | %d | %d | %d |",
			all.total, all.passed, all.failed, all.layout, all.tables["GSUB"], all.tables["GPOS"], all.tables["GDEF"],
			all.tables["name"], all.tables["post"], all.shape, all.errs, all.skipped, all.plan, all.cff, all.cffBytes, all.tabCases)
		var varTabs []string
		for _, tag := range hbSubsetFontTables {
			if n := all.tables[tag]; n > 0 {
				varTabs = append(varTabs, fmt.Sprintf("%s %d", tag, n))
			}
		}
		t.Logf("Tables: %s", strings.Join(varTabs, ", "))
	}

	for _, name := range sorted {
		got, known := perFile[name].failed, hbSubsetKnownFailures[name]
		if got > known {
			t.Errorf("REGRESSION in %s: %d failures (known: %d)", name, got, known)
		} else if got < known {
			t.Logf("PROGRESS in %s: %d failures (known: %d), update hbSubsetKnownFailures", name, got, known)
		}
		got, known = perFile[name].cff, hbSubsetCFFKnownFailures[name]
		if got > known {
			t.Errorf("CFF REGRESSION in %s: %d CFF mismatches (known: %d)", name, got, known)
		} else if got < known {
			t.Logf("CFF PROGRESS in %s: %d CFF mismatches (known: %d), update hbSubsetCFFKnownFailures", name, got, known)
		}
		got, known = perFile[name].tabCases, hbSubsetTablesKnownFailures[name]
		if got > known {
			t.Errorf("TABLES REGRESSION in %s: %d table mismatches (known: %d)", name, got, known)
		} else if got < known {
			t.Logf("TABLES PROGRESS in %s: %d table mismatches (known: %d), update hbSubsetTablesKnownFailures", name, got, known)
		}
		got, known = perFile[name].plan, hbSubsetPlanKnownFailures[name]
		if got > known {
			t.Errorf("PLAN REGRESSION in %s: %d plan mismatches (known: %d)", name, got, known)
		} else if got < known {
			t.Logf("PLAN PROGRESS in %s: %d plan mismatches (known: %d), update hbSubsetPlanKnownFailures", name, got, known)
		}
	}
}
