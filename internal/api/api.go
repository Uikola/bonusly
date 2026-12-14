// Package api serves the owner panel and the staff scanner (Telegram Mini
// Apps) over REST. Every request is authenticated with the Mini App's
// signed initData; the tenant is addressed by its webhook path.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/loyalty"
	"github.com/Uikola/bonusly/internal/tgx"
)

// Store resolves tenants; *gen.Queries satisfies it.
type Store interface {
	GetTenantByWebhookPath(ctx context.Context, path string) (gen.Tenant, error)
}

// Loyalty is the domain surface the API needs; *loyalty.Service satisfies it.
type Loyalty interface {
	Member(ctx context.Context, tenantID, tgID int64) (loyalty.Member, bool, error)
	Scan(ctx context.Context, tenantID int64, code string, memberID int64, source string) (loyalty.ScanResult, error)
	CreateReward(ctx context.Context, tenantID int64, title string, cost int32) (gen.Reward, error)
	AllRewards(ctx context.Context, tenantID int64) ([]gen.Reward, error)
	Reward(ctx context.Context, tenantID, rewardID int64) (gen.Reward, error)
	UpdateReward(ctx context.Context, tenantID, rewardID int64, in loyalty.RewardInput) (gen.Reward, error)
	SetRewardPhoto(ctx context.Context, tenantID, rewardID int64, photoPath *string) (gen.Reward, error)
	ApproveInvite(ctx context.Context, tenantID int64, code string) (gen.Member, error)
	Members(ctx context.Context, tenantID int64) ([]gen.Member, error)
	RemoveMember(ctx context.Context, tenantID, memberID int64) error
	Stats(ctx context.Context, tenantID int64) (loyalty.Stats, error)
}

// Opts wires the API.
type Opts struct {
	Store   Store
	Loyalty Loyalty
	Cipher  *tgx.Cipher
	// DataDir holds uploaded reward photos.
	DataDir string
	// MasterUsername builds the payment link to the master bot.
	MasterUsername string
	// MaxInitDataAge is how long a signed Mini App session is accepted.
	MaxInitDataAge time.Duration
	Logger         *slog.Logger
}

// Mount adds the API routes to r:
//
//	/api/{slug}/me, /subscription, /stats, /scan, /rewards, /members
//	/media/{slug}/rewards/{file}
func Mount(r chi.Router, o Opts) {
	if o.MaxInitDataAge <= 0 {
		o.MaxInitDataAge = 24 * time.Hour
	}
	a := &api{opt: o}
	anyRole, owner := a.authenticate(false), a.owner()

	r.Route("/api/{slug}", func(r chi.Router) {
		r.With(a.authenticate(true)).Get("/me", a.handleMe)
		r.With(a.authenticate(true)).Get("/subscription", a.handleSubscription)
		r.With(anyRole).Get("/stats", a.handleStats)
		r.With(anyRole).Post("/scan", a.handleScan)
		r.With(anyRole).Get("/rewards", a.handleRewards)
		r.With(owner).Post("/rewards", a.handleRewardCreate)
		r.With(owner).Patch("/rewards/{id}", a.handleRewardUpdate)
		r.With(owner).Delete("/rewards/{id}", a.handleRewardDelete)
		r.With(owner).Post("/rewards/{id}/photo", a.handleRewardPhoto)
		r.With(owner).Delete("/rewards/{id}/photo", a.handleRewardPhotoDelete)
		r.With(owner).Get("/members", a.handleMembers)
		r.With(owner).Post("/members", a.handleMemberAdd)
		r.With(owner).Delete("/members/{id}", a.handleMemberRemove)
	})
	r.Get("/media/{slug}/rewards/{file}", a.handlePhoto)
}

type api struct {
	opt Opts
}

// principal is the authenticated caller of a request.
type principal struct {
	tenant gen.Tenant
	user   User
	member loyalty.Member
}

type principalKey struct{}

func current(r *http.Request) principal {
	return r.Context().Value(principalKey{}).(principal)
}

// authenticate resolves the tenant from the URL, verifies initData against
// that tenant's bot token and loads the caller's role. allowSuspended keeps
// the subscription screen reachable for a suspended bot.
func (a *api) authenticate(allowSuspended bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p, ok := a.identify(w, r)
			if !ok {
				return
			}
			if !allowSuspended && p.tenant.Status == "suspended" {
				writeErr(w, http.StatusForbidden, "tenant_suspended", "Бот заведения приостановлен. Оплатите подписку.")
				return
			}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
		})
	}
}

// owner restricts a route to the tenant's owner.
func (a *api) owner() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return a.authenticate(false)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if current(r).member.Role != loyalty.RoleOwner {
				writeErr(w, http.StatusForbidden, "forbidden", "Это доступно только владельцу.")
				return
			}
			next.ServeHTTP(w, r)
		}))
	}
}

func (a *api) identify(w http.ResponseWriter, r *http.Request) (principal, bool) {
	tenant, err := a.opt.Store.GetTenantByWebhookPath(r.Context(), chi.URLParam(r, "slug"))
	if errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "tenant_not_found", "Заведение не найдено.")
		return principal{}, false
	}
	if err != nil {
		a.fail(w, err)
		return principal{}, false
	}

	token, err := a.opt.Cipher.Decrypt(tenant.TokenEncrypted)
	if err != nil {
		a.fail(w, err)
		return principal{}, false
	}
	user, err := ValidateInitData(r.Header.Get(InitDataHeader), string(token), time.Now(), a.opt.MaxInitDataAge)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "Сессия не подтверждена. Закройте и откройте приложение заново.")
		return principal{}, false
	}

	member, ok, err := a.opt.Loyalty.Member(r.Context(), tenant.ID, user.ID)
	if err != nil {
		a.fail(w, err)
		return principal{}, false
	}
	if !ok {
		writeErr(w, http.StatusForbidden, "not_a_member", "Вы не сотрудник этого заведения.")
		return principal{}, false
	}
	return principal{tenant: tenant, user: user, member: member}, true
}

// fail maps domain errors to the API error format; everything else is a
// logged 500 without details to the client.
func (a *api) fail(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, loyalty.ErrNotFound), errors.Is(err, loyalty.ErrRewardUnavailable), errors.Is(err, pgx.ErrNoRows):
		writeErr(w, http.StatusNotFound, "not_found", "Не найдено.")
	case errors.Is(err, loyalty.ErrCooldown):
		writeErr(w, http.StatusConflict, "cooldown", "Балл уже начислен недавно.")
	case errors.Is(err, loyalty.ErrAlreadyRedeemed):
		writeErr(w, http.StatusConflict, "already_redeemed", "Эта награда уже выдана.")
	case errors.Is(err, loyalty.ErrNotEnoughPoints):
		writeErr(w, http.StatusConflict, "not_enough_points", "Недостаточно баллов.")
	case errors.Is(err, loyalty.ErrInviteInvalid):
		writeErr(w, http.StatusBadRequest, "invite_invalid", "Код сотрудника не найден, истёк или уже использован.")
	case errors.Is(err, loyalty.ErrOwnerImmutable):
		writeErr(w, http.StatusConflict, "owner_immutable", "Владельца нельзя удалить из сотрудников.")
	default:
		a.opt.Logger.Error("api request failed", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal", "Что-то пошло не так. Попробуйте ещё раз.")
	}
}

type errorBody struct {
	Error   string `json:"error"`
	Message string `json:"message"`
}

func writeErr(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorBody{Error: code, Message: message})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// decodeJSON reads a small JSON body into dst; unknown fields are rejected.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeErr(w, http.StatusBadRequest, "validation", "Некорректный запрос.")
		return false
	}
	return true
}
