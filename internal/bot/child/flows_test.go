package child

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"image/png"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/loyalty"
)

var ctx = context.Background()

var testTenant = gen.Tenant{ID: 7, Username: "coffeego_bot", Title: "Кофейня Утро"}

type fakeStore struct{}

func (fakeStore) GetTenant(context.Context, int64) (gen.Tenant, error) { return testTenant, nil }

// fakeLoyalty is a scripted stand-in for the domain: it records calls and
// returns canned outcomes.
type fakeLoyalty struct {
	members    map[int64]loyalty.Member
	clients    map[int64]gen.Client
	rewards    map[int64]gen.Reward
	pending    []loyalty.Redemption
	history    []gen.PointEvent
	accrual    loyalty.Accrual
	accrueErr  error
	issued     loyalty.Redemption
	issueErr   error
	redeemed   loyalty.Redemption
	redeemErr  error
	lastCode   string
	lastSource string
	lastMember int64
	invites    int
	inviteUser int64
	inviteName string
}

func newFakeLoyalty() *fakeLoyalty {
	return &fakeLoyalty{
		members: map[int64]loyalty.Member{1: {ID: 100, Role: loyalty.RoleOwner}, 2: {ID: 101, Role: loyalty.RoleAdmin}},
		clients: map[int64]gen.Client{
			3: {ID: 300, TenantID: 7, TgID: 3, CardCode: "C-AB2CD3EF45"},
		},
		rewards: map[int64]gen.Reward{
			11: {ID: 11, TenantID: 7, Title: "Капучино", CostPoints: 30, Active: true},
			12: {ID: 12, TenantID: 7, Title: "Печенье", CostPoints: 5, Active: true},
			13: {ID: 13, TenantID: 7, Title: "Старое", CostPoints: 1, Active: false},
		},
		accrual:  loyalty.Accrual{Client: gen.Client{ID: 300, TgID: 3, Username: strp("maria")}, Points: 4, Delta: 1},
		issued:   loyalty.Redemption{Redemption: gen.Redemption{ID: 900, CodeSecret: "R-23456789AB", Status: "issued"}, Reward: gen.Reward{ID: 12, Title: "Печенье"}},
		redeemed: loyalty.Redemption{Redemption: gen.Redemption{ID: 900, Status: "redeemed"}, Reward: gen.Reward{ID: 12, Title: "Печенье"}, Client: gen.Client{ID: 300, Username: strp("maria")}},
	}
}

func (f *fakeLoyalty) Member(_ context.Context, _ int64, tgID int64) (loyalty.Member, bool, error) {
	m, ok := f.members[tgID]
	return m, ok, nil
}

func (f *fakeLoyalty) RegisterClient(_ context.Context, _ int64, tgID int64, _ string) (gen.Client, error) {
	c, ok := f.clients[tgID]
	if !ok {
		c = gen.Client{ID: tgID * 100, TenantID: 7, TgID: tgID, CardCode: "C-NEWCLIENT1"}
		f.clients[tgID] = c
	}
	return c, nil
}

func (f *fakeLoyalty) ClientByTgID(_ context.Context, _ int64, tgID int64) (gen.Client, error) {
	c, ok := f.clients[tgID]
	if !ok {
		return gen.Client{}, loyalty.ErrNotFound
	}
	return c, nil
}

func (f *fakeLoyalty) Accrue(context.Context, loyalty.AccrueParams) (loyalty.Accrual, error) {
	return f.accrual, f.accrueErr
}

func (f *fakeLoyalty) Rewards(context.Context, int64) ([]gen.Reward, error) {
	var out []gen.Reward
	for _, r := range f.rewards {
		if r.Active {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b gen.Reward) int { return cmp.Compare(a.CostPoints, b.CostPoints) })
	return out, nil
}

func (f *fakeLoyalty) Reward(_ context.Context, _ int64, id int64) (gen.Reward, error) {
	r, ok := f.rewards[id]
	if !ok {
		return gen.Reward{}, loyalty.ErrRewardUnavailable
	}
	return r, nil
}

func (f *fakeLoyalty) Issue(context.Context, int64, int64, int64) (loyalty.Redemption, error) {
	return f.issued, f.issueErr
}

func (f *fakeLoyalty) Redeem(_ context.Context, _ int64, code string, _ int64) (loyalty.Redemption, error) {
	f.lastCode = code
	return f.redeemed, f.redeemErr
}

func (f *fakeLoyalty) Redemptions(context.Context, int64, int64) ([]loyalty.Redemption, error) {
	return f.pending, nil
}

func (f *fakeLoyalty) History(context.Context, int64, int64, int32) ([]gen.PointEvent, error) {
	return f.history, nil
}

func (f *fakeLoyalty) Scan(_ context.Context, _ int64, code string, memberID int64, source string) (loyalty.ScanResult, error) {
	f.lastCode, f.lastSource, f.lastMember = code, source, memberID
	switch loyalty.CodeKind(loyalty.NormalizeCode(code)) {
	case loyalty.CardPrefix:
		return loyalty.ScanResult{Kind: loyalty.CardPrefix, Accrual: f.accrual}, f.accrueErr
	default:
		return loyalty.ScanResult{Kind: loyalty.RedemptionPrefix, Redemption: f.redeemed}, f.redeemErr
	}
}

func (f *fakeLoyalty) CreateInvite(_ context.Context, _ int64, tgID int64, username string) (loyalty.Invite, error) {
	f.invites++
	f.inviteUser = tgID
	f.inviteName = username
	return loyalty.Invite{Code: "482913"}, nil
}

func newTestService(lo *fakeLoyalty) *Service {
	return &Service{deps: Deps{TenantID: 7, Loyalty: lo, Store: fakeStore{}, WebhookBaseURL: "https://bonusly.example.com"}}
}

func strp(s string) *string { return &s }

func isPNG(b []byte) bool {
	_, err := png.Decode(bytes.NewReader(b))
	return err == nil
}

// lastRowButtons renders the last keyboard row as "Text|Unique|Data".
func lastRowButtons(r reply) []string {
	var out []string
	if r.KB == nil || len(r.KB.InlineKeyboard) == 0 {
		return out
	}
	for _, b := range r.KB.InlineKeyboard[len(r.KB.InlineKeyboard)-1] {
		out = append(out, b.Text+"|"+b.Unique+"|"+b.Data)
	}
	return out
}

func TestStart(t *testing.T) {
	t.Run("client is registered and gets the menu", func(t *testing.T) {
		lo := newFakeLoyalty()
		r, err := newTestService(lo).start(ctx, user{ID: 50, Username: "newbie"}, "")
		if err != nil {
			t.Fatalf("start() error = %v", err)
		}
		if _, ok := lo.clients[50]; !ok {
			t.Fatal("client was not registered")
		}
		if !strings.Contains(r.Text, "Кофейня Утро") || !strings.Contains(r.Text, "0 баллов") {
			t.Fatalf("greeting = %q", r.Text)
		}
		if !strings.Contains(r.Text, "https://bonusly.example.com/legal/privacy") {
			t.Fatalf("greeting lacks the privacy link: %q", r.Text)
		}
		if got := lastRowButtons(r); len(got) != 3 || got[0] != "Моя карта|menu_card|" || got[2] != "Мои баллы|menu_balance|" {
			t.Fatalf("menu = %v", got)
		}
	})

	t.Run("staff gets the staff greeting", func(t *testing.T) {
		lo := newFakeLoyalty()
		r, err := newTestService(lo).start(ctx, user{ID: 2}, "")
		if err != nil {
			t.Fatalf("start() error = %v", err)
		}
		if !strings.Contains(r.Text, "сотрудник") || len(lo.clients) != 1 {
			t.Fatalf("staff greeting = %q, clients = %d", r.Text, len(lo.clients))
		}
	})

	t.Run("staff deep link applies the code", func(t *testing.T) {
		lo := newFakeLoyalty()
		r, err := newTestService(lo).start(ctx, user{ID: 2}, "c-ab2cd3ef45")
		if err != nil {
			t.Fatalf("start() error = %v", err)
		}
		if lo.lastCode != "c-ab2cd3ef45" || lo.lastSource != loyalty.SourceScan || lo.lastMember != 101 {
			t.Fatalf("scan call = %q %q %d", lo.lastCode, lo.lastSource, lo.lastMember)
		}
		if !strings.Contains(r.Text, "+1 балл клиенту @maria") || !strings.Contains(r.Text, "4 балла") {
			t.Fatalf("accrual text = %q", r.Text)
		}
	})

	t.Run("client deep link applies nothing", func(t *testing.T) {
		lo := newFakeLoyalty()
		r, err := newTestService(lo).start(ctx, user{ID: 3}, "c-ab2cd3ef45")
		if err != nil {
			t.Fatalf("start() error = %v", err)
		}
		if lo.lastCode != "" {
			t.Fatalf("Scan was called for a client: %q", lo.lastCode)
		}
		if !strings.HasPrefix(r.Text, textCodeForStaffOnly) {
			t.Fatalf("client deep-link text = %q", r.Text)
		}
	})
}

func TestScanReplies(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*fakeLoyalty)
		code   string
		want   string
	}{
		{"redemption", func(lo *fakeLoyalty) {}, "r-23456789ab", "Выдача «Печенье» клиенту @maria подтверждена"},
		{"cooldown", func(lo *fakeLoyalty) { lo.accrueErr = loyalty.ErrCooldown }, "C-AB2CD3EF45", "уже получал балл"},
		{"not found", func(lo *fakeLoyalty) { lo.accrueErr = loyalty.ErrNotFound }, "C-AB2CD3EF45", textCodeNotFound},
		{"already redeemed", func(lo *fakeLoyalty) { lo.redeemErr = loyalty.ErrAlreadyRedeemed }, "R-23456789AB", textAlreadyRedeemed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lo := newFakeLoyalty()
			tc.mutate(lo)
			r, err := newTestService(lo).start(ctx, user{ID: 1}, tc.code)
			if err != nil {
				t.Fatalf("start() error = %v", err)
			}
			if !strings.Contains(r.Text, tc.want) {
				t.Fatalf("text = %q, want it to contain %q", r.Text, tc.want)
			}
		})
	}

	t.Run("infrastructure error bubbles up", func(t *testing.T) {
		lo := newFakeLoyalty()
		lo.accrueErr = errors.New("db down")
		if _, err := newTestService(lo).start(ctx, user{ID: 1}, "C-AB2CD3EF45"); err == nil {
			t.Fatal("start() must fail on a non-domain error")
		}
	})

	t.Run("unnamed client", func(t *testing.T) {
		lo := newFakeLoyalty()
		lo.accrual.Client.Username = nil
		r, _ := newTestService(lo).start(ctx, user{ID: 1}, "C-AB2CD3EF45")
		if !strings.Contains(r.Text, "клиенту клиент #300") {
			t.Fatalf("text = %q", r.Text)
		}
	})
}

func TestStaffScan(t *testing.T) {
	t.Run("rejects non-staff", func(t *testing.T) {
		lo := newFakeLoyalty()
		r, err := newTestService(lo).staffScan(ctx, user{ID: 3}, "C-AB2CD3EF45", loyalty.CardPrefix, loyalty.SourceManual)
		if err != nil || r.Text != textNotStaff || lo.lastCode != "" {
			t.Fatalf("reply = %+v (err %v), scanned %q", r, err, lo.lastCode)
		}
	})
	t.Run("usage and kind hints", func(t *testing.T) {
		lo := newFakeLoyalty()
		s := newTestService(lo)
		if r, _ := s.staffScan(ctx, user{ID: 2}, "  ", loyalty.CardPrefix, loyalty.SourceManual); r.Text != textCodeUsage["C-"] {
			t.Fatalf("empty code reply = %q", r.Text)
		}
		if r, _ := s.staffScan(ctx, user{ID: 2}, "R-23456789AB", loyalty.CardPrefix, loyalty.SourceManual); r.Text != textWrongKind {
			t.Fatalf("wrong kind reply = %q", r.Text)
		}
		if lo.lastCode != "" {
			t.Fatal("a hinted code must not reach the domain")
		}
	})
	t.Run("typed code is normalized and applied", func(t *testing.T) {
		lo := newFakeLoyalty()
		r, err := newTestService(lo).staffScan(ctx, user{ID: 2}, "https://t.me/coffeego_bot?start=r-23456789ab", loyalty.RedemptionPrefix, loyalty.SourceManual)
		if err != nil {
			t.Fatalf("staffScan() error = %v", err)
		}
		if lo.lastCode != "R-23456789AB" || lo.lastSource != loyalty.SourceManual {
			t.Fatalf("scan call = %q %q", lo.lastCode, lo.lastSource)
		}
		if !strings.Contains(r.Text, "подтверждена") {
			t.Fatalf("reply = %q", r.Text)
		}
	})
}

func TestJoin(t *testing.T) {
	lo := newFakeLoyalty()
	s := newTestService(lo)

	r, err := s.join(ctx, user{ID: 3, Username: "barista"})
	if err != nil || !strings.Contains(r.Text, "482913") || lo.invites != 1 || lo.inviteName != "barista" {
		t.Fatalf("join reply = %+v (err %v), invites = %d, username = %q", r, err, lo.invites, lo.inviteName)
	}
	if r, _ := s.join(ctx, user{ID: 1}); r.Text != textAlreadyStaff || lo.invites != 1 {
		t.Fatalf("staff join reply = %q", r.Text)
	}
}

func TestCatalogAndBuy(t *testing.T) {
	s := newTestService(newFakeLoyalty())

	r, err := s.catalog(ctx)
	if err != nil {
		t.Fatalf("catalog() error = %v", err)
	}
	rows := r.KB.InlineKeyboard
	if len(rows) != 3 || rows[0][0].Data != "12" || rows[0][0].Unique != "buy" || rows[0][0].Text != "Печенье · 5 баллов" || rows[2][0].Unique != "home" {
		t.Fatalf("catalog rows = %+v", rows)
	}

	empty := newFakeLoyalty()
	empty.rewards = map[int64]gen.Reward{}
	if r, _ := newTestService(empty).catalog(ctx); r.Text != textCatalogEmpty {
		t.Fatalf("empty catalog = %q", r.Text)
	}

	r, err = s.buyPrompt(ctx, user{ID: 3}, "11")
	if err != nil || !strings.Contains(r.Text, "«Капучино» за 30 баллов") || !strings.Contains(r.Text, "На карте: 0 баллов") {
		t.Fatalf("buyPrompt = %+v (err %v)", r, err)
	}
	if got := lastRowButtons(r); len(got) != 2 || got[0] != "✅ Купить|buy_ok|11" || got[1] != "Отмена|buy_no|" {
		t.Fatalf("confirm row = %v", got)
	}

	for _, arg := range []string{"999", "13", "abc", ""} {
		if r, err := s.buyPrompt(ctx, user{ID: 3}, arg); err != nil || r.Text != textRewardGone {
			t.Fatalf("buyPrompt(%q) = %+v (err %v), want %q", arg, r, err, textRewardGone)
		}
	}
}

func TestBuyConfirm(t *testing.T) {
	t.Run("success answers with a redemption QR", func(t *testing.T) {
		lo := newFakeLoyalty()
		r, err := newTestService(lo).buyConfirm(ctx, user{ID: 3}, "12")
		if err != nil {
			t.Fatalf("buyConfirm() error = %v", err)
		}
		if !isPNG(r.Photo) {
			t.Fatal("redemption reply must carry a PNG")
		}
		if !strings.Contains(r.Text, "«Печенье»") || !strings.Contains(r.Text, "R-23456789AB") {
			t.Fatalf("redemption text = %q", r.Text)
		}
	})

	t.Run("not enough points keeps it friendly", func(t *testing.T) {
		lo := newFakeLoyalty()
		lo.issueErr = loyalty.ErrNotEnoughPoints
		r, err := newTestService(lo).buyConfirm(ctx, user{ID: 3}, "11")
		if err != nil || !strings.Contains(r.Text, "Не хватает 30 баллов") || r.Photo != nil {
			t.Fatalf("reply = %+v (err %v)", r, err)
		}
	})

	t.Run("reward vanished and infrastructure errors", func(t *testing.T) {
		lo := newFakeLoyalty()
		s := newTestService(lo)
		if r, _ := s.buyConfirm(ctx, user{ID: 3}, "13"); r.Text != textRewardGone {
			t.Fatalf("inactive reward reply = %q", r.Text)
		}
		lo.issueErr = loyalty.ErrRewardUnavailable
		if r, _ := s.buyConfirm(ctx, user{ID: 3}, "11"); r.Text != textRewardGone {
			t.Fatalf("withdrawn reward reply = %q", r.Text)
		}
		lo.issueErr = errors.New("db down")
		if _, err := s.buyConfirm(ctx, user{ID: 3}, "11"); err == nil {
			t.Fatal("buyConfirm() must fail on a non-domain error")
		}
	})
}

func TestCardAndBalance(t *testing.T) {
	lo := newFakeLoyalty()
	lo.pending = []loyalty.Redemption{{}, {}}
	lo.history = []gen.PointEvent{{Delta: 1}, {Delta: -5}}
	lo.history[0].CreatedAt = pgtype.Timestamptz{Time: time.Date(2026, 12, 14, 9, 30, 0, 0, msk), Valid: true}
	s := newTestService(lo)

	card, err := s.card(ctx, user{ID: 3})
	if err != nil || !isPNG(card.Photo) || !strings.Contains(card.Text, "C-AB2CD3EF45") {
		t.Fatalf("card = %+v (err %v)", card, err)
	}
	if got := lastRowButtons(card); len(got) != 1 || got[0] != "⬅️ В меню|home|" {
		t.Fatalf("card buttons = %v", got)
	}

	balance, err := s.balance(ctx, user{ID: 3})
	if err != nil {
		t.Fatalf("balance() error = %v", err)
	}
	for _, want := range []string{"На карте: 0 баллов", "Неполученных наград: 2", "+1 · 14.12 09:30", "-5 · 01.01 03:00"} {
		if !strings.Contains(balance.Text, want) {
			t.Errorf("balance %q lacks %q", balance.Text, want)
		}
	}
}

func TestQRAndDeepLink(t *testing.T) {
	if got := deepLink(testTenant, "C-AB2CD3EF45"); got != "https://t.me/coffeego_bot?start=C-AB2CD3EF45" {
		t.Fatalf("deepLink = %q", got)
	}
	png, err := qrPNG("https://t.me/coffeego_bot?start=C-AB2CD3EF45")
	if err != nil || !isPNG(png) {
		t.Fatalf("qrPNG() = %d bytes (err %v)", len(png), err)
	}
}

func TestPoints(t *testing.T) {
	cases := map[int32]string{1: "1 балл", 2: "2 балла", 5: "5 баллов", 11: "11 баллов", 21: "21 балл", 22: "22 балла", 25: "25 баллов", 0: "0 баллов"}
	for n, want := range cases {
		if got := points(n); got != want {
			t.Errorf("points(%d) = %q, want %q", n, got, want)
		}
	}
}
