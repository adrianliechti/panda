package htmlparse

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// PseudoAttributes parses processing instruction data as xml-stylesheet
// pseudo-attributes (https://www.w3.org/TR/xml-stylesheet/#dt-parsing),
// the PseudoAtts production with CharRefs and the predefined entities
// resolved in values. It returns nil when data does not match or names an
// attribute twice.
func PseudoAttributes(data string) []Attribute {
	out := []Attribute{}
	i := 0
	skipS := func() bool {
		start := i
		for i < len(data) && isXMLSpace(data[i]) {
			i++
		}
		return i > start
	}
	sawS := skipS()
	for i < len(data) {
		if len(out) > 0 && !sawS {
			return nil
		}
		start := i
		for i < len(data) {
			r, size := utf8.DecodeRuneInString(data[i:])
			if r == utf8.RuneError && size <= 1 || i == start && !IsXMLNameStartChar(r) || !IsXMLNameChar(r) {
				break
			}
			i += size
		}
		if i == start {
			return nil
		}
		name := data[start:i]
		skipS()
		if i >= len(data) || data[i] != '=' {
			return nil
		}
		i++
		skipS()
		if i >= len(data) || data[i] != '"' && data[i] != '\'' {
			return nil
		}
		q := data[i]
		i++
		var val strings.Builder
		for {
			if i >= len(data) || data[i] == '<' {
				return nil
			}
			if data[i] == q {
				i++
				break
			}
			if data[i] == '&' {
				s, n := pseudoAttrRef(data[i:])
				if n == 0 {
					return nil
				}
				val.WriteString(s)
				i += n
				continue
			}
			r, size := utf8.DecodeRuneInString(data[i:])
			if r == utf8.RuneError && size <= 1 || !IsXMLChar(r) {
				return nil
			}
			val.WriteString(data[i : i+size])
			i += size
		}
		for _, a := range out {
			if a.Key == name {
				return nil
			}
		}
		out = append(out, Attribute{Key: name, Val: val.String()})
		sawS = skipS()
	}
	return out
}

func isXMLSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\r' }

// pseudoAttrRef parses the CharRef or predefined entity reference at the
// start of s, returning its replacement text and length (0 when malformed).
func pseudoAttrRef(s string) (string, int) {
	for _, e := range [...]struct{ ref, text string }{
		{"&amp;", "&"}, {"&lt;", "<"}, {"&gt;", ">"}, {"&quot;", `"`}, {"&apos;", "'"},
	} {
		if strings.HasPrefix(s, e.ref) {
			return e.text, len(e.ref)
		}
	}
	if !strings.HasPrefix(s, "&#") {
		return "", 0
	}
	digits, base := s[2:], 10
	if strings.HasPrefix(digits, "x") {
		digits, base = digits[1:], 16
	}
	end := strings.IndexByte(digits, ';')
	if end <= 0 {
		return "", 0
	}
	for _, c := range digits[:end] {
		if !('0' <= c && c <= '9' || base == 16 && ('a' <= c && c <= 'f' || 'A' <= c && c <= 'F')) {
			return "", 0
		}
	}
	v, err := strconv.ParseUint(digits[:end], base, 32)
	if err != nil || v > utf8.MaxRune || !IsXMLChar(rune(v)) {
		return "", 0
	}
	return string(rune(v)), len(s) - len(digits) + end + 1
}

// IsXMLChar reports whether r matches XML's Char production.
func IsXMLChar(r rune) bool {
	switch {
	case r == 0x9 || r == 0xA || r == 0xD:
		return true
	case r < 0x20:
		return false
	case r <= 0xD7FF:
		return true
	case r < 0xE000:
		return false
	case r <= 0xFFFD:
		return true
	case r < 0x10000:
		return false
	}
	return r <= 0x10FFFF
}

// IsXMLNameStartChar reports whether r matches XML's NameStartChar.
func IsXMLNameStartChar(r rune) bool {
	switch {
	case r < 0x80:
		return r == ':' || r == '_' || ('A' <= r && r <= 'Z') || ('a' <= r && r <= 'z')
	case r >= 0xC0 && r <= 0xD6, r >= 0xD8 && r <= 0xF6, r >= 0xF8 && r <= 0x2FF,
		r >= 0x370 && r <= 0x37D, r >= 0x37F && r <= 0x1FFF, r >= 0x200C && r <= 0x200D,
		r >= 0x2070 && r <= 0x218F, r >= 0x2C00 && r <= 0x2FEF, r >= 0x3001 && r <= 0xD7FF,
		r >= 0xF900 && r <= 0xFDCF, r >= 0xFDF0 && r <= 0xFFFD, r >= 0x10000 && r <= 0xEFFFF:
		return true
	}
	return false
}

// IsXMLNameChar reports whether r matches XML's NameChar.
func IsXMLNameChar(r rune) bool {
	if IsXMLNameStartChar(r) {
		return true
	}
	switch {
	case r < 0x80:
		return r == '-' || r == '.' || ('0' <= r && r <= '9')
	case r == 0xB7, r >= 0x300 && r <= 0x36F, r >= 0x203F && r <= 0x2040:
		return true
	}
	return false
}
