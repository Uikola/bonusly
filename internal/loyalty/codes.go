package loyalty

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"strings"
	"time"
)

// Code prefixes, as printed in QR codes and typed by staff.
const (
	CardPrefix       = "C-"
	RedemptionPrefix = "R-"

	codeLen   = 10
	inviteMax = 1_000_000
	inviteTTL = 10 * time.Minute
)

// codeAlphabet is Crockford base32 without I, L, O, U, 0 and 1: every
// symbol survives being read aloud or typed by hand.
const codeAlphabet = "23456789ABCDEFGHJKMNPQRSTUVWXYZ"

var alphabetLen = big.NewInt(int64(len(codeAlphabet)))
var inviteBound = big.NewInt(inviteMax)

// newCode returns prefix + codeLen random symbols of codeAlphabet.
func newCode(prefix string) (string, error) {
	out := make([]byte, 0, len(prefix)+codeLen)
	out = append(out, prefix...)
	for range codeLen {
		n, err := rand.Int(rand.Reader, alphabetLen)
		if err != nil {
			return "", fmt.Errorf("generate code: %w", err)
		}
		out = append(out, codeAlphabet[n.Int64()])
	}
	return string(out), nil
}

// newInviteCode returns a six-digit staff invite code.
func newInviteCode() (string, error) {
	n, err := rand.Int(rand.Reader, inviteBound)
	if err != nil {
		return "", fmt.Errorf("generate invite code: %w", err)
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// NormalizeCode prepares a code that was typed by hand, pasted, or decoded
// from a QR code. It accepts a bare code ("c-ab2…"), a deep link
// ("https://t.me/bot?start=c-ab2…") or a bot path ("t.me/bot/c-ab2…"),
// drops the noise around it and uppercases the result.
func NormalizeCode(s string) string {
	s = strings.TrimSpace(s)
	lower := strings.ToLower(s)

	if i := strings.Index(lower, "start="); i >= 0 {
		s = s[i+len("start="):]
	} else if strings.Contains(lower, "t.me/") {
		if i := strings.LastIndex(s, "/"); i >= 0 {
			s = s[i+1:]
		}
	}
	if i := strings.IndexAny(s, "?&#"); i >= 0 {
		s = s[:i]
	}
	return strings.ToUpper(strings.TrimSpace(s))
}

// CodeKind classifies a normalized code by prefix: CardPrefix,
// RedemptionPrefix, or "" when it is neither.
func CodeKind(code string) string {
	switch {
	case strings.HasPrefix(code, CardPrefix):
		return CardPrefix
	case strings.HasPrefix(code, RedemptionPrefix):
		return RedemptionPrefix
	}
	return ""
}

// validCode reports whether code has a known prefix and a well-formed body.
func validCode(code string) bool {
	kind := CodeKind(code)
	if kind == "" || len(code) != len(kind)+codeLen {
		return false
	}
	body := code[len(kind):]
	return strings.IndexFunc(body, func(r rune) bool {
		return !strings.ContainsRune(codeAlphabet, r)
	}) == -1
}
