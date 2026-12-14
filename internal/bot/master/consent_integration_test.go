//go:build integration

package master

import (
	"context"
	"testing"

	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/testutil"
)

// Consents must be recorded once per owner and follow the current offer
// version when the owner agrees again.
func TestConsentRecording(t *testing.T) {
	pool := testutil.DB(t)
	q := gen.New(pool)
	ctx := context.Background()

	if err := q.UpsertOwnerConsent(ctx, gen.UpsertOwnerConsentParams{TgID: 501, OfferVersion: "2026-11"}); err != nil {
		t.Fatalf("first UpsertOwnerConsent() error = %v", err)
	}
	if err := q.UpsertOwnerConsent(ctx, gen.UpsertOwnerConsentParams{TgID: 501, OfferVersion: OfferVersion}); err != nil {
		t.Fatalf("second UpsertOwnerConsent() error = %v", err)
	}

	var version string
	if err := pool.QueryRow(ctx, `SELECT offer_version FROM owner_consents WHERE tg_id = 501`).Scan(&version); err != nil {
		t.Fatalf("read consent: %v", err)
	}
	if version != OfferVersion {
		t.Fatalf("stored offer version = %q, want %q", version, OfferVersion)
	}

	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM owner_consents`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("consent rows = %d (err %v), want 1", n, err)
	}
}
