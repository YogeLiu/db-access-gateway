package control

import (
	"context"

	"github.com/yogel/db-access-gateway/internal/id"
)

const grantSelect = `SELECT g.id, g.principal_id, p.username, g.resource_id, r.resource_key,
	g.action, g.require_reason, g.row_limit, g.statement_timeout_ms, g.revoked_at, g.created_at, g.updated_at
	FROM grants g JOIN principals p ON p.id=g.principal_id JOIN database_resources r ON r.id=g.resource_id
	WHERE g.revoked_at IS NULL`

func scanGrant(row scanner) (Grant, error) {
	var g Grant
	err := row.Scan(&g.ID, &g.PrincipalID, &g.Username, &g.ResourceID, &g.ResourceKey, &g.Action,
		&g.RequireReason, &g.RowLimit, &g.StatementTimeoutMS, &g.RevokedAt, &g.CreatedAt, &g.UpdatedAt)
	return g, err
}

func (s *Store) ListGrants(ctx context.Context) ([]Grant, error) {
	return queryAll(ctx, s.db, scanGrant, grantSelect+` ORDER BY p.username, r.resource_key, g.action`)
}

func (s *Store) EffectiveGrants(ctx context.Context, principalID, resourceID string) ([]Grant, error) {
	return queryAll(ctx, s.db, scanGrant, grantSelect+` AND g.principal_id=? AND g.resource_id=?`, principalID, resourceID)
}

func (s *Store) UpsertGrant(ctx context.Context, g Grant) (Grant, error) {
	_, err := s.db.ExecContext(ctx, `INSERT INTO grants
		(id, principal_id, resource_id, action, require_reason, row_limit, statement_timeout_ms)
		VALUES (?,?,?,?,?,?,?)
		ON DUPLICATE KEY UPDATE require_reason=VALUES(require_reason), row_limit=VALUES(row_limit),
		statement_timeout_ms=VALUES(statement_timeout_ms), revoked_at=NULL`, id.New(), g.PrincipalID, g.ResourceID,
		g.Action, g.RequireReason, g.RowLimit, g.StatementTimeoutMS)
	if err != nil {
		return Grant{}, err
	}
	return scanGrant(s.db.QueryRowContext(ctx, grantSelect+` AND g.principal_id=? AND g.resource_id=? AND g.action=?`,
		g.PrincipalID, g.ResourceID, g.Action))
}

func (s *Store) UpdateGrant(ctx context.Context, g Grant) (Grant, error) {
	err := s.execOne(ctx, `UPDATE grants SET principal_id=?, resource_id=?, action=?,
		require_reason=?, row_limit=?, statement_timeout_ms=? WHERE id=? AND revoked_at IS NULL`,
		g.PrincipalID, g.ResourceID, g.Action, g.RequireReason, g.RowLimit, g.StatementTimeoutMS, g.ID)
	if err != nil {
		return Grant{}, err
	}
	return scanGrant(s.db.QueryRowContext(ctx, grantSelect+` AND g.id=?`, g.ID))
}

func (s *Store) RevokeGrant(ctx context.Context, grantID string) error {
	return s.execOne(ctx, `UPDATE grants SET revoked_at=NOW(6) WHERE id=? AND revoked_at IS NULL`, grantID)
}

// ListPrincipalAccess groups a user's active grants by enabled resource.
func (s *Store) ListPrincipalAccess(ctx context.Context, principalID string) ([]PrincipalAccess, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id, r.resource_key, r.display_name, r.database_name, r.enabled,
		g.id, g.action, g.require_reason, g.row_limit, g.statement_timeout_ms
		FROM database_resources r JOIN grants g ON g.resource_id=r.id
		WHERE r.enabled=TRUE AND g.principal_id=? AND g.revoked_at IS NULL
		ORDER BY r.resource_key, g.action`, principalID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]PrincipalAccess, 0)
	for rows.Next() {
		var access PrincipalAccess
		var grant AccessGrant
		if err := rows.Scan(&access.ResourceID, &access.ResourceKey, &access.DisplayName, &access.DatabaseName, &access.Enabled,
			&grant.ID, &grant.Action, &grant.RequireReason, &grant.RowLimit, &grant.StatementTimeoutMS); err != nil {
			return nil, err
		}
		// resource_key is unique, so rows of one resource are adjacent.
		if len(out) == 0 || out[len(out)-1].ResourceID != access.ResourceID {
			out = append(out, access)
		}
		last := &out[len(out)-1]
		last.Grants = append(last.Grants, grant)
	}
	return out, rows.Err()
}
