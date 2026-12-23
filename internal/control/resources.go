package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/yogel/db-access-gateway/internal/auth"
	"github.com/yogel/db-access-gateway/internal/id"
)

const resourceSelect = `SELECT r.id, r.resource_key, r.display_name, r.host, r.port, r.database_name,
	r.username, r.secret_ref, r.password_ciphertext, r.tls_mode, r.max_rows, r.max_write_rows,
	r.statement_timeout_ms, r.enabled, r.version, r.created_at, r.updated_at FROM database_resources r`

func (s *Store) scanResource(row scanner) (Resource, error) {
	var r Resource
	var secretRef sql.NullString
	var sealed []byte
	err := row.Scan(&r.ID, &r.ResourceKey, &r.DisplayName, &r.Host, &r.Port, &r.DatabaseName,
		&r.Username, &secretRef, &sealed, &r.TLSMode, &r.MaxRows, &r.MaxWriteRows,
		&r.StatementTimeoutMS, &r.Enabled, &r.Version, &r.CreatedAt, &r.UpdatedAt)
	if err != nil {
		return Resource{}, err
	}
	r.SecretRef = secretRef.String
	if len(sealed) > 0 {
		r.Password, err = auth.OpenResourcePassword(s.secretPepper, r.ID, sealed)
		if err != nil {
			return Resource{}, fmt.Errorf("decrypt resource password: %w", err)
		}
		r.PasswordSet = true
	}
	return r, nil
}

func (s *Store) sealPassword(resourceID, password string) ([]byte, error) {
	if password == "" {
		return nil, nil
	}
	return auth.SealResourcePassword(s.secretPepper, resourceID, password)
}

func (s *Store) ListResources(ctx context.Context) ([]Resource, error) {
	return queryAll(ctx, s.db, s.scanResource, resourceSelect+` ORDER BY r.resource_key`)
}

func (s *Store) VisibleResources(ctx context.Context, principalID string) ([]Resource, error) {
	return queryAll(ctx, s.db, s.scanResource, resourceSelect+` WHERE r.enabled=TRUE AND EXISTS (
		SELECT 1 FROM grants g WHERE g.resource_id=r.id AND g.principal_id=? AND g.revoked_at IS NULL)
		ORDER BY r.resource_key`, principalID)
}

func (s *Store) GetResourceByKey(ctx context.Context, key string) (Resource, error) {
	return s.scanResource(s.db.QueryRowContext(ctx, resourceSelect+` WHERE r.resource_key=?`, key))
}

func (s *Store) GetResource(ctx context.Context, resourceID string) (Resource, error) {
	return s.scanResource(s.db.QueryRowContext(ctx, resourceSelect+` WHERE r.id=?`, resourceID))
}

// CreateResources registers every resource or none of them.
func (s *Store) CreateResources(ctx context.Context, resources []Resource) ([]Resource, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	ids := make([]string, 0, len(resources))
	for _, r := range resources {
		r.ID = id.New()
		sealed, err := s.sealPassword(r.ID, r.Password)
		if err != nil {
			return nil, err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO database_resources
			(id, resource_key, display_name, host, port, database_name, username, secret_ref, password_ciphertext,
			 tls_mode, max_rows, max_write_rows, statement_timeout_ms, enabled)
			VALUES (?,?,?,?,?,?,?,NULLIF(?,''),?,?,?,?,?,?)`, r.ID, r.ResourceKey, r.DisplayName,
			r.Host, r.Port, r.DatabaseName, r.Username, r.SecretRef, sealed,
			r.TLSMode, r.MaxRows, r.MaxWriteRows, r.StatementTimeoutMS, r.Enabled)
		if err != nil {
			return nil, err
		}
		ids = append(ids, r.ID)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	items := make([]Resource, 0, len(ids))
	for _, resourceID := range ids {
		item, err := s.GetResource(ctx, resourceID)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, nil
}

// UpdateResource keeps the stored credential when no new password is given; a
// new password also replaces a legacy secret reference.
func (s *Store) UpdateResource(ctx context.Context, r Resource, expectedVersion uint64) (Resource, error) {
	sealed, err := s.sealPassword(r.ID, r.Password)
	if err != nil {
		return Resource{}, err
	}
	err = s.execOne(ctx, `UPDATE database_resources SET display_name=?, host=?, port=?, database_name=?, username=?,
		secret_ref=IF(?, NULL, secret_ref), password_ciphertext=COALESCE(?, password_ciphertext),
		tls_mode=?, max_rows=?, max_write_rows=?, statement_timeout_ms=?, enabled=?, version=version+1
		WHERE id=? AND version=?`, r.DisplayName, r.Host, r.Port, r.DatabaseName, r.Username,
		sealed != nil, sealed, r.TLSMode, r.MaxRows, r.MaxWriteRows, r.StatementTimeoutMS, r.Enabled, r.ID, expectedVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return Resource{}, ErrConflict
	}
	if err != nil {
		return Resource{}, err
	}
	return s.GetResource(ctx, r.ID)
}
