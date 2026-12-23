package master

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Step names the onboarding stage a chat is currently in.
type Step string

const (
	StepConsent      Step = "consent"
	StepAwaitToken   Step = "awaiting_token"
	StepAwaitTitle   Step = "awaiting_title"
	StepAwaitRewards Step = "awaiting_rewards"

	// Venue management states: the same state row doubles as a scratchpad
	// for multi-message edits started from the menus.
	StepRewardTitle Step = "reward_title"
	StepRewardCost  Step = "reward_cost"
	StepStaffCode   Step = "staff_code"
)

// onboardingActive reports whether the chat is in the middle of the
// first-run onboarding, which the menu buttons must not interrupt.
func (s Step) onboardingActive() bool {
	switch s {
	case StepConsent, StepAwaitToken, StepAwaitTitle, StepAwaitRewards:
		return true
	}
	return false
}

// maxRewards limits how many rewards are collected during onboarding.
const maxRewards = 3

// State is the persisted progress for one chat.
// Step is stored in its own column and not serialized into the payload.
type State struct {
	Step      Step   `json:"-"`
	TenantID  int64  `json:"tenant_id,omitempty"`
	Username  string `json:"username,omitempty"`
	Collected int    `json:"collected,omitempty"`
	// RewardID is the reward being edited (0: a new one in the making).
	RewardID int64  `json:"reward_id,omitempty"`
	RewardT  string `json:"reward_title,omitempty"`
}

func (s State) encode() ([]byte, error) {
	b, err := json.Marshal(s)
	if err != nil {
		return nil, fmt.Errorf("encode onboarding payload: %w", err)
	}
	return b, nil
}

func decodeState(payload []byte) (State, error) {
	var s State
	if len(payload) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(payload, &s); err != nil {
		return State{}, fmt.Errorf("decode onboarding payload: %w", err)
	}
	return s, nil
}

var tokenRx = regexp.MustCompile(`^\d{6,}:[A-Za-z0-9_-]{30,}$`)

// parseToken validates a BotFather token: digits, colon, secret part.
func parseToken(text string) (string, bool) {
	t := strings.TrimSpace(text)
	if tokenRx.MatchString(t) {
		return t, true
	}
	return "", false
}

var rewardRx = regexp.MustCompile(`^(.+?)\s+(\d{1,4})$`)

// parseRewardLine parses "Название цена", e.g. "Кофе с собой 15".
// The cost is the last whitespace-separated number; everything before it
// is the title.
func parseRewardLine(text string) (string, int32, bool) {
	m := rewardRx.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return "", 0, false
	}
	title := strings.TrimSpace(m[1])
	if title == "" || len([]rune(title)) > 100 {
		return "", 0, false
	}
	cost, ok := atoi32(m[2])
	if !ok || cost < 1 {
		return "", 0, false
	}
	return title, cost, true
}

// validateTitle normalizes a business name: 1..100 characters.
func validateTitle(text string) (string, bool) {
	t := strings.TrimSpace(text)
	n := len([]rune(t))
	if n < 1 || n > 100 {
		return "", false
	}
	return t, true
}

func atoi32(s string) (int32, bool) {
	var n int32
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int32(r-'0')
		if n > 9999 {
			return 0, false
		}
	}
	return n, len(s) > 0
}

// isDone marks the command that finishes reward collection.
func isDone(text string) bool {
	t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "/"))
	return strings.EqualFold(t, "готово")
}
