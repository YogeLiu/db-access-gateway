package masking

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"github.com/xwb1989/sqlparser"

	"github.com/yogel/db-access-gateway/internal/sqlrows"
)

const baseTable = "BASE TABLE"

type Field struct {
	Table     string `json:"table_name"`
	Column    string `json:"column_name"`
	Type      string `json:"data_type"`
	TableType string `json:"table_type"`
}

func (f Field) InBaseTable() bool { return f.TableType == baseTable }

type Queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// Tables lists base tables; masking rules cannot be attached to views.
func Tables(ctx context.Context, db Queryer, database string) ([]string, error) {
	rows, err := db.QueryContext(ctx, "SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA=? AND TABLE_TYPE='BASE TABLE' ORDER BY TABLE_NAME", database)
	if err != nil {
		return nil, err
	}
	return sqlrows.Collect(rows, func(row sqlrows.Scanner) (name string, err error) {
		err = row.Scan(&name)
		return name, err
	})
}

// Schema returns the columns of the named tables and views.
func Schema(ctx context.Context, db Queryer, database string, tables []string) ([]Field, error) {
	if len(tables) == 0 {
		return []Field{}, nil
	}
	args := []any{database}
	for _, table := range tables {
		args = append(args, table)
	}
	rows, err := db.QueryContext(ctx, `SELECT c.TABLE_NAME,c.COLUMN_NAME,c.DATA_TYPE,t.TABLE_TYPE
		FROM information_schema.COLUMNS c JOIN information_schema.TABLES t
		ON t.TABLE_SCHEMA=c.TABLE_SCHEMA AND t.TABLE_NAME=c.TABLE_NAME
		WHERE c.TABLE_SCHEMA=? AND c.TABLE_NAME IN (?`+strings.Repeat(",?", len(tables)-1)+`)
		ORDER BY c.TABLE_NAME,c.ORDINAL_POSITION`, args...)
	if err != nil {
		return nil, err
	}
	return sqlrows.Collect(rows, func(row sqlrows.Scanner) (f Field, err error) {
		err = row.Scan(&f.Table, &f.Column, &f.Type, &f.TableType)
		return f, err
	})
}

// ReferencedTables returns every name Compile and References may look up. It can
// include aliases used as column qualifiers, which match no table.
func ReferencedTables(stmt sqlparser.Statement) []string {
	var names []string
	_ = sqlparser.Walk(func(node sqlparser.SQLNode) (bool, error) {
		if table, ok := node.(sqlparser.TableName); ok && !table.IsEmpty() {
			names = append(names, table.Name.String())
		}
		return true, nil
	}, stmt)
	slices.Sort(names)
	return slices.Compact(names)
}

// tableFields resolves one FROM item. DUAL has no columns; views are rejected
// because the columns behind them cannot be traced.
func tableFields(fields []Field, table string) ([]Field, error) {
	if strings.EqualFold(table, "dual") {
		return nil, nil
	}
	var out []Field
	for _, f := range fields {
		if f.Table != table {
			continue
		}
		if !f.InBaseTable() {
			return nil, errors.New("views are unavailable on masked resources")
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		return nil, errors.New("masking requires a known base table")
	}
	return out, nil
}

// outputName is the name MySQL gives a select expression.
func outputName(e *sqlparser.AliasedExpr) string {
	if !e.As.IsEmpty() {
		return e.As.String()
	}
	if col, ok := e.Expr.(*sqlparser.ColName); ok {
		return col.Name.String()
	}
	return sqlparser.String(e.Expr)
}
