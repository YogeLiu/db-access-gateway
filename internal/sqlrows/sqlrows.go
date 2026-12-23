// Package sqlrows collects query results into slices.
package sqlrows

import "database/sql"

type Scanner interface{ Scan(...any) error }

// Collect scans every row and closes rows. The result is never nil, so API
// lists encode as [].
func Collect[T any](rows *sql.Rows, scan func(Scanner) (T, error)) ([]T, error) {
	defer func() { _ = rows.Close() }()
	out := make([]T, 0)
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
