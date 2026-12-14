//go:build integration

package billing

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Uikola/bonusly/internal/bot"
	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/testutil"
	"github.com/Uikola/bonusly/internal/tgx"
)

var ctx = context.Background()

var testKey = bytes.Repeat([]byte{9}, 32)

var seedSeq atomic.Int64

// fakeBots records start/stop calls.
type fakeBots struct {
	mu       sync.Mutex
	attached []int64
	detached []int64
	fail     map[int64]error
}

func (f *fakeBots) Attach(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err, ok := f.fail[id]; ok {
		return err
	}
	f.attached = append(f.attached, id)
	return nil
}

func (f *fakeBots) Detach(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err, ok := f.fail[id]; ok {
		return err
	}
	f.detached = append(f.detached, id)
	return nil
}

// fakeTG records webhook provisioning.
type fakeTG struct {
	sets    []tgx.SetWebhookParams
	deletes int
}

func (f *fakeTG) GetMe(context.Context, string) (*tgx.User, error) { return &tgx.User{}, nil }

func (f *fakeTG) SetWebhook(_ context.Context, _ string, p tgx.SetWebhookParams) error {
	f.sets = append(f.sets, p)
	return nil
}

func (f *fakeTG) DeleteWebhook(context.Context, string) error {
	f.deletes++
	return nil
}

// fakeNotifier collects messages per owner and for the operator.
type fakeNotifier struct {
	mu        sync.Mutex
	owners    map[int64][]string
	operators []string
	failOwner int64
}

func (n *fakeNotifier) owner(_ context.Context, tgID int64, text string) error {
	if tgID == n.failOwner {
		return errors.New("bot was blocked by the user")
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.owners[tgID] = append(n.owners[tgID], text)
	return nil
}

func (n *fakeNotifier) operator(_ context.Context, text string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.operators = append(n.operators, text)
	return nil
}

func (n *fakeNotifier) last(tgID int64) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	msgs := n.owners[tgID]
	if len(msgs) == 0 {
		return ""
	}
	return msgs[len(msgs)-1]
}

type harness struct {
	t     *testing.T
	s     *Scheduler
	q     *gen.Queries
	pool  *pgxpool.Pool
	bots  *fakeBots
	tg    *fakeTG
	notes *fakeNotifier
	c     *tgx.Cipher
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	pool := testutil.DB(t)
	cipher, err := tgx.NewCipher("0909090909090909090909090909090909090909090909090909090909090909")
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	h := &harness{
		t:     t,
		q:     gen.New(pool),
		pool:  pool,
		bots:  &fakeBots{fail: map[int64]error{}},
		tg:    &fakeTG{},
		notes: &fakeNotifier{owners: map[int64][]string{}},
		c:     cipher,
	}
	h.s = New(Deps{
		Pool:           pool,
		TG:             h.tg,
		Bots:           h.bots,
		Cipher:         cipher,
		NotifyOwner:    h.notes.owner,
		NotifyOperator: h.notes.operator,
		SecretKey:      testKey,
		WebhookBase:    "https://bonusly.example.com",
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return h
}

// seed creates a trial tenant owned by ownerTg whose trial ends at
// created+14d; the token is deterministic per tenant.
func (h *harness) seed(ownerTg int64, created time.Time) (gen.Tenant, string) {
	h.t.Helper()
	n := seedSeq.Add(1)
	token := "70000000" + string(rune('0'+n)) + ":SEEDSEEDSEEDSEEDSEEDSEEDSEEDSEED"
	enc, err := h.c.Encrypt([]byte(token))
	if err != nil {
		h.t.Fatalf("Encrypt: %v", err)
	}
	ten, err := h.q.CreateTenant(ctx, gen.CreateTenantParams{
		BotID:          700000000 + n,
		Username:       "seed_bot",
		Title:          "Кофейня",
		TokenEncrypted: enc,
		WebhookPath:    bot.WebhookPath(token),
		Status:         StatusTrial,
		TrialEndsAt:    ts(created.Add(14 * 24 * time.Hour)),
	})
	if err != nil {
		h.t.Fatalf("create tenant: %v", err)
	}
	if err := h.q.CreateMember(ctx, gen.CreateMemberParams{TenantID: ten.ID, TgID: ownerTg, Role: "owner"}); err != nil {
		h.t.Fatalf("create owner: %v", err)
	}
	return ten, token
}

func (h *harness) tenant(id int64) gen.Tenant {
	h.t.Helper()
	t, err := h.q.GetTenant(ctx, id)
	if err != nil {
		h.t.Fatalf("get tenant: %v", err)
	}
	return t
}

func (h *harness) pass(at time.Time) Report {
	h.t.Helper()
	rep, err := h.s.Pass(ctx, at)
	if err != nil {
		h.t.Fatalf("Pass(%s) error = %v", at.Format(time.RFC3339), err)
	}
	return rep
}

func TestPassLifecycle(t *testing.T) {
	h := newHarness(t)
	day := 24 * time.Hour
	t0 := time.Now().Add(-time.Hour)
	ten, token := h.seed(501, t0)

	if rep := h.pass(t0); rep != (Report{}) {
		t.Fatalf("day 0 report = %+v, want empty", rep)
	}
	if rep := h.pass(t0.Add(11 * day)); rep.Reminded != 1 || len(h.notes.owners[501]) != 1 {
		t.Fatalf("day 11 report = %+v, want one reminder", rep)
	}
	if last := h.notes.last(501); !strings.Contains(last, "через три дня") || !strings.Contains(last, "Кофейня") {
		t.Fatalf("first reminder = %q", last)
	}
	if rep := h.pass(t0.Add(11*day + time.Hour)); rep.Reminded != 0 || len(h.notes.owners[501]) != 1 {
		t.Fatalf("same day again: %+v, reminders = %d, want no repeats", rep, len(h.notes.owners[501]))
	}
	if rep := h.pass(t0.Add(13 * day)); rep.Reminded != 1 {
		t.Fatalf("day 13 report = %+v, want the final reminder", rep)
	}
	if last := h.notes.last(501); !strings.Contains(last, "завтра") {
		t.Fatalf("final reminder = %q", last)
	}
	if rep := h.pass(t0.Add(13*day + time.Hour)); rep.Reminded != 0 {
		t.Fatalf("day 13 again: %+v, want no repeats", rep)
	}

	if rep := h.pass(t0.Add(15 * day)); rep.Suspended != 1 {
		t.Fatalf("day 15 report = %+v, want one suspension", rep)
	}
	got := h.tenant(ten.ID)
	if got.Status != StatusSuspended || !got.SuspendedAt.Valid {
		t.Fatalf("tenant after expiry = %+v", got)
	}
	if len(h.bots.detached) != 1 || h.bots.detached[0] != ten.ID || h.tg.deletes != 1 {
		t.Fatalf("detached = %v, webhook deletes = %d", h.bots.detached, h.tg.deletes)
	}
	if last := h.notes.last(501); !strings.Contains(last, "приостановлен") || len(h.notes.owners[501]) != 3 {
		t.Fatalf("suspension notice = %q (messages %d)", last, len(h.notes.owners[501]))
	}
	if rep := h.pass(t0.Add(15*day + time.Hour)); rep != (Report{}) {
		t.Fatalf("after suspension report = %+v, want empty", rep)
	}

	payAt := t0.Add(15*day + 2*time.Hour)
	if err := h.s.Activate(ctx, ten.ID, payAt, DefaultPeriod); err != nil {
		t.Fatalf("Activate() error = %v", err)
	}
	got = h.tenant(ten.ID)
	if got.Status != StatusActive || got.SuspendedAt.Valid || got.PaidUntil.Valid == false {
		t.Fatalf("tenant after activation = %+v", got)
	}
	if d := got.PaidUntil.Time.Sub(payAt.Add(DefaultPeriod)); d > time.Second || d < -time.Second {
		t.Fatalf("paid_until = %v, want pay time + 30d", got.PaidUntil.Time)
	}
	if len(h.tg.sets) != 1 || h.tg.sets[0].SecretToken != bot.WebhookSecret(testKey, token) ||
		h.tg.sets[0].URL != "https://bonusly.example.com/webhook/"+ten.WebhookPath {
		t.Fatalf("webhook provisioning = %+v", h.tg.sets)
	}
	if len(h.bots.attached) != 1 || h.bots.attached[0] != ten.ID {
		t.Fatalf("attached = %v", h.bots.attached)
	}
	if last := h.notes.last(501); !strings.Contains(last, "оплачена до") {
		t.Fatalf("activation notice = %q", last)
	}

	if rep := h.pass(t0.Add(16 * day)); rep != (Report{}) {
		t.Fatalf("paid tenant report = %+v, want empty", rep)
	}
	if rep := h.pass(t0.Add(47 * day)); rep.Suspended != 1 {
		t.Fatalf("after paid period report = %+v, want one suspension", rep)
	}
	if last := h.notes.last(501); !strings.Contains(last, "оплаченный период закончился") {
		t.Fatalf("expiry notice = %q", last)
	}
}

func TestActivateExtendsFromPaidUntil(t *testing.T) {
	h := newHarness(t)
	now := time.Now()
	ten, _ := h.seed(501, now)
	if err := h.s.Activate(ctx, ten.ID, now, DefaultPeriod); err != nil {
		t.Fatalf("first Activate() error = %v", err)
	}

	renewAt := now.Add(10 * 24 * time.Hour)
	if err := h.s.Activate(ctx, ten.ID, renewAt, DefaultPeriod); err != nil {
		t.Fatalf("second Activate() error = %v", err)
	}
	// The first period is still running, so the second payment is added
	// on top of it: 30 days already paid plus 30 new ones.
	if got := h.tenant(ten.ID).PaidUntil.Time; !got.Equal(now.Add(60 * 24 * time.Hour).Truncate(time.Microsecond)) {
		t.Fatalf("paid_until after renewal = %v, want first paid_until + 30d", got)
	}
	if len(h.tg.sets) != 2 || len(h.bots.attached) != 2 {
		t.Fatalf("webhooks = %d, attaches = %d, want 2 each", len(h.tg.sets), len(h.bots.attached))
	}
}

func TestSuspendByOperator(t *testing.T) {
	h := newHarness(t)
	now := time.Now()
	ten, _ := h.seed(501, now)

	if err := h.s.Suspend(ctx, ten.ID, now, "спам"); err != nil {
		t.Fatalf("Suspend() error = %v", err)
	}
	if got := h.tenant(ten.ID); got.Status != StatusSuspended {
		t.Fatalf("status = %q", got.Status)
	}
	if last := h.notes.last(501); !strings.Contains(last, "спам") {
		t.Fatalf("notice = %q", last)
	}
	if err := h.s.Suspend(ctx, ten.ID+1000, now, ""); err == nil {
		t.Fatal("Suspend() of an unknown tenant must fail")
	}

	other, _ := h.seed(502, now)
	if err := h.s.Suspend(ctx, other.ID, now, ""); err != nil {
		t.Fatalf("Suspend() without a reason error = %v", err)
	}
	if last := h.notes.last(502); !strings.Contains(last, textNoReason) {
		t.Fatalf("notice without reason = %q", last)
	}
}

func TestNotifyPayment(t *testing.T) {
	h := newHarness(t)
	ten, _ := h.seed(501, time.Now())

	if err := h.s.NotifyPayment(ctx, ten.ID); err != nil {
		t.Fatalf("NotifyPayment() error = %v", err)
	}
	if !h.tenant(ten.ID).PaymentNotifiedAt.Valid {
		t.Fatal("payment claim was not recorded")
	}
	if len(h.notes.operators) != 1 || !strings.Contains(h.notes.operators[0], fmt.Sprintf("/activate %d", ten.ID)) {
		t.Fatalf("operator notices = %v", h.notes.operators)
	}

	// Activation clears the claim so the next one is noticed again.
	if err := h.s.Activate(ctx, ten.ID, time.Now(), DefaultPeriod); err != nil {
		t.Fatalf("Activate() error = %v", err)
	}
	if h.tenant(ten.ID).PaymentNotifiedAt.Valid {
		t.Fatal("payment claim must be cleared by activation")
	}
}

func TestPassResilience(t *testing.T) {
	h := newHarness(t)
	day := 24 * time.Hour
	t0 := time.Now().Add(-time.Hour)
	first, _ := h.seed(501, t0.Add(-15*day+time.Hour))
	second, _ := h.seed(502, t0.Add(-15*day+time.Hour))
	third, _ := h.seed(503, t0.Add(-11*day-time.Hour)) // reminder window, owner unreachable

	h.bots.fail[first.ID] = errors.New("detach failed")
	h.notes.failOwner = 503

	rep := h.pass(t0)
	if rep.Suspended != 2 || rep.Reminded != 0 {
		t.Fatalf("report = %+v, want 2 suspensions and no reminders", rep)
	}
	for _, id := range []int64{first.ID, second.ID} {
		if got := h.tenant(id); got.Status != StatusSuspended {
			t.Fatalf("tenant %d status = %q, want suspended despite the detach failure", id, got.Status)
		}
	}
	if got := h.tenant(third.ID); got.TrialReminderSentAt.Valid {
		t.Fatal("an undelivered reminder must not be marked as sent")
	}
}
