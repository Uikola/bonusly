//go:build integration

package tenants

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Uikola/bonusly/internal/bot"
	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/testutil"
	"github.com/Uikola/bonusly/internal/tgx"
)

const (
	childToken  = "222222222:CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC"
	masterBotID = int64(9022786679)
)

var testKey = bytes.Repeat([]byte{7}, 32)

// fakeTG records provisioning calls instead of reaching Telegram.
type fakeTG struct {
	me       tgx.User
	getMeErr error
	setErr   error
	sets     []tgx.SetWebhookParams
	deletes  int
}

func (f *fakeTG) GetMe(context.Context, string) (*tgx.User, error) {
	if f.getMeErr != nil {
		return nil, f.getMeErr
	}
	me := f.me
	return &me, nil
}

func (f *fakeTG) SetWebhook(_ context.Context, _ string, p tgx.SetWebhookParams) error {
	if f.setErr != nil {
		return f.setErr
	}
	f.sets = append(f.sets, p)
	return nil
}

func (f *fakeTG) DeleteWebhook(context.Context, string) error {
	f.deletes++
	return nil
}

func newTestService(t *testing.T) (*Service, *fakeTG, *gen.Queries) {
	t.Helper()
	pool := testutil.DB(t)
	tg := &fakeTG{me: tgx.User{ID: 222222222, Username: "coffeego_bot", FirstName: "Кофейня"}}
	cipher, err := tgx.NewCipher(hex.EncodeToString(testKey))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	svc := NewService(Deps{
		Pool:        pool,
		TG:          tg,
		Cipher:      cipher,
		MasterBotID: masterBotID,
		SecretKey:   testKey,
		WebhookBase: "https://bonusly.example.com",
		Trial:       14 * 24 * time.Hour,
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return svc, tg, gen.New(pool)
}

func TestCreate(t *testing.T) {
	create := func(svc *Service, owner int64) (gen.Tenant, error) {
		return svc.Create(context.Background(), CreateParams{Token: childToken, OwnerID: owner})
	}

	t.Run("provisions tenant with owner and signed webhook", func(t *testing.T) {
		svc, tg, q := newTestService(t)

		tenant, err := create(svc, 1001)
		if err != nil {
			t.Fatalf("Create() error = %v", err)
		}
		if tenant.BotID != 222222222 || tenant.Status != "trial" || tenant.Title != "Кофейня" {
			t.Fatalf("tenant = %+v", tenant)
		}
		if tenant.WebhookPath != bot.WebhookPath(childToken) {
			t.Fatalf("webhook path = %q, want %q", tenant.WebhookPath, bot.WebhookPath(childToken))
		}
		if d := time.Until(tenant.TrialEndsAt.Time) - 14*24*time.Hour; d > time.Minute || d < -time.Minute {
			t.Fatalf("trial_ends_at is %v away from now+14d", d)
		}

		owned, err := q.ListTenantsByOwner(context.Background(), 1001)
		if err != nil || len(owned) != 1 || owned[0].ID != tenant.ID {
			t.Fatalf("owner tenants = %d (err %v), want the new tenant", len(owned), err)
		}

		stored, err := q.GetTenantByBotID(context.Background(), 222222222)
		if err != nil {
			t.Fatalf("GetTenantByBotID: %v", err)
		}
		plain, err := cipher(t).Decrypt(stored.TokenEncrypted)
		if err != nil || string(plain) != childToken {
			t.Fatalf("stored token does not decrypt to the original: %v", err)
		}

		if len(tg.sets) != 1 {
			t.Fatalf("setWebhook calls = %d, want 1", len(tg.sets))
		}
		p := tg.sets[0]
		if p.URL != "https://bonusly.example.com/webhook/"+bot.WebhookPath(childToken) {
			t.Errorf("webhook url = %q", p.URL)
		}
		if p.SecretToken != bot.WebhookSecret(testKey, childToken) {
			t.Errorf("webhook secret = %q", p.SecretToken)
		}
		if !p.DropPendingUpdates {
			t.Error("drop_pending_updates must be set")
		}
		if tg.deletes != 0 {
			t.Errorf("deleteWebhook calls = %d, want 0", tg.deletes)
		}

		if err := svc.UpdateTitle(context.Background(), tenant.ID, "Кофейня Утро"); err != nil {
			t.Fatalf("UpdateTitle() error = %v", err)
		}
		if owned, _ := q.ListTenantsByOwner(context.Background(), 1001); owned[0].Title != "Кофейня Утро" {
			t.Fatalf("title = %q, want it updated", owned[0].Title)
		}
	})

	t.Run("rejects the same bot twice", func(t *testing.T) {
		svc, tg, q := newTestService(t)
		if _, err := create(svc, 1001); err != nil {
			t.Fatalf("first Create() error = %v", err)
		}

		if _, err := create(svc, 1002); !errors.Is(err, ErrDuplicateBot) {
			t.Fatalf("second Create() error = %v, want ErrDuplicateBot", err)
		}
		running, err := q.ListRunningTenants(context.Background())
		if err != nil || len(running) != 1 {
			t.Fatalf("running tenants = %d (err %v), want 1", len(running), err)
		}
		if len(tg.sets) != 1 {
			t.Fatalf("setWebhook calls = %d, want 1", len(tg.sets))
		}
	})

	t.Run("rejects the master bot token", func(t *testing.T) {
		svc, tg, _ := newTestService(t)
		tg.me.ID = masterBotID

		if _, err := create(svc, 1001); !errors.Is(err, ErrMasterToken) {
			t.Fatalf("Create() error = %v, want ErrMasterToken", err)
		}
		if len(tg.sets) != 0 {
			t.Fatalf("setWebhook calls = %d, want 0", len(tg.sets))
		}
	})

	t.Run("webhook failure leaves no tenant", func(t *testing.T) {
		svc, tg, q := newTestService(t)
		tg.setErr = errors.New("telegram down")

		if _, err := create(svc, 1001); err == nil {
			t.Fatal("Create() succeeded, want error")
		}
		running, err := q.ListRunningTenants(context.Background())
		if err != nil || len(running) != 0 {
			t.Fatalf("running tenants = %d (err %v), want 0", len(running), err)
		}
	})

	t.Run("storage failure removes the webhook", func(t *testing.T) {
		svc, tg, q := newTestService(t)
		// A foreign tenant squatting the same webhook path makes the insert fail.
		if _, err := q.CreateTenant(context.Background(), gen.CreateTenantParams{
			BotID:          777777777,
			Username:       "squatter_bot",
			Title:          "squatter",
			TokenEncrypted: []byte("x"),
			WebhookPath:    bot.WebhookPath(childToken),
			Status:         "trial",
			TrialEndsAt:    pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true},
		}); err != nil {
			t.Fatalf("seed conflicting tenant: %v", err)
		}

		if _, err := create(svc, 1001); err == nil {
			t.Fatal("Create() succeeded, want storage error")
		}
		if tg.deletes != 1 {
			t.Fatalf("deleteWebhook calls = %d, want 1", tg.deletes)
		}
		if owned, _ := q.ListTenantsByOwner(context.Background(), 1001); len(owned) != 0 {
			t.Fatalf("owner tenants = %d, want 0", len(owned))
		}
	})
}

func cipher(t *testing.T) *tgx.Cipher {
	t.Helper()
	c, err := tgx.NewCipher(hex.EncodeToString(testKey))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	return c
}
