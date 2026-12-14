//go:build integration

package loyalty

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/testutil"
)

var ctx = context.Background()

type fixture struct {
	t      *testing.T
	svc    *Service
	pool   *pgxpool.Pool
	q      *gen.Queries
	tenant gen.Tenant
	owner  gen.Member
	admin  gen.Member
}

func setup(t *testing.T) *fixture {
	t.Helper()
	pool := testutil.DB(t)
	q := gen.New(pool)

	tenant, err := q.CreateTenant(ctx, gen.CreateTenantParams{
		BotID:          555000001,
		Username:       "loyalty_bot",
		Title:          "Кофейня",
		TokenEncrypted: []byte("x"),
		WebhookPath:    "loyalty-test",
		Status:         "trial",
		TrialEndsAt:    ts(time.Now().Add(24 * time.Hour)),
	})
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	f := &fixture{t: t, svc: NewService(pool), pool: pool, q: q, tenant: tenant}
	f.owner = f.addMember(1, RoleOwner)
	f.admin = f.addMember(2, RoleAdmin)
	return f
}

func (f *fixture) addMember(tgID int64, role string) gen.Member {
	f.t.Helper()
	if err := f.q.CreateMember(ctx, gen.CreateMemberParams{TenantID: f.tenant.ID, TgID: tgID, Role: role}); err != nil {
		f.t.Fatalf("create member: %v", err)
	}
	m, err := f.q.GetMember(ctx, gen.GetMemberParams{TenantID: f.tenant.ID, TgID: tgID})
	if err != nil {
		f.t.Fatalf("get member: %v", err)
	}
	return m
}

func (f *fixture) client(tgID int64) gen.Client {
	f.t.Helper()
	c, err := f.svc.RegisterClient(ctx, f.tenant.ID, tgID, "")
	if err != nil {
		f.t.Fatalf("register client: %v", err)
	}
	return c
}

func (f *fixture) reward(title string, cost int32) gen.Reward {
	f.t.Helper()
	r, err := f.q.CreateReward(ctx, gen.CreateRewardParams{TenantID: f.tenant.ID, Title: title, CostPoints: cost})
	if err != nil {
		f.t.Fatalf("create reward: %v", err)
	}
	return r
}

func (f *fixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(ctx, sql, args...); err != nil {
		f.t.Fatalf("exec %q: %v", sql, err)
	}
}

func (f *fixture) setPoints(clientID int64, points int32) {
	f.exec(`UPDATE clients SET points = $2 WHERE id = $1`, clientID, points)
}

// ageEvents moves the client's point events into the past, past the cooldown.
func (f *fixture) ageEvents(clientID int64) {
	f.exec(`UPDATE point_events SET created_at = now() - interval '1 hour' WHERE client_id = $1`, clientID)
}

func (f *fixture) countEvents(clientID int64) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM point_events WHERE client_id = $1`, clientID).Scan(&n); err != nil {
		f.t.Fatalf("count events: %v", err)
	}
	return n
}

func (f *fixture) storedClient(id int64) gen.Client {
	f.t.Helper()
	c, err := f.q.GetClient(ctx, gen.GetClientParams{TenantID: f.tenant.ID, ID: id})
	if err != nil {
		f.t.Fatalf("get client: %v", err)
	}
	return c
}

func TestRegisterClient(t *testing.T) {
	f := setup(t)

	c1 := f.client(101)
	if c1.Points != 0 || !validCode(c1.CardCode) || c1.Username != nil {
		t.Fatalf("fresh client = %+v", c1)
	}
	c2 := f.client(101)
	if c2.ID != c1.ID || c2.CardCode != c1.CardCode {
		t.Fatalf("second registration changed the client: %+v vs %+v", c2, c1)
	}

	named, err := f.svc.RegisterClient(ctx, f.tenant.ID, 101, "@maria")
	if err != nil || named.ID != c1.ID || named.Username == nil || *named.Username != "@maria" {
		t.Fatalf("named registration = %+v (err %v)", named, err)
	}

	if _, err := f.svc.RegisterClient(ctx, f.tenant.ID+1000, 101, ""); err == nil {
		t.Fatal("registration under a missing tenant must fail")
	}
}

func TestAccrue(t *testing.T) {
	f := setup(t)
	c := f.client(101)

	a, err := f.svc.Accrue(ctx, AccrueParams{TenantID: f.tenant.ID, CardCode: c.CardCode, MemberID: f.admin.ID, Source: SourceScan})
	if err != nil || a.Points != 1 || a.Delta != 1 || a.Client.ID != c.ID {
		t.Fatalf("first accrual = %+v (err %v)", a, err)
	}
	events, _ := f.svc.History(ctx, f.tenant.ID, c.ID, 10)
	if len(events) != 1 || events[0].Source != SourceScan || events[0].MemberID == nil || *events[0].MemberID != f.admin.ID {
		t.Fatalf("events after accrual = %+v", events)
	}

	a, err = f.svc.Accrue(ctx, AccrueParams{TenantID: f.tenant.ID, CardCode: c.CardCode, Source: SourceApp})
	if !errors.Is(err, ErrCooldown) || a.Points != 1 || a.Delta != 0 {
		t.Fatalf("cooldown accrual = %+v (err %v), want ErrCooldown with balance 1", a, err)
	}
	if n := f.countEvents(c.ID); n != 1 {
		t.Fatalf("events after cooldown = %d, want 1", n)
	}

	f.ageEvents(c.ID)
	if _, err := f.svc.Accrue(ctx, AccrueParams{TenantID: f.tenant.ID, CardCode: c.CardCode, Source: SourceApp}); err != nil {
		t.Fatalf("accrual after cooldown: %v", err)
	}
	if got := f.storedClient(c.ID).Points; got != 2 {
		t.Fatalf("points = %d, want 2", got)
	}

	if _, err := f.svc.Accrue(ctx, AccrueParams{TenantID: f.tenant.ID, CardCode: "C-UNKNOWN0000"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown card error = %v, want ErrNotFound", err)
	}
}

func TestAccrueConcurrent(t *testing.T) {
	f := setup(t)
	c := f.client(101)

	const workers = 20
	errs := make(chan error, workers)
	var start sync.WaitGroup
	start.Add(1)
	for range workers {
		go func() {
			start.Wait()
			_, err := f.svc.Accrue(ctx, AccrueParams{TenantID: f.tenant.ID, CardCode: c.CardCode, Source: SourceApp})
			errs <- err
		}()
	}
	start.Done()

	var ok, cooled int
	for range workers {
		switch err := <-errs; {
		case err == nil:
			ok++
		case errors.Is(err, ErrCooldown):
			cooled++
		default:
			t.Fatalf("unexpected accrual error: %v", err)
		}
	}
	if ok != 1 || cooled != workers-1 {
		t.Fatalf("ok = %d, cooled = %d, want 1 and %d", ok, cooled, workers-1)
	}
	if got := f.storedClient(c.ID).Points; got != 1 {
		t.Fatalf("points = %d, want 1", got)
	}
	if n := f.countEvents(c.ID); n != 1 {
		t.Fatalf("events = %d, want 1", n)
	}
}

func TestIssue(t *testing.T) {
	f := setup(t)
	c := f.client(101)
	coffee := f.reward("Капучино", 30)
	cookie := f.reward("Печенье", 5)

	if _, err := f.svc.Issue(ctx, f.tenant.ID, c.ID, 999999); !errors.Is(err, ErrRewardUnavailable) {
		t.Fatalf("unknown reward error = %v, want ErrRewardUnavailable", err)
	}

	f.setPoints(c.ID, 30)
	red, err := f.svc.Issue(ctx, f.tenant.ID, c.ID, cookie.ID)
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	if red.Status != "issued" || !validCode(red.CodeSecret) || CodeKind(red.CodeSecret) != RedemptionPrefix {
		t.Fatalf("redemption = %+v", red.Redemption)
	}
	if red.Reward.ID != cookie.ID || red.Client.Points != 25 {
		t.Fatalf("redemption reward/client = %+v / %+v", red.Reward, red.Client)
	}
	events, _ := f.svc.History(ctx, f.tenant.ID, c.ID, 10)
	if len(events) != 1 || events[0].Delta != -5 || events[0].Source != SourceSystem {
		t.Fatalf("events = %+v", events)
	}

	issued, err := f.svc.Redemptions(ctx, f.tenant.ID, c.ID)
	if err != nil || len(issued) != 1 {
		t.Fatalf("issued redemptions = %d (err %v), want 1", len(issued), err)
	}

	f.setPoints(c.ID, 3)
	if _, err := f.svc.Issue(ctx, f.tenant.ID, c.ID, coffee.ID); !errors.Is(err, ErrNotEnoughPoints) {
		t.Fatalf("insufficient points error = %v, want ErrNotEnoughPoints", err)
	}
	if got := f.storedClient(c.ID).Points; got != 3 {
		t.Fatalf("points after failed issue = %d, want 3", got)
	}

	old := f.reward("Старое", 1)
	f.exec(`UPDATE rewards SET active = false WHERE id = $1`, old.ID)
	if _, err := f.svc.Issue(ctx, f.tenant.ID, c.ID, old.ID); !errors.Is(err, ErrRewardUnavailable) {
		t.Fatalf("inactive reward error = %v, want ErrRewardUnavailable", err)
	}

	if _, err := f.svc.Issue(ctx, f.tenant.ID+1000, c.ID, cookie.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign tenant error = %v, want ErrNotFound", err)
	}
}

func TestIssueConcurrent(t *testing.T) {
	f := setup(t)
	c := f.client(101)
	coffee := f.reward("Капучино", 30)
	f.setPoints(c.ID, 30)

	errs := make(chan error, 2)
	var start sync.WaitGroup
	start.Add(1)
	for range 2 {
		go func() {
			start.Wait()
			_, err := f.svc.Issue(ctx, f.tenant.ID, c.ID, coffee.ID)
			errs <- err
		}()
	}
	start.Done()

	var ok, broke int
	for range 2 {
		switch err := <-errs; {
		case err == nil:
			ok++
		case errors.Is(err, ErrNotEnoughPoints):
			broke++
		default:
			t.Fatalf("unexpected issue error: %v", err)
		}
	}
	if ok != 1 || broke != 1 {
		t.Fatalf("ok = %d, broke = %d, want 1 and 1", ok, broke)
	}
	if got := f.storedClient(c.ID).Points; got != 0 {
		t.Fatalf("points = %d, want 0", got)
	}
	issued, _ := f.svc.Redemptions(ctx, f.tenant.ID, c.ID)
	if len(issued) != 1 {
		t.Fatalf("issued redemptions = %d, want 1", len(issued))
	}
}

func TestRedeem(t *testing.T) {
	f := setup(t)
	c := f.client(101)
	coffee := f.reward("Кофе", 2)
	f.setPoints(c.ID, 2)
	red, err := f.svc.Issue(ctx, f.tenant.ID, c.ID, coffee.ID)
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}

	if _, err := f.svc.Redeem(ctx, f.tenant.ID, red.CodeSecret, f.admin.ID); err != nil {
		t.Fatalf("Redeem() error = %v", err)
	}
	if _, err := f.svc.Redeem(ctx, f.tenant.ID, red.CodeSecret, f.admin.ID); !errors.Is(err, ErrAlreadyRedeemed) {
		t.Fatalf("second Redeem() error = %v, want ErrAlreadyRedeemed", err)
	}
	if _, err := f.svc.Redeem(ctx, f.tenant.ID, "R-UNKNOWN0000", f.admin.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown code error = %v, want ErrNotFound", err)
	}
	if _, err := f.svc.Redeem(ctx, f.tenant.ID+1000, red.CodeSecret, f.admin.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("foreign tenant error = %v, want ErrNotFound", err)
	}

	// A second reward is still issued and shows up in the client's list.
	f.setPoints(c.ID, 2)
	pending, _ := f.svc.Issue(ctx, f.tenant.ID, c.ID, coffee.ID)
	issued, err := f.svc.Redemptions(ctx, f.tenant.ID, c.ID)
	if err != nil || len(issued) != 1 || issued[0].CodeSecret != pending.CodeSecret {
		t.Fatalf("issued = %+v (err %v), want only the pending one", issued, err)
	}
	if _, err := f.svc.Redeem(ctx, f.tenant.ID, pending.CodeSecret, f.admin.ID); err != nil {
		t.Fatalf("Redeem() pending error = %v", err)
	}
}

func TestInvites(t *testing.T) {
	f := setup(t)

	inv, err := f.svc.CreateInvite(ctx, f.tenant.ID, 300, "user_300")
	if err != nil || len(inv.Code) != 6 || time.Until(inv.ExpiresAt) > inviteTTL {
		t.Fatalf("invite = %+v (err %v)", inv, err)
	}
	m, err := f.svc.ApproveInvite(ctx, f.tenant.ID, inv.Code)
	if err != nil || m.Role != RoleAdmin || m.TgID != 300 {
		t.Fatalf("approved member = %+v (err %v)", m, err)
	}
	if m.Username == nil || *m.Username != "user_300" {
		t.Fatalf("approved member username = %v, want the invite's username", m.Username)
	}
	if _, err := f.svc.ApproveInvite(ctx, f.tenant.ID, inv.Code); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("reused invite error = %v, want ErrInviteInvalid", err)
	}
	if _, err := f.svc.ApproveInvite(ctx, f.tenant.ID, "000000"); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("unknown invite error = %v, want ErrInviteInvalid", err)
	}

	expired, _ := f.svc.CreateInvite(ctx, f.tenant.ID, 301, "user_301")
	f.exec(`UPDATE member_invites SET expires_at = now() - interval '1 minute' WHERE code = $1`, expired.Code)
	if _, err := f.svc.ApproveInvite(ctx, f.tenant.ID, expired.Code); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("expired invite error = %v, want ErrInviteInvalid", err)
	}

	// Re-issuing replaces the expired code and the user becomes staff.
	fresh, _ := f.svc.CreateInvite(ctx, f.tenant.ID, 301, "user_301")
	if fresh.Code == expired.Code {
		t.Fatal("re-issued invite kept the old code")
	}
	if _, err := f.svc.ApproveInvite(ctx, f.tenant.ID, fresh.Code); err != nil {
		t.Fatalf("approve fresh invite: %v", err)
	}

	// The owner keeps the owner role when invited again.
	ownerInvite, _ := f.svc.CreateInvite(ctx, f.tenant.ID, f.owner.TgID, "owner")
	m, err = f.svc.ApproveInvite(ctx, f.tenant.ID, ownerInvite.Code)
	if err != nil || m.Role != RoleOwner || m.ID != f.owner.ID {
		t.Fatalf("re-invited owner = %+v (err %v)", m, err)
	}

	members, err := f.svc.Members(ctx, f.tenant.ID)
	if err != nil || len(members) != 4 {
		t.Fatalf("members = %d (err %v), want 4: owner, admin, 300, 301", len(members), err)
	}

	if err := f.svc.RemoveMember(ctx, f.tenant.ID, f.owner.ID); !errors.Is(err, ErrOwnerImmutable) {
		t.Fatalf("remove owner error = %v, want ErrOwnerImmutable", err)
	}
	if err := f.svc.RemoveMember(ctx, f.tenant.ID, f.admin.ID); err != nil {
		t.Fatalf("remove admin: %v", err)
	}
	if err := f.svc.RemoveMember(ctx, f.tenant.ID, f.admin.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("remove twice error = %v, want ErrNotFound", err)
	}
	if members, _ = f.svc.Members(ctx, f.tenant.ID); len(members) != 3 {
		t.Fatalf("members after removal = %d, want 3", len(members))
	}
}

func TestScan(t *testing.T) {
	f := setup(t)
	c := f.client(101)
	coffee := f.reward("Кофе", 1)
	f.setPoints(c.ID, 1)
	red, _ := f.svc.Issue(ctx, f.tenant.ID, c.ID, coffee.ID)

	res, err := f.svc.Scan(ctx, f.tenant.ID, fmt.Sprintf("https://t.me/loyalty_bot?start=%s", c.CardCode), f.admin.ID, SourceScan)
	if err != nil || res.Kind != CardPrefix || res.Accrual.Points != 1 || res.Accrual.Delta != 1 {
		t.Fatalf("card scan = %+v (err %v)", res, err)
	}
	res, err = f.svc.Scan(ctx, f.tenant.ID, red.CodeSecret, f.admin.ID, SourceManual)
	if err != nil || res.Kind != RedemptionPrefix || res.Redemption.Status != "redeemed" || res.Redemption.Reward.Title != "Кофе" {
		t.Fatalf("redemption scan = %+v (err %v)", res, err)
	}
	if _, err := f.svc.Scan(ctx, f.tenant.ID, "мусор", f.admin.ID, SourceManual); !errors.Is(err, ErrNotFound) {
		t.Fatalf("garbage scan error = %v, want ErrNotFound", err)
	}
}

func TestStats(t *testing.T) {
	f := setup(t)
	c1 := f.client(101)
	c2 := f.client(102)
	coffee := f.reward("Кофе", 1)

	f.svc.Accrue(ctx, AccrueParams{TenantID: f.tenant.ID, CardCode: c1.CardCode, Source: SourceApp})
	f.svc.Accrue(ctx, AccrueParams{TenantID: f.tenant.ID, CardCode: c2.CardCode, Source: SourceApp})
	f.exec(`UPDATE point_events SET created_at = now() - interval '10 days' WHERE client_id = $1`, c2.ID)

	red, err := f.svc.Issue(ctx, f.tenant.ID, c1.ID, coffee.ID)
	if err != nil {
		t.Fatalf("Issue() error = %v", err)
	}
	if _, err := f.svc.Redeem(ctx, f.tenant.ID, red.CodeSecret, f.admin.ID); err != nil {
		t.Fatalf("Redeem() error = %v", err)
	}

	got, err := f.svc.Stats(ctx, f.tenant.ID)
	want := Stats{Clients: 2, Visits7d: 1, Visits30d: 2, Redemptions30d: 1, PointsOutstanding: 1}
	if err != nil || got != want {
		t.Fatalf("Stats() = %+v (err %v), want %+v", got, err, want)
	}
}

func TestMemberLookup(t *testing.T) {
	f := setup(t)
	m, ok, err := f.svc.Member(ctx, f.tenant.ID, f.admin.TgID)
	if err != nil || !ok || m.ID != f.admin.ID || m.Role != RoleAdmin {
		t.Fatalf("Member(admin) = %+v, %v (err %v)", m, ok, err)
	}
	if _, ok, err := f.svc.Member(ctx, f.tenant.ID, 424242); ok || err != nil {
		t.Fatalf("Member(stranger) ok = %v (err %v), want false", ok, err)
	}
}
