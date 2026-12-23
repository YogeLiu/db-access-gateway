package sqlguard

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/xwb1989/sqlparser"

	"github.com/yogel/db-access-gateway/internal/authz"
)

type Plan struct {
	Action authz.Action
	SQL    string
	Kind   string
	// Statement is the validated AST: the inner SELECT for EXPLAIN, nil for SHOW INDEX.
	Statement sqlparser.Statement
}

// KindExplain marks plans whose output describes execution, not table data.
const KindExplain = "explain"

var deniedFunctions = map[string]struct{}{
	"benchmark": {}, "get_lock": {}, "load_file": {}, "master_pos_wait": {},
	"release_all_locks": {}, "release_lock": {}, "sleep": {}, "sys_exec": {}, "sys_eval": {},
}

var systemSchemas = map[string]struct{}{
	"information_schema": {}, "mysql": {}, "performance_schema": {}, "sys": {},
}

func Inspect(sqlText, databaseName string) (Plan, error) {
	sqlText = strings.TrimSpace(sqlText)
	if sqlText == "" {
		return Plan{}, errors.New("SQL is required")
	}
	first, _ := sqlparser.NewStringTokenizer(sqlText).Scan()
	switch first {
	case sqlparser.SHOW:
		return inspectShowIndex(sqlText, databaseName)
	case sqlparser.EXPLAIN:
		return inspectExplain(sqlText, databaseName)
	}
	return inspectStatement(sqlText, databaseName)
}

// SHOW and EXPLAIN use separate validation because this parser discards their tails.
func inspectStatement(sqlText, databaseName string) (Plan, error) {
	tokenizer := sqlparser.NewStringTokenizer(sqlText)
	statement, err := sqlparser.ParseNext(tokenizer)
	if err != nil {
		return Plan{}, errors.New("SQL parse failed")
	}
	if _, err := sqlparser.ParseNext(tokenizer); err == nil {
		return Plan{}, errors.New("multiple statements are not allowed")
	} else if !errors.Is(err, io.EOF) {
		return Plan{}, errors.New("SQL parse failed")
	}

	plan := Plan{SQL: sqlText, Statement: statement}
	switch stmt := statement.(type) {
	case sqlparser.SelectStatement:
		if selectLimit(stmt) == nil {
			return Plan{}, errors.New("SELECT without LIMIT is not allowed; OFFSET is optional")
		}
		plan.Action, plan.Kind = authz.QueryRead, "select"
	case *sqlparser.Insert:
		if !strings.EqualFold(stmt.Action, sqlparser.InsertStr) {
			return Plan{}, errors.New("REPLACE is not allowed")
		}
		plan.Action, plan.Kind = authz.QueryWrite, "insert"
	case *sqlparser.Update:
		if stmt.Where == nil {
			return Plan{}, errors.New("UPDATE without WHERE is not allowed")
		}
		plan.Action, plan.Kind = authz.QueryWrite, "update"
	case *sqlparser.Delete:
		if stmt.Where == nil {
			return Plan{}, errors.New("DELETE without WHERE is not allowed")
		}
		plan.Action, plan.Kind = authz.QueryWrite, "delete"
	default:
		return Plan{}, errors.New("only SELECT, INSERT, UPDATE, and DELETE are allowed")
	}

	if err := sqlparser.Walk(func(node sqlparser.SQLNode) (bool, error) {
		switch value := node.(type) {
		case sqlparser.Comments:
			if len(value) > 0 {
				return false, errors.New("SQL comments and optimizer hints are not allowed")
			}
		case *sqlparser.Select:
			if hasTableSource(value) && value.Where == nil {
				return false, errors.New("SELECT from a table without WHERE is not allowed")
			}
			if strings.TrimSpace(value.Lock) != "" {
				return false, errors.New("locking SELECT is not allowed")
			}
			if strings.TrimSpace(value.Hints) != "" {
				return false, errors.New("optimizer hints are not allowed")
			}
		case sqlparser.TableName:
			qualifier := strings.ToLower(strings.TrimSpace(value.Qualifier.String()))
			if qualifier == "" {
				break
			}
			if _, denied := systemSchemas[qualifier]; denied {
				return false, fmt.Errorf("system schema %q is not available", qualifier)
			}
			if !strings.EqualFold(qualifier, strings.TrimSpace(databaseName)) {
				return false, errors.New("cross-database access is not allowed")
			}
		case *sqlparser.FuncExpr:
			name := strings.ToLower(strings.TrimSpace(value.Name.String()))
			if _, denied := deniedFunctions[name]; denied {
				return false, fmt.Errorf("function %q is not allowed", name)
			}
		}
		return true, nil
	}, statement); err != nil {
		return Plan{}, err
	}

	return plan, nil
}

func selectLimit(statement sqlparser.SelectStatement) *sqlparser.Limit {
	switch stmt := statement.(type) {
	case *sqlparser.Select:
		return stmt.Limit
	case *sqlparser.Union:
		return stmt.Limit
	case *sqlparser.ParenSelect:
		return selectLimit(stmt.Select)
	}
	return nil
}

func hasTableSource(statement *sqlparser.Select) bool {
	// The parser represents SELECT without FROM as SELECT from implicit dual.
	if len(statement.From) == 1 {
		if table, ok := statement.From[0].(*sqlparser.AliasedTableExpr); ok {
			if name, ok := table.Expr.(sqlparser.TableName); ok && name.Qualifier.IsEmpty() && strings.EqualFold(name.Name.String(), "dual") {
				return false
			}
		}
	}
	return len(statement.From) > 0
}

// ValidateReadLimits applies the effective resource and grant cap before execution.
// LIMIT bounds the result, while IN bounds the size of each input list.
func (plan Plan) ValidateReadLimits(rowLimit uint32, params []any) error {
	return sqlparser.Walk(func(node sqlparser.SQLNode) (bool, error) {
		switch value := node.(type) {
		case *sqlparser.Limit:
			if err := validateLimit(value, rowLimit, params); err != nil {
				return false, err
			}
		case *sqlparser.Union:
			// This parser's Union.walkSubtree does not visit its LIMIT.
			if err := validateLimit(value.Limit, rowLimit, params); err != nil {
				return false, err
			}
		case *sqlparser.ComparisonExpr:
			if value.Operator == sqlparser.InStr || value.Operator == sqlparser.NotInStr {
				if items, ok := value.Right.(sqlparser.ValTuple); ok && uint64(len(items)) > uint64(rowLimit) {
					return false, fmt.Errorf("IN list exceeds effective item limit %d", rowLimit)
				}
			}
		}
		return true, nil
	}, plan.Statement)
}

func validateLimit(limit *sqlparser.Limit, rowLimit uint32, params []any) error {
	if limit == nil {
		return nil
	}
	count, err := limitCount(limit.Rowcount, params)
	if err != nil {
		return err
	}
	if count > uint64(rowLimit) {
		return fmt.Errorf("SELECT LIMIT exceeds effective row limit %d", rowLimit)
	}
	return nil
}

func limitCount(expression sqlparser.Expr, params []any) (uint64, error) {
	if value, ok := expression.(*sqlparser.SQLVal); ok {
		switch value.Type {
		case sqlparser.IntVal:
			if count, err := strconv.ParseUint(string(value.Val), 10, 64); err == nil {
				return count, nil
			}
		case sqlparser.ValArg:
			// Positional placeholders are numbered by the parser as :v1, :v2, ...
			if strings.HasPrefix(string(value.Val), ":v") {
				index, err := strconv.Atoi(string(value.Val[2:]))
				if err == nil && index > 0 && index <= len(params) {
					if count, ok := params[index-1].(int64); ok && count >= 0 {
						return uint64(count), nil
					}
				}
			}
		}
	}
	return 0, errors.New("SELECT LIMIT must be a non-negative integer or an integer parameter")
}
