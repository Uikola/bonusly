package master

import (
	"fmt"
	"strconv"
	"strings"
	"sync"

	tele "gopkg.in/telebot.v3"

	"github.com/Uikola/bonusly/internal/db/gen"
	"github.com/Uikola/bonusly/internal/loyalty"
)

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

// Callback buttons. Unique names the callback; Data appends "|"-separated
// arguments delivered back in c.Data().
var (
	btnVenueOpen = tele.Btn{Unique: "v_open"} // args: tenant id
	btnVenueBack = tele.Btn{Unique: "v_back", Text: "⬅️ Мои заведения"}
	btnVenueCat  = tele.Btn{Unique: "v_cat", Text: "🎁 Каталог"}
	btnVenueStaf = tele.Btn{Unique: "v_staff", Text: "👥 Сотрудники"}
	btnVenueStat = tele.Btn{Unique: "v_stats", Text: "📊 Статистика"}
	btnVenueLink = tele.Btn{Unique: "v_link", Text: "🔗 Пригласить клиентов"}

	btnCatPage     = tele.Btn{Unique: "v_cat_p"}                            // args: tenant id, page
	btnCatBack     = tele.Btn{Unique: "v_cat_back", Text: "⬅️ К заведению"} // args: tenant id
	btnRewardOpen  = tele.Btn{Unique: "v_reward"}                           // args: tenant id, reward id, page
	btnRewardAdd   = tele.Btn{Unique: "v_r_add", Text: "➕ Добавить награду"}
	btnRewardName  = tele.Btn{Unique: "v_r_name", Text: "✏️ Название"}     // args: tenant id, reward id, page
	btnRewardCost  = tele.Btn{Unique: "v_r_cost", Text: "💰 Цена"}          // args: tenant id, reward id, page
	btnRewardDel   = tele.Btn{Unique: "v_r_del", Text: "🗑 Удалить"}        // args: tenant id, reward id, page
	btnRewardDelOK = tele.Btn{Unique: "v_r_del_ok", Text: "🗑 Да, удалить"} // args: tenant id, reward id, page

	btnStaffAdd = tele.Btn{Unique: "v_s_add", Text: "➕ Добавить сотрудника"}
	btnStaffRm  = tele.Btn{Unique: "v_s_rm"} // args: tenant id, member id

	// btnEditCancel disarms a management prompt and returns to the venue.
	btnEditCancel = tele.Btn{Unique: "v_cancel", Text: "❌ Отмена"}

	btnAdminMenu = tele.Btn{Unique: "a_menu", Text: "🛠 Платформа"}
	btnAdminList = tele.Btn{Unique: "a_list", Text: "📋 Список заведений"}
	btnAdminAct  = tele.Btn{Unique: "a_act"}  // args: tenant id
	btnAdminSusp = tele.Btn{Unique: "a_susp"} // args: tenant id

	btnNoop = tele.Btn{Unique: "noop"}
)

// argID renders an int64 callback argument.
func argID(n int64) string { return strconv.FormatInt(n, 10) }

// parseArgs splits callback data on the telebot separator. Zero is a valid
// argument (page 0); only unparsable parts reject the whole set.
func parseArgs(data string) []int64 {
	parts := strings.Split(data, "|")
	out := make([]int64, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64)
		if err != nil || n < 0 {
			return nil
		}
		out = append(out, n)
	}
	return out
}

func ownerMenuKB(tenants []gen.Tenant, operator bool) *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	rows := make([]tele.Row, 0, len(tenants)+2)
	for _, t := range tenants {
		if len(rows) == maxOwnerRows {
			break
		}
		rows = append(rows, kb.Row(kb.Data(tenantLabel(t), btnVenueOpen.Unique, argID(t.ID))))
	}
	rows = append(rows, kb.Row(btnNewBot))
	if operator {
		rows = append(rows, kb.Row(btnAdminMenu))
	}
	kb.Inline(rows...)
	return kb
}

// venueMenuKB is the section menu of one venue; every button carries the
// tenant id so the handlers can resolve it.
func venueMenuKB(tenantID int64) *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	id := argID(tenantID)
	kb.Inline(
		kb.Row(
			kb.Data(btnVenueCat.Text, btnVenueCat.Unique, id),
			kb.Data(btnVenueStaf.Text, btnVenueStaf.Unique, id),
		),
		kb.Row(
			kb.Data(btnVenueStat.Text, btnVenueStat.Unique, id),
			kb.Data(btnVenueLink.Text, btnVenueLink.Unique, id),
		),
		kb.Row(kb.Data(btnVenueBack.Text, btnVenueBack.Unique)),
	)
	return kb
}

// mgmtPageSize is how many rewards fit on one catalog screen.
const mgmtPageSize = 8

func venueCatalogKB(kb *tele.ReplyMarkup, tenantID int64, rewards []gen.Reward, page, pages int) *tele.ReplyMarkup {
	rows := make([]tele.Row, 0, mgmtPageSize+3)
	for _, r := range rewards {
		label := fmt.Sprintf("%s · %s", r.Title, points(r.CostPoints))
		if !r.Active {
			label += " · архив"
		}
		rows = append(rows, kb.Row(kb.Data(label, btnRewardOpen.Unique,
			argID(tenantID), argID(r.ID), strconv.Itoa(page))))
	}
	if pages > 1 {
		nav := tele.Row{}
		if page > 0 {
			nav = append(nav, kb.Data("◀️", btnCatPage.Unique, argID(tenantID), strconv.Itoa(page-1)))
		}
		nav = append(nav, tele.Btn{Text: fmt.Sprintf("%d / %d", page+1, pages), Unique: btnNoop.Unique})
		if page < pages-1 {
			nav = append(nav, kb.Data("▶️", btnCatPage.Unique, argID(tenantID), strconv.Itoa(page+1)))
		}
		rows = append(rows, nav)
	}
	rows = append(rows, kb.Row(kb.Data(btnRewardAdd.Text, btnRewardAdd.Unique, argID(tenantID))))
	rows = append(rows, kb.Row(kb.Data(btnCatBack.Text, btnCatBack.Unique, argID(tenantID))))
	kb.Inline(rows...)
	return kb
}

func rewardKB(kb *tele.ReplyMarkup, tenantID, rewardID int64, reward gen.Reward, page int) *tele.ReplyMarkup {
	del := kb.Data(btnRewardDel.Text, btnRewardDel.Unique, argID(tenantID), argID(rewardID), strconv.Itoa(page))
	kb.Inline(
		kb.Row(
			kb.Data(btnRewardName.Text, btnRewardName.Unique, argID(tenantID), argID(rewardID), strconv.Itoa(page)),
			kb.Data(btnRewardCost.Text, btnRewardCost.Unique, argID(tenantID), argID(rewardID), strconv.Itoa(page)),
		),
		kb.Row(del),
		kb.Row(kb.Data("◀️ К каталогу", btnCatPage.Unique, argID(tenantID), strconv.Itoa(page))),
		kb.Row(kb.Data(btnVenueBack.Text, btnVenueBack.Unique)),
	)
	return kb
}

// deleteConfirmKB asks one final question before the reward is gone.
func deleteConfirmKB(kb *tele.ReplyMarkup, tenantID, rewardID int64, page int) *tele.ReplyMarkup {
	kb.Inline(
		kb.Row(kb.Data(btnRewardDelOK.Text, btnRewardDelOK.Unique, argID(tenantID), argID(rewardID), strconv.Itoa(page))),
		kb.Row(kb.Data("◀️ Оставить", btnCatPage.Unique, argID(tenantID), strconv.Itoa(page))),
	)
	return kb
}

func staffKB(kb *tele.ReplyMarkup, tenantID int64, members []gen.Member) *tele.ReplyMarkup {
	rows := make([]tele.Row, 0, len(members)+2)
	for _, m := range members {
		row := tele.Row{kb.Data(memberLabel(m), btnNoop.Unique, argID(m.ID))}
		if m.Role != loyalty.RoleOwner {
			row = append(row, kb.Data("❌", btnStaffRm.Unique, argID(tenantID), argID(m.ID)))
		}
		rows = append(rows, row)
	}
	rows = append(rows, kb.Row(kb.Data(btnStaffAdd.Text, btnStaffAdd.Unique, argID(tenantID))))
	rows = append(rows, kb.Row(kb.Data("⬅️ К заведению", btnCatBack.Unique, argID(tenantID))))
	kb.Inline(rows...)
	return kb
}

// memberLabel renders one staff row.
func memberLabel(m gen.Member) string {
	name := "id " + argID(m.TgID)
	if m.Username != nil && *m.Username != "" {
		name = "@" + *m.Username
	}
	return name + " · " + m.Role
}

func adminMenuKB() *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	kb.Inline(kb.Row(btnAdminList), kb.Row(kb.Data("⬅️ Меню", btnVenueBack.Unique)))
	return kb
}

// cancelKB arms the escape button of a management prompt: it clears the
// pending state and returns to the venue menu.
func cancelKB(tenantID int64) *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	kb.Inline(kb.Row(kb.Data(btnEditCancel.Text, btnEditCancel.Unique, argID(tenantID))))
	return kb
}

// points renders a number with the Russian word for "point(s)".
func points(n int32) string {
	return fmt.Sprintf("%d %s", n, plural(int64(n), "балл", "балла", "баллов"))
}

// plural picks one of three word forms for a Russian numeral.
func plural(n int64, one, few, many string) string {
	switch n % 100 {
	case 11, 12, 13, 14:
		return many
	}
	switch n % 10 {
	case 1:
		return one
	case 2, 3, 4:
		return few
	}
	return many
}

func adminTenantsKB(kb *tele.ReplyMarkup, tenants []gen.Tenant) *tele.ReplyMarkup {
	rows := make([]tele.Row, 0, len(tenants))
	for _, t := range tenants {
		rows = append(rows, tele.Row{
			tele.Btn{Text: fmt.Sprintf("#%d %s", t.ID, t.Title), Unique: btnNoop.Unique},
			kb.Data("✅", btnAdminAct.Unique, argID(t.ID)),
			kb.Data("⏸", btnAdminSusp.Unique, argID(t.ID)),
		})
	}
	kb.Inline(rows...)
	return kb
}
