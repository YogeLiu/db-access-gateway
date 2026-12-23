package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

const testPepper = "test-pepper-0123456789abcdef0123"

// newTestStore migrates a separate schema on TEST_MYSQL_DSN and drops it afterwards.
// The DSN needs CREATE/DROP DATABASE on a disposable server; never use production.
func newTestStore(t *testing.T) *Store {
	t.Helper()
	store := newEmptyTestStore(t)
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return store
}

func newEmptyTestStore(t *testing.T) *Store {
	t.Helper()
	dsn := os.Getenv("TEST_MYSQL_DSN")
	if dsn == "" {
		t.Skip("TEST_MYSQL_DSN not set")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.DBName = ""
	admin, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admin.Close() })
	cfg.DBName = fmt.Sprintf("gateway_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec("CREATE DATABASE " + cfg.DBName); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec("DROP DATABASE " + cfg.DBName) })
	store, err := Open(cfg.FormatDSN(), testPepper)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func must[T any](t *testing.T) func(T, error) T {
	return func(value T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
}

// Releases before audit cursors ended at migration 18; their data must survive.
func TestMigrateUpgradesPreviousRelease(t *testing.T) {
	store, ctx := newEmptyTestStore(t), context.Background()
	all := migrations
	t.Cleanup(func() { migrations = all })
	migrations = all[:18]
	if err := store.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		"INSERT INTO database_resources(id,resource_key,display_name,host,database_name,username) VALUES ('r','app','App','db','app','reader')",
		"INSERT INTO masking_rules(resource_id,table_name,column_name,mode) VALUES ('r','users','phone','partial')",
		"INSERT INTO audit_logs(request_id,tool,outcome) VALUES ('old','query_sql','SUCCEEDED')",
	} {
		if _, err := store.db.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	migrations = all
	for range 2 { // The second run must be a no-op.
		if err := store.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	page := must[AuditPage](t)(store.ListAudits(ctx, 0, 20))
	if len(page.Items) != 1 || page.Items[0].SensitivityStatus != "unknown" || page.Items[0].SQLText != nil {
		t.Fatalf("audit after upgrade: %+v", page.Items)
	}
	if err := store.SaveMaskRule(ctx, MaskRule{ResourceID: "r", TableName: "users", ColumnName: "profile", Mode: "content"}); err != nil {
		t.Fatal(err)
	}
	rules := must[[]MaskRule](t)(store.MaskRules(ctx, "r"))
	if len(rules) != 2 || rules[0].Mode != "partial" || rules[1].Mode != "content" || *rules[1].KeepPrefix != 1 {
		t.Fatalf("rules after upgrade: %+v", rules)
	}
	if r := must[Resource](t)(store.GetResource(ctx, "r")); r.Version != 2 || r.PasswordSet {
		t.Fatalf("resource after upgrade: %+v", r)
	}
}

func TestPrincipalUpdates(t *testing.T) {
	store, ctx := newTestStore(t), context.Background()
	owner := must[Principal](t)(store.CreatePrincipal(ctx, "old-login", "old-name", "original-hash"))
	must[Principal](t)(store.CreatePrincipal(ctx, "taken", "", "other-hash"))
	username, displayName := "new-login", "新名字"
	for range 2 { // An unchanged submission must also succeed.
		if err := store.UpdatePrincipal(ctx, owner.ID, PrincipalUpdate{Username: &username, DisplayName: &displayName}); err != nil {
			t.Fatal(err)
		}
	}
	got := must[Principal](t)(store.GetPrincipalByUsername(ctx, username))
	if got.ID != owner.ID || got.DisplayName != displayName || got.Status != "active" || got.Role != "user" || got.PasswordHash != "original-hash" {
		t.Fatalf("profile update changed unrelated fields: %+v", got)
	}
	taken := "taken"
	if err := store.UpdatePrincipal(ctx, owner.ID, PrincipalUpdate{Username: &taken}); !errors.Is(err, ErrUsernameExists) {
		t.Fatalf("duplicate username: %v", err)
	}
	if err := store.UpdatePrincipal(ctx, "missing", PrincipalUpdate{DisplayName: &displayName}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing user: %v", err)
	}
	for range 2 {
		if err := store.EnsureDefaultAdmin(ctx, "admin-hash"); err != nil {
			t.Fatal(err)
		}
	}
	if users := must[[]Principal](t)(store.ListPrincipals(ctx)); len(users) != 3 {
		t.Fatalf("users: %+v", users)
	}
}

// The test servers run with a non-UTC default time zone to expose offset bugs.
func TestTokenAndSessionLifecycle(t *testing.T) {
	store, ctx := newTestStore(t), context.Background()
	owner := must[Principal](t)(store.CreatePrincipal(ctx, "owner", "", "hash"))
	insert := func(id string, expires *time.Time) [32]byte {
		digest := [32]byte{id[0]}
		if err := store.InsertToken(ctx, id, owner.ID, "test", "prefix", digest, expires, []byte("ciphertext")); err != nil {
			t.Fatal(err)
		}
		return digest
	}
	soon, past := time.Now().Add(time.Minute), time.Now().Add(-time.Minute)
	for _, tc := range []struct {
		id      string
		expires *time.Time
		valid   bool
	}{{"forever", nil, true}, {"soon", &soon, true}, {"past", &past, false}} {
		digest := insert(tc.id, tc.expires)
		_, err := store.PrincipalByTokenDigest(ctx, digest)
		if (err == nil) != tc.valid {
			t.Fatalf("%s token: err=%v", tc.id, err)
		}
		if _, err := store.TokenCiphertext(ctx, tc.id, owner.ID); (err == nil) != tc.valid {
			t.Fatalf("%s token secret: err=%v", tc.id, err)
		}
		if _, err := store.TokenCiphertext(ctx, tc.id, "other"); !errors.Is(err, sql.ErrNoRows) {
			t.Fatal("cross-user token retrieval allowed")
		}
	}
	tokens := must[[]APIToken](t)(store.ListTokens(ctx, owner.ID))
	if len(tokens) != 3 || !tokens[0].ConfigAvailable {
		t.Fatalf("tokens: %+v", tokens)
	}
	for _, token := range tokens {
		if token.ID == "soon" && token.ExpiresAt.Sub(soon).Abs() > time.Second || token.ID == "forever" && token.ExpiresAt != nil {
			t.Fatalf("expiry changed in storage: %+v", token)
		}
		if time.Since(token.CreatedAt).Abs() > time.Minute {
			t.Fatalf("created_at is not the current instant: %v", token.CreatedAt)
		}
	}
	if err := store.DeleteTokenForPrincipal(ctx, "soon", "other"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("cross-user deletion allowed")
	}
	if err := store.DeleteTokenForPrincipal(ctx, "soon", owner.ID); err != nil {
		t.Fatal(err)
	}

	live, expired := [32]byte{1}, [32]byte{2}
	for digest, expires := range map[[32]byte]time.Time{live: soon, expired: past} {
		if err := store.InsertSession(ctx, fmt.Sprint(digest[0]), owner.ID, digest, expires); err != nil {
			t.Fatal(err)
		}
	}
	must[Principal](t)(store.PrincipalBySessionDigest(ctx, live))
	if _, err := store.PrincipalBySessionDigest(ctx, expired); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expired session: %v", err)
	}
	disabled := "disabled"
	if err := store.UpdatePrincipal(ctx, owner.ID, PrincipalUpdate{Status: &disabled}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PrincipalBySessionDigest(ctx, live); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("disabled user kept a session")
	}
}

func TestResourceCredentialsAndGrants(t *testing.T) {
	store, ctx := newTestStore(t), context.Background()
	user := must[Principal](t)(store.CreatePrincipal(ctx, "user", "", "hash"))
	base := Resource{DisplayName: "App", Host: "db", Port: 3306, DatabaseName: "app", Username: "app", TLSMode: "required",
		MaxRows: 100, MaxWriteRows: 10, StatementTimeoutMS: 1000, Enabled: true}
	sealed, legacy := base, base
	sealed.ResourceKey, sealed.Password = "sealed", "secret"
	legacy.ResourceKey, legacy.SecretRef = "legacy", "app_prod"
	items := must[[]Resource](t)(store.CreateResources(ctx, []Resource{sealed, legacy}))
	if items[0].Password != "secret" || items[0].SecretRef != "" || items[1].PasswordSet || items[1].SecretRef != "app_prod" {
		t.Fatalf("created resources: %+v", items)
	}
	if _, err := store.CreateResources(ctx, []Resource{{ResourceKey: "new", TLSMode: "required"}, legacy}); err == nil {
		t.Fatal("duplicate resource_key accepted")
	}
	if all := must[[]Resource](t)(store.ListResources(ctx)); len(all) != 2 {
		t.Fatal("failed batch was partially stored")
	}

	// Without a password both credential kinds are kept; a new password replaces the legacy reference.
	for i, item := range items {
		item.Password = ""
		updated := must[Resource](t)(store.UpdateResource(ctx, item, item.Version))
		if updated.Password != items[i].Password || updated.SecretRef != items[i].SecretRef || updated.Version != 2 {
			t.Fatalf("update lost credentials: %+v", updated)
		}
		if _, err := store.UpdateResource(ctx, item, item.Version); !errors.Is(err, ErrConflict) {
			t.Fatalf("stale version accepted: %v", err)
		}
	}
	items[1].Password = "rotated"
	if r := must[Resource](t)(store.UpdateResource(ctx, items[1], 2)); r.Password != "rotated" || r.SecretRef != "" {
		t.Fatalf("rotated resource: %+v", r)
	}

	limit := uint32(50)
	grant := Grant{PrincipalID: user.ID, ResourceID: items[0].ID, Action: "query_read", RowLimit: &limit}
	first := must[Grant](t)(store.UpsertGrant(ctx, grant))
	if first.Username != "user" || first.ResourceKey != "sealed" || *first.RowLimit != 50 || first.StatementTimeoutMS != nil {
		t.Fatalf("grant: %+v", first)
	}
	grant.ResourceID = "missing"
	if _, err := store.UpsertGrant(ctx, grant); err == nil {
		t.Fatal("grant for an unknown resource accepted")
	}
	first.Action, first.RowLimit = "query_write", nil
	for range 2 {
		if g := must[Grant](t)(store.UpdateGrant(ctx, first)); g.Action != "query_write" || g.RowLimit != nil {
			t.Fatalf("updated grant: %+v", g)
		}
	}
	must[Grant](t)(store.UpsertGrant(ctx, Grant{PrincipalID: user.ID, ResourceID: items[0].ID, Action: "schema_read"}))
	access := must[[]PrincipalAccess](t)(store.ListPrincipalAccess(ctx, user.ID))
	if len(access) != 1 || len(access[0].Grants) != 2 {
		t.Fatalf("access: %+v", access)
	}
	if visible := must[[]Resource](t)(store.VisibleResources(ctx, user.ID)); len(visible) != 1 || visible[0].ID != items[0].ID {
		t.Fatalf("visible: %+v", visible)
	}
	if err := store.RevokeGrant(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.RevokeGrant(ctx, first.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("second revoke: %v", err)
	}
	if grants := must[[]Grant](t)(store.EffectiveGrants(ctx, user.ID, items[0].ID)); len(grants) != 1 {
		t.Fatalf("grants after revoke: %+v", grants)
	}
	if g := must[Grant](t)(store.UpsertGrant(ctx, Grant{PrincipalID: user.ID, ResourceID: items[0].ID, Action: "query_write"})); g.ID != first.ID || g.RevokedAt != nil {
		t.Fatalf("revoked grant was not restored: %+v", g)
	}
}
