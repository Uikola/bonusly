package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// InitDataHeader carries the signed Telegram Mini App context on every
// request from the frontend.
const InitDataHeader = "X-Telegram-Init-Data"

// ErrUnauthorized is returned when initData is missing, forged or stale.
var ErrUnauthorized = errors.New("initdata: unauthorized")

// User is the Telegram account behind a Mini App session.
type User struct {
	ID        int64
	Username  string
	FirstName string
}

type initDataUser struct {
	ID        int64  `json:"id"`
	IsBot     bool   `json:"is_bot"`
	Username  string `json:"username"`
	FirstName string `json:"first_name"`
}

// ValidateInitData verifies Telegram's signature over initData for the bot
// token and returns the signed user. It follows "Validating data received
// via the Mini App": data_check_string is every field except hash, sorted
// by key and joined with newlines; the HMAC key is HMAC_SHA256 over
// "WebAppData" keyed with the bot token.
func ValidateInitData(initData, token string, now time.Time, maxAge time.Duration) (User, error) {
	var (
		pairs    []string
		hash     string
		userRaw  string
		authDate string
	)
	for _, pair := range strings.Split(initData, "&") {
		if pair == "" {
			continue
		}
		k, v, err := cutField(pair)
		if err != nil {
			return User{}, ErrUnauthorized
		}
		switch k {
		case "hash":
			hash = v
		case "user":
			userRaw = v
		case "auth_date":
			authDate = v
		}
		if k != "hash" {
			pairs = append(pairs, k+"="+v)
		}
	}
	if hash == "" || userRaw == "" || authDate == "" {
		return User{}, ErrUnauthorized
	}

	sort.Strings(pairs)
	key := hmac.New(sha256.New, []byte(token))
	key.Write([]byte("WebAppData"))
	mac := hmac.New(sha256.New, key.Sum(nil))
	mac.Write([]byte(strings.Join(pairs, "\n")))
	signed, err := hex.DecodeString(hash)
	if err != nil || !hmac.Equal(signed, mac.Sum(nil)) {
		return User{}, ErrUnauthorized
	}

	var u initDataUser
	if err := json.Unmarshal([]byte(userRaw), &u); err != nil || u.ID == 0 || u.IsBot {
		return User{}, ErrUnauthorized
	}
	issued, err := strconv.ParseInt(authDate, 10, 64)
	if err != nil || issued > now.Add(5*time.Minute).Unix() || now.Sub(time.Unix(issued, 0)) > maxAge {
		return User{}, ErrUnauthorized
	}
	return User{ID: u.ID, Username: u.Username, FirstName: u.FirstName}, nil
}

// cutField splits and URL-decodes one "key=value" pair of initData.
func cutField(pair string) (string, string, error) {
	k, v, ok := strings.Cut(pair, "=")
	if !ok {
		return "", "", errors.New("malformed initData field")
	}
	key, err := url.QueryUnescape(k)
	if err != nil {
		return "", "", err
	}
	value, err := url.QueryUnescape(v)
	if err != nil {
		return "", "", err
	}
	return key, value, nil
}
