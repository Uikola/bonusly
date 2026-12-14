//go:build integration

package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Uikola/bonusly/internal/tgx"
)

// tgButton is one inline keyboard button as sent by the bots.
type tgButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data"`
	URL          string `json:"url"`
	WebApp       *struct {
		URL string `json:"url"`
	} `json:"web_app"`
}

// tgMessage is one outgoing message the bots sent through the fake API.
type tgMessage struct {
	Method    string // sendMessage, sendPhoto or editMessageText
	Token     string
	ChatID    int64
	MessageID int64
	Text      string
	Buttons   []tgButton
	Photo     int // bytes of the uploaded photo
}

// fakeTelegram is an in-process Telegram Bot API: it answers the methods
// the bots use and records every message, so a test can press the buttons
// of a message it received.
type fakeTelegram struct {
	mu       sync.Mutex
	bots     map[string]tgx.User
	messages []tgMessage
	webhooks map[string]tgx.SetWebhookParams
	calls    map[string]int
	nextID   int64
}

func newFakeTelegram(bots map[string]tgx.User) *fakeTelegram {
	return &fakeTelegram{bots: bots, webhooks: map[string]tgx.SetWebhookParams{}, calls: map[string]int{}}
}

func (f *fakeTelegram) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token, method, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/bot"), "/")
	f.mu.Lock()
	f.calls[method+"@"+token]++
	f.mu.Unlock()

	switch method {
	case "getMe":
		me, known := f.bots[token]
		if !known {
			fail(w, http.StatusUnauthorized, "Unauthorized")
			return
		}
		ok(w, me)
	case "setWebhook":
		var p tgx.SetWebhookParams
		if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		f.mu.Lock()
		f.webhooks[token] = p
		f.mu.Unlock()
		ok(w, true)
	case "deleteWebhook":
		f.mu.Lock()
		delete(f.webhooks, token)
		f.mu.Unlock()
		ok(w, true)
	case "getWebhookInfo":
		f.mu.Lock()
		p := f.webhooks[token]
		f.mu.Unlock()
		ok(w, tgx.WebhookInfo{URL: p.URL})
	case "setMyCommands", "answerCallbackQuery":
		ok(w, true)
	case "sendMessage", "editMessageText":
		var body struct {
			// Telebot sends chat_id as a JSON string; Telegram accepts both.
			ChatID    json.RawMessage `json:"chat_id"`
			MessageID json.RawMessage `json:"message_id"`
			Text      string          `json:"text"`
			// Telebot double-encodes the keyboard: a JSON string inside JSON.
			ReplyMarkup string `json:"reply_markup"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		msg := f.record(token, method, parseID(body.ChatID), parseID(body.MessageID), body.Text, buttonsOf([]byte(body.ReplyMarkup)), 0)
		ok(w, messageJSON(msg))
	case "sendPhoto":
		// Telebot uploads in-memory files with an empty filename, which Go's
		// multipart reader files under Value rather than File.
		if err := r.ParseMultipartForm(8 << 20); err != nil {
			fail(w, http.StatusBadRequest, "multipart: "+err.Error())
			return
		}
		var photo []byte
		if fhs := r.MultipartForm.File["photo"]; len(fhs) > 0 {
			file, err := fhs[0].Open()
			if err != nil {
				fail(w, http.StatusBadRequest, "photo: "+err.Error())
				return
			}
			photo, _ = io.ReadAll(file)
			file.Close()
		} else {
			photo = []byte(r.FormValue("photo"))
		}
		chatID, _ := strconv.ParseInt(r.FormValue("chat_id"), 10, 64)
		msg := f.record(token, method, chatID, 0, r.FormValue("caption"), buttonsOf([]byte(r.FormValue("reply_markup"))), len(photo))
		result := messageJSON(msg)
		result["photo"] = []map[string]any{{"file_id": "photo-" + strconv.FormatInt(msg.MessageID, 10), "file_unique_id": "u", "width": 512, "height": 512}}
		ok(w, result)
	default:
		fail(w, http.StatusNotImplemented, "unsupported method "+method)
	}
}

// record stores an outgoing message and assigns it an id when it is new.
func (f *fakeTelegram) record(token, method string, chatID, messageID int64, text string, buttons []tgButton, photo int) tgMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	if messageID == 0 {
		f.nextID++
		messageID = f.nextID
	}
	msg := tgMessage{Method: method, Token: token, ChatID: chatID, MessageID: messageID, Text: text, Buttons: buttons, Photo: photo}
	f.messages = append(f.messages, msg)
	return msg
}

// parseID reads an integer that may arrive as a JSON string or number.
func parseID(raw json.RawMessage) int64 {
	text := strings.Trim(string(raw), `"`)
	id, _ := strconv.ParseInt(text, 10, 64)
	return id
}

func buttonsOf(markup json.RawMessage) []tgButton {
	if len(markup) == 0 {
		return nil
	}
	var kb struct {
		InlineKeyboard [][]tgButton `json:"inline_keyboard"`
	}
	if json.Unmarshal(markup, &kb) != nil {
		return nil
	}
	var out []tgButton
	for _, row := range kb.InlineKeyboard {
		out = append(out, row...)
	}
	return out
}

func messageJSON(m tgMessage) map[string]any {
	return map[string]any{
		"message_id": m.MessageID,
		"date":       time.Now().Unix(),
		"chat":       map[string]any{"id": m.ChatID, "type": "private"},
		"text":       m.Text,
	}
}

func ok(w http.ResponseWriter, result any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
}

func fail(w http.ResponseWriter, status int, description string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": status, "description": description})
}

// to returns every message sent to the chat, oldest first.
func (f *fakeTelegram) to(chatID int64) []tgMessage {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []tgMessage
	for _, m := range f.messages {
		if m.ChatID == chatID {
			out = append(out, m)
		}
	}
	return out
}

// count returns how many messages the chat received in total.
func (f *fakeTelegram) count(chatID int64) int {
	return len(f.to(chatID))
}

// callCount returns how many times a bot called an API method.
func (f *fakeTelegram) callCount(token, method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[method+"@"+token]
}

func (f *fakeTelegram) webhook(token string) (tgx.SetWebhookParams, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.webhooks[token]
	return p, ok
}
