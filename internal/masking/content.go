package masking

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/yogel/db-access-gateway/internal/control"
)

const (
	MaxContentBytes      = 256 << 10
	MaxContentQueryBytes = 2 << 20
	maxContentDepth      = 16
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
	return ContentResult{MaskedSample: Hidden, FullyHidden: true, Reason: reason}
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
					v[key] = Hidden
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
	if kind == "name" {
		return Apply(value, control.MaskRule{Mode: control.MaskName}).(string)
	}
	prefix, suffix := 3, 4
	switch kind {
	case "id_card":
		prefix = 4
	case "bank_card":
		prefix = 6
	}
	return Apply(value, control.MaskRule{Mode: control.MaskPartial, KeepPrefix: &prefix, KeepSuffix: &suffix}).(string)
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
