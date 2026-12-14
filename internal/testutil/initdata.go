package testutil

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// SignInitData builds a wire-format Telegram Mini App initData signed with
// the bot token, exactly as Telegram would issue it for the user.
func SignInitData(token string, userID int64, username string, at time.Time) string {
	user, _ := json.Marshal(map[string]any{"id": userID, "is_bot": false, "first_name": "Тест", "username": username})
	fields := map[string]string{
		"auth_date": strconv.FormatInt(at.Unix(), 10),
		"query_id":  "AAHdFcIQAAAAAN0XohDhrOrc",
		"user":      string(user),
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
