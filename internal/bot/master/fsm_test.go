package master

import (
	"reflect"
	"testing"
)

func TestParseToken(t *testing.T) {
	tests := []struct {
		name  string
		text  string
		want  string
		wantB bool
	}{
		{name: "valid", text: "7216548321:AAF-3gxNr8weLowwVvK-example_token", want: "7216548321:AAF-3gxNr8weLowwVvK-example_token", wantB: true},
		{name: "valid with spaces", text: "  7216548321:AAF-3gxNr8weLowwVvK-example_token \n", want: "7216548321:AAF-3gxNr8weLowwVvK-example_token", wantB: true},
		{name: "no colon", text: "7216548321AAF3gxNr8weLowwVvKexampletoken", wantB: false},
		{name: "short secret", text: "7216548321:short", wantB: false},
		{name: "no digits before colon", text: "abcdef:AAF-3gxNr8weLowwVvK-example_token", wantB: false},
		{name: "random text", text: "вот мой токен: 123", wantB: false},
		{name: "empty", text: "", wantB: false},
		{name: "underscore and dash allowed", text: "123456:AAE_-abc123def456ghi789jkl0123", want: "123456:AAE_-abc123def456ghi789jkl0123", wantB: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseToken(tt.text)
			if ok != tt.wantB {
				t.Fatalf("parseToken(%q) ok = %v, want %v", tt.text, ok, tt.wantB)
			}
			if ok && got != tt.want {
				t.Fatalf("parseToken(%q) = %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}

func TestParseRewardLine(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		wantName string
		wantCost int32
		wantB    bool
	}{
		{name: "simple", text: "Капучино 30", wantName: "Капучино", wantCost: 30, wantB: true},
		{name: "multi-word title", text: "Кофе с собой 15", wantName: "Кофе с собой", wantCost: 15, wantB: true},
		{name: "double space", text: "Круассан  50", wantName: "Круассан", wantCost: 50, wantB: true},
		{name: "trailing spaces", text: "  Чай 10  ", wantName: "Чай", wantCost: 10, wantB: true},
		{name: "no cost", text: "Капучино", wantB: false},
		{name: "no title", text: "30", wantB: false},
		{name: "zero cost", text: "Капучино 0", wantB: false},
		{name: "cost too big", text: "Капучино 10000", wantB: false},
		{name: "negative cost", text: "Капучино -5", wantB: false},
		{name: "title too long", text: string(make([]rune, 0)) + longTitle() + " 30", wantB: false},
		{name: "cost not a number", text: "Капучино много", wantB: false},
		{name: "empty", text: "", wantB: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			title, cost, ok := parseRewardLine(tt.text)
			if ok != tt.wantB {
				t.Fatalf("parseRewardLine(%q) ok = %v, want %v", tt.text, ok, tt.wantB)
			}
			if ok && (title != tt.wantName || cost != tt.wantCost) {
				t.Fatalf("parseRewardLine(%q) = (%q, %d), want (%q, %d)", tt.text, title, cost, tt.wantName, tt.wantCost)
			}
		})
	}
}

func TestValidateTitle(t *testing.T) {
	tests := []struct {
		name string
		text string
		want string
		ok   bool
	}{
		{name: "normal", text: "  Кофейня Утро  ", want: "Кофейня Утро", ok: true},
		{name: "empty after trim", text: "   ", want: "", ok: false},
		{name: "exactly 100 runes", text: strings100(), want: strings100(), ok: true},
		{name: "101 runes", text: strings100() + "Я", want: "", ok: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := validateTitle(tt.text)
			if ok != tt.ok {
				t.Fatalf("validateTitle(%q) ok = %v, want %v", tt.text, ok, tt.ok)
			}
			if ok && got != tt.want {
				t.Fatalf("validateTitle(%q) = %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}

func TestStateEncodeDecode(t *testing.T) {
	tests := []struct {
		name  string
		state State
	}{
		{name: "empty", state: State{}},
		{name: "full", state: State{TenantID: 42, Username: "morning_coffee_bot", Collected: 2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := tt.state.encode()
			if err != nil {
				t.Fatalf("encode() error: %v", err)
			}
			got, err := decodeState(b)
			if err != nil {
				t.Fatalf("decodeState() error: %v", err)
			}
			if !reflect.DeepEqual(got, tt.state) {
				t.Fatalf("roundtrip = %+v, want %+v", got, tt.state)
			}
		})
	}
}

func TestDecodeStateEmptyPayload(t *testing.T) {
	got, err := decodeState(nil)
	if err != nil {
		t.Fatalf("decodeState(nil) error: %v", err)
	}
	if got != (State{}) {
		t.Fatalf("decodeState(nil) = %+v, want zero State", got)
	}
}

func TestDecodeStateCorrupted(t *testing.T) {
	if _, err := decodeState([]byte("{not json")); err == nil {
		t.Fatal("decodeState(corrupted) must fail")
	}
}

func TestIsDone(t *testing.T) {
	tests := []struct {
		text string
		want bool
	}{
		{text: "готово", want: true},
		{text: "ГОТОВО", want: true},
		{text: "  Готово  ", want: true},
		{text: "/готово", want: true},
		{text: "готов!", want: false},
		{text: "ещё одну: Капучино 30", want: false},
		{text: "", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.text, func(t *testing.T) {
			if got := isDone(tt.text); got != tt.want {
				t.Fatalf("isDone(%q) = %v, want %v", tt.text, got, tt.want)
			}
		})
	}
}

func longTitle() string {
	b := make([]rune, 101)
	for i := range b {
		b[i] = 'а'
	}
	return string(b)
}

func strings100() string {
	b := make([]rune, 100)
	for i := range b {
		b[i] = 'б'
	}
	return string(b)
}
