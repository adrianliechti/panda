package layout

import (
	"math"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/adrianliechti/scout/internal/grapheme"
)

// TextField lays out a control's value or placeholder. Painting, hit
// testing and editing use the same visual lines and insertion points.
type TextField struct {
	Lines             []FieldLine
	LineHeight, Width float64
}

// FieldLine is a visual line without its terminating newline. Offsets
// count UTF-16 units in the original value, as selectionStart does.
type FieldLine struct {
	Text       string
	Start, End int
	stops      []fieldStop
}

type fieldStop struct {
	offset int
	x      float64 // CSS px from the content box's left edge
}

// LineAt puts the caret after a soft wrap at the start of the next line.
func (f *TextField) LineAt(offset int) int {
	return max(0, sort.Search(len(f.Lines), func(i int) bool { return f.Lines[i].Start > offset })-1)
}

func (l FieldLine) stopAt(offset int) int {
	return sort.Search(len(l.stops), func(i int) bool { return l.stops[i].offset >= offset })
}

// XAt returns the position of offset relative to the content box.
func (l FieldLine) XAt(offset int) float64 {
	return l.stops[min(l.stopAt(offset), len(l.stops)-1)].x
}

// OffsetAt returns the nearest insertion point to x in content coordinates.
func (l FieldLine) OffsetAt(x float64) int {
	i := sort.Search(len(l.stops)-1, func(i int) bool {
		return x < (l.stops[i].x+l.stops[i+1].x)/2
	})
	return l.stops[i].offset
}

// Step moves one grapheme or newline in either direction.
func (f *TextField) Step(offset int, forward bool) int {
	i := f.LineAt(offset)
	line := f.Lines[i]
	if !forward {
		if offset == line.Start && i > 0 {
			line = f.Lines[i-1]
		}
		return line.stops[max(0, line.stopAt(offset)-1)].offset
	}
	if offset < line.End {
		return line.stops[line.stopAt(offset+1)].offset
	}
	if i+1 < len(f.Lines) {
		return f.Lines[i+1].Start
	}
	return line.End
}

func (lc *lctx) textField(b *Box, width float64) *TextField {
	st, n := b.Style, b.Node
	multi := isTag(n, "textarea")
	password := false
	if !multi {
		if !isTag(n, "input") {
			return nil
		}
		switch strings.ToLower(strings.TrimSpace(attr(n, "type"))) {
		case "", "text", "search", "email", "tel", "url", "number":
		case "password":
			password = !st.ControlPlaceholder
		default:
			return nil
		}
	}
	m := lc.metrics(st)
	field := &TextField{LineHeight: m.lh}
	wrap := multi && st.WhiteSpace.wraps() && !strings.EqualFold(attr(n, "wrap"), "off")
	run := m.f.NewRun(m.size)
	run.LetterSpacing, run.WordSpacing = st.LetterSpacing, st.WordSpacing
	text := st.ControlText
	start := 0
	// Share backing storage across lines, keeping the initial allocation
	// small for long values with many multi-byte characters.
	stops := make([]fieldStop, 0, min(len(text), 1024)+1)
	for {
		run.Break()
		stops = append(stops, fieldStop{offset: start})
		end, split, splitAt := 0, 0, 0
		prev, prev2 := rune(-1), rune(-1)
		for end < len(text) && text[end] != '\n' {
			cluster := text[end : end+grapheme.Next(text[end:])]
			first, _ := utf8.DecodeRuneInString(cluster)
			if wrap && (prev == ' ' || prev == '\t' || prev == 0x200b || breakBetween(prev2, prev, first, st.WordBreak)) {
				split, splitAt = end, len(stops)
			}
			prev2, prev = prev, first
			last := stops[len(stops)-1]
			x, offset := last.x, last.offset
			for _, r := range cluster {
				offset += utf16.RuneLen(r)
				if !password {
					x += run.Next(r)
				}
			}
			if password {
				x += run.Next('•')
			}
			if wrap && end > 0 && x > width+0.001 && first != ' ' && first != '\t' {
				// Prefer a word boundary. Even an overlong word
				// wraps only between complete grapheme clusters.
				if split > 0 {
					end, stops = split, stops[:splitAt]
				}
				break
			}
			stops = append(stops, fieldStop{offset, x})
			end += len(cluster)
		}
		last := stops[len(stops)-1]
		line := FieldLine{Text: text[:end], Start: start, End: last.offset, stops: stops}
		if password {
			line.Text = strings.Repeat("•", len(stops)-1)
		}
		field.Width = math.Max(field.Width, last.x)
		if st.TextAlign == TextAlignCenter || st.TextAlign == TextAlignRight || st.TextAlign == TextAlignEnd {
			dx := math.Max(0, width-last.x)
			if st.TextAlign == TextAlignCenter {
				dx /= 2
			}
			for i := range stops {
				stops[i].x += dx
			}
		}
		field.Lines = append(field.Lines, line)
		if end == len(text) {
			break
		}
		stops = stops[len(stops):]
		start = line.End
		if text[end] == '\n' {
			end++
			start++
		}
		text = text[end:]
	}
	return field
}
