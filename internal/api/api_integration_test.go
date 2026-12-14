//go:build integration

package api

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Uikola/bonusly/internal/bot"
	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/loyalty"
	"github.com/Uikola/bonusly/internal/testutil"
	"github.com/Uikola/bonusly/internal/tgx"
)

var ctx = context.Background()

const (
	ownerJSON = `{"id":1,"is_bot":false,"first_name":"Влад","username":"owner"}`
	adminJSON = `{"id":2,"is_bot":false,"first_name":"Аня","username":"barista"}`
	stranger  = `{"id":999,"is_bot":false,"first_name":"X","username":"stranger"}`
)

type harness struct {
	t        *testing.T
	h        http.Handler
	q        *gen.Queries
	loy      *loyalty.Service
	slug     string
	token    string
	tenantID int64
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	pool := testutil.DB(t)
	q := gen.New(pool)

	token := "222222222:CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC"
	cipher, err := tgx.NewCipher(hex.EncodeToString(bytes.Repeat([]byte{5}, 32)))
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	enc, _ := cipher.Encrypt([]byte(token))
	slug := bot.WebhookPath(token)
	tenant, err := q.CreateTenant(ctx, gen.CreateTenantParams{
		BotID:          222222222,
		Username:       "coffeego_bot",
		Title:          "Кофейня Утро",
		TokenEncrypted: enc,
		WebhookPath:    slug,
		Status:         "trial",
		TrialEndsAt:    pgtype.Timestamptz{Time: time.Now().Add(14 * 24 * time.Hour), Valid: true},
	})
	if err != nil {
		t.Fatalf("create tenant: %v", err)
	}
	ownerName, adminName := "owner", "barista"
	for _, m := range []struct {
		tg   int64
		role string
		name *string
	}{{1, loyalty.RoleOwner, &ownerName}, {2, loyalty.RoleAdmin, &adminName}} {
		if err := q.CreateMember(ctx, gen.CreateMemberParams{TenantID: tenant.ID, TgID: m.tg, Role: m.role, Username: m.name}); err != nil {
			t.Fatalf("create member: %v", err)
		}
	}

	loy := loyalty.NewService(pool)
	r := chi.NewRouter()
	Mount(r, Opts{
		Store:          q,
		Loyalty:        loy,
		Cipher:         cipher,
		DataDir:        t.TempDir(),
		MasterUsername: "bonuslyrobot",
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return &harness{t: t, h: r, q: q, loy: loy, slug: slug, token: token, tenantID: tenant.ID}
}

// call performs a request as the given Telegram user.
func (h *harness) call(method, path, user, body string, hdr map[string]string) (int, string, http.Header) {
	h.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	if user != "" {
		req.Header.Set(InitDataHeader, signInitData(h.token, user, time.Now()))
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	if body != "" && hdr["Content-Type"] == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String(), rec.Header()
}

func expect(t *testing.T, got int, body string, wantStatus int, wantCode string) map[string]any {
	t.Helper()
	if got != wantStatus {
		t.Fatalf("status = %d, want %d; body = %s", got, wantStatus, body)
	}
	if wantStatus == http.StatusNoContent {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		if wantCode == "" {
			t.Fatalf("body is not JSON: %v (%s)", err, body)
		}
		return nil
	}
	if wantCode != "" && out["error"] != wantCode {
		t.Fatalf("error = %v, want %q; body = %s", out["error"], wantCode, body)
	}
	return out
}

func TestAuth(t *testing.T) {
	h := newHarness(t)
	me := "/api/" + h.slug + "/me"

	code, body, _ := h.call(http.MethodGet, me, "", "", nil)
	expect(t, code, body, http.StatusUnauthorized, "unauthorized")

	req := httptest.NewRequest(http.MethodGet, me, nil)
	req.Header.Set(InitDataHeader, signInitData(h.token, ownerJSON, time.Now())+"0")
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, req)
	expect(t, rec.Code, rec.Body.String(), http.StatusUnauthorized, "unauthorized")

	code, body, _ = h.call(http.MethodGet, "/api/"+strings.Repeat("0", 32)+"/me", ownerJSON, "", nil)
	expect(t, code, body, http.StatusNotFound, "tenant_not_found")

	code, body, _ = h.call(http.MethodGet, me, stranger, "", nil)
	expect(t, code, body, http.StatusForbidden, "not_a_member")

	code, body, _ = h.call(http.MethodGet, me, ownerJSON, "", nil)
	out := expect(t, code, body, http.StatusOK, "")
	if out["role"] != "owner" || out["tenant"].(map[string]any)["title"] != "Кофейня Утро" {
		t.Fatalf("me = %v", out)
	}

	code, body, _ = h.call(http.MethodGet, me, adminJSON, "", nil)
	if out = expect(t, code, body, http.StatusOK, ""); out["role"] != "admin" {
		t.Fatalf("admin me = %v", out)
	}

	code, body, _ = h.call(http.MethodPost, "/api/"+h.slug+"/rewards", adminJSON, `{"title":"X","cost_points":1}`, nil)
	expect(t, code, body, http.StatusForbidden, "forbidden")
}

func TestSuspendedTenant(t *testing.T) {
	h := newHarness(t)
	if err := h.q.SetTenantStatus(ctx, gen.SetTenantStatusParams{ID: h.tenantID, Status: "suspended", SuspendedAt: pgtype.Timestamptz{Time: time.Now(), Valid: true}}); err != nil {
		t.Fatalf("suspend: %v", err)
	}

	code, body, _ := h.call(http.MethodGet, "/api/"+h.slug+"/subscription", ownerJSON, "", nil)
	out := expect(t, code, body, http.StatusOK, "")
	if out["status"] != "suspended" || out["price_rub"] != float64(990) || !strings.Contains(out["pay_url"].(string), "bonuslyrobot") {
		t.Fatalf("subscription = %v", out)
	}

	code, body, _ = h.call(http.MethodPost, "/api/"+h.slug+"/scan", ownerJSON, `{"code":"C-AB2CD3EF45"}`, nil)
	expect(t, code, body, http.StatusForbidden, "tenant_suspended")
}

func TestScanEndpoint(t *testing.T) {
	h := newHarness(t)
	client, err := h.loy.RegisterClient(ctx, h.tenantID, 501, "maria")
	if err != nil {
		t.Fatalf("register client: %v", err)
	}
	coffee, _ := h.loy.CreateReward(ctx, h.tenantID, "Кофе", 1)
	h.setPoints(client.ID, 1)
	red, err := h.loy.Issue(ctx, h.tenantID, client.ID, coffee.ID)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	scan := "/api/" + h.slug + "/scan"

	code, body, _ := h.call(http.MethodPost, scan, adminJSON, `{"code":"`+client.CardCode+`"}`, nil)
	out := expect(t, code, body, http.StatusOK, "")
	if out["kind"] != "accrual" || out["points"] != float64(1) || out["delta"] != float64(1) {
		t.Fatalf("accrual scan = %v", out)
	}

	code, body, _ = h.call(http.MethodPost, scan, adminJSON, `{"code":"`+client.CardCode+`"}`, nil)
	expect(t, code, body, http.StatusConflict, "cooldown")

	code, body, _ = h.call(http.MethodPost, scan, ownerJSON, `{"code":"https://t.me/coffeego_bot?start=`+strings.ToLower(red.CodeSecret)+`"}`, nil)
	out = expect(t, code, body, http.StatusOK, "")
	if out["kind"] != "redemption" || out["reward"] != "Кофе" || out["client"].(map[string]any)["username"] != "maria" {
		t.Fatalf("redemption scan = %v", out)
	}

	code, body, _ = h.call(http.MethodPost, scan, ownerJSON, `{"code":"`+red.CodeSecret+`"}`, nil)
	expect(t, code, body, http.StatusConflict, "already_redeemed")

	code, body, _ = h.call(http.MethodPost, scan, ownerJSON, `{"code":"C-UNKNOWN00000"}`, nil)
	expect(t, code, body, http.StatusNotFound, "not_found")

	code, body, _ = h.call(http.MethodPost, scan, ownerJSON, `{"code":"  "}`, nil)
	expect(t, code, body, http.StatusBadRequest, "validation")

	code, body, _ = h.call(http.MethodPost, scan, ownerJSON, `{"codex":"C-AB2CD3EF45"}`, nil)
	expect(t, code, body, http.StatusBadRequest, "validation")
}

func TestRewardsEndpoint(t *testing.T) {
	h := newHarness(t)
	base := "/api/" + h.slug + "/rewards"

	code, body, _ := h.call(http.MethodPost, base, ownerJSON, `{"title":"","cost_points":0}`, nil)
	expect(t, code, body, http.StatusBadRequest, "validation")

	code, body, _ = h.call(http.MethodPost, base, ownerJSON, `{"title":"Капучино","cost_points":30}`, nil)
	created := expect(t, code, body, http.StatusCreated, "")
	id := int(created["id"].(float64))
	if created["photo_url"] != nil || created["active"] != true {
		t.Fatalf("created = %v", created)
	}

	code, body, _ = h.call(http.MethodPatch, base+"/0", ownerJSON, `{"cost_points":5}`, nil)
	expect(t, code, body, http.StatusBadRequest, "validation")

	code, body, _ = h.call(http.MethodPatch, base+"/"+itoa(id), ownerJSON, `{"cost_points":5,"active":false}`, nil)
	updated := expect(t, code, body, http.StatusOK, "")
	if updated["cost_points"] != float64(5) || updated["active"] != false {
		t.Fatalf("updated = %v", updated)
	}

	// Upload a real PNG.
	var buf bytes.Buffer
	form := multipart.NewWriter(&buf)
	part, _ := form.CreateFormFile("photo", "c.png")
	png.Encode(part, testImage())
	form.Close()
	code, body, _ = h.upload(base+"/"+itoa(id)+"/photo", form, &buf)
	withPhoto := expect(t, code, body, http.StatusOK, "")
	photoURL, _ := withPhoto["photo_url"].(string)
	if !strings.HasPrefix(photoURL, "/media/"+h.slug+"/rewards/") {
		t.Fatalf("photo_url = %q (body %s)", photoURL, body)
	}

	// Anything that is not a JPEG or PNG image is refused.
	junk := &bytes.Buffer{}
	junkForm := multipart.NewWriter(junk)
	junkPart, _ := junkForm.CreateFormFile("photo", "x.jpg")
	junkPart.Write([]byte("this is not an image"))
	junkForm.Close()
	code, body, _ = h.upload(base+"/"+itoa(id)+"/photo", junkForm, junk)
	expect(t, code, body, http.StatusUnsupportedMediaType, "unsupported_media")

	// A body without the photo field is a validation error.
	empty := &bytes.Buffer{}
	emptyForm := multipart.NewWriter(empty)
	emptyForm.WriteField("note", "no photo here")
	emptyForm.Close()
	code, body, _ = h.upload(base+"/"+itoa(id)+"/photo", emptyForm, empty)
	expect(t, code, body, http.StatusBadRequest, "validation")

	got, photo, headers := h.call(http.MethodGet, photoURL, "", "", nil)
	if got != http.StatusOK || !strings.HasPrefix(headers.Get("Content-Type"), "image/png") || !strings.Contains(headers.Get("Cache-Control"), "immutable") {
		t.Fatalf("GET photo = %d %q %q", got, headers.Get("Content-Type"), headers.Get("Cache-Control"))
	}
	if _, err := png.Decode(strings.NewReader(photo)); err != nil {
		t.Fatalf("stored photo is not a PNG: %v", err)
	}

	code, body, _ = h.call(http.MethodDelete, base+"/"+itoa(id)+"/photo", ownerJSON, "", nil)
	cleared := expect(t, code, body, http.StatusOK, "")
	if cleared["photo_url"] != nil {
		t.Fatalf("photo_url after delete = %v", cleared["photo_url"])
	}
	code, _, _ = h.call(http.MethodGet, photoURL, "", "", nil)
	if code != http.StatusNotFound {
		t.Fatalf("GET removed photo = %d, want 404", code)
	}

	code, body, _ = h.call(http.MethodDelete, base+"/"+itoa(id), ownerJSON, "", nil)
	expect(t, code, body, http.StatusNoContent, "")

	code, body, _ = h.call(http.MethodGet, base, adminJSON, "", nil)
	var list []map[string]any
	json.Unmarshal([]byte(body), &list)
	if code != http.StatusOK || len(list) != 1 || list[0]["active"] != false {
		t.Fatalf("list = %s", body)
	}

	code, body, _ = h.call(http.MethodDelete, base+"/999", ownerJSON, "", nil)
	expect(t, code, body, http.StatusNotFound, "not_found")
}

// upload sends a prepared multipart body.
func (h *harness) upload(path string, form *multipart.Writer, body io.Reader) (int, string, http.Header) {
	h.t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, body)
	req.Header.Set(InitDataHeader, signInitData(h.token, ownerJSON, time.Now()))
	req.Header.Set("Content-Type", form.FormDataContentType())
	rec := httptest.NewRecorder()
	h.h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String(), rec.Header()
}

func TestMembersEndpoint(t *testing.T) {
	h := newHarness(t)
	base := "/api/" + h.slug + "/members"

	inv, err := h.loy.CreateInvite(ctx, h.tenantID, 777, "newbie")
	if err != nil {
		t.Fatalf("create invite: %v", err)
	}
	code, body, _ := h.call(http.MethodPost, base, ownerJSON, `{"code":"`+inv.Code+`"}`, nil)
	added := expect(t, code, body, http.StatusCreated, "")
	if added["role"] != "admin" || added["username"] != "newbie" {
		t.Fatalf("added = %v", added)
	}
	adminID := int64(added["id"].(float64))

	code, body, _ = h.call(http.MethodPost, base, ownerJSON, `{"code":"`+inv.Code+`"}`, nil)
	expect(t, code, body, http.StatusBadRequest, "invite_invalid")

	code, body, _ = h.call(http.MethodGet, base, ownerJSON, "", nil)
	var members []map[string]any
	json.Unmarshal([]byte(body), &members)
	if code != http.StatusOK || len(members) != 3 {
		t.Fatalf("members = %s", body)
	}
	ownerID := int64(members[0]["id"].(float64))

	code, body, _ = h.call(http.MethodDelete, base+"/"+itoa(int(ownerID)), ownerJSON, "", nil)
	expect(t, code, body, http.StatusConflict, "owner_immutable")

	code, body, _ = h.call(http.MethodDelete, base+"/"+itoa(int(adminID)), ownerJSON, "", nil)
	expect(t, code, body, http.StatusNoContent, "")

	code, body, _ = h.call(http.MethodGet, "/api/"+h.slug+"/stats", adminJSON, "", nil)
	out := expect(t, code, body, http.StatusOK, "")
	if out["clients"] != float64(0) {
		t.Fatalf("stats = %v", out)
	}
}

func (h *harness) setPoints(clientID int64, points int32) {
	h.t.Helper()
	if _, err := h.q.AddClientPoints(ctx, gen.AddClientPointsParams{TenantID: h.tenantID, ID: clientID, Points: points}); err != nil {
		h.t.Fatalf("set points: %v", err)
	}
}

func itoa(v int) string { return strconv.Itoa(v) }

// testImage renders a tiny valid PNG.
func testImage() image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.Set(1, 1, color.RGBA{255, 0, 0, 255})
	return img
}
