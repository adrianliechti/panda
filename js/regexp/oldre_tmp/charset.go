package oldre_tmp

import (
	"sort"
	"strings"
	"sync"
	"unicode"
)

type rng struct{ lo, hi rune }

// charSet is a set of code points (sorted, merged ranges) plus, in v-mode,
// a set of multi-character strings.
type charSet struct {
	ranges []rng
	strs   [][]rune // strings of length != 1 (sorted by length, descending)
	name   string   // used temporarily for named backreferences
}

func (s *charSet) addRange(lo, hi rune) { s.ranges = append(s.ranges, rng{lo, hi}) }

func (s *charSet) addString(r []rune) {
	if len(r) == 1 {
		s.addRange(r[0], r[0])
		return
	}
	for _, x := range s.strs {
		if string(x) == string(r) {
			return
		}
	}
	s.strs = append(s.strs, append([]rune(nil), r...))
}

func (s *charSet) addSet(o *charSet) {
	s.ranges = append(s.ranges, o.ranges...)
	for _, x := range o.strs {
		s.addString(x)
	}
}

func (s *charSet) normalize() {
	if len(s.ranges) > 1 {
		sort.Slice(s.ranges, func(i, j int) bool { return s.ranges[i].lo < s.ranges[j].lo })
		out := s.ranges[:1]
		for _, r := range s.ranges[1:] {
			last := &out[len(out)-1]
			if r.lo <= last.hi+1 {
				if r.hi > last.hi {
					last.hi = r.hi
				}
				continue
			}
			out = append(out, r)
		}
		s.ranges = out
	}
	sort.SliceStable(s.strs, func(i, j int) bool { return len(s.strs[i]) > len(s.strs[j]) })
}

func (s *charSet) contains(c rune) bool {
	rs := s.ranges
	i := sort.Search(len(rs), func(i int) bool { return rs[i].hi >= c })
	return i < len(rs) && rs[i].lo <= c
}

func (s *charSet) complement() *charSet {
	s.normalize()
	out := &charSet{}
	next := rune(0)
	for _, r := range s.ranges {
		if r.lo > next {
			out.ranges = append(out.ranges, rng{next, r.lo - 1})
		}
		next = r.hi + 1
	}
	if next <= 0x10ffff {
		out.ranges = append(out.ranges, rng{next, 0x10ffff})
	}
	return out
}

func (s *charSet) intersect(o *charSet) *charSet {
	s.normalize()
	o.normalize()
	out := &charSet{}
	i, j := 0, 0
	for i < len(s.ranges) && j < len(o.ranges) {
		a, b := s.ranges[i], o.ranges[j]
		lo := max(a.lo, b.lo)
		hi := min(a.hi, b.hi)
		if lo <= hi {
			out.ranges = append(out.ranges, rng{lo, hi})
		}
		if a.hi < b.hi {
			i++
		} else {
			j++
		}
	}
	for _, x := range s.strs {
		for _, y := range o.strs {
			if string(x) == string(y) {
				out.strs = append(out.strs, x)
			}
		}
	}
	return out
}

func (s *charSet) subtract(o *charSet) *charSet {
	out := s.intersect(o.complement())
	for _, x := range s.strs {
		found := false
		for _, y := range o.strs {
			if string(x) == string(y) {
				found = true
			}
		}
		if !found {
			out.strs = append(out.strs, x)
		}
	}
	return out
}

func digitSet() *charSet { return &charSet{ranges: []rng{{'0', '9'}}} }

func wordSet() *charSet {
	return &charSet{ranges: []rng{{'0', '9'}, {'A', 'Z'}, {'_', '_'}, {'a', 'z'}}}
}

func spaceSet() *charSet {
	s := &charSet{}
	for _, c := range []rune{9, 10, 11, 12, 13, 32, 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff} {
		s.addRange(c, c)
	}
	s.addRange(0x2000, 0x200a)
	s.normalize()
	return s
}

var tableCache sync.Map // *unicode.RangeTable -> []rng

func tableRanges(t *unicode.RangeTable) []rng {
	if v, ok := tableCache.Load(t); ok {
		return v.([]rng)
	}
	var out []rng
	add := func(lo, hi, stride rune) {
		if stride == 1 {
			out = append(out, rng{lo, hi})
			return
		}
		for c := lo; c <= hi; c += stride {
			out = append(out, rng{c, c})
		}
	}
	for _, r := range t.R16 {
		add(rune(r.Lo), rune(r.Hi), rune(r.Stride))
	}
	for _, r := range t.R32 {
		add(rune(r.Lo), rune(r.Hi), rune(r.Stride))
	}
	s := &charSet{ranges: out}
	s.normalize()
	tableCache.Store(t, s.ranges)
	return s.ranges
}

func setFromTables(ts ...*unicode.RangeTable) *charSet {
	s := &charSet{}
	for _, t := range ts {
		s.ranges = append(s.ranges, tableRanges(t)...)
	}
	s.normalize()
	return s
}

var categoryAliases = map[string]string{
	"Letter": "L", "Cased_Letter": "LC", "Uppercase_Letter": "Lu", "Lowercase_Letter": "Ll", "Titlecase_Letter": "Lt",
	"Modifier_Letter": "Lm", "Other_Letter": "Lo", "Mark": "M", "Combining_Mark": "M", "Nonspacing_Mark": "Mn",
	"Spacing_Mark": "Mc", "Enclosing_Mark": "Me", "Number": "N", "Decimal_Number": "Nd", "digit": "Nd",
	"Letter_Number": "Nl", "Other_Number": "No", "Punctuation": "P", "punct": "P", "Connector_Punctuation": "Pc",
	"Dash_Punctuation": "Pd", "Open_Punctuation": "Ps", "Close_Punctuation": "Pe", "Initial_Punctuation": "Pi",
	"Final_Punctuation": "Pf", "Other_Punctuation": "Po", "Symbol": "S", "Math_Symbol": "Sm", "Currency_Symbol": "Sc",
	"Modifier_Symbol": "Sk", "Other_Symbol": "So", "Separator": "Z", "Space_Separator": "Zs", "Line_Separator": "Zl",
	"Paragraph_Separator": "Zp", "Other": "C", "Control": "Cc", "cntrl": "Cc", "Format": "Cf", "Surrogate": "Cs",
	"Private_Use": "Co", "Unassigned": "Cn",
}

var scriptAliases = map[string]string{
	"Adlm": "Adlam", "Arab": "Arabic", "Armn": "Armenian", "Bali": "Balinese", "Beng": "Bengali", "Bopo": "Bopomofo",
	"Brai": "Braille", "Cher": "Cherokee", "Copt": "Coptic", "Qaac": "Coptic", "Cyrl": "Cyrillic", "Deva": "Devanagari",
	"Ethi": "Ethiopic", "Geor": "Georgian", "Glag": "Glagolitic", "Goth": "Gothic", "Grek": "Greek", "Gujr": "Gujarati",
	"Guru": "Gurmukhi", "Hang": "Hangul", "Hani": "Han", "Hebr": "Hebrew", "Hira": "Hiragana", "Kana": "Katakana",
	"Khmr": "Khmer", "Knda": "Kannada", "Laoo": "Lao", "Latn": "Latin", "Mlym": "Malayalam", "Mong": "Mongolian",
	"Mymr": "Myanmar", "Orya": "Oriya", "Runr": "Runic", "Sinh": "Sinhala", "Syrc": "Syriac", "Taml": "Tamil",
	"Telu": "Telugu", "Thaa": "Thaana", "Thai": "Thai", "Tibt": "Tibetan", "Zinh": "Inherited", "Qaai": "Inherited",
	"Zyyy": "Common", "Zzzz": "Unknown", "Ogam": "Ogham", "Linb": "Linear_B", "Ital": "Old_Italic", "Dsrt": "Deseret",
}

var binaryAliases = map[string]string{
	"Alpha": "Alphabetic", "WSpace": "White_Space", "space": "White_Space", "Upper": "Uppercase", "Lower": "Lowercase",
	"Hex": "Hex_Digit", "AHex": "ASCII_Hex_Digit", "IDS": "ID_Start", "IDC": "ID_Continue", "Dash": "Dash",
	"Ideo": "Ideographic", "QMark": "Quotation_Mark", "Term": "Terminal_Punctuation", "STerm": "Sentence_Terminal",
	"Dia": "Diacritic", "Ext": "Extender", "Math": "Math", "NChar": "Noncharacter_Code_Point", "VS": "Variation_Selector",
	"Join_C": "Join_Control", "Bidi_C": "Bidi_Control", "DI": "Default_Ignorable_Code_Point", "RI": "Regional_Indicator",
	"Pat_Syn": "Pattern_Syntax", "Pat_WS": "Pattern_White_Space", "XIDS": "XID_Start", "XIDC": "XID_Continue",
	"CI": "Case_Ignorable", "Cased": "Cased", "SD": "Soft_Dotted", "Dep": "Deprecated", "UIdeo": "Unified_Ideograph",
	"EPres": "Emoji_Presentation", "EMod": "Emoji_Modifier", "EBase": "Emoji_Modifier_Base", "EComp": "Emoji_Component",
	"ExtPict": "Extended_Pictographic",
}

// lookupProperty resolves \p{...} bodies; strs reports a property of
// strings (v-mode only; unsupported ones return nil).
func lookupProperty(body string, vmode bool) (*charSet, bool) {
	name, value, hasEq := strings.Cut(body, "=")
	if hasEq {
		switch name {
		case "General_Category", "gc":
			return generalCategory(value), false
		case "Script", "sc", "Script_Extensions", "scx":
			if a, ok := scriptAliases[value]; ok {
				value = a
			}
			if t, ok := unicode.Scripts[value]; ok {
				return setFromTables(t), false
			}
		}
		return nil, false
	}
	if s := generalCategory(body); s != nil {
		return s, false
	}
	if a, ok := binaryAliases[body]; ok {
		body = a
	}
	switch body {
	case "Any":
		return &charSet{ranges: []rng{{0, 0x10ffff}}}, false
	case "ASCII":
		return &charSet{ranges: []rng{{0, 0x7f}}}, false
	case "Assigned":
		return generalCategory("Cn").complement(), false
	case "Alphabetic":
		return setFromTables(unicode.L, unicode.Nl, unicode.Other_Alphabetic), false
	case "Uppercase":
		return setFromTables(unicode.Lu, unicode.Other_Uppercase), false
	case "Lowercase":
		return setFromTables(unicode.Ll, unicode.Other_Lowercase), false
	case "ID_Start":
		s := setFromTables(unicode.L, unicode.Nl, unicode.Other_ID_Start)
		return s.subtract(setFromTables(unicode.Pattern_Syntax, unicode.Pattern_White_Space)), false
	case "ID_Continue":
		s := setFromTables(unicode.L, unicode.Nl, unicode.Other_ID_Start, unicode.Mn, unicode.Mc, unicode.Nd, unicode.Pc, unicode.Other_ID_Continue)
		return s.subtract(setFromTables(unicode.Pattern_Syntax, unicode.Pattern_White_Space)), false
	case "Cased":
		return setFromTables(unicode.Lu, unicode.Ll, unicode.Lt, unicode.Other_Uppercase, unicode.Other_Lowercase), false
	case "Math":
		return setFromTables(unicode.Sm, unicode.Other_Math), false
	case "Default_Ignorable_Code_Point":
		return setFromTables(unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector), false
	}
	if t, ok := unicode.Properties[body]; ok {
		return setFromTables(t), false
	}
	if vmode {
		switch body {
		case "RGI_Emoji", "Basic_Emoji", "Emoji_Keycap_Sequence", "RGI_Emoji_Flag_Sequence",
			"RGI_Emoji_Modifier_Sequence", "RGI_Emoji_Tag_Sequence", "RGI_Emoji_ZWJ_Sequence":
			return nil, true
		}
	}
	return nil, false
}

func generalCategory(v string) *charSet {
	if a, ok := categoryAliases[v]; ok {
		v = a
	}
	switch v {
	case "LC":
		return setFromTables(unicode.Lu, unicode.Ll, unicode.Lt)
	case "Cn":
		// unassigned: complement of all categories
		all := &charSet{}
		for _, t := range unicode.Categories {
			all.ranges = append(all.ranges, tableRanges(t)...)
		}
		all.normalize()
		return all.complement()
	case "C":
		s := setFromTables(unicode.Cc, unicode.Cf, unicode.Cs, unicode.Co)
		s.addSet(generalCategory("Cn"))
		s.normalize()
		return s
	}
	if t, ok := unicode.Categories[v]; ok {
		return setFromTables(t)
	}
	return nil
}
