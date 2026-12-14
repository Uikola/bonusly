package api

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Uikola/bonusly/internal/billing"
	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/loyalty"
)

// Limits mirrored by the frontend.
const (
	maxTitleRunes = 100
	maxCost       = 9999
	maxCodeLen    = 64
)

// Response shapes. Times are RFC3339 or null.
type (
	tenantDTO struct {
		ID       int64  `json:"id"`
		Title    string `json:"title"`
		Username string `json:"username"`
	}
	userDTO struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	}
	meDTO struct {
		Tenant tenantDTO `json:"tenant"`
		Role   string    `json:"role"`
		User   userDTO   `json:"user"`
	}
	subscriptionDTO struct {
		Status      string  `json:"status"`
		TrialEndsAt *string `json:"trial_ends_at"`
		PaidUntil   *string `json:"paid_until"`
		PriceRub    int     `json:"price_rub"`
		PayURL      string  `json:"pay_url"`
	}
	clientDTO struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	}
	scanDTO struct {
		Kind   string    `json:"kind"`
		Client clientDTO `json:"client"`
		// Points is the balance after an accrual.
		Points *int32 `json:"points,omitempty"`
		// Delta is 1 for a new accrual and 0 when the cooldown applied.
		Delta  *int32 `json:"delta,omitempty"`
		Reward string `json:"reward,omitempty"`
	}
	rewardDTO struct {
		ID         int64   `json:"id"`
		Title      string  `json:"title"`
		CostPoints int32   `json:"cost_points"`
		Active     bool    `json:"active"`
		PhotoURL   *string `json:"photo_url"`
		CreatedAt  string  `json:"created_at"`
	}
	memberDTO struct {
		ID        int64   `json:"id"`
		TgID      int64   `json:"tg_id"`
		Username  *string `json:"username"`
		Role      string  `json:"role"`
		CreatedAt string  `json:"created_at"`
	}
	statsDTO struct {
		Clients           int64 `json:"clients"`
		Visits7d          int64 `json:"visits_7d"`
		Visits30d         int64 `json:"visits_30d"`
		Redemptions30d    int64 `json:"redemptions_30d"`
		PointsOutstanding int64 `json:"points_outstanding"`
	}
)

func newRewardDTO(r gen.Reward) rewardDTO {
	return rewardDTO{
		ID:         r.ID,
		Title:      r.Title,
		CostPoints: r.CostPoints,
		Active:     r.Active,
		PhotoURL:   r.PhotoPath,
		CreatedAt:  r.CreatedAt.Time.Format(time.RFC3339),
	}
}

func newMemberDTO(m gen.Member) memberDTO {
	return memberDTO{
		ID:        m.ID,
		TgID:      m.TgID,
		Username:  m.Username,
		Role:      m.Role,
		CreatedAt: m.CreatedAt.Time.Format(time.RFC3339),
	}
}

func clientOf(c gen.Client) clientDTO {
	if c.Username != nil {
		return clientDTO{ID: c.ID, Username: *c.Username}
	}
	return clientDTO{ID: c.ID}
}

func rfc3339(t time.Time) *string {
	s := t.Format(time.RFC3339)
	return &s
}

// handleMe tells the frontend who is calling and in which venue.
func (a *api) handleMe(w http.ResponseWriter, r *http.Request) {
	p := current(r)
	writeJSON(w, http.StatusOK, meDTO{
		Tenant: tenantDTO{ID: p.tenant.ID, Title: p.tenant.Title, Username: p.tenant.Username},
		Role:   p.member.Role,
		User:   userDTO{ID: p.user.ID, Username: p.user.Username},
	})
}

// handleSubscription reports the subscription state; reachable even when
// the bot is suspended, so the owner sees why and where to pay.
func (a *api) handleSubscription(w http.ResponseWriter, r *http.Request) {
	p := current(r)
	out := subscriptionDTO{
		Status:   p.tenant.Status,
		PriceRub: billing.PriceRub,
		PayURL:   "https://t.me/" + a.opt.MasterUsername + "?start=pay",
	}
	if p.tenant.TrialEndsAt.Valid {
		out.TrialEndsAt = rfc3339(p.tenant.TrialEndsAt.Time)
	}
	if p.tenant.PaidUntil.Valid {
		out.PaidUntil = rfc3339(p.tenant.PaidUntil.Time)
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *api) handleStats(w http.ResponseWriter, r *http.Request) {
	p := current(r)
	st, err := a.opt.Loyalty.Stats(r.Context(), p.tenant.ID)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, statsDTO{
		Clients:           st.Clients,
		Visits7d:          st.Visits7d,
		Visits30d:         st.Visits30d,
		Redemptions30d:    st.Redemptions30d,
		PointsOutstanding: st.PointsOutstanding,
	})
}

// handleScan applies a code read by the camera or typed by hand.
func (a *api) handleScan(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	code := loyalty.NormalizeCode(body.Code)
	if code == "" || len(code) > maxCodeLen {
		writeErr(w, http.StatusBadRequest, "validation", "Введите код.")
		return
	}
	p := current(r)
	res, err := a.opt.Loyalty.Scan(r.Context(), p.tenant.ID, code, p.member.ID, loyalty.SourceApp)
	if err != nil {
		a.fail(w, err)
		return
	}
	if res.Kind == loyalty.CardPrefix {
		writeJSON(w, http.StatusOK, scanDTO{Kind: "accrual", Client: clientOf(res.Accrual.Client), Points: &res.Accrual.Points, Delta: &res.Accrual.Delta})
		return
	}
	writeJSON(w, http.StatusOK, scanDTO{Kind: "redemption", Client: clientOf(res.Redemption.Client), Reward: res.Redemption.Reward.Title})
}

func (a *api) handleRewards(w http.ResponseWriter, r *http.Request) {
	p := current(r)
	rewards, err := a.opt.Loyalty.AllRewards(r.Context(), p.tenant.ID)
	if err != nil {
		a.fail(w, err)
		return
	}
	out := make([]rewardDTO, 0, len(rewards))
	for _, rw := range rewards {
		out = append(out, newRewardDTO(rw))
	}
	writeJSON(w, http.StatusOK, out)
}

// rewardInput is the body of reward creation and of partial updates,
// where absent fields stay untouched.
type rewardInput struct {
	Title      *string `json:"title"`
	CostPoints *int32  `json:"cost_points"`
	Active     *bool   `json:"active"`
}

func (in rewardInput) valid() bool {
	if in.Title != nil {
		if n := len([]rune(strings.TrimSpace(*in.Title))); n < 1 || n > maxTitleRunes {
			return false
		}
	}
	if in.CostPoints != nil && (*in.CostPoints < 1 || *in.CostPoints > maxCost) {
		return false
	}
	return true
}

func (a *api) handleRewardCreate(w http.ResponseWriter, r *http.Request) {
	var in rewardInput
	if !decodeJSON(w, r, &in) {
		return
	}
	if in.Title == nil || in.CostPoints == nil || !in.valid() {
		writeErr(w, http.StatusBadRequest, "validation", "Укажите название (до 100 символов) и цену от 1 до 9999 баллов.")
		return
	}
	p := current(r)
	reward, err := a.opt.Loyalty.CreateReward(r.Context(), p.tenant.ID, strings.TrimSpace(*in.Title), *in.CostPoints)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, newRewardDTO(reward))
}

func (a *api) handleRewardUpdate(w http.ResponseWriter, r *http.Request) {
	var in rewardInput
	if !decodeJSON(w, r, &in) {
		return
	}
	id, ok := pathID(r)
	empty := in.Title == nil && in.CostPoints == nil && in.Active == nil
	if !ok || empty || !in.valid() {
		writeErr(w, http.StatusBadRequest, "validation", "Некорректные данные награды.")
		return
	}
	if in.Title != nil {
		title := strings.TrimSpace(*in.Title)
		in.Title = &title
	}
	p := current(r)
	reward, err := a.opt.Loyalty.UpdateReward(r.Context(), p.tenant.ID, id, loyalty.RewardInput(in))
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, newRewardDTO(reward))
}

// handleRewardDelete retires a reward; issued redemptions keep working.
func (a *api) handleRewardDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "validation", "Некорректный идентификатор награды.")
		return
	}
	inactive := false
	p := current(r)
	if _, err := a.opt.Loyalty.UpdateReward(r.Context(), p.tenant.ID, id, loyalty.RewardInput{Active: &inactive}); err != nil {
		a.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) handleMembers(w http.ResponseWriter, r *http.Request) {
	p := current(r)
	members, err := a.opt.Loyalty.Members(r.Context(), p.tenant.ID)
	if err != nil {
		a.fail(w, err)
		return
	}
	out := make([]memberDTO, 0, len(members))
	for _, m := range members {
		out = append(out, newMemberDTO(m))
	}
	writeJSON(w, http.StatusOK, out)
}

// handleMemberAdd turns the code a new staff member got from /join into
// an admin membership.
func (a *api) handleMemberAdd(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	code := strings.TrimSpace(body.Code)
	if len(code) != 6 {
		writeErr(w, http.StatusBadRequest, "validation", "Введите шестизначный код сотрудника.")
		return
	}
	p := current(r)
	member, err := a.opt.Loyalty.ApproveInvite(r.Context(), p.tenant.ID, code)
	if err != nil {
		a.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, newMemberDTO(member))
}

func (a *api) handleMemberRemove(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, "validation", "Некорректный идентификатор сотрудника.")
		return
	}
	p := current(r)
	if err := a.opt.Loyalty.RemoveMember(r.Context(), p.tenant.ID, id); err != nil {
		a.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// pathID reads the positive {id} route parameter.
func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	return id, err == nil && id > 0
}
