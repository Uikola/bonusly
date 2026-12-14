package child

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	tele "gopkg.in/telebot.v3"

	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/loyalty"
)

// Buttons. Unique names the callback; ReplyMarkup.Data appends an argument.
var (
	btnMenuCard    = tele.Btn{Unique: "menu_card", Text: "Моя карта"}
	btnMenuCatalog = tele.Btn{Unique: "menu_catalog", Text: "Каталог наград"}
	btnMenuBalance = tele.Btn{Unique: "menu_balance", Text: "Мои баллы"}
	btnHome        = tele.Btn{Unique: "home", Text: "⬅️ В меню"}
	btnBuy         = tele.Btn{Unique: "buy"}
	btnBuyOK       = tele.Btn{Unique: "buy_ok", Text: "✅ Купить"}
	btnBuyNo       = tele.Btn{Unique: "buy_no", Text: "Отмена"}
)

const (
	// maxCatalogRows caps the rewards listed in one message.
	maxCatalogRows = 10
	// historyLimit is how many point events the balance message shows.
	historyLimit = 5
)

func menuKB() *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	kb.Inline(kb.Row(btnMenuCard, btnMenuCatalog, btnMenuBalance))
	return kb
}

func backKB() *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	kb.Inline(kb.Row(btnHome))
	return kb
}

// catalogKB lists one reward per row; the reward id travels as callback data.
func catalogKB(rewards []gen.Reward) *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	rows := make([]tele.Row, 0, len(rewards)+1)
	for _, r := range rewards {
		label := fmt.Sprintf("%s · %s", r.Title, points(r.CostPoints))
		rows = append(rows, kb.Row(kb.Data(label, btnBuy.Unique, strconv.FormatInt(r.ID, 10))))
	}
	rows = append(rows, kb.Row(btnHome))
	kb.Inline(rows...)
	return kb
}

func confirmKB(rewardID int64) *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	ok := kb.Data(btnBuyOK.Text, btnBuyOK.Unique, strconv.FormatInt(rewardID, 10))
	kb.Inline(kb.Row(ok, btnBuyNo))
	return kb
}

func (s *Service) tenant(ctx context.Context) (gen.Tenant, error) {
	t, err := s.deps.Store.GetTenant(ctx, s.deps.TenantID)
	if err != nil {
		return gen.Tenant{}, fmt.Errorf("get tenant: %w", err)
	}
	return t, nil
}

// start handles /start, with or without a deep-link payload.
func (s *Service) start(ctx context.Context, u user, payload string) (reply, error) {
	tenant, err := s.tenant(ctx)
	if err != nil {
		return reply{}, err
	}
	member, isStaff, err := s.deps.Loyalty.Member(ctx, s.deps.TenantID, u.ID)
	if err != nil {
		return reply{}, fmt.Errorf("lookup member: %w", err)
	}

	if payload != "" {
		if isStaff {
			return s.scanReply(ctx, member.ID, payload, loyalty.SourceScan)
		}
		// A client opened somebody's QR code: nothing to do, explain and greet.
		r, err := s.home(ctx, tenant, u)
		if err != nil {
			return reply{}, err
		}
		return reply{Text: textCodeForStaffOnly + "\n\n" + r.Text, KB: r.KB}, nil
	}
	if isStaff {
		return reply{Text: fmt.Sprintf(textStaffHello, tenant.Title)}, nil
	}
	return s.home(ctx, tenant, u)
}

// home greets a client, registering them on first contact.
func (s *Service) home(ctx context.Context, tenant gen.Tenant, u user) (reply, error) {
	client, err := s.deps.Loyalty.RegisterClient(ctx, s.deps.TenantID, u.ID, u.Username)
	if err != nil {
		return reply{}, fmt.Errorf("register client: %w", err)
	}
	text := fmt.Sprintf(textClientHello, tenant.Title, points(client.Points))
	if s.deps.WebhookBaseURL != "" {
		text += "\n\n" + fmt.Sprintf(textPrivacyNote, s.deps.WebhookBaseURL+"/legal/privacy")
	}
	return reply{Text: text, KB: menuKB()}, nil
}

// client returns the sender's client card, registering them if needed.
func (s *Service) client(ctx context.Context, u user) (gen.Client, error) {
	c, err := s.deps.Loyalty.ClientByTgID(ctx, s.deps.TenantID, u.ID)
	if errors.Is(err, loyalty.ErrNotFound) {
		c, err = s.deps.Loyalty.RegisterClient(ctx, s.deps.TenantID, u.ID, u.Username)
	}
	if err != nil {
		return gen.Client{}, fmt.Errorf("load client: %w", err)
	}
	return c, nil
}

// card answers with the client's QR code: the staff scans it to add a point.
func (s *Service) card(ctx context.Context, u user) (reply, error) {
	tenant, err := s.tenant(ctx)
	if err != nil {
		return reply{}, err
	}
	client, err := s.client(ctx, u)
	if err != nil {
		return reply{}, err
	}
	png, err := qrPNG(deepLink(tenant, client.CardCode))
	if err != nil {
		return reply{}, fmt.Errorf("render card qr: %w", err)
	}
	return reply{Text: fmt.Sprintf(textCard, points(client.Points), client.CardCode), Photo: png, KB: backKB()}, nil
}

func (s *Service) catalog(ctx context.Context) (reply, error) {
	rewards, err := s.deps.Loyalty.Rewards(ctx, s.deps.TenantID)
	if err != nil {
		return reply{}, fmt.Errorf("list rewards: %w", err)
	}
	if len(rewards) == 0 {
		return reply{Text: textCatalogEmpty, KB: backKB()}, nil
	}
	if len(rewards) > maxCatalogRows {
		rewards = rewards[:maxCatalogRows]
	}
	return reply{Text: textCatalog, KB: catalogKB(rewards)}, nil
}

// buyPrompt asks the client to confirm a purchase from the catalog.
func (s *Service) buyPrompt(ctx context.Context, u user, arg string) (reply, error) {
	reward, ok, err := s.reward(ctx, arg)
	if err != nil {
		return reply{}, err
	}
	if !ok {
		return reply{Text: textRewardGone, KB: backKB()}, nil
	}
	client, err := s.client(ctx, u)
	if err != nil {
		return reply{}, err
	}
	text := fmt.Sprintf(textBuyPrompt, reward.Title, points(reward.CostPoints), points(client.Points))
	return reply{Text: text, KB: confirmKB(reward.ID)}, nil
}

// buyConfirm withdraws the points and answers with the redemption QR code.
func (s *Service) buyConfirm(ctx context.Context, u user, arg string) (reply, error) {
	reward, ok, err := s.reward(ctx, arg)
	if err != nil {
		return reply{}, err
	}
	if !ok {
		return reply{Text: textRewardGone, KB: backKB()}, nil
	}
	client, err := s.client(ctx, u)
	if err != nil {
		return reply{}, err
	}

	redemption, err := s.deps.Loyalty.Issue(ctx, s.deps.TenantID, client.ID, reward.ID)
	switch {
	case errors.Is(err, loyalty.ErrNotEnoughPoints):
		missing := reward.CostPoints - client.Points
		if missing < 0 {
			missing = 0
		}
		return reply{Text: fmt.Sprintf(textNotEnough, points(missing)), KB: backKB()}, nil
	case errors.Is(err, loyalty.ErrRewardUnavailable):
		return reply{Text: textRewardGone, KB: backKB()}, nil
	case err != nil:
		return reply{}, fmt.Errorf("issue reward: %w", err)
	}

	tenant, err := s.tenant(ctx)
	if err != nil {
		return reply{}, err
	}
	png, err := qrPNG(deepLink(tenant, redemption.CodeSecret))
	if err != nil {
		return reply{}, fmt.Errorf("render redemption qr: %w", err)
	}
	return reply{Text: fmt.Sprintf(textRedemption, reward.Title, redemption.CodeSecret), Photo: png, KB: backKB()}, nil
}

func (s *Service) balance(ctx context.Context, u user) (reply, error) {
	client, err := s.client(ctx, u)
	if err != nil {
		return reply{}, err
	}
	issued, err := s.deps.Loyalty.Redemptions(ctx, s.deps.TenantID, client.ID)
	if err != nil {
		return reply{}, fmt.Errorf("list redemptions: %w", err)
	}
	history, err := s.deps.Loyalty.History(ctx, s.deps.TenantID, client.ID, historyLimit)
	if err != nil {
		return reply{}, fmt.Errorf("load history: %w", err)
	}

	var b strings.Builder
	fmt.Fprintf(&b, textBalanceHeader, points(client.Points), len(issued))
	if len(history) == 0 {
		b.WriteString(textHistoryEmpty)
	}
	for _, e := range history {
		fmt.Fprintf(&b, "\n• %+d · %s", e.Delta, e.CreatedAt.Time.In(msk).Format("02.01 15:04"))
	}
	return reply{Text: b.String(), KB: menuKB()}, nil
}

// staffScan serves /add and /redeem: the code arrives typed, so it is
// checked against the kind the command expects before it is applied.
func (s *Service) staffScan(ctx context.Context, u user, code, want, source string) (reply, error) {
	member, isStaff, err := s.deps.Loyalty.Member(ctx, s.deps.TenantID, u.ID)
	if err != nil {
		return reply{}, fmt.Errorf("lookup member: %w", err)
	}
	if !isStaff {
		return reply{Text: textNotStaff}, nil
	}

	code = loyalty.NormalizeCode(code)
	switch {
	case code == "":
		return reply{Text: textCodeUsage[want]}, nil
	case loyalty.CodeKind(code) != want:
		return reply{Text: textWrongKind}, nil
	}
	return s.scanReply(ctx, member.ID, code, source)
}

// scanReply applies any staff-scanned code and renders the outcome.
func (s *Service) scanReply(ctx context.Context, memberID int64, code, source string) (reply, error) {
	res, err := s.deps.Loyalty.Scan(ctx, s.deps.TenantID, code, memberID, source)
	switch {
	case err == nil && res.Kind == loyalty.CardPrefix:
		return reply{Text: fmt.Sprintf(textAccrued, clientName(res.Accrual.Client), points(res.Accrual.Points))}, nil
	case err == nil:
		return reply{Text: fmt.Sprintf(textRedeemed, res.Redemption.Reward.Title, clientName(res.Redemption.Client))}, nil
	case errors.Is(err, loyalty.ErrCooldown):
		return reply{Text: fmt.Sprintf(textCooldown, clientName(res.Accrual.Client), points(res.Accrual.Points))}, nil
	case errors.Is(err, loyalty.ErrNotFound):
		return reply{Text: textCodeNotFound}, nil
	case errors.Is(err, loyalty.ErrAlreadyRedeemed):
		return reply{Text: textAlreadyRedeemed}, nil
	}
	return reply{}, fmt.Errorf("apply code: %w", err)
}

// join issues the invite code a new staff member shows to the owner.
func (s *Service) join(ctx context.Context, u user) (reply, error) {
	if _, isStaff, err := s.deps.Loyalty.Member(ctx, s.deps.TenantID, u.ID); err != nil {
		return reply{}, fmt.Errorf("lookup member: %w", err)
	} else if isStaff {
		return reply{Text: textAlreadyStaff}, nil
	}
	invite, err := s.deps.Loyalty.CreateInvite(ctx, s.deps.TenantID, u.ID, u.Username)
	if err != nil {
		return reply{}, fmt.Errorf("create invite: %w", err)
	}
	return reply{Text: fmt.Sprintf(textInvite, invite.Code)}, nil
}

// reward resolves a reward id from callback data; ok=false when it is gone.
func (s *Service) reward(ctx context.Context, arg string) (gen.Reward, bool, error) {
	id, ok := parseID(arg)
	if !ok {
		return gen.Reward{}, false, nil
	}
	reward, err := s.deps.Loyalty.Reward(ctx, s.deps.TenantID, id)
	switch {
	case errors.Is(err, loyalty.ErrRewardUnavailable), err == nil && !reward.Active:
		return gen.Reward{}, false, nil
	case err != nil:
		return gen.Reward{}, false, fmt.Errorf("get reward: %w", err)
	}
	return reward, true, nil
}
