package control

import (
	"context"
	"time"
)

const tokenIsValid = `t.revoked_at IS NULL AND (t.expires_at IS NULL OR t.expires_at>NOW(6))`

func (s *Store) InsertToken(ctx context.Context, tokenID, principalID, name, prefix string, digest [32]byte, expiresAt *time.Time, ciphertext []byte) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO api_tokens(id, principal_id, name, prefix, token_digest, expires_at, token_ciphertext)
		VALUES (?,?,?,?,?,?,?)`, tokenID, principalID, name, prefix, digest[:], expiresAt, ciphertext)
	return err
}

func (s *Store) TokenCiphertext(ctx context.Context, tokenID, principalID string) ([]byte, error) {
	var ciphertext []byte
	err := s.db.QueryRowContext(ctx, `SELECT t.token_ciphertext FROM api_tokens t
		WHERE t.id=? AND t.principal_id=? AND `+tokenIsValid, tokenID, principalID).Scan(&ciphertext)
	return ciphertext, err
}

func (s *Store) PrincipalByTokenDigest(ctx context.Context, digest [32]byte) (Principal, error) {
	return scanPrincipal(s.db.QueryRowContext(ctx, `SELECT `+principalColumns+`
		FROM api_tokens t JOIN principals p ON p.id=t.principal_id
		WHERE t.token_digest=? AND p.status='active' AND `+tokenIsValid, digest[:]))
}

func (s *Store) ListTokens(ctx context.Context, principalID string) ([]APIToken, error) {
	return queryAll(ctx, s.db, func(row scanner) (APIToken, error) {
		var t APIToken
		err := row.Scan(&t.ID, &t.Name, &t.Prefix, &t.ExpiresAt, &t.RevokedAt, &t.CreatedAt, &t.ConfigAvailable)
		return t, err
	}, `SELECT id, name, prefix, expires_at, revoked_at, created_at, token_ciphertext IS NOT NULL
		FROM api_tokens WHERE principal_id=? ORDER BY created_at DESC`, principalID)
}

func (s *Store) DeleteTokenForPrincipal(ctx context.Context, tokenID, principalID string) error {
	return s.execOne(ctx, `DELETE FROM api_tokens WHERE id=? AND principal_id=?`, tokenID, principalID)
}

func (s *Store) InsertSession(ctx context.Context, sessionID, principalID string, digest [32]byte, expiresAt time.Time) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO web_sessions(id, principal_id, token_digest, expires_at) VALUES (?,?,?,?)`,
		sessionID, principalID, digest[:], expiresAt)
	return err
}

func (s *Store) PrincipalBySessionDigest(ctx context.Context, digest [32]byte) (Principal, error) {
	return scanPrincipal(s.db.QueryRowContext(ctx, `SELECT `+principalColumns+`
		FROM web_sessions s JOIN principals p ON p.id=s.principal_id
		WHERE s.token_digest=? AND s.expires_at>NOW(6) AND p.status='active'`, digest[:]))
}

func (s *Store) DeleteSession(ctx context.Context, digest [32]byte) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE token_digest=?`, digest[:])
	return err
}

func (s *Store) DeleteSessionsForPrincipal(ctx context.Context, principalID string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE principal_id=?`, principalID)
	return err
}
