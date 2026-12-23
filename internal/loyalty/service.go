// Package loyalty owns the loyalty domain: clients, points, rewards,
// redemptions and staff. It knows nothing about Telegram or HTTP; the bot
// chats and the Mini App API call into it.
package loyalty

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Uikola/bonusly/internal/db/gen"
)

// Domain errors. Transport layers map them to user-facing messages.
var (
	ErrNotFound          = errors.New("loyalty: code not found")
	ErrCooldown          = errors.New("loyalty: accrual cooldown")
	ErrNotEnoughPoints   = errors.New("loyalty: not enough points")
	ErrRewardUnavailable = errors.New("loyalty: reward unavailable")
	ErrAlreadyRedeemed   = errors.New("loyalty: redemption already used")
	ErrInviteInvalid     = errors.New("loyalty: staff invite invalid")
	ErrOwnerImmutable    = errors.New("loyalty: owner cannot be removed")
)

// Cooldown is the minimum pause between two accruals to one client.
const Cooldown = 5 * time.Minute

// Roles stored in members.role.
const (
	RoleOwner = "owner"
	RoleAdmin = "admin"
)

// point event sources.
const (
	SourceScan   = "scan"
	SourceManual = "manual"
	SourceApp    = "app"
	SourceSystem = "system"
)

// Service is the single place where points, rewards and staff change.
type Service struct {
	q    *gen.Queries
	pool *pgxpool.Pool
}

// NewService builds a loyalty service over the pool.
func NewService(pool *pgxpool.Pool) *Service {
	return &Service{q: gen.New(pool), pool: pool}
}

// Member is a staff identity of one tenant.
type Member struct {
	ID   int64
	Role string
}

// Member returns the staff record of a Telegram user, or ok=false when the
// user is not staff of this tenant.
func (s *Service) Member(ctx context.Context, tenantID, tgID int64) (Member, bool, error) {
	m, err := s.q.GetMember(ctx, gen.GetMemberParams{TenantID: tenantID, TgID: tgID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Member{}, false, nil
	}
	if err != nil {
		return Member{}, false, fmt.Errorf("get member: %w", err)
	}
	return Member{ID: m.ID, Role: m.Role}, true, nil
}

// RegisterClient creates the client of a tenant, or returns the existing
// one with the username refreshed.
func (s *Service) RegisterClient(ctx context.Context, tenantID, tgID int64, username string) (gen.Client, error) {
	var name *string
	if username != "" {
		name = &username
	}

	var lastErr error
	for range 3 {
		card, err := newCode(CardPrefix)
		if err != nil {
			return gen.Client{}, err
		}
		client, err := s.q.CreateClient(ctx, gen.CreateClientParams{
			TenantID: tenantID,
			TgID:     tgID,
			Username: name,
			CardCode: card,
		})
		if err == nil {
			return client, nil
		}
		if !isUniqueViolation(err, "clients_card_code_key") {
			return gen.Client{}, fmt.Errorf("register client: %w", err)
		}
		lastErr = err
	}
	return gen.Client{}, fmt.Errorf("register client: card code collision: %w", lastErr)
}

// ClientByID returns a client of the tenant.
func (s *Service) ClientByID(ctx context.Context, tenantID, clientID int64) (gen.Client, error) {
	client, err := s.q.GetClient(ctx, gen.GetClientParams{TenantID: tenantID, ID: clientID})
	if err != nil {
		return gen.Client{}, notFound(err, ErrNotFound, "get client")
	}
	return client, nil
}

// ClientByTgID returns the client behind a Telegram user, or ErrNotFound
// when that user never started the bot.
func (s *Service) ClientByTgID(ctx context.Context, tenantID, tgID int64) (gen.Client, error) {
	client, err := s.q.GetClientByTgID(ctx, gen.GetClientByTgIDParams{TenantID: tenantID, TgID: tgID})
	if err != nil {
		return gen.Client{}, notFound(err, ErrNotFound, "get client by tg id")
	}
	return client, nil
}

// Reward returns one reward of the tenant, active or not.
func (s *Service) Reward(ctx context.Context, tenantID, rewardID int64) (gen.Reward, error) {
	reward, err := s.q.GetReward(ctx, gen.GetRewardParams{TenantID: tenantID, ID: rewardID})
	if err != nil {
		return gen.Reward{}, notFound(err, ErrRewardUnavailable, "get reward")
	}
	return reward, nil
}

// CreateReward adds a reward to the owner's catalog.
func (s *Service) CreateReward(ctx context.Context, tenantID int64, title string, cost int32) (gen.Reward, error) {
	reward, err := s.q.CreateReward(ctx, gen.CreateRewardParams{TenantID: tenantID, Title: title, CostPoints: cost})
	if err != nil {
		return gen.Reward{}, fmt.Errorf("create reward: %w", err)
	}
	return reward, nil
}

// AllRewards lists the catalog as the owner sees it: active first, including
// retired rewards.
func (s *Service) AllRewards(ctx context.Context, tenantID int64) ([]gen.Reward, error) {
	rewards, err := s.q.ListRewards(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list rewards: %w", err)
	}
	return rewards, nil
}

// RewardInput is a partial update of a reward; nil fields are left as is.
type RewardInput struct {
	Title      *string
	CostPoints *int32
	Active     *bool
}

// UpdateReward applies a partial update and returns the reward.
func (s *Service) UpdateReward(ctx context.Context, tenantID, rewardID int64, in RewardInput) (gen.Reward, error) {
	reward, err := s.Reward(ctx, tenantID, rewardID)
	if err != nil {
		return gen.Reward{}, err
	}
	if in.Title != nil {
		reward.Title = *in.Title
	}
	if in.CostPoints != nil {
		reward.CostPoints = *in.CostPoints
	}
	if in.Active != nil {
		reward.Active = *in.Active
	}
	reward, err = s.q.UpdateReward(ctx, gen.UpdateRewardParams{
		TenantID:   tenantID,
		Title:      reward.Title,
		CostPoints: reward.CostPoints,
		Active:     reward.Active,
		ID:         rewardID,
	})
	if err != nil {
		return gen.Reward{}, fmt.Errorf("update reward: %w", err)
	}
	return reward, nil
}

// SetRewardPhoto points a reward at its uploaded photo; nil removes it.
func (s *Service) SetRewardPhoto(ctx context.Context, tenantID, rewardID int64, photoPath *string) (gen.Reward, error) {
	reward, err := s.q.SetRewardPhoto(ctx, gen.SetRewardPhotoParams{TenantID: tenantID, PhotoPath: photoPath, ID: rewardID})
	if err != nil {
		return gen.Reward{}, notFound(err, ErrRewardUnavailable, "set reward photo")
	}
	return reward, nil
}

// AccrueParams describes a +1 accrual.
type AccrueParams struct {
	TenantID int64
	CardCode string
	// MemberID is the staff member who scanned; 0 for system accruals.
	MemberID int64
	// Source is one of the Source* constants.
	Source string
}

// Accrual is the outcome of an accrual attempt.
type Accrual struct {
	Client gen.Client
	// Points is the balance after the operation.
	Points int32
	// Delta is the applied change: 1, or 0 when ErrCooldown is returned.
	Delta int32
}

// Accrue adds one point to the client holding the card code. A client gets
// at most one point per Cooldown; a second attempt inside the window returns
// ErrCooldown together with the current balance. The client row is locked
// for the whole transaction, so concurrent scans cannot both succeed.
func (s *Service) Accrue(ctx context.Context, p AccrueParams) (Accrual, error) {
	card := NormalizeCode(p.CardCode)
	var out Accrual

	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := gen.New(tx)
		client, err := q.LockClientByCardCode(ctx, gen.LockClientByCardCodeParams{TenantID: p.TenantID, CardCode: card})
		if err != nil {
			return notFound(err, ErrNotFound, "lock client")
		}

		since := time.Now().Add(-Cooldown)
		recent, err := q.HasRecentAccrual(ctx, gen.HasRecentAccrualParams{ClientID: client.ID, CreatedAt: ts(since)})
		if err != nil {
			return fmt.Errorf("check cooldown: %w", err)
		}
		if recent {
			out = Accrual{Client: client, Points: client.Points}
			return ErrCooldown
		}

		client, err = q.AddClientPoints(ctx, gen.AddClientPointsParams{TenantID: p.TenantID, ID: client.ID, Points: 1})
		if err != nil {
			return fmt.Errorf("add points: %w", err)
		}
		if err := q.CreatePointEvent(ctx, gen.CreatePointEventParams{
			TenantID: p.TenantID,
			ClientID: client.ID,
			Delta:    1,
			Source:   p.Source,
			MemberID: nullInt64(p.MemberID),
		}); err != nil {
			return fmt.Errorf("record point event: %w", err)
		}
		out = Accrual{Client: client, Points: client.Points, Delta: 1}
		return nil
	})
	return out, err
}

// Rewards lists the active rewards of a tenant, cheapest first.
func (s *Service) Rewards(ctx context.Context, tenantID int64) ([]gen.Reward, error) {
	rewards, err := s.q.ListActiveRewards(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list rewards: %w", err)
	}
	return rewards, nil
}

// Redemption is an issued reward together with its reward and client.
type Redemption struct {
	gen.Redemption
	Reward gen.Reward
	Client gen.Client
}

// Issue sells a reward to a client: it withdraws the price and creates a
// redemption with status issued and a fresh R- code. The client row is
// locked, and the withdrawal itself refuses to go below zero.
func (s *Service) Issue(ctx context.Context, tenantID, clientID, rewardID int64) (Redemption, error) {
	code, err := newCode(RedemptionPrefix)
	if err != nil {
		return Redemption{}, err
	}

	var out Redemption
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := gen.New(tx)

		client, err := q.LockClient(ctx, gen.LockClientParams{TenantID: tenantID, ID: clientID})
		if err != nil {
			return notFound(err, ErrNotFound, "lock client")
		}
		reward, err := q.GetReward(ctx, gen.GetRewardParams{TenantID: tenantID, ID: rewardID})
		if err != nil {
			return notFound(err, ErrRewardUnavailable, "get reward")
		}
		if !reward.Active {
			return ErrRewardUnavailable
		}

		client, err = q.AddClientPoints(ctx, gen.AddClientPointsParams{
			TenantID: tenantID,
			ID:       clientID,
			Points:   -reward.CostPoints,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotEnoughPoints
		}
		if err != nil {
			return fmt.Errorf("withdraw points: %w", err)
		}

		redemption, err := q.CreateRedemption(ctx, gen.CreateRedemptionParams{
			TenantID:   tenantID,
			ClientID:   clientID,
			RewardID:   rewardID,
			CodeSecret: code,
		})
		if err != nil {
			return fmt.Errorf("create redemption: %w", err)
		}
		if err := q.CreatePointEvent(ctx, gen.CreatePointEventParams{
			TenantID: tenantID,
			ClientID: clientID,
			Delta:    -reward.CostPoints,
			Source:   SourceSystem,
		}); err != nil {
			return fmt.Errorf("record point event: %w", err)
		}
		out = Redemption{Redemption: redemption, Reward: reward, Client: client}
		return nil
	})
	return out, err
}

// Redeem marks an issued redemption as redeemed. The status guard on the
// UPDATE makes it idempotent: a second call returns ErrAlreadyRedeemed.
func (s *Service) Redeem(ctx context.Context, tenantID int64, code string, _ int64) (Redemption, error) {
	code = NormalizeCode(code)

	redemption, err := s.q.RedeemRedemption(ctx, gen.RedeemRedemptionParams{TenantID: tenantID, CodeSecret: code})
	if errors.Is(err, pgx.ErrNoRows) {
		if _, lookupErr := s.q.GetRedemptionByCode(ctx, gen.GetRedemptionByCodeParams{TenantID: tenantID, CodeSecret: code}); lookupErr != nil {
			return Redemption{}, notFound(lookupErr, ErrNotFound, "get redemption")
		}
		return Redemption{}, ErrAlreadyRedeemed
	}
	if err != nil {
		return Redemption{}, fmt.Errorf("redeem: %w", err)
	}
	return s.loadRedemption(ctx, redemption)
}

// Redemptions lists the client's issued, not yet redeemed rewards.
func (s *Service) Redemptions(ctx context.Context, tenantID, clientID int64) ([]Redemption, error) {
	rows, err := s.q.ListIssuedRedemptions(ctx, gen.ListIssuedRedemptionsParams{TenantID: tenantID, ClientID: clientID})
	if err != nil {
		return nil, fmt.Errorf("list redemptions: %w", err)
	}
	out := make([]Redemption, 0, len(rows))
	for _, row := range rows {
		full, err := s.loadRedemption(ctx, row)
		if err != nil {
			return nil, err
		}
		out = append(out, full)
	}
	return out, nil
}

func (s *Service) loadRedemption(ctx context.Context, r gen.Redemption) (Redemption, error) {
	reward, err := s.q.GetReward(ctx, gen.GetRewardParams{TenantID: r.TenantID, ID: r.RewardID})
	if err != nil {
		return Redemption{}, fmt.Errorf("get reward: %w", err)
	}
	client, err := s.q.GetClient(ctx, gen.GetClientParams{TenantID: r.TenantID, ID: r.ClientID})
	if err != nil {
		return Redemption{}, fmt.Errorf("get client: %w", err)
	}
	return Redemption{Redemption: r, Reward: reward, Client: client}, nil
}

// History returns the client's latest point events, newest first.
func (s *Service) History(ctx context.Context, tenantID, clientID int64, limit int32) ([]gen.PointEvent, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	events, err := s.q.ListPointEvents(ctx, gen.ListPointEventsParams{TenantID: tenantID, ClientID: clientID, Limit: limit})
	if err != nil {
		return nil, fmt.Errorf("list point events: %w", err)
	}
	return events, nil
}

// ScanResult is the outcome of Scan.
type ScanResult struct {
	// Kind is CardPrefix for an accrual, RedemptionPrefix for a redemption.
	Kind       string
	Accrual    Accrual
	Redemption Redemption
}

// Scan routes a code by its prefix to Accrue or Redeem. It is the single
// entry point for deep links, typed codes and the Mini App scanner.
func (s *Service) Scan(ctx context.Context, tenantID int64, code string, memberID int64, source string) (ScanResult, error) {
	code = NormalizeCode(code)
	switch CodeKind(code) {
	case CardPrefix:
		accrual, err := s.Accrue(ctx, AccrueParams{TenantID: tenantID, CardCode: code, MemberID: memberID, Source: source})
		return ScanResult{Kind: CardPrefix, Accrual: accrual}, err
	case RedemptionPrefix:
		redemption, err := s.Redeem(ctx, tenantID, code, memberID)
		return ScanResult{Kind: RedemptionPrefix, Redemption: redemption}, err
	}
	return ScanResult{}, ErrNotFound
}

// Invite is a pending staff invite code.
type Invite struct {
	Code      string
	ExpiresAt time.Time
}

// CreateInvite issues a fresh six-digit invite for a Telegram user,
// replacing any previous invite of the same user. The username travels
// with the invite so the owner sees who is asking to join.
func (s *Service) CreateInvite(ctx context.Context, tenantID, tgID int64, username string) (Invite, error) {
	code, err := newInviteCode()
	if err != nil {
		return Invite{}, err
	}
	expires := time.Now().Add(inviteTTL)
	if _, err := s.q.UpsertMemberInvite(ctx, gen.UpsertMemberInviteParams{
		TenantID:  tenantID,
		TgID:      tgID,
		Username:  nullString(username),
		Code:      code,
		ExpiresAt: ts(expires),
	}); err != nil {
		return Invite{}, fmt.Errorf("create invite: %w", err)
	}
	return Invite{Code: code, ExpiresAt: expires}, nil
}

// ApproveInvite turns a pending invite code into an admin member. A user
// who is already staff keeps the existing role; the invite is consumed
// either way.
func (s *Service) ApproveInvite(ctx context.Context, tenantID int64, code string) (gen.Member, error) {
	code = strings.TrimSpace(code)

	var member gen.Member
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := gen.New(tx)

		invite, err := q.LockMemberInvite(ctx, gen.LockMemberInviteParams{TenantID: tenantID, Code: code})
		if err != nil {
			return notFound(err, ErrInviteInvalid, "lock invite")
		}
		if invite.UsedAt.Valid || !invite.ExpiresAt.Time.After(time.Now()) {
			return ErrInviteInvalid
		}

		member, err = q.GetMember(ctx, gen.GetMemberParams{TenantID: tenantID, TgID: invite.TgID})
		switch {
		case err == nil:
		case errors.Is(err, pgx.ErrNoRows):
			if err := q.CreateMember(ctx, gen.CreateMemberParams{
				TenantID: tenantID,
				TgID:     invite.TgID,
				Role:     RoleAdmin,
				Username: invite.Username,
			}); err != nil {
				return fmt.Errorf("create admin member: %w", err)
			}
			if member, err = q.GetMember(ctx, gen.GetMemberParams{TenantID: tenantID, TgID: invite.TgID}); err != nil {
				return fmt.Errorf("get created member: %w", err)
			}
		default:
			return fmt.Errorf("get member: %w", err)
		}

		if err := q.MarkMemberInviteUsed(ctx, invite.ID); err != nil {
			return fmt.Errorf("mark invite used: %w", err)
		}
		return nil
	})
	return member, err
}

// Members lists the staff of a tenant, oldest first.
func (s *Service) Members(ctx context.Context, tenantID int64) ([]gen.Member, error) {
	members, err := s.q.ListMembers(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("list members: %w", err)
	}
	return members, nil
}

// ErrRewardInUse marks a reward that clients already bought: it cannot be
// deleted because it is part of their history.
var ErrRewardInUse = errors.New("loyalty: reward already issued")

// DeleteReward removes a reward completely. Rewards that clients already
// bought cannot be deleted: they are part of the redemption history.
func (s *Service) DeleteReward(ctx context.Context, tenantID, rewardID int64) error {
	n, err := s.q.CountRewardRedemptions(ctx, gen.CountRewardRedemptionsParams{
		TenantID: tenantID, RewardID: rewardID,
	})
	if err != nil {
		return fmt.Errorf("count reward redemptions: %w", err)
	}
	if n > 0 {
		return ErrRewardInUse
	}
	deleted, err := s.q.DeleteReward(ctx, gen.DeleteRewardParams{TenantID: tenantID, ID: rewardID})
	if err != nil {
		return fmt.Errorf("delete reward: %w", err)
	}
	if deleted == 0 {
		return ErrRewardUnavailable
	}
	return nil
}

// RemoveMember deletes a staff member. The owner cannot be removed.
func (s *Service) RemoveMember(ctx context.Context, tenantID, memberID int64) error {
	member, err := s.q.GetMemberByID(ctx, gen.GetMemberByIDParams{TenantID: tenantID, ID: memberID})
	if err != nil {
		return notFound(err, ErrNotFound, "get member")
	}
	if member.Role == RoleOwner {
		return ErrOwnerImmutable
	}
	deleted, err := s.q.DeleteMember(ctx, gen.DeleteMemberParams{TenantID: tenantID, ID: memberID})
	if err != nil {
		return fmt.Errorf("delete member: %w", err)
	}
	if deleted == 0 {
		return ErrOwnerImmutable
	}
	return nil
}

// Stats holds the owner-facing counters of a tenant.
type Stats struct {
	Clients           int64
	Visits7d          int64
	Visits30d         int64
	Redemptions30d    int64
	PointsOutstanding int64
}

// Stats computes the counters as of now.
func (s *Service) Stats(ctx context.Context, tenantID int64) (Stats, error) {
	now := time.Now()
	var out Stats
	var err error

	if out.Clients, err = s.q.CountClients(ctx, tenantID); err != nil {
		return Stats{}, fmt.Errorf("count clients: %w", err)
	}
	if out.Visits7d, err = s.q.CountVisitsSince(ctx, gen.CountVisitsSinceParams{TenantID: tenantID, CreatedAt: ts(now.Add(-7 * 24 * time.Hour))}); err != nil {
		return Stats{}, fmt.Errorf("count visits: %w", err)
	}
	if out.Visits30d, err = s.q.CountVisitsSince(ctx, gen.CountVisitsSinceParams{TenantID: tenantID, CreatedAt: ts(now.Add(-30 * 24 * time.Hour))}); err != nil {
		return Stats{}, fmt.Errorf("count visits: %w", err)
	}
	if out.Redemptions30d, err = s.q.CountRedemptionsSince(ctx, gen.CountRedemptionsSinceParams{TenantID: tenantID, RedeemedAt: ts(now.Add(-30 * 24 * time.Hour))}); err != nil {
		return Stats{}, fmt.Errorf("count redemptions: %w", err)
	}
	if out.PointsOutstanding, err = s.q.SumClientPoints(ctx, tenantID); err != nil {
		return Stats{}, fmt.Errorf("sum points: %w", err)
	}
	return out, nil
}

// notFound maps pgx.ErrNoRows to sentinel and prefixes other errors with op.
func notFound(err error, sentinel error, op string) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return sentinel
	}
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	return nil
}

func isUniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == constraint
}

func ts(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }

func nullInt64(v int64) *int64 {
	if v == 0 {
		return nil
	}
	return &v
}

func nullString(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}
