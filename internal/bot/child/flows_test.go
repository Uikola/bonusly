package child

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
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

var testTenant = gen.Tenant{ID: 7, Username: "coffeego_bot", WebhookPath: "coffeego_bot", Title: "Кофейня Утро"}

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
	return &Service{
		deps: Deps{TenantID: 7, Loyalty: lo, Store: fakeStore{}, WebhookBaseURL: "https://bonusly.example.com"},
		pend: newPending(), modes: newModes(), win: newWindows(),
	}
}

func strp(s string) *string { return &s }

func isPNG(b []byte) bool {
	_, err := png.Decode(bytes.NewReader(b))
	return err == nil
}

// rowButtons renders one keyboard row as "Text|Unique|Data".
func rowButtons(r reply, row int) []string {
	var out []string
	if r.KB == nil || len(r.KB.InlineKeyboard) == 0 || row >= len(r.KB.InlineKeyboard) {
		return out
	}
	for _, b := range r.KB.InlineKeyboard[row] {
		out = append(out, b.Text+"|"+b.Unique+"|"+b.Data)
	}
	return out
}

func lastRowButtons(r reply) []string {
	var out []string
	if r.KB == nil || len(r.KB.InlineKeyboard) == 0 {
		return out
	}
	return rowButtons(r, len(r.KB.InlineKeyboard)-1)
}

func findButton(r reply, unique string) *string {
	if r.KB == nil {
		return nil
	}
	for _, row := range r.KB.InlineKeyboard {
		for _, b := range row {
			if b.Unique == unique {
				s := b.Text + "|" + b.Unique + "|" + b.Data
				return &s
			}
		}
	}
	return nil
}

// findWebApp returns the URL of the first WebApp button in the reply.
func findWebApp(r reply) string {
	if r.KB == nil {
		return ""
	}
	for _, row := range r.KB.InlineKeyboard {
		for _, b := range row {
			if b.WebApp != nil {
				return b.WebApp.URL
			}
		}
	}
	return ""
}

func TestStart(t *testing.T) {
	t.Run("client is registered and gets the menu", func(t *testing.T) {
		lo := newFakeLoyalty()
		r, err := newTestService(lo).homeReply(ctx, user{ID: 50, Username: "newbie"})
		if err != nil {
			t.Fatalf("homeReply() error = %v", err)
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
		if got := rowButtons(r, 0); len(got) != 2 || got[0] != "🎫 Моя карта|c_card|" || got[1] != "🎁 Каталог|c_cat|" {
			t.Fatalf("menu row 0 = %v", got)
		}
		if got := rowButtons(r, 1); len(got) != 2 || got[0] != "⭐️ Баланс|c_bal|" || got[1] != "ℹ️ Как это работает|c_help|" {
			t.Fatalf("menu row 1 = %v", got)
		}
	})

	t.Run("staff gets the operations menu with a scanner button", func(t *testing.T) {
		lo := newFakeLoyalty()
		r, err := newTestService(lo).homeReply(ctx, user{ID: 2})
		if err != nil {
			t.Fatalf("homeReply() error = %v", err)
		}
		if !strings.Contains(r.Text, "сотрудник") || len(lo.clients) != 1 {
			t.Fatalf("staff greeting = %q, clients = %d", r.Text, len(lo.clients))
		}
		if findButton(r, "s_add") == nil || findButton(r, "s_redeem") == nil {
			t.Fatalf("staff menu lacks the operations buttons: %+v", r.KB.InlineKeyboard)
		}
		if findWebApp(r) != "" {
			t.Fatal("the bot must not carry Mini App screens anymore")
		}
	})

	t.Run("staff client mode sticks across screens", func(t *testing.T) {
		lo := newFakeLoyalty()
		s := newTestService(lo)
		// Switch to the client mode.
		s.modes.set(2, true)
		r, err := s.homeReply(ctx, user{ID: 2})
		if err != nil {
			t.Fatalf("homeReply() error = %v", err)
		}
		if findButton(r, "s_add") != nil {
			t.Fatal("client mode must hide staff screens")
		}
		if findButton(r, "s_staff") == nil {
			t.Fatal("client mode must offer the way back to the staff menu")
		}
		// Back to staff.
		s.modes.set(2, false)
		r, err = s.homeReply(ctx, user{ID: 2})
		if err != nil {
			t.Fatalf("homeReply() error = %v", err)
		}
		if findButton(r, "s_add") == nil {
			t.Fatal("staff menu must be back after the mode switch")
		}
	})
}

func TestScanReplies(t *testing.T) {
	apply := func(s *Service, u user, code string) (reply, error) {
		if _, err := s.staffCodeReply(ctx, u, pendingAdd); err != nil {
			return reply{}, err
		}
		return s.staffTextReply(ctx, u, code)
	}

	cases := []struct {
		name   string
		mutate func(*fakeLoyalty)
		code   string
		want   string
	}{
		{"cooldown", func(lo *fakeLoyalty) { lo.accrueErr = loyalty.ErrCooldown }, "C-AB2CD3EF45", "уже получал балл"},
		{"not found", func(lo *fakeLoyalty) { lo.accrueErr = loyalty.ErrNotFound }, "C-AB2CD3EF45", textCodeNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lo := newFakeLoyalty()
			tc.mutate(lo)
			s := newTestService(lo)
			r, err := apply(s, user{ID: 2}, tc.code)
			if err != nil {
				t.Fatalf("apply() error = %v", err)
			}
			if !strings.Contains(r.Text, tc.want) {
				t.Fatalf("text = %q, want it to contain %q", r.Text, tc.want)
			}
		})
	}

	t.Run("infrastructure error bubbles up", func(t *testing.T) {
		lo := newFakeLoyalty()
		lo.accrueErr = errors.New("db down")
		s := newTestService(lo)
		if _, err := apply(s, user{ID: 2}, "C-AB2CD3EF45"); err == nil {
			t.Fatal("apply() must fail on a non-domain error")
		}
	})

	t.Run("unnamed client", func(t *testing.T) {
		lo := newFakeLoyalty()
		lo.accrual.Client.Username = nil
		s := newTestService(lo)
		r, _ := apply(s, user{ID: 2}, "C-AB2CD3EF45")
		if !strings.Contains(r.Text, "клиенту клиент #300") {
			t.Fatalf("text = %q", r.Text)
		}
	})
}

func TestStaffPrompts(t *testing.T) {
	t.Run("non-staff cannot arm a prompt", func(t *testing.T) {
		lo := newFakeLoyalty()
		s := newTestService(lo)
		r, err := s.staffCodeReply(ctx, user{ID: 3}, pendingAdd)
		if err != nil || r.Text != textNotStaff || s.pend.get(3) != "" {
			t.Fatalf("reply = %+v (err %v), pending = %q", r, err, s.pend.get(3))
		}
	})

	t.Run("prompt is armed and discharged by a typed code", func(t *testing.T) {
		lo := newFakeLoyalty()
		s := newTestService(lo)
		r, err := s.staffCodeReply(ctx, user{ID: 2}, pendingRedeem)
		if err != nil || !strings.Contains(r.Text, "код выдачи") || s.pend.get(2) != pendingRedeem {
			t.Fatalf("prompt = %+v (err %v), pending = %q", r, err, s.pend.get(2))
		}
		r, err = s.staffTextReply(ctx, user{ID: 2}, "https://t.me/coffeego_bot?start=r-23456789ab")
		if err != nil {
			t.Fatalf("staffTextReply() error = %v", err)
		}
		if lo.lastCode != "R-23456789AB" || lo.lastSource != loyalty.SourceManual || lo.lastMember != 101 {
			t.Fatalf("scan call = %q %q %d", lo.lastCode, lo.lastSource, lo.lastMember)
		}
		if !strings.Contains(r.Text, "подтверждена") {
			t.Fatalf("reply = %q", r.Text)
		}
		if s.pend.get(2) != "" {
			t.Fatal("a consumed code must disarm the prompt")
		}
	})

	t.Run("wrong kind keeps the prompt armed", func(t *testing.T) {
		lo := newFakeLoyalty()
		s := newTestService(lo)
		if _, err := s.staffCodeReply(ctx, user{ID: 2}, pendingAdd); err != nil {
			t.Fatalf("staffCodeReply() error = %v", err)
		}
		r, err := s.staffTextReply(ctx, user{ID: 2}, "R-23456789AB")
		if err != nil || !strings.Contains(r.Text, textCodeUsage["C-"]) {
			t.Fatalf("reply = %+v (err %v), want %q", r, err, textCodeUsage["C-"])
		}
		if lo.lastCode != "" || s.pend.get(2) != pendingAdd {
			t.Fatalf("scanned %q, pending = %q", lo.lastCode, s.pend.get(2))
		}
	})

	t.Run("cancel disarms the prompt", func(t *testing.T) {
		lo := newFakeLoyalty()
		s := newTestService(lo)
		if _, err := s.staffCodeReply(ctx, user{ID: 2}, pendingAdd); err != nil {
			t.Fatalf("staffCodeReply() error = %v", err)
		}
		s.pend.clear(2)
		if s.pend.get(2) != "" {
			t.Fatal("cancel must disarm the prompt")
		}
	})

	t.Run("unknown code keeps the prompt armed", func(t *testing.T) {
		lo := newFakeLoyalty()
		lo.accrueErr = loyalty.ErrNotFound
		s := newTestService(lo)
		if _, err := s.staffCodeReply(ctx, user{ID: 2}, pendingAdd); err != nil {
			t.Fatalf("staffCodeReply() error = %v", err)
		}
		r, err := s.staffTextReply(ctx, user{ID: 2}, "C-NOPE12345")
		if err != nil || r.Text != textCodeNotFound {
			t.Fatalf("reply = %+v (err %v), want %q", r, err, textCodeNotFound)
		}
		if s.pend.get(2) != pendingAdd {
			t.Fatal("an unknown code must keep the prompt armed for a retake")
		}
	})
}

func TestJoin(t *testing.T) {
	lo := newFakeLoyalty()
	s := newTestService(lo)

	r, err := s.joinReply(ctx, user{ID: 3, Username: "barista"})
	if err != nil || !strings.Contains(r.Text, "482913") || lo.invites != 1 || lo.inviteName != "barista" {
		t.Fatalf("join reply = %+v (err %v), invites = %d, username = %q", r, err, lo.invites, lo.inviteName)
	}
	if r, _ := s.joinReply(ctx, user{ID: 1}); r.Text != textAlreadyStaff || lo.invites != 1 {
		t.Fatalf("staff join reply = %q", r.Text)
	}
}

func TestCatalogAndBuy(t *testing.T) {
	s := newTestService(newFakeLoyalty())

	r, err := s.catalogReply(ctx, 0)
	if err != nil {
		t.Fatalf("catalogReply() error = %v", err)
	}
	rows := r.KB.InlineKeyboard
	if len(rows) != 3 || rows[0][0].Data != "12|0" || rows[0][0].Unique != "c_buy" || rows[0][0].Text != "Печенье · 5 баллов" || rows[2][0].Unique != "home" {
		t.Fatalf("catalog rows = %+v", rows)
	}

	empty := newFakeLoyalty()
	empty.rewards = map[int64]gen.Reward{}
	if r, _ := newTestService(empty).catalogReply(ctx, 0); r.Text != textCatalogEmpty {
		t.Fatalf("empty catalog = %q", r.Text)
	}

	r, err = s.buyPromptReply(ctx, user{ID: 3}, "11")
	if err != nil || !strings.Contains(r.Text, "«Капучино» за 30 баллов") || !strings.Contains(r.Text, "На карте: 0 баллов") {
		t.Fatalf("buyPrompt = %+v (err %v)", r, err)
	}
	if got := lastRowButtons(r); len(got) != 2 || got[0] != "✅ Купить|c_buy_ok|11" || got[1] != "✖️ Не сейчас|c_buy_no|11|0" {
		t.Fatalf("confirm row = %v", got)
	}

	for _, arg := range []string{"999", "13", "abc", ""} {
		if r, err := s.buyPromptReply(ctx, user{ID: 3}, arg); err != nil || r.Text != textRewardGone {
			t.Fatalf("buyPrompt(%q) = %+v (err %v), want %q", arg, r, err, textRewardGone)
		}
	}
}

func TestCatalogPagination(t *testing.T) {
	lo := newFakeLoyalty()
	lo.rewards = map[int64]gen.Reward{}
	for i := range 12 {
		lo.rewards[int64(i+1)] = gen.Reward{ID: int64(i + 1), TenantID: 7, Title: fmt.Sprintf("Награда %d", i+1), CostPoints: int32(i + 1), Active: true}
	}
	s := newTestService(lo)

	r, err := s.catalogReply(ctx, 0)
	if err != nil {
		t.Fatalf("catalogReply() error = %v", err)
	}
	if !strings.Contains(r.Text, "Страница 1 из 2") {
		t.Fatalf("page header = %q", r.Text)
	}
	if len(r.KB.InlineKeyboard) != pageSize+2 { // rewards + pager + home
		t.Fatalf("rows = %d", len(r.KB.InlineKeyboard))
	}
	if next := findButton(r, "c_cat_p"); next == nil || !strings.Contains(*next, "c_cat_p|1") {
		t.Fatalf("page 0 must offer page 1, got %v", next)
	}

	r, err = s.catalogReply(ctx, 1)
	if err != nil {
		t.Fatalf("catalogReply() error = %v", err)
	}
	if !strings.Contains(r.Text, "Страница 2 из 2") || len(r.KB.InlineKeyboard) != 4+2 { // 4 rewards + pager + home
		t.Fatalf("page 2: %q, %d rows", r.Text, len(r.KB.InlineKeyboard))
	}
	if prev := findButton(r, "c_cat_p"); prev == nil || !strings.Contains(*prev, "c_cat_p|0") {
		t.Fatalf("page 1 must offer page 0, got %v", prev)
	}

	if r, _ := s.catalogReply(ctx, 99); !strings.Contains(r.Text, "Страница 2 из 2") {
		t.Fatalf("out-of-range page must clamp: %q", r.Text)
	}
}

func TestBuyConfirm(t *testing.T) {
	t.Run("success answers with a redemption QR", func(t *testing.T) {
		lo := newFakeLoyalty()
		r, err := newTestService(lo).buyConfirmReply(ctx, user{ID: 3}, "12|0")
		if err != nil {
			t.Fatalf("buyConfirmReply() error = %v", err)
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
		r, err := newTestService(lo).buyConfirmReply(ctx, user{ID: 3}, "11|0")
		if err != nil || !strings.Contains(r.Text, "Не хватает 30 баллов") || r.Photo != nil {
			t.Fatalf("reply = %+v (err %v)", r, err)
		}
	})

	t.Run("reward vanished and infrastructure errors", func(t *testing.T) {
		lo := newFakeLoyalty()
		s := newTestService(lo)
		if r, _ := s.buyConfirmReply(ctx, user{ID: 3}, "13|0"); r.Text != textRewardGone {
			t.Fatalf("inactive reward reply = %q", r.Text)
		}
		lo.issueErr = loyalty.ErrRewardUnavailable
		if r, _ := s.buyConfirmReply(ctx, user{ID: 3}, "11|0"); r.Text != textRewardGone {
			t.Fatalf("withdrawn reward reply = %q", r.Text)
		}
		lo.issueErr = errors.New("db down")
		if _, err := s.buyConfirmReply(ctx, user{ID: 3}, "11|0"); err == nil {
			t.Fatal("buyConfirmReply() must fail on a non-domain error")
		}
	})
}

func TestCardAndBalance(t *testing.T) {
	lo := newFakeLoyalty()
	lo.pending = []loyalty.Redemption{{}, {}}
	lo.history = []gen.PointEvent{{Delta: 1}, {Delta: -5}}
	lo.history[0].CreatedAt = pgtype.Timestamptz{Time: time.Date(2026, 12, 14, 9, 30, 0, 0, msk), Valid: true}
	s := newTestService(lo)

	card, err := s.cardReply(ctx, user{ID: 3})
	if err != nil || !isPNG(card.Photo) || !strings.Contains(card.Text, "C-AB2CD3EF45") {
		t.Fatalf("card = %+v (err %v)", card, err)
	}
	if got := lastRowButtons(card); len(got) != 1 || got[0] != "⬅️ Меню|home|" {
		t.Fatalf("card buttons = %v", got)
	}

	balance, err := s.balanceReply(ctx, user{ID: 3})
	if err != nil {
		t.Fatalf("balanceReply() error = %v", err)
	}
	for _, want := range []string{"На карте: 0 баллов", "Неполученных наград: 2", "+1 · 14.12 09:30", "-5 · 01.01 03:00"} {
		if !strings.Contains(balance.Text, want) {
			t.Errorf("balance %q lacks %q", balance.Text, want)
		}
	}
}

func TestStaffClientMode(t *testing.T) {
	lo := newFakeLoyalty()
	s := newTestService(lo)

	// A staff member switching to the client mode gets the client menu
	// and becomes a client of the venue.
	s.modes.set(2, true)
	r, err := s.clientHome(ctx, testTenant, user{ID: 2}, true)
	if err != nil {
		t.Fatalf("clientHome() error = %v", err)
	}
	if _, ok := lo.clients[2]; !ok {
		t.Fatal("staff client mode did not register the client")
	}
	if findButton(r, "c_card") == nil {
		t.Fatal("client mode must show the client menu")
	}
	if findButton(r, "s_scan") != nil {
		t.Fatal("client mode must not show staff buttons")
	}
}

func TestQR(t *testing.T) {
	// The QR encodes the raw code: the Mini App scanner reads it as is.
	png, err := qrPNG("C-AB2CD3EF45")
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
