package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testToken = "222222222:CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC"

// signInitData builds a wire-format initData exactly as Telegram does:
// URL-encoded fields on the wire, HMAC over the decoded values. Extra
// fields come as key, value pairs.
func signInitData(token, user string, authDate time.Time, extra ...string) string {
	fields := map[string]string{
		"auth_date": strconv.FormatInt(authDate.Unix(), 10),
		"query_id":  "AAHdFcIQAAAAAN0XohDhrOrc",
		"user":      user,
	}
	for i := 0; i+1 < len(extra); i += 2 {
		fields[extra[i]] = extra[i+1]
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var check, wire []string
	for _, k := range keys {
		check = append(check, k+"="+fields[k])
		wire = append(wire, k+"="+url.QueryEscape(fields[k]))
	}

	key := hmac.New(sha256.New, []byte(token))
	key.Write([]byte("WebAppData"))
	mac := hmac.New(sha256.New, key.Sum(nil))
	mac.Write([]byte(strings.Join(check, "\n")))
	return strings.Join(wire, "&") + "&hash=" + hex.EncodeToString(mac.Sum(nil))
}

const testUserJSON = `{"id":501,"is_bot":false,"first_name":"Мария","username":"maria"}`

func TestValidateInitData(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	age := 24 * time.Hour

	t.Run("accepts a genuine session", func(t *testing.T) {
		u, err := ValidateInitData(signInitData(testToken, testUserJSON, now.Add(-time.Hour)), testToken, now, age)
		if err != nil || u.ID != 501 || u.Username != "maria" || u.FirstName != "Мария" {
			t.Fatalf("user = %+v (err %v)", u, err)
		}
	})
	t.Run("accepts extra fields such as start_param", func(t *testing.T) {
		raw := signInitData(testToken, testUserJSON, now, "start_param", "c-AB2CD3EF45")
		if _, err := ValidateInitData(raw, testToken, now, age); err != nil {
			t.Fatalf("ValidateInitData() with start_param error = %v", err)
		}
	})

	bad := map[string]struct {
		raw, token string
		at         time.Time
	}{
		"empty":         {"", testToken, now},
		"no hash":       {strings.Replace(signInitData(testToken, testUserJSON, now), "&hash=", "&old=", 1), testToken, now},
		"tampered hash": {signInitData(testToken, testUserJSON, now)[:len(signInitData(testToken, testUserJSON, now))-1] + "0", testToken, now},
		"tampered user": {"user=" + url.QueryEscape(`{"id":999,"is_bot":false}`) + "&" + signInitData(testToken, testUserJSON, now), testToken, now},
		"other bot":     {signInitData("999999999:OTHEROTHEROTHEROTHEROTHEROTHEROTHER", testUserJSON, now), testToken, now},
		"stale":         {signInitData(testToken, testUserJSON, now.Add(-25*time.Hour)), testToken, now},
		"future":        {signInitData(testToken, testUserJSON, now.Add(time.Hour)), testToken, now},
		"malformed":     {"not-a-field", testToken, now},
		"bot user":      {signInitData(testToken, `{"id":501,"is_bot":true}`, now), testToken, now},
		"no user":       {signInitData(testToken, "", now), testToken, now},
	}
	for name, tc := range bad {
		t.Run("rejects "+name, func(t *testing.T) {
			if _, err := ValidateInitData(tc.raw, tc.token, tc.at, age); err != ErrUnauthorized {
				t.Fatalf("ValidateInitData() error = %v, want ErrUnauthorized", err)
			}
		})
	}
}
