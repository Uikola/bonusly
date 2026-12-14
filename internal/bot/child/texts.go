package child

import (
	"fmt"
	"time"
)

// User-facing messages (Russian audience).

const (
	textClientHello = `Привет! Это %s.

1 визит = 1 балл. Баллы меняй на награды из каталога.

На карте: %s`

	textPrivacyNote = "Регистрируясь, ты соглашаешься с политикой конфиденциальности: %s"

	textStaffHello = `Привет! Это бот заведения «%s», ты его сотрудник.

Отсканируй QR-код клиента камерой телефона — балл начислится сам.

/add <код> — начислить балл по коду карты
/redeem <код> — подтвердить выдачу награды
/join — код для подключения ещё одного сотрудника`

	textCodeForStaffOnly = "Этот код — для сотрудника заведения: покажи его на кассе, тебе начислят балл."

	textPanel           = "Открой сканер, чтобы начислить балл или выдать награду по QR-коду клиента."
	textPanelForClients = "Панель управления — для сотрудников заведения. Клиенту доступны /card, /catalog и /balance."

	textCard = `Твоя карта. Покажи этот QR-код сотруднику на кассе.

На карте: %s
Код карты: %s`

	textRedemption = `Награда «%s» оплачена баллами. Покажи этот QR-код сотруднику, чтобы её получить.

Код выдачи: %s`

	textAccrued         = "✅ +1 балл клиенту %s. На карте: %s"
	textRedeemed        = "🎁 Выдача «%s» клиенту %s подтверждена."
	textCooldown        = "⏳ %s уже получал балл за последние 5 минут. На карте: %s"
	textCodeNotFound    = "Код не найден. Проверь, что QR или код от этого заведения."
	textAlreadyRedeemed = "Эта награда уже выдана."
	textNotStaff        = "Эта команда — для сотрудников заведения."
	textInvite          = "Код для подключения: %s\n\nПокажи его владельцу, он добавит тебя в панели управления. Код действует 10 минут."
	textAlreadyStaff    = "Ты уже сотрудник этого заведения."

	textCatalog      = "Выбери награду:"
	textCatalogEmpty = "Каталог пока пуст — загляни позже."
	textBuyPrompt    = "Взять «%s» за %s?\n\nНа карте: %s"
	textNotEnough    = "Не хватает %s. Баллы дают за визиты — покажи карту сотруднику на кассе."
	textRewardGone   = "Этой награды больше нет."

	textBalanceHeader = "На карте: %s.\nНеполученных наград: %d\n\nИстория:"
	textHistoryEmpty  = "\nПока пусто — баллы появятся после первого визита."

	textHelp = `Как пользоваться ботом.

Клиент:
• /card — карта с QR-кодом: покажи её сотруднику на кассе
• /catalog — награды, которые можно взять за баллы
• /balance — сколько баллов и что с ними происходило

Сотрудник заведения:
• отсканируй QR-код клиента камерой телефона — балл начислится сам
• /add <код> — то же самое, если код введён руками
• /redeem <код> — подтвердить выдачу награды
• /join — получить код для подключения нового сотрудника`
)

// textCodeUsage is the usage line shown for an empty /add or /redeem.
var textCodeUsage = map[string]string{
	"C-": "Формат: /add C-КОД — код указан под QR-кодом карты клиента.",
	"R-": "Формат: /redeem R-КОД — код указан под QR-кодом выдачи.",
}

// textWrongKind tells staff which command fits the code they typed.
const textWrongKind = "Не тот тип кода: код карты (C-…) — через /add, код выдачи (R-…) — через /redeem."

// msk is the timezone of the audience, used for history timestamps.
var msk = time.FixedZone("MSK", 3*60*60)

// points renders a number with the Russian word for "point(s)":
// 1 балл, 2 балла, 5 баллов, 21 балл.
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
