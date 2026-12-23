package query

import (
	"testing"
	"time"

	"github.com/yogel/db-access-gateway/internal/authz"
	"github.com/yogel/db-access-gateway/internal/control"
	"github.com/yogel/db-access-gateway/internal/sqlguard"
)

func TestReadLimitsFollowEffectivePolicy(t *testing.T) {
	plan, err := sqlguard.Inspect("SELECT id FROM users WHERE id = 1 LIMIT 200", "app")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name          string
		resourceLimit uint32
		grantLimit    uint32
		wantErr       bool
	}{
		{"current grant", 1000, 200, false},
		{"stricter grant", 1000, 100, true},
		{"larger grant", 1000, 500, false},
		{"stricter resource", 100, 200, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			decision := authz.Evaluate([]control.Grant{{Action: "query_read", RowLimit: &tc.grantLimit}}, authz.QueryRead)
			limit := effectiveRows(tc.resourceLimit, decision.Constraints.RowLimit, 0)
			err := plan.ValidateReadLimits(limit, nil)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateReadLimits error=%v, wantErr=%v", err, tc.wantErr)
			}
			// max_rows can further reduce returned rows, but never raise the policy cap.
			if got := effectiveRows(tc.resourceLimit, decision.Constraints.RowLimit, 50); got != 50 {
				t.Fatalf("requested output limit=%d, want 50", got)
			}
		})
	}
}

func TestEffectiveTimeoutFollowsConstraints(t *testing.T) {
	grantMS := uint32(5000)
	if got := effectiveTimeout(10000, &grantMS); got != 5*time.Second {
		t.Fatalf("timeout=%v, want 5s", got)
	}
	grantMS = 2000
	if got := effectiveTimeout(10000, &grantMS); got != 2*time.Second {
		t.Fatalf("changed grant timeout=%v, want 2s", got)
	}
	if got := effectiveTimeout(1000, &grantMS); got != time.Second {
		t.Fatalf("resource timeout=%v, want 1s", got)
	}
}
