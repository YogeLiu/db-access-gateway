// Package masking tracks sensitive output columns and masks returned values.
// SQL predicates and stored target data are unchanged.
package masking

import (
	"errors"
	"fmt"
	"strings"

	"github.com/xwb1989/sqlparser"

	"github.com/yogel/db-access-gateway/internal/control"
)

// Hidden replaces a value that is masked in full.
const Hidden = "******"

func Active(rules []control.MaskRule) bool {
	for _, r := range rules {
		if r.Masks() {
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

// Stored functions may read sensitive data internally, so only these built-ins
// are accepted on masked resources.
var allowedFunctions = map[string]struct{}{
	"count": {}, "sum": {}, "avg": {}, "min": {}, "max": {}, "group_concat": {},
	"concat": {}, "concat_ws": {}, "left": {}, "right": {}, "substring": {}, "substr": {},
	"length": {}, "char_length": {}, "lower": {}, "upper": {}, "trim": {}, "replace": {}, "hex": {},
	"coalesce": {}, "ifnull": {}, "nullif": {}, "if": {}, "round": {}, "abs": {},
	"date": {}, "year": {}, "month": {}, "day": {}, "now": {},
}

// Compile resolves output positions without changing the SQL sent to MySQL.
func Compile(stmt sqlparser.Statement, rules []control.MaskRule, fields []Field) ([]control.MaskRule, error) {
	if !Active(rules) {
		return nil, nil
	}
	for _, r := range rules {
		if r.Validate() != nil {
			return nil, errors.New("invalid masking policy")
		}
	}
	selectStmt, ok := stmt.(sqlparser.SelectStatement)
	if !ok {
		return nil, errors.New("masked resources only support read queries")
	}
	err := sqlparser.Walk(func(node sqlparser.SQLNode) (bool, error) {
		if f, ok := node.(*sqlparser.FuncExpr); ok {
			if _, allowed := allowedFunctions[f.Name.Lowered()]; !allowed || !f.Qualifier.IsEmpty() {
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
	switch {
	case unmasked(a):
		return b
	case unmasked(b):
		return a
	case a.Mode != b.Mode:
		return control.MaskRule{Mode: control.MaskFull}
	case a.Mode == control.MaskName || a.Mode == control.MaskContent:
		return a // These modes ignore the keep lengths.
	case keep(a.KeepPrefix) == keep(b.KeepPrefix) && keep(a.KeepSuffix) == keep(b.KeepSuffix):
		return a
	}
	return control.MaskRule{Mode: control.MaskFull}
}

// unmasked also covers the zero rule of a column that has no rule at all.
func unmasked(r control.MaskRule) bool { return r.Mode == "" || !r.Masks() }

func keep(n *int) int {
	if n == nil {
		return 1
	}
	return *n
}

func (c compiler) tableOutputs(expr sqlparser.TableExpr, outer []output) ([]output, error) {
	switch t := expr.(type) {
	case *sqlparser.AliasedTableExpr:
		var cols []output
		switch src := t.Expr.(type) {
		case sqlparser.TableName:
			name := src.Name.String()
			fields, err := tableFields(c.fields, name)
			if err != nil {
				return nil, err
			}
			for _, f := range fields {
				col := output{name: f.Column, source: name}
				for _, r := range c.rules {
					if r.Matches(name, f.Column) {
						col.rule = r
					}
				}
				cols = append(cols, col)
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
	if rule.Mode == control.MaskContent {
		if _, directColumn := expr.(*sqlparser.ColName); !directColumn {
			rule = control.MaskRule{Mode: control.MaskFull}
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
				cols = append(cols, output{name: outputName(e), rule: rule})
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
	if value == nil || unmasked(rule) {
		return value
	}
	if rule.Mode == control.MaskFull || rule.Mode == control.MaskContent {
		return Hidden
	}
	chars := []rune(fmt.Sprint(value))
	if rule.Mode == control.MaskName {
		// 姓名按字符数选择规则：两字留末字，三字及以上留首尾。
		switch len(chars) {
		case 0, 1:
			return Hidden
		case 2:
			return "*" + string(chars[1])
		}
		return string(chars[0]) + "*" + string(chars[len(chars)-1])
	}
	prefix, suffix := keep(rule.KeepPrefix), keep(rule.KeepSuffix)
	if len(chars) <= prefix+suffix {
		return Hidden
	}
	return string(chars[:prefix]) + "****" + string(chars[len(chars)-suffix:])
}
