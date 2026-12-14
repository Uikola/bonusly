package loyalty

import (
	"regexp"
	"testing"
)

var codeBodyRx = regexp.MustCompile(`^[23456789ABCDEFGHJKMNPQRSTUVWXYZ]{10}$`)

func TestNewCode(t *testing.T) {
	seen := make(map[string]bool)
	for range 300 {
		card, err := newCode(CardPrefix)
		if err != nil {
			t.Fatalf("newCode() error: %v", err)
		}
		if !codeBodyRx.MatchString(card[len(CardPrefix):]) {
			t.Fatalf("card code %q has a malformed body", card)
		}
		if CodeKind(card) != CardPrefix {
			t.Fatalf("CodeKind(%q) = %q, want %q", card, CodeKind(card), CardPrefix)
		}
		seen[card] = true
	}
	if len(seen) < 299 {
		t.Fatalf("generated only %d distinct codes out of 300", len(seen))
	}

	red, err := newCode(RedemptionPrefix)
	if err != nil || CodeKind(red) != RedemptionPrefix {
		t.Fatalf("redemption code = %q (err %v)", red, err)
	}
}

func TestInviteCode(t *testing.T) {
	code, err := newInviteCode()
	if err != nil {
		t.Fatalf("newInviteCode() error: %v", err)
	}
	if !regexp.MustCompile(`^\d{6}$`).MatchString(code) {
		t.Fatalf("invite code = %q, want six digits", code)
	}
}

func TestNormalizeCode(t *testing.T) {
	cases := map[string]string{
		"c-ab2cd3ef4":                        "C-AB2CD3EF4",
		"  R-AB2CD3EF4 \n":                   "R-AB2CD3EF4",
		"https://t.me/bot?start=c-ab2cd3ef4": "C-AB2CD3EF4",
		"t.me/bot?start=r-ab2cd3ef4&x=1":     "R-AB2CD3EF4",
		"t.me/bot/c-ab2cd3ef4":               "C-AB2CD3EF4",
		"":                                   "",
		"просто текст":                       "ПРОСТО ТЕКСТ",
	}
	for in, want := range cases {
		if got := NormalizeCode(in); got != want {
			t.Errorf("NormalizeCode(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCodeKindAndValidCode(t *testing.T) {
	if CodeKind("X-123") != "" {
		t.Error("unknown prefix must yield an empty kind")
	}
	for code, valid := range map[string]bool{
		"C-AB2CD3EF45":  true,
		"R-23456789AB":  true,
		"C-AB2CD3EF4":   false,
		"C-AB2CD3EF45X": false,
		"C-AB2CD3EF01":  false,
		"C-ab2cd3ef45":  false,
		"":              false,
	} {
		if got := validCode(code); got != valid {
			t.Errorf("validCode(%q) = %v, want %v", code, got, valid)
		}
	}
}
