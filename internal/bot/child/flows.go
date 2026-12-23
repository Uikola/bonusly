package child

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/loyalty"
)

// Screen builders. They return data for deliver(); handlers stay thin.

// startReply answers /start: a deep-link payload (scanned QR) applies a
// staff scan, otherwise the role's main menu is built.
func (s *Service) startReply(ctx context.Context, u user, payload string) (reply, error) {
	if payload == "" {
		return s.homeReply(ctx, u)
	}
	tenant, err := s.tenant(ctx)
	if err != nil {
		return reply{}, err
	}
	member, isStaff, err := s.deps.Loyalty.Member(ctx, s.deps.TenantID, u.ID)
	if err != nil {
		return reply{}, fmt.Errorf("lookup member: %w", err)
	}
	if isStaff {
		return s.staffScanReply(ctx, member.ID, payload, loyalty.SourceScan)
	}
	// A client scanned somebody's QR: explain, then greet.
	r, err := s.clientHome(ctx, tenant, u, false)
	if err != nil {
		return reply{}, err
	}
	r.Text = textCodeForStaffOnly + "\n\n" + r.Text
	return r, nil
}

// homeReply builds the main menu of the sender's role: staff get the
// operations menu, everybody else the client one. A staff member who
// switched to the client mode stays in the client flow until they
// switch back.
func (s *Service) homeReply(ctx context.Context, u user) (reply, error) {
	tenant, err := s.tenant(ctx)
	if err != nil {
		return reply{}, err
	}
	_, isStaff, err := s.deps.Loyalty.Member(ctx, s.deps.TenantID, u.ID)
	if err != nil {
		return reply{}, fmt.Errorf("lookup member: %w", err)
	}
	if isStaff && !s.modes.get(u.ID) {
		return s.staffHome(tenant), nil
	}
	return s.clientHome(ctx, tenant, u, isStaff)
}

// staffHome builds the staff main menu.
func (s *Service) staffHome(tenant gen.Tenant) reply {
	return reply{Text: fmt.Sprintf(textStaffHello, tenant.Title), KB: staffMenuKB()}
}

// clientHome greets a client, registering them on first contact. A staff
// member browsing in the client mode also gets the way back to their menu.
func (s *Service) clientHome(ctx context.Context, tenant gen.Tenant, u user, isStaff bool) (reply, error) {
	client, err := s.deps.Loyalty.RegisterClient(ctx, s.deps.TenantID, u.ID, u.Username)
	if err != nil {
		return reply{}, fmt.Errorf("register client: %w", err)
	}
	text := fmt.Sprintf(textClientHello, tenant.Title, points(client.Points))
	if s.deps.WebhookBaseURL != "" {
		text += "\n\n" + fmt.Sprintf(textPrivacyNote, s.deps.WebhookBaseURL+"/legal/privacy")
	}
	return reply{Text: text, KB: clientMenuKB(isStaff && s.modes.get(u.ID))}, nil
}

// cardReply renders the client's QR card; the scanner reads the raw code.
func (s *Service) cardReply(ctx context.Context, u user) (reply, error) {
	client, err := s.client(ctx, u)
	if err != nil {
		return reply{}, err
	}
	tenant, terr := s.tenant(ctx)
	if terr != nil {
		return reply{}, terr
	}
	png, err := qrPNG(deepLink(tenant, client.CardCode))
	if err != nil {
		return reply{}, fmt.Errorf("render card qr: %w", err)
	}
	return reply{Text: fmt.Sprintf(textCard, points(client.Points), client.CardCode), Photo: png, KB: homeKB()}, nil
}

// catalogReply renders one page of active rewards.
func (s *Service) catalogReply(ctx context.Context, page int) (reply, error) {
	rewards, err := s.deps.Loyalty.Rewards(ctx, s.deps.TenantID)
	if err != nil {
		return reply{}, fmt.Errorf("list rewards: %w", err)
	}
	if len(rewards) == 0 {
		return reply{Text: textCatalogEmpty, KB: homeKB()}, nil
	}
	pages := (len(rewards) + pageSize - 1) / pageSize
	if page < 0 {
		page = 0
	}
	if page >= pages {
		page = pages - 1
	}
	from, to := page*pageSize, (page+1)*pageSize
	if to > len(rewards) {
		to = len(rewards)
	}
	text := textCatalog
	if pages > 1 {
		text = fmt.Sprintf("%s\nСтраница %d из %d", textCatalog, page+1, pages)
	}
	return reply{Text: text, KB: catalogKB(rewards[from:to], page, pages)}, nil
}

// buyPromptReply asks the client to confirm a purchase from the catalog.
func (s *Service) buyPromptReply(ctx context.Context, u user, arg string) (reply, error) {
	id, page, ok := parseIDPage(arg)
	if !ok {
		return reply{Text: textRewardGone, KB: homeKB()}, nil
	}
	reward, err := s.reward(ctx, id)
	if err != nil {
		return reply{}, err
	}
	if reward.ID == 0 {
		return reply{Text: textRewardGone, KB: backToCatalogKB(page)}, nil
	}
	client, err := s.client(ctx, u)
	if err != nil {
		return reply{}, err
	}
	text := fmt.Sprintf(textBuyPrompt, reward.Title, points(reward.CostPoints), points(client.Points))
	return reply{Text: text, KB: confirmKB(reward.ID, page)}, nil
}

// buyConfirmReply withdraws the points and answers with the redemption QR.
// The photo cannot replace a text message, so it is always sent fresh.
func (s *Service) buyConfirmReply(ctx context.Context, u user, arg string) (reply, error) {
	id, page, _ := parseIDPage(arg)
	reward, err := s.reward(ctx, id)
	if err != nil {
		return reply{}, err
	}
	if reward.ID == 0 {
		return reply{Text: textRewardGone, KB: backToCatalogKB(page)}, nil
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
		return reply{Text: fmt.Sprintf(textNotEnough, points(missing)), KB: backToCatalogKB(page)}, nil
	case errors.Is(err, loyalty.ErrRewardUnavailable):
		return reply{Text: textRewardGone, KB: backToCatalogKB(page)}, nil
	case err != nil:
		return reply{}, fmt.Errorf("issue reward: %w", err)
	}

	tenant, terr := s.tenant(ctx)
	if terr != nil {
		return reply{}, terr
	}
	png, err := qrPNG(deepLink(tenant, redemption.CodeSecret))
	if err != nil {
		return reply{}, fmt.Errorf("render redemption qr: %w", err)
	}
	return reply{Text: fmt.Sprintf(textRedemption, reward.Title, redemption.CodeSecret), Photo: png, KB: homeKB()}, nil
}

// balanceReply shows the client's points and recent history.
func (s *Service) balanceReply(ctx context.Context, u user) (reply, error) {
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
	return reply{Text: b.String(), KB: clientMenuKB(s.modes.get(u.ID))}, nil
}

// staffCodeReply starts a manual accrue/redeem prompt: the staff member
// is asked to type the code in the next message.
func (s *Service) staffCodeReply(ctx context.Context, u user, action string) (reply, error) {
	if _, isStaff, err := s.deps.Loyalty.Member(ctx, s.deps.TenantID, u.ID); err != nil {
		return reply{}, fmt.Errorf("lookup member: %w", err)
	} else if !isStaff {
		return reply{Text: textNotStaff}, nil
	}
	s.pend.set(u.ID, action)
	return reply{Text: textCodePrompt[action], KB: cancelKB()}, nil
}

// staffTextReply applies the code the staff member typed. An unconsumed
// code keeps the pending action armed, so it can be retyped at once.
func (s *Service) staffTextReply(ctx context.Context, u user, text string) (reply, error) {
	want := loyalty.CardPrefix
	if s.pend.get(u.ID) == pendingRedeem {
		want = loyalty.RedemptionPrefix
	}

	code := loyalty.NormalizeCode(text)
	if code == "" || loyalty.CodeKind(code) != want {
		return reply{Text: textCodeUsage[want], KB: cancelKB()}, nil
	}

	member, isStaff, err := s.deps.Loyalty.Member(ctx, s.deps.TenantID, u.ID)
	if err != nil {
		return reply{}, fmt.Errorf("lookup member: %w", err)
	}
	if !isStaff {
		s.pend.clear(u.ID)
		return reply{Text: textNotStaff}, nil
	}

	res, err := s.deps.Loyalty.Scan(ctx, s.deps.TenantID, code, member.ID, loyalty.SourceManual)
	if err != nil {
		switch {
		case errors.Is(err, loyalty.ErrNotFound):
			return reply{Text: textCodeNotFound, KB: cancelKB()}, nil
		case errors.Is(err, loyalty.ErrAlreadyRedeemed):
			return reply{Text: textAlreadyRedeemed, KB: cancelKB()}, nil
		case errors.Is(err, loyalty.ErrCooldown):
			return reply{Text: fmt.Sprintf(textCooldown, clientName(res.Accrual.Client), points(res.Accrual.Points)), KB: cancelKB()}, nil
		}
		return reply{}, fmt.Errorf("apply code: %w", err)
	}

	s.pend.clear(u.ID)
	if res.Kind == loyalty.CardPrefix {
		return reply{Text: fmt.Sprintf(textAccrued, clientName(res.Accrual.Client), points(res.Accrual.Points)), KB: homeKB()}, nil
	}
	return reply{Text: fmt.Sprintf(textRedeemed, res.Redemption.Reward.Title, clientName(res.Redemption.Client)), KB: homeKB()}, nil
}

// staffScanReply applies a code scanned with the phone camera (the QR
// encodes a deep link that lands here as a /start payload).
func (s *Service) staffScanReply(ctx context.Context, memberID int64, code, source string) (reply, error) {
	res, err := s.deps.Loyalty.Scan(ctx, s.deps.TenantID, code, memberID, source)
	switch {
	case err == nil && res.Kind == loyalty.CardPrefix:
		return reply{Text: fmt.Sprintf(textAccrued, clientName(res.Accrual.Client), points(res.Accrual.Points)), KB: homeKB()}, nil
	case err == nil:
		return reply{Text: fmt.Sprintf(textRedeemed, res.Redemption.Reward.Title, clientName(res.Redemption.Client)), KB: homeKB()}, nil
	case errors.Is(err, loyalty.ErrCooldown):
		return reply{Text: fmt.Sprintf(textCooldown, clientName(res.Accrual.Client), points(res.Accrual.Points)), KB: homeKB()}, nil
	case errors.Is(err, loyalty.ErrNotFound):
		return reply{Text: textCodeNotFound, KB: homeKB()}, nil
	case errors.Is(err, loyalty.ErrAlreadyRedeemed):
		return reply{Text: textAlreadyRedeemed, KB: homeKB()}, nil
	}
	return reply{}, fmt.Errorf("apply code: %w", err)
}

// joinReply issues the invite code a staff candidate shows to the owner.
func (s *Service) joinReply(ctx context.Context, u user) (reply, error) {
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

// reward resolves a reward id; reward.ID == 0 marks a gone reward.
func (s *Service) reward(ctx context.Context, id int64) (gen.Reward, error) {
	if id <= 0 {
		return gen.Reward{}, nil
	}
	reward, err := s.deps.Loyalty.Reward(ctx, s.deps.TenantID, id)
	switch {
	case errors.Is(err, loyalty.ErrRewardUnavailable), err == nil && !reward.Active:
		return gen.Reward{}, nil
	case err != nil:
		return gen.Reward{}, fmt.Errorf("get reward: %w", err)
	}
	return reward, nil
}

// parseIDPage parses "id|page" callback arguments (telebot joins Data
// with "|"); page defaults to 0.
func parseIDPage(arg string) (int64, int, bool) {
	parts := strings.SplitN(arg, "|", 2)
	id, ok := parseID(parts[0])
	if !ok {
		return 0, 0, false
	}
	page := 0
	if len(parts) == 2 {
		if n, err := strconv.Atoi(parts[1]); err == nil && n >= 0 {
			page = n
		}
	}
	return id, page, true
}
