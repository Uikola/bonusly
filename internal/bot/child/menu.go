package child

import (
	"fmt"
	"strconv"
	"sync"

	tele "gopkg.in/telebot.v3"

	"github.com/Uikola/bonusly/internal/db/gen"
)

// Callback buttons. Unique names the callback; Data appends ";"-separated
// arguments delivered back in c.Data().
var (
	// btnHome returns to the main menu of the sender's role.
	btnHome = tele.Btn{Unique: "home", Text: "⬅️ Меню"}

	// client menu
	btnCard    = tele.Btn{Unique: "c_card", Text: "🎫 Моя карта"}
	btnCatalog = tele.Btn{Unique: "c_cat", Text: "🎁 Каталог"}
	btnBalance = tele.Btn{Unique: "c_bal", Text: "⭐️ Баланс"}
	btnHelp    = tele.Btn{Unique: "c_help", Text: "ℹ️ Как это работает"}
	btnCatPage = tele.Btn{Unique: "c_cat_p"}                        // args: page
	btnBuy     = tele.Btn{Unique: "c_buy"}                          // args: reward id, page
	btnBuyOK   = tele.Btn{Unique: "c_buy_ok", Text: "✅ Купить"}     // args: reward id
	btnBuyNo   = tele.Btn{Unique: "c_buy_no", Text: "✖️ Не сейчас"} // args: reward id, page

	// staff menu
	btnStaffAdd    = tele.Btn{Unique: "s_add", Text: "➕ Начислить балл"}
	btnStaffRedeem = tele.Btn{Unique: "s_redeem", Text: "🎁 Выдать награду"}
	btnStaffClient = tele.Btn{Unique: "s_client", Text: "⭐️ Режим клиента"}
	btnStaffMode   = tele.Btn{Unique: "s_staff", Text: "🛠 Режим сотрудника"}
	btnStaffHelp   = tele.Btn{Unique: "s_help", Text: "ℹ️ Помощь"}

	// shared
	btnCancel = tele.Btn{Unique: "cancel", Text: "❌ Отмена"}
)

// Pending actions: the staff member opened "accrue" or "redeem" and must
// type the code in the next message.
const (
	pendingAdd    = "add"
	pendingRedeem = "redeem"
)

// pending remembers which code the user promised to type next.
// The map is process-local: a restart drops unfinished prompts, which is
// acceptable — the menu reopens them in one tap.
type pending struct {
	mu sync.Mutex
	m  map[int64]string
}

func newPending() *pending {
	return &pending{m: map[int64]string{}}
}

func (p *pending) set(userID int64, action string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.m[userID] = action
}

func (p *pending) get(userID int64) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.m[userID]
}

func (p *pending) clear(userID int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.m, userID)
}

// pageSize is how many catalog rows fit on one catalog screen.
const pageSize = 8

// historyLimit is how many point events the balance screen shows.
const historyLimit = 5

func clientMenuKB(staffEscape bool) *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	rows := []tele.Row{
		kb.Row(btnCard, btnCatalog),
		kb.Row(btnBalance, btnHelp),
	}
	if staffEscape {
		rows = append(rows, kb.Row(btnStaffMode))
	}
	kb.Inline(rows...)
	return kb
}

func staffMenuKB() *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	kb.Inline(
		kb.Row(btnStaffAdd, btnStaffRedeem),
		kb.Row(btnStaffClient, btnStaffHelp),
	)
	return kb
}

// catalogKB renders one page of the client catalog: a row per reward,
// the pager and the way back.
func catalogKB(rewards []gen.Reward, page, pages int) *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	rows := make([]tele.Row, 0, pageSize+2)
	for _, r := range rewards {
		label := fmt.Sprintf("%s · %s", r.Title, points(r.CostPoints))
		rows = append(rows, kb.Row(kb.Data(label, btnBuy.Unique,
			strconv.FormatInt(r.ID, 10), strconv.Itoa(page))))
	}
	if pages > 1 {
		nav := tele.Row{}
		if page > 0 {
			nav = append(nav, kb.Data("◀️", btnCatPage.Unique, strconv.Itoa(page-1)))
		}
		nav = append(nav, tele.Btn{Text: fmt.Sprintf("%d / %d", page+1, pages), Unique: "noop"})
		if page < pages-1 {
			nav = append(nav, kb.Data("▶️", btnCatPage.Unique, strconv.Itoa(page+1)))
		}
		rows = append(rows, nav)
	}
	rows = append(rows, kb.Row(btnHome))
	kb.Inline(rows...)
	return kb
}

func confirmKB(rewardID int64, page int) *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	id := strconv.FormatInt(rewardID, 10)
	pg := strconv.Itoa(page)
	back := kb.Data(btnBuyNo.Text, btnBuyNo.Unique, id, pg)
	kb.Inline(kb.Row(kb.Data(btnBuyOK.Text, btnBuyOK.Unique, id), back))
	return kb
}

func backToCatalogKB(page int) *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	kb.Inline(kb.Row(kb.Data("◀️ В каталог", btnCatPage.Unique, strconv.Itoa(page)), btnHome))
	return kb
}

func cancelKB() *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	kb.Inline(kb.Row(btnCancel))
	return kb
}

// homeKB is the single "back to menu" button.
func homeKB() *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	kb.Inline(kb.Row(btnHome))
	return kb
}

// windows remembers the single editable menu message of each chat: every
// screen edits it in place, user messages are consumed and deleted.
type windows struct {
	mu sync.Mutex
	m  map[int64]int64
}

func newWindows() *windows { return &windows{m: map[int64]int64{}} }

func (w *windows) get(chatID int64) (int64, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	id, ok := w.m[chatID]
	return id, ok
}

func (w *windows) set(chatID, id int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.m[chatID] = id
}

// modes remembers which staff member is browsing the bot as a client:
// while the flag is on, every screen is the client flow until they
// switch back.
type modes struct {
	mu sync.Mutex
	m  map[int64]bool
}

func newModes() *modes { return &modes{m: map[int64]bool{}} }

func (m *modes) set(tgID int64, client bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.m[tgID] = client
}

func (m *modes) get(tgID int64) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.m[tgID]
}
