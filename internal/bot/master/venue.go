package master

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	tele "gopkg.in/telebot.v3"

	"github.com/Uikola/bonusly/internal/loyalty"
)

// Venue management screens: every handler resolves the tenant from the
// callback arguments and verifies the sender owns it.

var errVenueDenied = errors.New("venue does not belong to the sender")

// defaultActivationDays is the period the operator's ✅ grants.
const defaultActivationDays = 30 * 24 * time.Hour

// timeNow is the clock used by operator actions; a var for tests.
var timeNow = time.Now

// beginEdit arms a management state for the sender. An unfinished
// onboarding must not be overwritten by menu flows.
func (s *Service) beginEdit(c tele.Context, state State) error {
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()

	current, err := s.stateOf(ctx, uid)
	if err != nil {
		return err
	}
	if current != nil && current.Step.onboardingActive() {
		return s.show(c, textOnboardingBusy, nil)
	}
	if err := s.saveState(ctx, uid, state); err != nil {
		return err
	}
	return nil
}

// onVenueOpen shows one venue's management menu.
func (s *Service) onVenueOpen(c tele.Context) error {
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()

	tenant, ok, err := s.ownedTenant(ctx, uid, c.Data())
	if err != nil {
		return err
	}
	if !ok {
		return s.show(c, textVenueDenied, nil)
	}
	return s.show(c, fmt.Sprintf(textVenueMenu, tenantLabel(tenant)), venueMenuKB(tenant.ID))
}

// onVenueCatalog shows a page of the venue's catalog, archived included.
func (s *Service) onVenueCatalog(c tele.Context) error {
	return s.catalogScreen(c, parseArgs(c.Data()), 0)
}

// onCatalogPage renders a catalog page from "<tenant>|<page>" data
// (pages are zero-based).
func (s *Service) onCatalogPage(c tele.Context) error {
	args := parseArgs(c.Data())
	if len(args) == 0 {
		return s.show(c, textVenueDenied, nil)
	}
	page := 0
	if len(args) >= 2 {
		page = int(args[1])
	}
	return s.catalogScreen(c, args[:1], page)
}

func (s *Service) catalogScreen(c tele.Context, tenantIDs []int64, page int) error {
	if len(tenantIDs) == 0 {
		return s.show(c, textVenueDenied, nil)
	}
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()

	tenant, ok, err := s.ownedTenant(ctx, uid, argID(tenantIDs[0]))
	if err != nil {
		return err
	}
	if !ok {
		return s.show(c, textVenueDenied, nil)
	}
	rewards, err := s.loyalty.AllRewards(ctx, tenant.ID)
	if err != nil {
		return fmt.Errorf("list rewards: %w", err)
	}
	if len(rewards) == 0 {
		kb := &tele.ReplyMarkup{}
		kb.Inline(kb.Row(btnRewardAdd), kb.Row(kb.Data(btnCatBack.Text, btnCatBack.Unique, argID(tenant.ID))))
		return s.show(c, textMgmtCatalogEmpty, kb)
	}
	pages := (len(rewards) + mgmtPageSize - 1) / mgmtPageSize
	if page < 0 {
		page = 0
	}
	if page >= pages {
		page = pages - 1
	}
	from, to := page*mgmtPageSize, (page+1)*mgmtPageSize
	if to > len(rewards) {
		to = len(rewards)
	}
	text := fmt.Sprintf(textMgmtCatalog, tenant.Title)
	if pages > 1 {
		text += fmt.Sprintf("\nСтраница %d из %d", page+1, pages)
	}
	kb := &tele.ReplyMarkup{}
	return s.show(c, text, venueCatalogKB(kb, tenant.ID, rewards[from:to], page, pages))
}

// onRewardOpen shows one reward and its edit buttons.
func (s *Service) onRewardOpen(c tele.Context) error {
	args := parseArgs(c.Data())
	if len(args) < 3 {
		return s.show(c, textVenueDenied, nil)
	}
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()

	tenant, ok, err := s.ownedTenant(ctx, uid, argID(args[0]))
	if err != nil {
		return err
	}
	if !ok {
		return s.show(c, textVenueDenied, nil)
	}
	reward, err := s.loyalty.Reward(ctx, tenant.ID, args[1])
	if err != nil {
		if errors.Is(err, loyalty.ErrRewardUnavailable) {
			return s.show(c, textRewardMissing, nil)
		}
		return fmt.Errorf("get reward: %w", err)
	}

	state := "активна"
	if !reward.Active {
		state = "в архиве"
	}
	text := fmt.Sprintf(textRewardScreen, reward.Title, points(reward.CostPoints), state)
	kb := &tele.ReplyMarkup{}
	return s.show(c, text, rewardKB(kb, tenant.ID, reward.ID, reward, int(args[2])))
}

// onRewardAdd starts the new-reward prompt.
func (s *Service) onRewardAdd(c tele.Context) error {
	args := parseArgs(c.Data())
	if len(args) == 0 {
		return s.show(c, textVenueDenied, nil)
	}
	if err := s.beginEdit(c, State{Step: StepRewardTitle, TenantID: args[0], RewardID: 0}); err != nil {
		return err
	}
	return s.show(c, textRewardTitlePrompt, cancelKB(args[0]))
}

// onRewardName starts the rename prompt.
func (s *Service) onRewardName(c tele.Context) error {
	args := parseArgs(c.Data())
	if len(args) < 3 {
		return s.show(c, textVenueDenied, nil)
	}
	if err := s.beginEdit(c, State{Step: StepRewardTitle, TenantID: args[0], RewardID: args[1]}); err != nil {
		return err
	}
	return s.show(c, textRewardTitlePrompt, cancelKB(args[0]))
}

// onRewardCost starts the cost prompt.
func (s *Service) onRewardCost(c tele.Context) error {
	args := parseArgs(c.Data())
	if len(args) < 3 {
		return s.show(c, textVenueDenied, nil)
	}
	ctx, cancel := handlerCtx()
	defer cancel()

	tenant, ok, err := s.ownedTenant(ctx, c.Sender().ID, argID(args[0]))
	if err != nil {
		return err
	}
	if !ok {
		return s.show(c, textVenueDenied, nil)
	}
	reward, err := s.loyalty.Reward(ctx, tenant.ID, args[1])
	if err != nil {
		if errors.Is(err, loyalty.ErrRewardUnavailable) {
			return s.show(c, textRewardMissing, nil)
		}
		return fmt.Errorf("get reward: %w", err)
	}
	if err := s.beginEdit(c, State{Step: StepRewardCost, TenantID: tenant.ID, RewardID: reward.ID, RewardT: reward.Title}); err != nil {
		return err
	}
	return s.show(c, fmt.Sprintf(textRewardCostEdit, reward.Title), cancelKB(tenant.ID))
}

// onRewardDelete asks one final question: deletion is irreversible.
func (s *Service) onRewardDelete(c tele.Context) error {
	args := parseArgs(c.Data())
	if len(args) < 3 {
		return s.show(c, textVenueDenied, nil)
	}
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()

	tenant, ok, err := s.ownedTenant(ctx, uid, argID(args[0]))
	if err != nil {
		return err
	}
	if !ok {
		return s.show(c, textVenueDenied, nil)
	}
	reward, err := s.loyalty.Reward(ctx, tenant.ID, args[1])
	if err != nil {
		if errors.Is(err, loyalty.ErrRewardUnavailable) {
			return s.show(c, textRewardMissing, nil)
		}
		return fmt.Errorf("get reward: %w", err)
	}
	text := fmt.Sprintf(textDeleteConfirm, reward.Title)
	kb := &tele.ReplyMarkup{}
	return s.show(c, text, deleteConfirmKB(kb, tenant.ID, reward.ID, int(args[2])))
}

// onRewardDeleteOK performs the deletion and returns to the catalog.
func (s *Service) onRewardDeleteOK(c tele.Context) error {
	args := parseArgs(c.Data())
	if len(args) < 3 {
		return s.show(c, textVenueDenied, nil)
	}
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()

	tenant, ok, err := s.ownedTenant(ctx, uid, argID(args[0]))
	if err != nil {
		return err
	}
	if !ok {
		return s.show(c, textVenueDenied, nil)
	}
	switch err := s.loyalty.DeleteReward(ctx, tenant.ID, args[1]); {
	case errors.Is(err, loyalty.ErrRewardInUse):
		if c.Callback() != nil {
			return c.Respond(&tele.CallbackResponse{Text: textDeleteInUse, ShowAlert: true})
		}
		return s.show(c, textDeleteInUse, nil)
	case errors.Is(err, loyalty.ErrRewardUnavailable):
		return s.show(c, textRewardMissing, nil)
	case err != nil:
		s.logger.Error("delete reward", "tenant_id", tenant.ID, "reward_id", args[1], "err", err)
		return s.show(c, textGenericError, nil)
	}
	return s.catalogScreen(c, []int64{tenant.ID}, int(args[2]))
}

// onVenueStaff lists the venue's staff members.
func (s *Service) onVenueStaff(c tele.Context) error {
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()

	tenant, ok, err := s.ownedTenant(ctx, uid, c.Data())
	if err != nil {
		return err
	}
	if !ok {
		return s.show(c, textVenueDenied, nil)
	}
	return s.renderStaff(c, tenant.ID)
}

// renderStaff shows the current staff list of a venue.
func (s *Service) renderStaff(c tele.Context, tenantID int64) error {
	ctx, cancel := handlerCtx()
	defer cancel()

	tenant, err := s.q.GetTenant(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("get tenant: %w", err)
	}
	members, err := s.loyalty.Members(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("list members: %w", err)
	}
	kb := &tele.ReplyMarkup{}
	return s.show(c, fmt.Sprintf(textMgmtStaff, tenant.Title), staffKB(kb, tenantID, members))
}

// onStaffRemove detaches a staff member from the venue.
func (s *Service) onStaffRemove(c tele.Context) error {
	args := parseArgs(c.Data())
	if len(args) < 2 {
		return s.show(c, textVenueDenied, nil)
	}
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()

	tenant, ok, err := s.ownedTenant(ctx, uid, argID(args[0]))
	if err != nil {
		return err
	}
	if !ok {
		return s.show(c, textVenueDenied, nil)
	}
	if err := s.loyalty.RemoveMember(ctx, tenant.ID, args[1]); err != nil {
		switch {
		case errors.Is(err, loyalty.ErrOwnerImmutable):
			if c.Callback() != nil {
				return c.Respond(&tele.CallbackResponse{Text: "Владельца удалить нельзя", ShowAlert: true})
			}
			return s.show(c, "Владельца удалить нельзя.", nil)
		case errors.Is(err, loyalty.ErrNotFound):
			return s.show(c, textStaffMissing, nil)
		}
		return fmt.Errorf("remove member: %w", err)
	}
	return s.renderStaff(c, tenant.ID)
}

// onEditCancel disarms a pending prompt and returns to the venue menu.
func (s *Service) onEditCancel(c tele.Context) error {
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()
	if err := s.q.DeleteOnboardingState(ctx, uid); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("delete onboarding state: %w", err)
	}
	return s.onVenueOpen(c)
}

// onStaffAdd starts the invite-code prompt.
func (s *Service) onStaffAdd(c tele.Context) error {
	args := parseArgs(c.Data())
	if len(args) == 0 {
		return s.show(c, textVenueDenied, nil)
	}
	if err := s.beginEdit(c, State{Step: StepStaffCode, TenantID: args[0]}); err != nil {
		return err
	}
	return s.show(c, textStaffCodePrompt, cancelKB(args[0]))
}

// onVenueStats renders the owner-facing counters.
func (s *Service) onVenueStats(c tele.Context) error {
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()

	tenant, ok, err := s.ownedTenant(ctx, uid, c.Data())
	if err != nil {
		return err
	}
	if !ok {
		return s.show(c, textVenueDenied, nil)
	}
	st, err := s.loyalty.Stats(ctx, tenant.ID)
	if err != nil {
		return fmt.Errorf("tenant stats: %w", err)
	}
	text := fmt.Sprintf(textStats, tenant.Title,
		st.Clients, st.Visits7d, st.Visits30d, st.Redemptions30d, points(int32(st.PointsOutstanding)))
	kb := &tele.ReplyMarkup{}
	kb.Inline(kb.Row(kb.Data("⬅️ К заведению", btnCatBack.Unique, argID(tenant.ID))))
	return s.show(c, text, kb)
}

// onVenueLink shows how clients find the venue's bot.
func (s *Service) onVenueLink(c tele.Context) error {
	uid := c.Sender().ID
	ctx, cancel := handlerCtx()
	defer cancel()

	tenant, ok, err := s.ownedTenant(ctx, uid, c.Data())
	if err != nil {
		return err
	}
	if !ok {
		return s.show(c, textVenueDenied, nil)
	}
	kb := &tele.ReplyMarkup{}
	rows := []tele.Row{}
	if tenant.Username != "" {
		rows = append(rows, tele.Row{tele.Btn{
			Text: "Открыть @" + tenant.Username,
			URL:  "https://t.me/" + tenant.Username,
		}})
	}
	rows = append(rows, tele.Row{kb.Data("⬅️ К заведению", btnCatBack.Unique, argID(tenant.ID))})
	kb.Inline(rows...)
	return s.show(c, fmt.Sprintf(textVenueLink, tenant.Username), kb)
}

// Platform operator screens.

// onAdminMenu opens the operator menu.
func (s *Service) onAdminMenu(c tele.Context) error {
	if !s.isOperator(c.Sender().ID) {
		return s.show(c, textVenueDenied, nil)
	}
	return s.show(c, textAdminMenu, adminMenuKB())
}

// onAdminList renders every tenant with activate/suspend shortcuts.
func (s *Service) onAdminList(c tele.Context) error {
	if !s.isOperator(c.Sender().ID) {
		return s.show(c, textVenueDenied, nil)
	}
	ctx, cancel := handlerCtx()
	defer cancel()

	tenants, err := s.billing.Tenants(ctx, 25)
	if err != nil {
		return err
	}
	if len(tenants) == 0 {
		return s.show(c, textOperatorNoTenants, nil)
	}
	lines := make([]string, 0, len(tenants))
	for _, t := range tenants {
		lines = append(lines, fmt.Sprintf("#%d %s · %s", t.ID, t.Title, subscriptionLabel(t)))
	}
	kb := &tele.ReplyMarkup{}
	return s.show(c, strings.Join(lines, "\n"), adminTenantsKB(kb, tenants))
}

// onAdminActivate grants a payment period from the list.
func (s *Service) onAdminActivate(c tele.Context) error {
	return s.adminToggle(c, true)
}

// onAdminSuspend takes a tenant offline from the list.
func (s *Service) onAdminSuspend(c tele.Context) error {
	return s.adminToggle(c, false)
}

func (s *Service) adminToggle(c tele.Context, activate bool) error {
	if !s.isOperator(c.Sender().ID) {
		return s.show(c, textVenueDenied, nil)
	}
	args := parseArgs(c.Data())
	if len(args) == 0 {
		return s.show(c, textOperatorUsage, nil)
	}
	ctx, cancel := handlerCtx()
	defer cancel()

	if activate {
		if err := s.billing.Activate(ctx, args[0], timeNow(), defaultActivationDays); err != nil {
			s.logger.Error("activate tenant", "tenant_id", args[0], "err", err)
			return s.show(c, textGenericError, nil)
		}
		if c.Callback() != nil {
			if err := c.Respond(&tele.CallbackResponse{Text: fmt.Sprintf(textOperatorActivated, args[0], int(defaultActivationDays/time.Hour/24)), ShowAlert: true}); err != nil {
				return err
			}
		}
	} else {
		if err := s.billing.Suspend(ctx, args[0], timeNow(), "по решению оператора"); err != nil {
			s.logger.Error("suspend tenant", "tenant_id", args[0], "err", err)
			return s.show(c, textGenericError, nil)
		}
		if c.Callback() != nil {
			if err := c.Respond(&tele.CallbackResponse{Text: fmt.Sprintf(textOperatorSuspended, args[0]), ShowAlert: true}); err != nil {
				return err
			}
		}
	}
	return s.onAdminList(c)
}

// normalizeCode keeps only the characters an invite code consists of.
func normalizeCode(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f', r >= 'A' && r <= 'F':
			b.WriteRune(r)
		}
	}
	return strings.ToUpper(b.String())
}

// parseCost parses a reward price typed as a bare number: 1..9999.
func parseCost(text string) (int32, error) {
	t := strings.TrimSpace(text)
	if t == "" || len(t) > 4 {
		return 0, fmt.Errorf("cost out of range")
	}
	var n int32
	for _, r := range t {
		if r < '0' || r > '9' {
			return 0, fmt.Errorf("cost must be a number")
		}
		n = n*10 + int32(r-'0')
	}
	if n < 1 {
		return 0, fmt.Errorf("cost must be positive")
	}
	return n, nil
}
