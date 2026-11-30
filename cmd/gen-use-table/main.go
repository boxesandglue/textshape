// Command gen-use-table generates the USE (Universal Shaping Engine)
// category table from Unicode data.
//
// HarfBuzz equivalent: gen-use-table.py (the classification is a port of
// it, the output a sorted range table instead of packTab arrays).
//
// Usage (from the textshape directory):
//
//	go run ./cmd/gen-use-table \
//	    cmd/gen-use-table/IndicSyllabicCategory.txt \
//	    cmd/gen-use-table/IndicPositionalCategory.txt \
//	    cmd/gen-use-table/ArabicShaping.txt \
//	    DerivedCoreProperties.txt UnicodeData.txt \
//	    cmd/gen-use-table/Blocks.txt cmd/gen-use-table/Scripts.txt \
//	    cmd/gen-use-table/IndicSyllabicCategory-Additional.txt \
//	    cmd/gen-use-table/IndicPositionalCategory-Additional.txt > ot/use_table.go
//
// The files in cmd/gen-use-table are the versions HarfBuzz main used for
// its table (Unicode 18.0.0). DerivedCoreProperties.txt and UnicodeData.txt
// are too large to keep here, download the same versions:
//
//	https://www.unicode.org/Public/17.0.0/ucd/DerivedCoreProperties.txt
//	https://www.unicode.org/Public/18.0.0/ucd/UnicodeData.txt
//
// The two -Additional files are Microsoft's USE override data, vendored from
// HarfBuzz src/ms-use/ (MIT licensed, see ms-use-COPYING).
package main

import (
	"bufio"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
)

// disabledScripts are the scripts with their own shaper.
// HarfBuzz equivalent: DISABLED_SCRIPTS in gen-use-table.py
var disabledScripts = map[string]bool{
	"Arabic":    true,
	"Lao":       true,
	"Samaritan": true,
	"Syriac":    true,
	"Thai":      true,
}

// Indices of the merged properties of a codepoint.
const (
	pUISC = iota
	pUIPC
	pAJT
	pUDI
	pUGC
	pBlock
	pScript
	numProps
)

var defaults = [numProps]string{"Other", "Not_Applicable", "jt_X", "", "Cn", "No_Block", "Unknown"}

func main() {
	if len(os.Args) != 10 {
		fmt.Fprintln(os.Stderr, "usage: gen-use-table IndicSyllabicCategory.txt IndicPositionalCategory.txt ArabicShaping.txt DerivedCoreProperties.txt UnicodeData.txt Blocks.txt Scripts.txt IndicSyllabicCategory-Additional.txt IndicPositionalCategory-Additional.txt")
		os.Exit(1)
	}
	files := os.Args[1:]

	var headers [][]string
	var unicodeData [9]map[uint32]string
	for i := range unicodeData {
		unicodeData[i] = map[uint32]string{}
	}
	for i, name := range files {
		h, err := readFile(name, i, unicodeData[:])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		switch {
		case i == 4:
		case i >= 7:
			headers = append(headers, h)
		default:
			headers = append(headers, h[:2])
		}
	}
	headers = append(headers, []string{"UnicodeData.txt does not have a header."})

	// Characters that are not in the Unicode Indic files, but that USE
	// gives a class: the generic bases that isBaseOther lists.
	for _, u := range []uint32{0x2015, 0x2022, 0x25FB, 0x25FC, 0x25FD, 0x25FE} {
		unicodeData[pUISC][u] = defaults[pUISC]
	}

	// Merge data into one map.
	combined := map[uint32]*[numProps]string{}
	for i := 0; i < numProps; i++ {
		for u, v := range unicodeData[i] {
			if _, ok := combined[u]; !ok {
				if i >= pUGC && !(i == pUGC && v == "Zs") {
					continue
				}
				d := defaults
				combined[u] = &d
			}
			combined[u][i] = v
		}
	}
	for u, v := range combined {
		if disabledScripts[v[pScript]] {
			delete(combined, u)
		}
	}

	data := map[uint32]string{}
	for u, v := range combined {
		data[u] = mapToUSE(u, v)
	}

	writeTable(headers, data)
}

// readFile reads one UCD file into unicodeData and returns its header
// lines (the first two, or for the -Additional files all lines up to the
// first blank one).
// HarfBuzz equivalent: the file loop of gen-use-table.py
func readFile(name string, i int, unicodeData []map[uint32]string) ([]string, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var header []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	line := 0
	inHeader := true
	for sc.Scan() {
		text := sc.Text()
		line++
		if i != 4 {
			if i >= 7 {
				if inHeader {
					if strings.TrimRight(text, " \t") == "" {
						inHeader = false
					} else {
						header = append(header, strings.TrimRight(text, " \t"))
					}
				}
			} else if line <= 2 {
				header = append(header, text)
			}
		}

		if j := strings.IndexByte(text, '#'); j >= 0 {
			text = text[:j]
		}
		fields := strings.Split(text, ";")
		if len(fields) == 1 {
			continue
		}
		for k := range fields {
			fields[k] = strings.TrimSpace(fields[k])
		}

		uu := strings.Split(fields[0], "..")
		start, err := strconv.ParseUint(uu[0], 16, 32)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %v", name, line, err)
		}
		end := start
		if len(uu) > 1 {
			if end, err = strconv.ParseUint(uu[1], 16, 32); err != nil {
				return nil, fmt.Errorf("%s:%d: %v", name, line, err)
			}
		}

		t := fields[1]
		if i == 2 || i == 4 {
			t = fields[2]
		}
		switch {
		case i == 2:
			t = "jt_" + t
		case i == 3 && t != "Default_Ignorable_Code_Point":
			continue
		case i == 7 && t == "Consonant_Final_Modifier":
			// TODO: https://github.com/MicrosoftDocs/typography-issues/issues/336
			t = "Syllable_Modifier"
		case i == 8 && t == "NA":
			t = "Not_Applicable"
		}

		i0 := i
		if i >= 7 {
			i0 = i - 7
		}
		for u := start; u <= end; u++ {
			unicodeData[i0][uint32(u)] = t
		}
	}
	return header, sc.Err()
}

// props are the properties the classification looks at.
type props struct {
	U    uint32
	UISC string
	UDI  bool
	UGC  string
	AJT  string
}

func in(v string, list ...string) bool {
	for _, l := range list {
		if v == l {
			return true
		}
	}
	return false
}

// The USE categories, gen-use-table.py:224-320 (is_BASE ... is_Word_Joiner).
func isBase(p props) bool {
	return in(p.UISC, "Number", "Consonant", "Consonant_Head_Letter", "Tone_Letter", "Vowel_Independent") ||
		// TODO: https://github.com/MicrosoftDocs/typography-issues/issues/484
		in(p.AJT, "jt_C", "jt_D", "jt_L", "jt_R") && p.UISC != "Joiner" ||
		(p.UGC == "Lo" && in(p.UISC, "Avagraha", "Bindu", "Consonant_Final", "Consonant_Medial",
			"Consonant_Subjoined", "Vowel", "Vowel_Dependent"))
}
func isBaseNum(p props) bool { return p.UISC == "Brahmi_Joining_Number" }
func isBaseOther(p props) bool {
	if p.UISC == "Consonant_Placeholder" {
		return true
	}
	switch p.U {
	case 0x2015, 0x2022, 0x25FB, 0x25FC, 0x25FD, 0x25FE:
		return true
	}
	return false
}
func isCGJ(p props) bool {
	// Also includes VARIATION_SELECTOR and ZWJ
	return p.UISC == "Joiner" || p.UDI && in(p.UGC, "Mc", "Me", "Mn")
}
func isConsFinal(p props) bool {
	return (p.UISC == "Consonant_Final" && p.UGC != "Lo") || p.UISC == "Consonant_Succeeding_Repha"
}
func isConsFinalMod(p props) bool { return p.UISC == "Syllable_Modifier" }
func isConsMed(p props) bool {
	// Consonant_Initial_Postfixed is new in Unicode 11; not in the spec.
	return p.UISC == "Consonant_Medial" && p.UGC != "Lo" || p.UISC == "Consonant_Initial_Postfixed"
}
func isConsMod(p props) bool { return in(p.UISC, "Nukta", "Gemination_Mark", "Consonant_Killer") }
func isConsSub(p props) bool { return p.UISC == "Consonant_Subjoined" && p.UGC != "Lo" }
func isConsWithStacker(p props) bool {
	return p.UISC == "Consonant_With_Stacker"
}
func isHalant(p props) bool { return p.UISC == "Virama" && !isHalantOrVowelModifier(p) }
func isHalantOrVowelModifier(p props) bool {
	// Split off of HALANT
	return p.U == 0x0DCA
}
func isHalantNum(p props) bool        { return p.UISC == "Number_Joiner" }
func isHieroglyph(p props) bool       { return p.UISC == "Hieroglyph" }
func isHieroglyphJoiner(p props) bool { return p.UISC == "Hieroglyph_Joiner" }
func isHieroglyphMirror(p props) bool { return p.UISC == "Hieroglyph_Mirror" }
func isHieroglyphMod(p props) bool    { return p.UISC == "Hieroglyph_Modifier" }
func isHieroglyphSegmentBegin(p props) bool {
	return in(p.UISC, "Hieroglyph_Mark_Begin", "Hieroglyph_Segment_Begin")
}
func isHieroglyphSegmentEnd(p props) bool {
	return in(p.UISC, "Hieroglyph_Mark_End", "Hieroglyph_Segment_End")
}
func isInvisibleStacker(p props) bool {
	// Split off of HALANT
	return p.UISC == "Invisible_Stacker" && !isSakot(p)
}
func isZWNJ(p props) bool { return p.UISC == "Non_Joiner" }
func isOther(p props) bool {
	// Also includes BASE_IND and SYM
	return (p.UGC == "Po" || in(p.UISC, "Consonant_Dead", "Joiner", "Modifying_Letter", "Other")) &&
		!isBase(p) && !isBaseOther(p) && !isCGJ(p) && !isSpace(p) && !isSymMod(p) && !isWordJoiner(p)
}
func isReorderingKiller(p props) bool { return p.UISC == "Reordering_Killer" }
func isRepha(p props) bool {
	return in(p.UISC, "Consonant_Preceding_Repha", "Consonant_Prefixed")
}
func isSakot(p props) bool {
	// Split off of HALANT
	return p.U == 0x1A60
}
func isSpace(p props) bool  { return p.UGC == "Zs" && !isBaseOther(p) }
func isSymMod(p props) bool { return p.UISC == "Symbol_Modifier" }
func isVowel(p props) bool {
	return p.UISC == "Pure_Killer" || p.UGC != "Lo" && in(p.UISC, "Vowel", "Vowel_Dependent")
}
func isVowelMod(p props) bool {
	return in(p.UISC, "Tone_Mark", "Cantillation_Mark", "Register_Shifter", "Visarga") ||
		p.UGC != "Lo" && p.UISC == "Bindu"
}
func isWordJoiner(p props) bool {
	// Also includes Rsv
	switch p.U {
	case 0x115F, 0x1160, 0x3164, 0xFFA0, 0x1BCA0, 0x1BCA1, 0x1BCA2, 0x1BCA3:
		return p.UGC == "Cn"
	}
	return (p.UDI && p.UISC == "Other" && !isCGJ(p)) || p.UGC == "Cn"
}

// useMapping is use_mapping of gen-use-table.py, in its order.
var useMapping = []struct {
	name string
	is   func(props) bool
}{
	{"B", isBase},
	{"N", isBaseNum},
	{"GB", isBaseOther},
	{"CGJ", isCGJ},
	{"F", isConsFinal},
	{"FM", isConsFinalMod},
	{"M", isConsMed},
	{"CM", isConsMod},
	{"SUB", isConsSub},
	{"CS", isConsWithStacker},
	{"H", isHalant},
	{"HVM", isHalantOrVowelModifier},
	{"HN", isHalantNum},
	{"IS", isInvisibleStacker},
	{"G", isHieroglyph},
	{"HM", isHieroglyphMod},
	{"HR", isHieroglyphMirror},
	{"J", isHieroglyphJoiner},
	{"SB", isHieroglyphSegmentBegin},
	{"SE", isHieroglyphSegmentEnd},
	{"ZWNJ", isZWNJ},
	{"O", isOther},
	{"SP", isSpace},
	{"RK", isReorderingKiller},
	{"R", isRepha},
	{"Sk", isSakot},
	{"SM", isSymMod},
	{"V", isVowel},
	{"VM", isVowelMod},
	{"WJ", isWordJoiner},
}

// usePositions is use_positions of gen-use-table.py: the position suffix
// per Indic_Positional_Category. Categories not listed take no suffix.
var usePositions = map[string][]struct {
	suffix string
	uipc   []string
}{
	"F": {
		{"Abv", []string{"Top"}},
		{"Blw", []string{"Bottom"}},
		{"Pst", []string{"Right"}},
	},
	"M": {
		{"Abv", []string{"Top"}},
		{"Blw", []string{"Bottom", "Bottom_And_Left", "Bottom_And_Right"}},
		{"Pst", []string{"Right"}},
		{"Pre", []string{"Left", "Top_And_Bottom_And_Left"}},
	},
	"CM": {
		{"Abv", []string{"Top"}},
		{"Blw", []string{"Bottom", "Overstruck"}},
	},
	"V": {
		{"Abv", []string{"Top", "Top_And_Bottom", "Top_And_Bottom_And_Right", "Top_And_Right"}},
		{"Blw", []string{"Bottom", "Overstruck", "Bottom_And_Right"}},
		{"Pst", []string{"Right"}},
		{"Pre", []string{"Left", "Top_And_Left", "Top_And_Left_And_Right", "Left_And_Right"}},
	},
	"VM": {
		{"Abv", []string{"Top"}},
		{"Blw", []string{"Bottom", "Overstruck"}},
		{"Pst", []string{"Right"}},
		{"Pre", []string{"Left"}},
	},
	"SM": {
		{"Abv", []string{"Top"}},
		{"Blw", []string{"Bottom"}},
	},
	"FM": {
		{"Abv", []string{"Top"}},
		{"Blw", []string{"Bottom"}},
		{"Pst", []string{"Not_Applicable"}},
	},
}

// Categories listed in use_positions with None: no suffix, but positions
// other than Not_Applicable are allowed.
var positionsNone = map[string]bool{
	"H": true, "HM": true, "HR": true, "HVM": true, "IS": true, "B": true, "R": true, "RK": true, "SUB": true,
}

// mapToUSE resolves the USE category of a codepoint.
// HarfBuzz equivalent: map_to_use() in gen-use-table.py
func mapToUSE(u uint32, v *[numProps]string) string {
	uisc, uipc := v[pUISC], v[pUIPC]

	// Resolve Indic_Syllabic_Category

	// TODO: These don't have UISC assigned in Unicode 13.0.0, but have UIPC
	if 0x1CE2 <= u && u <= 0x1CE8 {
		uisc = "Cantillation_Mark"
	}
	// Tibetan:
	// TODO: These don't have UISC assigned in Unicode 13.0.0, but have UIPC
	if 0x0F18 <= u && u <= 0x0F19 || 0x0F3E <= u && u <= 0x0F3F {
		uisc = "Vowel_Dependent"
	}
	// TODO: U+1CED should only be allowed after some of
	// the nasalization marks, maybe only for U+1CE9..U+1CF1.
	if u == 0x1CED {
		uisc = "Tone_Mark"
	}

	p := props{U: u, UISC: uisc, UDI: v[pUDI] != "", UGC: v[pUGC], AJT: v[pAJT]}
	var values []string
	for _, m := range useMapping {
		if m.is(p) {
			values = append(values, m.name)
		}
	}
	if len(values) != 1 {
		fatalf("%#x %s %v %s %s %v", u, uisc, p.UDI, p.UGC, p.AJT, values)
	}
	use := values[0]

	// Resolve Indic_Positional_Category

	// TODO: https://github.com/harfbuzz/harfbuzz/pull/1037
	//  and https://github.com/harfbuzz/harfbuzz/issues/1631
	if u == 0x11302 || u == 0x11303 || u == 0x114C1 {
		uipc = "Top"
	}

	_, hasPositions := usePositions[use]
	if !(uipc == "Not_Applicable" || uipc == "Visual_Order_Left" || u == 0x0F7F || hasPositions || positionsNone[use]) {
		fatalf("%#x %s %s %s %v %s %s", u, uipc, use, uisc, p.UDI, p.UGC, p.AJT)
	}

	if positions, ok := usePositions[use]; ok {
		var suffixes []string
		for _, pos := range positions {
			if in(uipc, pos.uipc...) {
				suffixes = append(suffixes, pos.suffix)
			}
		}
		if len(suffixes) != 1 {
			fatalf("%#x %s %s %s %v %s %s %v", u, uipc, use, uisc, p.UDI, p.UGC, p.AJT, suffixes)
		}
		use += suffixes[0]
	}
	return use
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "gen-use-table: "+format+"\n", args...)
	os.Exit(1)
}

// writeTable prints ot/use_table.go: the codepoints that are not O as
// sorted ranges of equal category, and getUSECategory.
func writeTable(headers [][]string, data map[uint32]string) {
	codepoints := make([]uint32, 0, len(data))
	for u, c := range data {
		if c != "O" {
			codepoints = append(codepoints, u)
		}
	}
	sort.Slice(codepoints, func(i, j int) bool { return codepoints[i] < codepoints[j] })

	type run struct {
		start, end uint32
		cat        string
	}
	var runs []run
	for _, u := range codepoints {
		c := data[u]
		if n := len(runs); n > 0 && runs[n-1].end+1 == u && runs[n-1].cat == c {
			runs[n-1].end = u
			continue
		}
		runs = append(runs, run{u, u, c})
	}

	w := bufio.NewWriter(os.Stdout)
	defer w.Flush()
	fmt.Fprintln(w, "// Code generated by cmd/gen-use-table. DO NOT EDIT.")
	fmt.Fprintln(w, "//")
	fmt.Fprintln(w, "// HarfBuzz equivalent: hb-ot-shaper-use-table.hh (gen-use-table.py), from")
	fmt.Fprintln(w, "// files with these headers:")
	fmt.Fprintln(w, "//")
	for _, h := range headers {
		for _, l := range h {
			fmt.Fprintf(w, "// %s\n", strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "#")))
		}
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "package ot")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "// useCategoryRange is a run of codepoints with the same USE category.")
	fmt.Fprintln(w, "type useCategoryRange struct {")
	fmt.Fprintln(w, "\tstart, end Codepoint")
	fmt.Fprintln(w, "\tcategory   USECategory")
	fmt.Fprintln(w, "}")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "// useCategoryRanges lists the codepoints whose USE category is not O,")
	fmt.Fprintln(w, "// sorted.")
	fmt.Fprintln(w, "var useCategoryRanges = [...]useCategoryRange{")
	for _, r := range runs {
		fmt.Fprintf(w, "\t{0x%04X, 0x%04X, USE_%s},\n", r.start, r.end, r.cat)
	}
	fmt.Fprintln(w, "}")
	fmt.Fprintln(w)
	fmt.Fprintln(w, `// getUSECategory returns the USE category of a codepoint.
// HarfBuzz equivalent: hb_use_get_category() in hb-ot-shaper-use-table.hh
func getUSECategory(cp Codepoint) USECategory {
	lo, hi := 0, len(useCategoryRanges)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		r := &useCategoryRanges[mid]
		switch {
		case cp < r.start:
			hi = mid
		case cp > r.end:
			lo = mid + 1
		default:
			return r.category
		}
	}
	return USE_O
}`)
}
