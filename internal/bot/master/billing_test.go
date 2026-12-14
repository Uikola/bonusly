package master

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Uikola/bonusly/internal/db/gen"
)

func TestParseIDAndNumber(t *testing.T) {
	cases := []struct {
		in     string
		id     int64
		number int
		ok     bool
	}{
		{"42", 42, 30, true},
		{"42 7", 42, 7, true},
		{"  42   60 ", 42, 60, true},
		{"", 0, 0, false},
		{"abc", 0, 0, false},
		{"0", 0, 0, false},
		{"42 400", 0, 0, false},
		{"42 -3", 0, 0, false},
		{"42 x", 0, 0, false},
	}
	for _, tc := range cases {
		id, n, ok := parseIDAndNumber(tc.in, 30)
		if id != tc.id || n != tc.number || ok != tc.ok {
			t.Errorf("parseIDAndNumber(%q) = %d, %d, %v; want %d, %d, %v", tc.in, id, n, ok, tc.id, tc.number, tc.ok)
		}
	}
}

func TestCutID(t *testing.T) {
	if id, rest, ok := cutID("7 спам клиентов"); id != 7 || rest != "спам клиентов" || !ok {
		t.Fatalf("cutID with reason = %d, %q, %v", id, rest, ok)
	}
	if id, rest, ok := cutID("9"); id != 9 || rest != "" || !ok {
		t.Fatalf("cutID without reason = %d, %q, %v", id, rest, ok)
	}
	if _, _, ok := cutID("нет id"); ok {
		t.Fatal("cutID must reject text without an id")
	}
}

func TestSubscriptionLabel(t *testing.T) {
	ends := time.Date(2026, 12, 17, 12, 0, 0, 0, msk)
	base := gen.Tenant{Title: "Кофейня", TrialEndsAt: pgtype.Timestamptz{Time: ends, Valid: true}}

	if got := tenantLabel(base); got != "Кофейня · триал до 17.12" {
		t.Errorf("trial label = %q", got)
	}

	paid := base
	paid.Status = "active"
	paid.PaidUntil = pgtype.Timestamptz{Time: time.Date(2027, 1, 1, 0, 0, 0, 0, msk), Valid: true}
	if got := tenantLabel(paid); got != "Кофейня · оплачен до 01.01" {
		t.Errorf("paid label = %q", got)
	}

	suspended := base
	suspended.Status = "suspended"
	if got := tenantLabel(suspended); got != "Кофейня · приостановлен" {
		t.Errorf("suspended label = %q", got)
	}
}
