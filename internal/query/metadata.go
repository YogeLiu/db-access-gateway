package query

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/yogel/db-access-gateway/internal/control"
	"github.com/yogel/db-access-gateway/internal/masking"
	"github.com/yogel/db-access-gateway/internal/sqlguard"
)

type TableDescription struct {
	Columns []Column `json:"columns"`
	Indexes []Index  `json:"indexes"`
}

// Index describes one key part; rows with the same name form an ordered index.
type Index struct {
	Name        string  `json:"name"`
	NonUnique   bool    `json:"non_unique"`
	Sequence    uint64  `json:"seq_in_index"`
	ColumnName  *string `json:"column_name"`
	Collation   *string `json:"collation,omitempty"`
	Cardinality *uint64 `json:"cardinality,omitempty"`
	SubPart     *uint64 `json:"sub_part,omitempty"`
	Type        string  `json:"index_type"`
	Visible     *string `json:"visible,omitempty"`
	Expression  *string `json:"expression,omitempty"`
}

func readIndexes(ctx context.Context, db masking.Queryer, database, table string) ([]Index, error) {
	quote := func(name string) string { return "`" + strings.ReplaceAll(name, "`", "``") + "`" }
	rows, err := db.QueryContext(ctx, "SHOW INDEX FROM "+quote(database)+"."+quote(table))
	if err != nil {
		return nil, errors.New("index query failed")
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := make([]Index, 0)
	for rows.Next() {
		var item Index
		values := make([]any, len(columns))
		dest := make([]any, len(columns))
		for i, column := range columns {
			switch strings.ToLower(column) {
			case "key_name":
				dest[i] = &item.Name
			case "non_unique":
				dest[i] = &item.NonUnique
			case "seq_in_index":
				dest[i] = &item.Sequence
			case "column_name":
				dest[i] = &item.ColumnName
			case "collation":
				dest[i] = &item.Collation
			case "cardinality":
				dest[i] = &item.Cardinality
			case "sub_part":
				dest[i] = &item.SubPart
			case "index_type":
				dest[i] = &item.Type
			case "visible":
				dest[i] = &item.Visible
			case "expression":
				dest[i] = &item.Expression
			default:
				dest[i] = &values[i]
			}
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name == out[j].Name {
			return out[i].Sequence < out[j].Sequence
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func queryPolicy(plan sqlguard.Plan, rules []control.MaskRule, fields []masking.Field) (string, []control.SensitiveColumn, []control.MaskRule, error) {
	if !masking.Active(rules) {
		return "unconfigured", nil, nil, nil
	}
	if plan.Kind == "show_index" {
		return "complete", nil, nil, nil
	}
	text := plan.SQL
	if plan.Kind == "explain" {
		text = plan.ExplainedSQL
	}
	status, refs := masking.References(text, rules, fields)
	outputRules, err := masking.Compile(text, rules, fields)
	if plan.Kind == "explain" {
		// The output is an execution plan, not the SELECT's business columns.
		outputRules = nil
	}
	return status, refs, outputRules, err
}
