package masking

import (
	"errors"
	"sort"
	"strconv"
	"strings"

	"github.com/xwb1989/sqlparser"
	"github.com/yogel/db-access-gateway/internal/control"
)

type referenceColumn struct {
	name, qualifier string
	origins         []control.SensitiveColumn
}

type referenceAnalyzer struct {
	fields []Field
	rules  []control.MaskRule
	found  map[control.SensitiveColumn]bool
}

// References observes column use without changing SQL or output masking policies.
// Unknown lineage is reported explicitly, including views and ambiguous columns.
func References(stmt sqlparser.Statement, rules []control.MaskRule, fields []Field) (string, []control.SensitiveColumn) {
	if !Active(rules) {
		return "unconfigured", nil
	}
	a := referenceAnalyzer{fields: fields, rules: rules, found: make(map[control.SensitiveColumn]bool)}
	status := "complete"
	if err := a.statement(stmt); err != nil {
		status = "unknown"
	}
	out := make([]control.SensitiveColumn, 0, len(a.found))
	for ref := range a.found {
		out = append(out, ref)
	}
	sort.Slice(out, func(i, j int) bool {
		x, y := out[i], out[j]
		if x.Table != y.Table {
			return x.Table < y.Table
		}
		if x.Column != y.Column {
			return x.Column < y.Column
		}
		return x.Usage < y.Usage
	})
	return status, out
}

func (a *referenceAnalyzer) statement(stmt sqlparser.Statement) error {
	switch s := stmt.(type) {
	case sqlparser.SelectStatement:
		_, err := a.selectColumns(s, nil)
		return err
	case *sqlparser.Update:
		scope, err := a.tables(s.TableExprs, nil)
		if err != nil {
			return err
		}
		if err := a.assignments(s.Exprs, scope); err != nil {
			return err
		}
		return a.filter(s.Where, s.OrderBy, scope)
	case *sqlparser.Delete:
		scope, err := a.tables(s.TableExprs, nil)
		if err != nil {
			return err
		}
		return a.filter(s.Where, s.OrderBy, scope)
	case *sqlparser.Insert:
		return a.insert(s)
	}
	return errors.New("unsupported statement")
}

func (a *referenceAnalyzer) insert(s *sqlparser.Insert) error {
	scope, err := a.table(&sqlparser.AliasedTableExpr{Expr: s.Table}, nil)
	if err != nil {
		return err
	}
	if len(s.Columns) == 0 {
		for _, col := range scope {
			a.record(col.origins, "insert")
		}
	}
	for _, col := range s.Columns {
		if err := a.visit(&sqlparser.ColName{Name: col}, scope, nil, "insert"); err != nil {
			return err
		}
	}
	if selectStmt, ok := s.Rows.(sqlparser.SelectStatement); ok {
		_, err = a.selectColumns(selectStmt, nil)
	} else {
		err = a.visit(s.Rows, scope, nil, "insert")
	}
	if err != nil {
		return err
	}
	return a.assignments(sqlparser.UpdateExprs(s.OnDup), scope)
}

func (a *referenceAnalyzer) assignments(exprs sqlparser.UpdateExprs, scope []referenceColumn) error {
	for _, e := range exprs {
		if err := a.visit(e.Name, scope, nil, "update"); err != nil {
			return err
		}
		if err := a.visit(e.Expr, scope, nil, "update"); err != nil {
			return err
		}
	}
	return nil
}

func (a *referenceAnalyzer) filter(where *sqlparser.Where, orderBy sqlparser.OrderBy, scope []referenceColumn) error {
	if where != nil {
		if err := a.visit(where.Expr, scope, nil, "where"); err != nil {
			return err
		}
	}
	for _, e := range orderBy {
		if err := a.visit(e.Expr, scope, nil, "order_by"); err != nil {
			return err
		}
	}
	return nil
}

func (a *referenceAnalyzer) record(origins []control.SensitiveColumn, usage string) {
	for _, r := range origins {
		r.Usage = usage
		a.found[r] = true
	}
}

func (a *referenceAnalyzer) tables(tables sqlparser.TableExprs, outer [][]referenceColumn) ([]referenceColumn, error) {
	var scope []referenceColumn
	for _, table := range tables {
		cols, err := a.table(table, outer)
		if err != nil {
			return nil, err
		}
		scope = append(scope, cols...)
	}
	return scope, nil
}

func (a *referenceAnalyzer) table(table sqlparser.TableExpr, outer [][]referenceColumn) ([]referenceColumn, error) {
	switch t := table.(type) {
	case *sqlparser.AliasedTableExpr:
		var cols []referenceColumn
		switch source := t.Expr.(type) {
		case sqlparser.TableName:
			fields, err := tableFields(a.fields, source.Name.String())
			if err != nil {
				return nil, err
			}
			for _, f := range fields {
				col := referenceColumn{name: f.Column, qualifier: f.Table}
				for _, rule := range a.rules {
					if rule.Masks() && rule.Matches(f.Table, f.Column) {
						col.origins = append(col.origins, control.SensitiveColumn{Table: f.Table, Column: f.Column, Mode: rule.Mode})
					}
				}
				cols = append(cols, col)
			}
		case *sqlparser.Subquery:
			var err error
			cols, err = a.selectColumns(source.Select, outer)
			if err != nil {
				return nil, err
			}
		default:
			return nil, errors.New("unknown table expression")
		}
		if !t.As.IsEmpty() {
			for i := range cols {
				cols[i].qualifier = t.As.String()
			}
		}
		return cols, nil
	case *sqlparser.JoinTableExpr:
		left, err := a.table(t.LeftExpr, outer)
		if err != nil {
			return nil, err
		}
		right, err := a.table(t.RightExpr, outer)
		if err != nil {
			return nil, err
		}
		scope := append(left, right...)
		if t.Condition.On != nil {
			if err := a.visit(t.Condition.On, scope, outer, "join"); err != nil {
				return nil, err
			}
		}
		if len(t.Condition.Using) > 0 || strings.Contains(t.Join, "natural") {
			return nil, errors.New("coalesced join columns")
		}
		return scope, nil
	case *sqlparser.ParenTableExpr:
		return a.tables(t.Exprs, outer)
	}
	return nil, errors.New("unknown table expression")
}

func resolveReference(n *sqlparser.ColName, scope []referenceColumn, outer [][]referenceColumn) ([]control.SensitiveColumn, error) {
	for _, level := range append([][]referenceColumn{scope}, outer...) {
		var matches []referenceColumn
		for _, col := range level {
			if strings.EqualFold(col.name, n.Name.String()) && (n.Qualifier.IsEmpty() || strings.EqualFold(col.qualifier, n.Qualifier.Name.String())) {
				matches = append(matches, col)
			}
		}
		if len(matches) > 1 {
			return nil, errors.New("ambiguous column")
		}
		if len(matches) == 1 {
			return matches[0].origins, nil
		}
	}
	return nil, errors.New("unknown column")
}

func (a *referenceAnalyzer) expression(node sqlparser.SQLNode, scope []referenceColumn, outer [][]referenceColumn, usage string) ([]control.SensitiveColumn, error) {
	var origins []control.SensitiveColumn
	err := sqlparser.Walk(func(node sqlparser.SQLNode) (bool, error) {
		switch n := node.(type) {
		case *sqlparser.ColName:
			refs, err := resolveReference(n, scope, outer)
			if err != nil {
				return false, err
			}
			origins = append(origins, refs...)
		case *sqlparser.Subquery:
			cols, err := a.selectColumns(n.Select, append([][]referenceColumn{scope}, outer...))
			if err != nil {
				return false, err
			}
			for _, col := range cols {
				origins = append(origins, col.origins...)
			}
			return false, nil
		}
		return true, nil
	}, node)
	a.record(origins, usage)
	return origins, err
}

// visit records column use where the caller does not need the origins.
func (a *referenceAnalyzer) visit(node sqlparser.SQLNode, scope []referenceColumn, outer [][]referenceColumn, usage string) error {
	_, err := a.expression(node, scope, outer, usage)
	return err
}

func (a *referenceAnalyzer) selectColumns(stmt sqlparser.SelectStatement, outer [][]referenceColumn) ([]referenceColumn, error) {
	switch s := stmt.(type) {
	case *sqlparser.ParenSelect:
		return a.selectColumns(s.Select, outer)
	case *sqlparser.Union:
		left, err := a.selectColumns(s.Left, outer)
		if err != nil {
			return nil, err
		}
		right, err := a.selectColumns(s.Right, outer)
		if err != nil {
			return nil, err
		}
		if len(left) != len(right) {
			return nil, errors.New("union output mismatch")
		}
		for i := range left {
			left[i].origins = append(left[i].origins, right[i].origins...)
		}
		for _, order := range s.OrderBy {
			if err := a.outputExpression(order.Expr, left, left, outer, "order_by"); err != nil {
				return nil, err
			}
		}
		return left, nil
	case *sqlparser.Select:
		scope, err := a.tables(s.From, outer)
		if err != nil {
			return nil, err
		}
		var outputs, aliases []referenceColumn
		for _, projection := range s.SelectExprs {
			switch e := projection.(type) {
			case *sqlparser.StarExpr:
				found := false
				for _, col := range scope {
					if e.TableName.IsEmpty() || strings.EqualFold(col.qualifier, e.TableName.Name.String()) {
						outputs = append(outputs, col)
						a.record(col.origins, "select")
						found = true
					}
				}
				if !found {
					return nil, errors.New("unknown star")
				}
			case *sqlparser.AliasedExpr:
				refs, err := a.expression(e.Expr, scope, outer, "select")
				if err != nil {
					return nil, err
				}
				col := referenceColumn{name: outputName(e), origins: refs}
				outputs = append(outputs, col)
				if !e.As.IsEmpty() {
					aliases = append(aliases, col)
				}
			default:
				return nil, errors.New("unknown projection")
			}
		}
		if s.Where != nil {
			if err := a.visit(s.Where.Expr, scope, outer, "where"); err != nil {
				return nil, err
			}
		}
		for _, e := range s.GroupBy {
			if err := a.outputExpression(e, outputs, scope, append([][]referenceColumn{aliases}, outer...), "group_by"); err != nil {
				return nil, err
			}
		}
		if s.Having != nil {
			if err := a.visit(s.Having.Expr, aliases, append([][]referenceColumn{scope}, outer...), "having"); err != nil {
				return nil, err
			}
		}
		for _, e := range s.OrderBy {
			if err := a.outputExpression(e.Expr, outputs, aliases, append([][]referenceColumn{scope}, outer...), "order_by"); err != nil {
				return nil, err
			}
		}
		return outputs, nil
	}
	return nil, errors.New("unknown select")
}

func (a *referenceAnalyzer) outputExpression(expr sqlparser.Expr, outputs, scope []referenceColumn, outer [][]referenceColumn, usage string) error {
	if value, ok := expr.(*sqlparser.SQLVal); ok && value.Type == sqlparser.IntVal {
		index, err := strconv.Atoi(string(value.Val))
		if err != nil || index < 1 || index > len(outputs) {
			return errors.New("unknown output position")
		}
		a.record(outputs[index-1].origins, usage)
		return nil
	}
	return a.visit(expr, scope, outer, usage)
}
