// Package masking tracks sensitive output columns and masks returned values.
// SQL predicates and stored target data are unchanged.
package masking

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/xwb1989/sqlparser"
	"github.com/yogel/db-access-gateway/internal/control"
	"strings"
)

type Field struct {
	Table     string `json:"table_name"`
	Column    string `json:"column_name"`
	Type      string `json:"data_type"`
	TableType string `json:"table_type"`
}

type Queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func Schema(ctx context.Context, db Queryer, database string, table ...string) ([]Field, error) {
	query := `SELECT c.TABLE_NAME,c.COLUMN_NAME,c.DATA_TYPE,t.TABLE_TYPE
 FROM information_schema.COLUMNS c JOIN information_schema.TABLES t
 ON t.TABLE_SCHEMA=c.TABLE_SCHEMA AND t.TABLE_NAME=c.TABLE_NAME
 WHERE c.TABLE_SCHEMA=?`
	args := []any{database}
	if len(table) > 0 {
		query += " AND c.TABLE_NAME=?"
		args = append(args, table[0])
	}
	rows, err := db.QueryContext(ctx, query+" ORDER BY c.TABLE_NAME,c.ORDINAL_POSITION", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Field, 0)
	for rows.Next() {
		var f Field
		if err := rows.Scan(&f.Table, &f.Column, &f.Type, &f.TableType); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func Active(rules []control.MaskRule) bool {
	for _, r := range rules {
		if r.Mode != "plain" {
			return true
		}
	}
	return false
}

type output struct {
	name, source string
	rule         control.MaskRule
}

type compiler struct {
	fields []Field
	rules  []control.MaskRule
}

// Compile resolves output positions without changing the SQL sent to MySQL.
func Compile(text string, rules []control.MaskRule, fields []Field) ([]control.MaskRule, error) {
	if !Active(rules) {
		return nil, nil
	}
	for _, r := range rules {
		if r.Mode != "plain" && r.Mode != "partial" && r.Mode != "full" && r.Mode != "name" && r.Mode != "content" {
			return nil, errors.New("invalid masking policy")
		}
		for _, n := range []*int{r.KeepPrefix, r.KeepSuffix} {
			if n != nil && (*n < 0 || *n > 64) {
				return nil, errors.New("invalid masking policy")
			}
		}
	}
	stmt, err := sqlparser.Parse(text)
	if err != nil {
		return nil, err
	}
	selectStmt, ok := stmt.(sqlparser.SelectStatement)
	if !ok {
		return nil, errors.New("masked resources only support read queries")
	}
	// Stored functions may read sensitive data internally.
	err = sqlparser.Walk(func(node sqlparser.SQLNode) (bool, error) {
		if f, ok := node.(*sqlparser.FuncExpr); ok {
			allowed := " count sum avg min max concat concat_ws left right substring substr length char_length lower upper trim coalesce ifnull nullif if round abs date year month day now group_concat replace hex "
			if !f.Qualifier.IsEmpty() || !strings.Contains(allowed, " "+strings.ToLower(f.Name.String())+" ") {
				return false, errors.New("function is unavailable on masked resources")
			}
		}
		return true, nil
	}, stmt)
	if err != nil {
		return nil, err
	}
	c := compiler{fields: fields, rules: rules}
	cols, err := c.selectOutputs(selectStmt, nil)
	if err != nil {
		return nil, err
	}
	result := make([]control.MaskRule, len(cols))
	for i, col := range cols {
		result[i] = col.rule
	}
	return result, nil
}

// Combining different policies hides the entire result rather than exposing
// characters that another contributing column's policy would hide.
func combine(a, b control.MaskRule) control.MaskRule {
	if a.Mode == "" || a.Mode == "plain" {
		return b
	}
	if b.Mode == "" || b.Mode == "plain" {
		return a
	}
	prefix := func(p *int) int {
		if p == nil {
			return 1
		}
		return *p
	}
	if (a.Mode == "name" || a.Mode == "content") && a.Mode == b.Mode {
		return a
	}
	if a.Mode == b.Mode && prefix(a.KeepPrefix) == prefix(b.KeepPrefix) && prefix(a.KeepSuffix) == prefix(b.KeepSuffix) {
		return a
	}
	return control.MaskRule{Mode: "full"}
}

func (c compiler) tableOutputs(expr sqlparser.TableExpr, outer []output) ([]output, error) {
	switch t := expr.(type) {
	case *sqlparser.AliasedTableExpr:
		var cols []output
		switch src := t.Expr.(type) {
		case sqlparser.TableName:
			name := src.Name.String()
			if strings.EqualFold(name, "dual") {
				break
			}
			for _, f := range c.fields {
				if f.Table != name {
					continue
				}
				if f.TableType != "BASE TABLE" {
					return nil, errors.New("views are unavailable on masked resources")
				}
				col := output{name: f.Column, source: name}
				for _, r := range c.rules {
					if r.TableName == name && strings.EqualFold(r.ColumnName, f.Column) {
						col.rule = r
					}
				}
				cols = append(cols, col)
			}
			if len(cols) == 0 {
				return nil, errors.New("masking requires a known base table")
			}
		case *sqlparser.Subquery:
			var err error
			cols, err = c.selectOutputs(src.Select, outer)
			if err != nil {
				return nil, err
			}
		default:
			return nil, errors.New("unsupported table source")
		}
		if !t.As.IsEmpty() {
			for i := range cols {
				cols[i].source = t.As.String()
			}
		}
		return cols, nil
	case *sqlparser.JoinTableExpr:
		left, err := c.tableOutputs(t.LeftExpr, outer)
		if err != nil {
			return nil, err
		}
		right, err := c.tableOutputs(t.RightExpr, outer)
		if err != nil {
			return nil, err
		}
		// USING and NATURAL joins coalesce columns and change SELECT * positions.
		if len(t.Condition.Using) > 0 || strings.Contains(t.Join, "natural") {
			return nil, errors.New("USING and NATURAL joins are unavailable on masked resources")
		}
		return append(left, right...), nil
	case *sqlparser.ParenTableExpr:
		var cols []output
		for _, t := range t.Exprs {
			out, err := c.tableOutputs(t, outer)
			if err != nil {
				return nil, err
			}
			cols = append(cols, out...)
		}
		return cols, nil
	}
	return nil, errors.New("unsupported table source")
}

func (c compiler) exprRule(expr sqlparser.Expr, scope, outer []output) (control.MaskRule, error) {
	var rule control.MaskRule
	err := sqlparser.Walk(func(node sqlparser.SQLNode) (bool, error) {
		switch n := node.(type) {
		case *sqlparser.FuncExpr:
			if strings.EqualFold(n.Name.String(), "count") {
				return false, nil
			}
		case *sqlparser.Subquery:
			cols, err := c.selectOutputs(n.Select, append(scope, outer...))
			if err != nil {
				return false, err
			}
			for _, col := range cols {
				rule = combine(rule, col.rule)
			}
			return false, nil
		case *sqlparser.ColName:
			found := false
			for _, level := range [][]output{scope, outer} {
				for _, col := range level {
					if strings.EqualFold(col.name, n.Name.String()) && (n.Qualifier.IsEmpty() || strings.EqualFold(col.source, n.Qualifier.Name.String())) {
						rule = combine(rule, col.rule)
						found = true
					}
				}
				if found {
					break
				}
			}
			if !found {
				return false, errors.New("cannot resolve output column: " + sqlparser.String(n))
			}
		}
		return true, nil
	}, expr)
	// Content recognition is safe only on the original column value. Any
	// transformation may slice or encode the sensitive text before it is seen.
	if rule.Mode == "content" {
		if _, directColumn := expr.(*sqlparser.ColName); !directColumn {
			rule = control.MaskRule{Mode: "full"}
		}
	}
	return rule, err
}

func (c compiler) selectOutputs(stmt sqlparser.SelectStatement, outer []output) ([]output, error) {
	switch s := stmt.(type) {
	case *sqlparser.ParenSelect:
		return c.selectOutputs(s.Select, outer)
	case *sqlparser.Union:
		left, err := c.selectOutputs(s.Left, outer)
		if err != nil {
			return nil, err
		}
		right, err := c.selectOutputs(s.Right, outer)
		if err != nil {
			return nil, err
		}
		if len(left) != len(right) {
			return nil, errors.New("UNION output mismatch")
		}
		for i := range left {
			left[i].rule = combine(left[i].rule, right[i].rule)
		}
		return left, nil
	case *sqlparser.Select:
		var scope, cols []output
		for _, t := range s.From {
			out, err := c.tableOutputs(t, outer)
			if err != nil {
				return nil, err
			}
			scope = append(scope, out...)
		}
		for _, expr := range s.SelectExprs {
			switch e := expr.(type) {
			case *sqlparser.StarExpr:
				count := 0
				for _, col := range scope {
					if e.TableName.IsEmpty() || strings.EqualFold(e.TableName.Name.String(), col.source) {
						cols = append(cols, col)
						count++
					}
				}
				if count == 0 {
					return nil, errors.New("cannot resolve output star")
				}
			case *sqlparser.AliasedExpr:
				rule, err := c.exprRule(e.Expr, scope, outer)
				if err != nil {
					return nil, err
				}
				name := e.As.String()
				if name == "" {
					if col, ok := e.Expr.(*sqlparser.ColName); ok {
						name = col.Name.String()
					} else {
						name = sqlparser.String(e.Expr)
					}
				}
				cols = append(cols, output{name: name, rule: rule})
			default:
				return nil, errors.New("unsupported output expression")
			}
		}
		return cols, nil
	}
	return nil, errors.New("unsupported select")
}

// Apply masks one returned value. Partial masking counts Unicode characters.
func Apply(value any, rule control.MaskRule) any {
	if value == nil || rule.Mode == "" || rule.Mode == "plain" {
		return value
	}
	if rule.Mode == "full" || rule.Mode == "content" {
		return "******"
	}
	if rule.Mode == "name" {
		chars := []rune(fmt.Sprint(value))
		// 姓名按字符数选择规则：两字留末字，三字及以上留首尾。
		if len(chars) < 2 {
			return "******"
		}
		if len(chars) == 2 {
			return "*" + string(chars[1])
		}
		return string(chars[0]) + "*" + string(chars[len(chars)-1])
	}
	prefix, suffix := 1, 1
	if rule.KeepPrefix != nil {
		prefix = *rule.KeepPrefix
	}
	if rule.KeepSuffix != nil {
		suffix = *rule.KeepSuffix
	}
	chars := []rune(fmt.Sprint(value))
	if len(chars) <= prefix+suffix {
		return "******"
	}
	return string(chars[:prefix]) + "****" + string(chars[len(chars)-suffix:])
}
