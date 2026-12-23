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

📷 Сканируй QR-код клиента камерой телефона - балл начислится сам.
➕ Начислить - если код карты введён руками.
🎁 Выдать награду - подтверждение QR покупки.
⭐️ Режим клиента - твоя собственная карта этого заведения.`

	textCodeForStaffOnly = "Этот код - для сотрудника заведения: покажи его на кассе, тебе начислят балл."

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
	textNotStaff        = "Это меню - для сотрудников заведения."
	textInvite          = "Код для подключения: %s\n\nПерешли его владельцу - он добавит тебя через мастер-бота. Код действует 10 минут."
	textAlreadyStaff    = "Ты уже сотрудник этого заведения."

	textCatalog      = "Выбери награду:"
	textCatalogEmpty = "Каталог пока пуст - загляни позже."
	textBuyPrompt    = "Взять «%s» за %s?\n\nНа карте: %s"
	textNotEnough    = "Не хватает %s. Баллы дают за визиты - покажи карту сотруднику на кассе."
	textRewardGone   = "Этой награды больше нет."

	textBalanceHeader = "На карте: %s.\nНеполученных наград: %d\n\nИстория:"
	textHistoryEmpty  = "\nПока пусто - баллы появятся после первого визита."

	textPendingOff = "Готово, отменил."

	textHelp = `Как пользоваться ботом.

🎫 Моя карта - QR-код: покажи его сотруднику на кассе, он начислит балл.
🎁 Каталог - награды, которые можно взять за баллы.
⭐️ Баланс - сколько баллов и что с ними происходило.`

	textStaffHelp = `Меню сотрудника.

📷 Сканируй QR-код клиента камерой телефона: балл начислится сам,
QR покупки подтвердит выдачу награды.

➕ Начислить балл - то же самое по коду карты (C-…), если камеры нет.
🎁 Выдать награду - подтверждение выдачи по коду (R-…).
⭐️ Режим клиента - твоя собственная карта этого заведения;
вернуться можно кнопкой «🛠 Режим сотрудника».`
)

// textCodePrompt asks for the code of a pending staff action.
var textCodePrompt = map[string]string{
	pendingAdd:    "Пришли код карты клиента (начинается с C-) одним сообщением.",
	pendingRedeem: "Пришли код выдачи награды (начинается с R-) одним сообщением.",
}

// textCodeUsage is the hint shown when the typed code has a wrong format
// or kind; the pending action stays armed.
var textCodeUsage = map[string]string{
	"C-": "Не похоже на код карты: он начинается с C- и указан под QR-кодом карты клиента.",
	"R-": "Не похоже на код выдачи: он начинается с R- и указан под QR-кодом покупки.",
}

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
