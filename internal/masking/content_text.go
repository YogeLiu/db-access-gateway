package masking

import (
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
)

var contentLabels = regexp.MustCompile(`(投保人姓名|被保人姓名|身份证号码|身份证号|手机号码|联系电话|手机号|身份证|投保人|被保人|姓名|手机)[\t\r\n\p{Zs}]*[:：=][\t\p{Zs}]*`)
var contentNumbers = regexp.MustCompile(`[0-9]+[xX]?`)

type contentMatch struct {
	start, end int
	kind       string
	hide       bool
}

func (s *contentScanner) freeText(text string, depth int) (string, error) {
	matches, err := s.labeledMatches(text, depth)
	if err != nil {
		return "", err
	}
	numbers, err := s.numberMatches(text)
	if err != nil {
		return "", err
	}
	return s.render(text, dedupeMatches(append(matches, numbers...))), nil
}

func (s *contentScanner) labeledMatches(text string, depth int) ([]contentMatch, error) {
	var matches []contentMatch
	for _, loc := range contentLabels.FindAllStringSubmatchIndex(text, -1) {
		if err := s.ctx.Err(); err != nil {
			return nil, err
		}
		match, err := s.labelValue(text, loc[1], depth)
		if err != nil {
			return nil, err
		}
		match.kind = labelKind(text[loc[2]:loc[3]])
		if match.kind == "phone" && match.start == match.end {
			continue
		}
		matches = append(matches, match)
	}
	return matches, nil
}

func labelKind(label string) string {
	switch {
	case strings.Contains(label, "手机"), label == "联系电话":
		return "phone"
	case strings.HasPrefix(label, "身份证"):
		return "id_card"
	}
	return "name"
}

// labelValue finds the extent of the value after a label: a JSON subtree, a
// quoted string, or plain text up to the next delimiter.
func (s *contentScanner) labelValue(text string, start, depth int) (contentMatch, error) {
	if start < len(text) {
		switch text[start] {
		case '{', '[':
			end, err := s.structuredLabelEnd(text, start, depth)
			return contentMatch{start: start, end: end, hide: true}, err
		case '\'', '"':
			return quotedValue(text, start)
		}
	}
	end := len(text)
	if i := strings.IndexAny(text[start:], ",，;；\r\n\"'"); i >= 0 {
		end = start + i
	}
	return trimmedMatch(text, start, end), nil
}

func quotedValue(text string, open int) (contentMatch, error) {
	end := open + 1
	for end < len(text) && text[end] != text[open] {
		if text[end] == '\\' {
			end++
		}
		end++
	}
	if end >= len(text) {
		return contentMatch{}, errors.New("invalid_json")
	}
	match := trimmedMatch(text, open+1, end)
	value := text[match.start:match.end]
	// Escaped text or encoded structures are not safe to partially expose.
	match.hide = strings.ContainsRune(value, '\\') || strings.HasPrefix(value, "{") || strings.HasPrefix(value, "[")
	return match, nil
}

func trimmedMatch(text string, start, end int) contentMatch {
	value := text[start:end]
	start += len(value) - len(strings.TrimLeftFunc(value, unicode.IsSpace))
	return contentMatch{start: start, end: start + len(strings.TrimSpace(value))}
}

func (s *contentScanner) numberMatches(text string) ([]contentMatch, error) {
	var matches []contentMatch
	for _, loc := range contentNumbers.FindAllStringIndex(text, -1) {
		if err := s.ctx.Err(); err != nil {
			return nil, err
		}
		start, end := loc[0], loc[1]
		if start > 0 && asciiAlphaNumeric(text[start-1]) || end < len(text) && asciiAlphaNumeric(text[end]) {
			continue
		}
		if value := text[start:end]; validContentID(value) {
			matches = append(matches, contentMatch{start: start, end: end, kind: "id_card"})
		} else if isContentPhone(value) {
			matches = append(matches, contentMatch{start: start, end: end, kind: "phone"})
		}
	}
	return matches, nil
}

// dedupeMatches sorts by position and merges identical intervals before
// rendering, so overlap expansion cannot count the same candidate again. The
// sort puts the stricter kind first.
func dedupeMatches(matches []contentMatch) []contentMatch {
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].start != matches[j].start {
			return matches[i].start < matches[j].start
		}
		if matches[i].end != matches[j].end {
			return matches[i].end > matches[j].end
		}
		return contentPriority(matches[i].kind) > contentPriority(matches[j].kind)
	})
	unique := matches[:0]
	for _, candidate := range matches {
		if len(unique) > 0 {
			last := &unique[len(unique)-1]
			if last.start == candidate.start && last.end == candidate.end {
				last.hide = last.hide || candidate.hide
				continue
			}
		}
		unique = append(unique, candidate)
	}
	return unique
}

// render counts every match and hides overlapping ones as a single span.
func (s *contentScanner) render(text string, matches []contentMatch) string {
	var out strings.Builder
	position := 0
	for i := 0; i < len(matches); {
		current := matches[i]
		s.addMatch(current.kind)
		for i++; i < len(matches) && matches[i].start < current.end; i++ {
			current.hide = true
			current.end = max(current.end, matches[i].end)
			s.addMatch(matches[i].kind)
		}
		out.WriteString(text[position:current.start])
		if current.hide {
			out.WriteString(Hidden)
		} else {
			out.WriteString(maskContentValue(text[current.start:current.end], current.kind))
		}
		position = current.end
	}
	out.WriteString(text[position:])
	return out.String()
}

// A labeled object/array is a sensitive subtree, including its internal
// delimiters. A malformed subtree makes the whole cell unsafe to display.
func (s *contentScanner) structuredLabelEnd(text string, start, depth int) (int, error) {
	decoder := json.NewDecoder(strings.NewReader(text[start:]))
	decoder.UseNumber()
	if _, err := s.readJSON(decoder, depth); err != nil {
		return 0, err
	}
	return start + int(decoder.InputOffset()), nil
}

func contentPriority(kind string) int {
	switch kind {
	case "id_card":
		return 3
	case "phone":
		return 2
	default:
		return 1
	}
}

func asciiAlphaNumeric(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isContentPhone(value string) bool {
	if len(value) != 11 || value[0] != '1' || value[1] < '3' || value[1] > '9' {
		return false
	}
	for i := 2; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

func validContentID(value string) bool {
	if len(value) != 18 || value[0] < '1' || value[0] > '9' {
		return false
	}
	weights := [...]int{7, 9, 10, 5, 8, 4, 2, 1, 6, 3, 7, 9, 10, 5, 8, 4, 2}
	sum := 0
	for i, weight := range weights {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
		sum += int(value[i]-'0') * weight
	}
	if _, err := time.Parse("20060102", value[6:14]); err != nil {
		return false
	}
	check := "10X98765432"[sum%11]
	last := value[17]
	if last == 'x' {
		last = 'X'
	}
	return last == check
}
