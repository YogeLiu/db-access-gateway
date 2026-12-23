package masking

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yogel/db-access-gateway/internal/control"
)

const (
	MaxContentBytes      = 256 << 10
	MaxContentQueryBytes = 2 << 20
	maxContentDepth      = 16
	contentHidden        = "******"
)

// ContentMatches counts sensitive values, not characters.
type ContentMatches struct {
	Name     int `json:"name"`      // 姓名命中数
	Phone    int `json:"phone"`     // 手机号命中数
	IDCard   int `json:"id_card"`   // 身份证命中数
	BankCard int `json:"bank_card"` // 银行卡命中数
}

type ContentResult struct {
	MaskedSample string         `json:"masked_sample"` // 完整脱敏结果
	Matches      ContentMatches `json:"matches"`       // 分类命中数
	FullyHidden  bool           `json:"fully_hidden"`  // 是否整段隐藏
	Reason       string         `json:"reason"`        // 整段隐藏原因
}

type contentScanner struct {
	ctx     context.Context
	matches ContentMatches
}

// ApplyContent only returns a completed result. Invalid or excessive input is
// hidden in full; cancellation is propagated so callers withhold the query.
func ApplyContent(ctx context.Context, text string) (ContentResult, error) {
	if err := ctx.Err(); err != nil {
		return ContentResult{}, err
	}
	if len(text) > MaxContentBytes {
		return hiddenContent("size_limit"), nil
	}
	if !utf8.ValidString(text) {
		return hiddenContent("invalid_utf8"), nil
	}
	scanner := contentScanner{ctx: ctx}
	masked, err := scanner.text(text, "", 0)
	if ctx.Err() != nil {
		return ContentResult{}, ctx.Err()
	}
	if err != nil {
		return hiddenContent(err.Error()), nil
	}
	return ContentResult{MaskedSample: masked, Matches: scanner.matches}, nil
}

func hiddenContent(reason string) ContentResult {
	return ContentResult{MaskedSample: contentHidden, FullyHidden: true, Reason: reason}
}

func (s *contentScanner) text(text, parent string, depth int) (string, error) {
	if err := s.ctx.Err(); err != nil {
		return "", err
	}
	trimmed := strings.TrimSpace(text)
	looksJSON := strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") || strings.HasPrefix(trimmed, `"`)
	if !looksJSON && (depth > 0 || !json.Valid([]byte(trimmed)) || validContentID(trimmed) || isContentPhone(trimmed)) {
		return s.freeText(text, depth)
	}
	if looksJSON && depth >= maxContentDepth {
		return "", errors.New("depth_limit")
	}
	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.UseNumber()
	value, err := s.readJSON(decoder, depth)
	if err != nil {
		return "", err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return "", errors.New("invalid_json")
	}
	value, err = s.jsonValue(value, parent, depth)
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", errors.New("invalid_json")
	}
	return string(encoded), nil
}

// Token decoding preserves number precision and rejects duplicate decoded keys
// before a map can overwrite either value.
func (s *contentScanner) readJSON(decoder *json.Decoder, depth int) (any, error) {
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	token, err := decoder.Token()
	if err != nil {
		return nil, errors.New("invalid_json")
	}
	delim, container := token.(json.Delim)
	if !container {
		return token, nil
	}
	if depth >= maxContentDepth {
		return nil, errors.New("depth_limit")
	}
	switch delim {
	case '{':
		object := make(map[string]any)
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return nil, errors.New("invalid_json")
			}
			key, ok := keyToken.(string)
			if !ok {
				return nil, errors.New("invalid_json")
			}
			if _, exists := object[key]; exists {
				return nil, errors.New("duplicate_key")
			}
			object[key], err = s.readJSON(decoder, depth+1)
			if err != nil {
				return nil, err
			}
		}
		if end, err := decoder.Token(); err != nil || end != json.Delim('}') {
			return nil, errors.New("invalid_json")
		}
		return object, nil
	case '[':
		array := make([]any, 0)
		for decoder.More() {
			item, err := s.readJSON(decoder, depth+1)
			if err != nil {
				return nil, err
			}
			array = append(array, item)
		}
		if end, err := decoder.Token(); err != nil || end != json.Delim(']') {
			return nil, errors.New("invalid_json")
		}
		return array, nil
	}
	return nil, errors.New("invalid_json")
}

func (s *contentScanner) jsonValue(value any, parent string, depth int) (any, error) {
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	switch v := value.(type) {
	case map[string]any:
		// Carrier policy lists can name people or products. Only treat entries
		// with an explicit identity field as people; do not propagate to siblings.
		if analyzeContentKey(parent).compact == "policylist" {
			for key := range v {
				if contentExactKind(analyzeContentKey(key).compact) == "id_card" {
					parent = "insured"
					break
				}
			}
		}
		for key, child := range v {
			kind := semanticKind(key, parent)
			if kind != "" && child != nil {
				// An absent phone is not a sensitive value to mask or count.
				if phone, ok := child.(string); kind == "phone" && ok && phone == "" {
					continue
				}
				s.addMatch(kind)
				switch scalar := child.(type) {
				case string:
					v[key] = maskContentValue(scalar, kind)
				case json.Number:
					v[key] = maskContentValue(string(scalar), kind)
				default:
					v[key] = contentHidden
				}
				continue
			}
			if kind == "" && contentExcludedScalar(key, child) {
				continue
			}
			masked, err := s.jsonValue(child, key, depth+1)
			if err != nil {
				return nil, err
			}
			v[key] = masked
		}
		return v, nil
	case []any:
		for i, child := range v {
			masked, err := s.jsonValue(child, parent, depth+1)
			if err != nil {
				return nil, err
			}
			v[i] = masked
		}
		return v, nil
	case string:
		return s.text(v, parent, depth+1)
	default:
		return value, nil
	}
}

func maskContentValue(value, kind string) string {
	if kind == "phone" && value == "" {
		return ""
	}
	if kind == "name" {
		return Apply(value, control.MaskRule{Mode: "name"}).(string)
	}
	prefix, suffix := 3, 4
	if kind == "id_card" {
		prefix = 4
	} else if kind == "bank_card" {
		prefix = 6
	}
	return Apply(value, control.MaskRule{Mode: "partial", KeepPrefix: &prefix, KeepSuffix: &suffix}).(string)
}

func (s *contentScanner) addMatch(kind string) {
	switch kind {
	case "name":
		s.matches.Name++
	case "phone":
		s.matches.Phone++
	case "id_card":
		s.matches.IDCard++
	case "bank_card":
		s.matches.BankCard++
	}
}

var contentLabels = regexp.MustCompile(`(投保人姓名|被保人姓名|身份证号码|身份证号|手机号码|联系电话|手机号|身份证|投保人|被保人|姓名|手机)[\t\r\n\p{Zs}]*[:：=][\t\p{Zs}]*`)
var contentNumbers = regexp.MustCompile(`[0-9]+[xX]?`)

type contentMatch struct {
	start, end int
	kind       string
	hide       bool
}

func (s *contentScanner) freeText(text string, depth int) (string, error) {
	matches := make([]contentMatch, 0)
	for _, loc := range contentLabels.FindAllStringSubmatchIndex(text, -1) {
		if err := s.ctx.Err(); err != nil {
			return "", err
		}
		label := text[loc[2]:loc[3]]
		kind := "name"
		if strings.Contains(label, "手机") || label == "联系电话" {
			kind = "phone"
		} else if strings.HasPrefix(label, "身份证") {
			kind = "id_card"
		}
		start := loc[1]
		end := start
		hide := false
		if start < len(text) && (text[start] == '{' || text[start] == '[') {
			var err error
			end, err = s.structuredLabelEnd(text, start, depth)
			if err != nil {
				return "", err
			}
			hide = true
		} else if start < len(text) && (text[start] == '\'' || text[start] == '"') {
			quote := text[start]
			start++
			end = start
			for end < len(text) && text[end] != quote {
				if text[end] == '\\' {
					end++
				}
				end++
			}
			if end >= len(text) {
				return "", errors.New("invalid_json")
			}
			// Escaped text or encoded structures are not safe to partially expose.
			raw := text[start:end]
			value := strings.TrimSpace(raw)
			start += len(raw) - len(strings.TrimLeftFunc(raw, unicode.IsSpace))
			end = start + len(value)
			hide = strings.ContainsRune(value, '\\') || strings.HasPrefix(value, "{") || strings.HasPrefix(value, "[")
		} else {
			for end < len(text) {
				r, size := utf8.DecodeRuneInString(text[end:])
				if strings.ContainsRune(",，;；\r\n\"'", r) {
					break
				}
				end += size
			}
			value := text[start:end]
			start += len(value) - len(strings.TrimLeftFunc(value, unicode.IsSpace))
			end = start + len(strings.TrimSpace(value))
		}
		if kind == "phone" && start == end {
			continue
		}
		matches = append(matches, contentMatch{start: start, end: end, kind: kind, hide: hide})
	}
	for _, loc := range contentNumbers.FindAllStringIndex(text, -1) {
		if err := s.ctx.Err(); err != nil {
			return "", err
		}
		start, end := loc[0], loc[1]
		if start > 0 && asciiAlphaNumeric(text[start-1]) || end < len(text) && asciiAlphaNumeric(text[end]) {
			continue
		}
		value := text[start:end]
		kind := ""
		if validContentID(value) {
			kind = "id_card"
		} else if isContentPhone(value) {
			kind = "phone"
		}
		if kind != "" {
			matches = append(matches, contentMatch{start: start, end: end, kind: kind})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].start != matches[j].start {
			return matches[i].start < matches[j].start
		}
		if matches[i].end != matches[j].end {
			return matches[i].end > matches[j].end
		}
		return contentPriority(matches[i].kind) > contentPriority(matches[j].kind)
	})
	// Deduplicate original intervals before merging so overlap expansion cannot
	// count the same candidate again. The sort puts the stricter kind first.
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
	matches = unique
	var out strings.Builder
	position := 0
	for i := 0; i < len(matches); {
		current := matches[i]
		s.addMatch(current.kind)
		j := i + 1
		for j < len(matches) && (matches[j].start < current.end || matches[j].start == current.start && matches[j].end == current.end) {
			next := matches[j]
			if next.start != current.start || next.end != current.end {
				current.hide = true
				s.addMatch(next.kind)
			}
			if next.end > current.end {
				current.end = next.end
			}
			j++
		}
		out.WriteString(text[position:current.start])
		if current.hide {
			out.WriteString(contentHidden)
		} else {
			out.WriteString(maskContentValue(text[current.start:current.end], current.kind))
		}
		position = current.end
		i = j
	}
	out.WriteString(text[position:])
	return out.String(), nil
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
