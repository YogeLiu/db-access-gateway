package control

import (
	"context"
	"database/sql"
	"errors"

	"github.com/go-sql-driver/mysql"

	"github.com/yogel/db-access-gateway/internal/id"
)

var ErrUsernameExists = errors.New("username already exists")

const (
	principalColumns = `p.id, p.username, p.display_name, p.role, p.status, p.password_hash, p.created_at, p.updated_at`
	principalSelect  = `SELECT ` + principalColumns + ` FROM principals p`
)

func scanPrincipal(row scanner) (Principal, error) {
	var p Principal
	var passwordHash sql.NullString
	err := row.Scan(&p.ID, &p.Username, &p.DisplayName, &p.Role, &p.Status, &passwordHash, &p.CreatedAt, &p.UpdatedAt)
	p.PasswordHash = passwordHash.String
	p.PasswordSet = passwordHash.String != ""
	return p, err
}

func (s *Store) ListPrincipals(ctx context.Context) ([]Principal, error) {
	return queryAll(ctx, s.db, scanPrincipal, principalSelect+` ORDER BY p.username`)
}

func (s *Store) GetPrincipal(ctx context.Context, principalID string) (Principal, error) {
	return scanPrincipal(s.db.QueryRowContext(ctx, principalSelect+` WHERE p.id=?`, principalID))
}

func (s *Store) GetPrincipalByUsername(ctx context.Context, username string) (Principal, error) {
	return scanPrincipal(s.db.QueryRowContext(ctx, principalSelect+` WHERE p.username=?`, username))
}

func (s *Store) CreatePrincipal(ctx context.Context, username, displayName, passwordHash string) (Principal, error) {
	principalID := id.New()
	_, err := s.db.ExecContext(ctx, `INSERT INTO principals(id, username, display_name, role, password_hash, status)
		VALUES (?,?,?,'user',?,'active')`, principalID, username, displayName, passwordHash)
	if err != nil {
		return Principal{}, err
	}
	return s.GetPrincipal(ctx, principalID)
}

func (s *Store) EnsureDefaultAdmin(ctx context.Context, passwordHash string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO principals
		(id, username, display_name, role, password_hash, status) VALUES (?,?,?,?,?,?)
		ON DUPLICATE KEY UPDATE role='admin', password_hash=IF(principals.password_hash IS NULL, VALUES(password_hash), principals.password_hash)`,
		id.New(), "admin", "系统管理员", "admin", passwordHash, "active")
	return err
}

// PrincipalUpdate leaves nil fields unchanged.
type PrincipalUpdate struct {
	Username     *string
	DisplayName  *string
	Status       *string
	PasswordHash *string
}

func (s *Store) UpdatePrincipal(ctx context.Context, principalID string, update PrincipalUpdate) error {
	err := s.execOne(ctx, `UPDATE principals SET username=COALESCE(?, username),
		display_name=COALESCE(?, display_name), status=COALESCE(?, status),
		password_hash=COALESCE(?, password_hash) WHERE id=?`,
		update.Username, update.DisplayName, update.Status, update.PasswordHash, principalID)
	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) && mysqlErr.Number == 1062 {
		return ErrUsernameExists
	}
	return err
}
