package reportfield

import (
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/KazuhaHub/StockAnalysisPrediction-Report-Portal/internal/cardformula"
)

// Hit is the outcome of running a field's rule on one report.
type Hit struct {
	OK    bool
	Value string // canonical, as NormalizeValue returns it
	At    string // "<section>:<line>": the heading the line sits under and its 1-based line in the body
	Line  string // the matched line, trimmed, for the reader's link and the dry run
	// Miss says why nothing was taken, for the dry run: no_section, no_line, no_value, invalid_value.
	Miss string
}

// Reasons a rule took nothing.
const (
	MissNoSection    = "no_section"
	MissNoLine       = "no_line"
	MissNoValue      = "no_value"
	MissInvalidValue = "invalid_value"
)

var (
	headingRe = regexp.MustCompile(`^\s{0,3}#{1,6}\s+(.*?)\s*#*\s*$`)
	// A number as reports write it: an optional sign, digits with thousands separators, decimals,
	// and an optional percent sign (ASCII or full-width) right after it.
	numberRe = regexp.MustCompile(`[+\-\x{2212}]?\d[\d,]*(?:\.\d+)?\s?[%\x{ff05}]?`)
	dateRe   = regexp.MustCompile(`\d{4}-\d{2}-\d{2}`)
	// Where a label ends and its value begins.
	colonRe = regexp.MustCompile(`[:\x{ff1a}]`)
)

// Extract runs f's rule on a report's Markdown. The first line that yields a valid value wins;
// a line that matches the rule but holds no valid value is remembered as the reason for a miss.
func Extract(f Field, md string) Hit {
	if f.Rule == nil {
		return Hit{Miss: MissNoLine}
	}
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	switch f.Rule.Kind {
	case RuleLabel:
		return extractLabel(f, lines)
	case RuleRegex:
		re, err := regexp.Compile(f.Rule.Pattern)
		if err != nil || re.NumSubexp() != 1 {
			return Hit{Miss: MissNoLine}
		}
		return extractRegex(f, re, lines)
	}
	return Hit{Miss: MissNoLine}
}

// section tracks the heading each line sits under.
type section struct {
	title string
	level int
}

func headingOf(line string) (string, int, bool) {
	m := headingRe.FindStringSubmatch(line)
	if m == nil {
		return "", 0, false
	}
	level := strings.Count(strings.SplitN(strings.TrimSpace(line), " ", 2)[0], "#")
	return stripMarkup(m[1]), level, true
}

// stripMarkup removes the emphasis and code marks a report puts around a label, so a bold label
// still matches the plain text of a rule.
func stripMarkup(s string) string {
	return strings.TrimSpace(strings.NewReplacer("**", "", "__", "", "`", "").Replace(s))
}

func extractLabel(f Field, lines []string) Hit {
	r := f.Rule
	inSection := r.Section == ""
	sectionLevel := 0
	sectionTitle := ""
	sawSection := r.Section == ""
	var miss Hit
	miss.Miss = MissNoLine
	for i, raw := range lines {
		if title, level, ok := headingOf(raw); ok {
			if r.Section != "" {
				if strings.Contains(title, r.Section) {
					inSection, sectionLevel, sectionTitle, sawSection = true, level, title, true
					continue
				}
				// A heading at the section's level or above ends it; a deeper one is inside it.
				if inSection && level <= sectionLevel {
					inSection = false
				}
			} else {
				sectionTitle = title
			}
			continue
		}
		if !inSection {
			continue
		}
		line := stripMarkup(raw)
		if !strings.Contains(line, r.Contains) {
			continue
		}
		// Read only after the label, so a number inside the label (a "3-month target" label) is not
		// taken for the value.
		rest := line[strings.Index(line, r.Contains)+len(r.Contains):]
		value, ok := takeValue(f, rest)
		hit := Hit{At: sectionTitle + ":" + strconv.Itoa(i+1), Line: strings.TrimSpace(line)}
		if !ok {
			if miss.Miss == MissNoLine {
				hit.Miss = value // the reason
				miss = hit
			}
			continue
		}
		hit.OK, hit.Value = true, value
		return hit
	}
	if !sawSection {
		return Hit{Miss: MissNoSection}
	}
	return miss
}

// takeValue reads the value a label line carries, as the field's type wants it. On failure the
// first result is the miss reason.
func takeValue(f Field, rest string) (string, bool) {
	// The value is what follows the line's first colon after the rule's text, so the rest of a
	// longer label (and any number in it, like a bracketed "3 months") is not read as the value.
	// A line without a colon is read right after the rule's text.
	after := strings.TrimSpace(rest)
	if loc := colonRe.FindStringIndex(after); loc != nil {
		after = strings.TrimSpace(after[loc[1]:])
	}
	switch f.Type {
	case cardformula.TypePrice, cardformula.TypeNumber, cardformula.TypeRatio:
		m := numberRe.FindString(after)
		if m == "" {
			return MissNoValue, false
		}
		m = strings.ReplaceAll(strings.ReplaceAll(m, " ", ""), "−", "-")
		if f.Type != cardformula.TypeRatio && (strings.HasSuffix(m, "%") || strings.HasSuffix(m, "％")) {
			return MissInvalidValue, false // a percent where a price or number was asked for
		}
		v, ok := NormalizeValue(f, m)
		if !ok {
			return MissInvalidValue, false
		}
		return v, true
	case cardformula.TypeDate:
		m := dateRe.FindString(after)
		if m == "" {
			return MissNoValue, false
		}
		v, ok := NormalizeValue(f, m)
		if !ok {
			return MissInvalidValue, false
		}
		return v, true
	case cardformula.TypeEnum:
		word := firstWord(after)
		if word == "" {
			return MissNoValue, false
		}
		v, ok := NormalizeValue(f, word)
		if !ok {
			return MissInvalidValue, false
		}
		return v, true
	case cardformula.TypeText:
		text := strings.TrimSpace(after)
		if text == "" {
			return MissNoValue, false
		}
		if utf8.RuneCountInString(text) > MaxExtractedRunes {
			text = string([]rune(text)[:MaxExtractedRunes])
		}
		v, ok := NormalizeValue(f, text)
		if !ok {
			return MissInvalidValue, false
		}
		return v, true
	}
	return MissInvalidValue, false
}

// firstWord cuts a value at the first bracket, punctuation or space, so a rating followed by a
// bracketed note reads as the rating. An enum then needs an exact match: a value with an extra
// qualifier in front is not the plain value.
func firstWord(s string) string {
	s = strings.TrimSpace(s)
	end := strings.IndexFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsPunct(r) || strings.ContainsRune("<>", r) // brackets of every width are punctuation already
	})
	if end == 0 {
		return ""
	}
	if end > 0 {
		s = s[:end]
	}
	return s
}

func extractRegex(f Field, re *regexp.Regexp, lines []string) Hit {
	sectionTitle := ""
	miss := Hit{Miss: MissNoLine}
	for i, raw := range lines {
		if title, _, ok := headingOf(raw); ok {
			sectionTitle = title
		}
		m := re.FindStringSubmatch(raw)
		if m == nil {
			continue
		}
		hit := Hit{At: sectionTitle + ":" + strconv.Itoa(i+1), Line: strings.TrimSpace(stripMarkup(raw))}
		capture := strings.TrimSpace(m[1])
		if capture == "" {
			if miss.Miss == MissNoLine {
				hit.Miss = MissNoValue
				miss = hit
			}
			continue
		}
		if f.Type == cardformula.TypeText && utf8.RuneCountInString(capture) > MaxExtractedRunes {
			capture = string([]rune(capture)[:MaxExtractedRunes])
		}
		v, ok := NormalizeValue(f, strings.ReplaceAll(capture, "−", "-"))
		if !ok {
			if miss.Miss == MissNoLine {
				hit.Miss = MissInvalidValue
				miss = hit
			}
			continue
		}
		hit.OK, hit.Value = true, v
		return hit
	}
	return miss
}
