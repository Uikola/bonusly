//go:build integration

package loyalty

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/testutil"
)

// TestAccrueCooldown blocks a second accrual to the same client within
// the cooldown window, even when both scans happen back to back.
func TestAccrueCooldown(t *testing.T) {
	pool := testutil.DB(t)
	s := NewService(pool)
	ctx := context.Background()

	q := gen.New(pool)
	tenant, err := q.CreateTenant(ctx, gen.CreateTenantParams{
		BotID:          1,
		Username:       "cooldown_bot",
		Title:          "Тест",
		TokenEncrypted: []byte("x"),
		WebhookPath:    "cooldown_test",
		Status:         "trial",
		TrialEndsAt:    pgtype.Timestamptz{Time: time.Now().Add(24 * time.Hour), Valid: true},
	})
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	ownerName := "owner"
	if err := q.CreateMember(ctx, gen.CreateMemberParams{TenantID: tenant.ID, TgID: 2, Role: RoleOwner, Username: &ownerName}); err != nil {
		t.Fatalf("create member: %v", err)
	}
	member, found, err := s.Member(ctx, tenant.ID, 2)
	if err != nil || !found {
		t.Fatalf("member: %v (found %t)", err, found)
	}
	client, rerr := s.RegisterClient(ctx, tenant.ID, 9999, "maria")
	if rerr != nil {
		t.Fatalf("register: %v", rerr)
	}

	params := AccrueParams{TenantID: tenant.ID, CardCode: client.CardCode, MemberID: member.ID, Source: "app"}
	if _, err := s.Accrue(ctx, params); err != nil {
		t.Fatalf("accrue 1: %v", err)
	}
	_, err = s.Accrue(ctx, params)
	if !errors.Is(err, ErrCooldown) {
		t.Fatalf("accrue 2: err = %v, want ErrCooldown", err)
	}
}
