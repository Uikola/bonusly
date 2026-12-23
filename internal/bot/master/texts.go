package master

import (
	"time"

	tele "gopkg.in/telebot.v3"

	"github.com/Uikola/bonusly/internal/db/gen"
)

// User-facing messages (Russian audience).

const (
	textOffer = `Привет! Здесь ты за 10 минут создашь бота лояльности для своего заведения.

Как это работает:
• Клиенты копят баллы за визиты - 1 визит = 1 балл
• За баллы берут награды из твоего каталога
• Сотрудники сканируют QR-код клиента через панель

Условия: 14 дней бесплатно, дальше 990 ₽ в месяц за бота. Отключиться можно в любой момент.

Принимай условия и начнём.`

	textOfferReminder = `Чтобы продолжить, прими условия - кнопка в сообщении выше. Если сообщение потерялось, отправь /start.`

	textTokenIntro = `Отлично! Теперь создадим твоего бота.

1. Открой @BotFather - кнопка ниже
2. Отправь команду /newbot
3. Придумай имя и username бота (его увидят клиенты)
4. BotFather пришлёт токен вида 123456789:AAF...
5. Скопируй и пришли токен сюда

Токен - это доступ к боту, поэтому мы храним его только в зашифрованном виде.`

	textTokenInvalid   = "Это не похоже на токен. Формат: 123456789:AAF... Скопируй токен из сообщения BotFather целиком."
	textTokenMaster    = "Это токен мастер-бота Bonusly - он не для подключения. Создай для заведения отдельного бота через @BotFather и пришли его токен."
	textTokenDuplicate = "Этот бот уже подключён к платформе. Если это ошибка, отправь /cancel и создай нового бота через @BotFather."
	textTokenFailed    = "Не удалось подключить бота. Проверь токен и попробуй ещё раз."
	textGenericError   = "Что-то пошло не так. Попробуй ещё раз через минуту."
	textTitleIntro     = "Бот @%s подключён!\n\nТеперь: как называется твоё заведение? Например: Кофейня Утро"
	textTitleInvalid   = "Название должно быть от 1 до 100 символов. Попробуй ещё раз."
	textRewardIntro    = `Почти готово! Добавь до 3 наград для клиентов - по одной за сообщение, в формате:
Капучино 30
Круассан 50

Цена - в баллах, 1 балл клиент получает за визит. Когда закончишь, напиши «готово».`
	textRewardInvalid      = "Не понял награду. Формат: «Название цена», например: Капучино 30"
	textRewardsLimit       = "Максимум 3 награды на старте - остальное добавишь через меню мастер-бота. Напиши «готово»."
	textRewardsEmpty       = "Сначала добавь хотя бы одну награду, например: Капучино 30"
	textRewardAccepted     = "Принято! Наград: %d из %d. Можно добавить ещё или напиши «готово»."
	textRewardAcceptedLast = "Принято! Наград: %d из %d. Напиши «готово»."
	textDone               = `Всё готово!

Твой бот: @%s
Наград в каталоге: %d

Дальше всё управление - здесь, в мастер-боте: отправь /start
и нажми на своё заведение (каталог, сотрудники, статистика).

Как это работает:
• Клиент открывает бота и получает карту с QR-кодом
• Сотрудник сканирует QR - клиент получает балл
• Клиент меняет баллы на награды из каталога`

	textOwnerMenu = `Твои заведения (%d) - кнопки ниже. Нажми на заведение: каталог наград, сотрудники, статистика.

Отправь /start, чтобы вернуться к этому меню.`
	textOwnerMenuMore = "\nПоказаны первые %d - остальных видно после подключения."

	textHelp = `Я помогаю запустить программу лояльности для заведения.

• /start - твои заведения: каталог, сотрудники, статистика
• Создание нового бота - кнопка «➕ Создать ещё бота» в меню
• /pay - подписка и оплата
• /cancel - прервать текущее действие
• /help - это сообщение

Как работает бот заведения:
• Клиент открывает бота и получает карту с QR-кодом
• Сотрудник сканирует QR клиента - клиент получает балл за визит
• За баллы клиент берёт награды из твоего каталога`

	textPayChoose = "По какому заведению показать подписку?"
	textPayNone   = "У тебя пока нет ботов. Создать первого: /start"
	textPay       = `Подписка «%s»

Статус: %s
Тариф: %d ₽ в месяц за бота

Как оплатить:
%s

После оплаты нажми «Я оплатил» - мы проверим платёж и продлим подписку.`

	textClaimAccepted     = "Заявка принята"
	textClaimAcceptedFor  = "Заявка на оплату «%s» принята. Проверим платёж и продлим подписку в течение дня - напишем сюда."
	textOperatorNoTenants = "Заведений пока нет."
	textOperatorActivated = "Заведение #%d активировано на %d дн."
	textOperatorSuspended = "Заведение #%d приостановлено."
	textOperatorUsage     = "Формат: /activate <id> [дней] или /suspend <id> [причина]. Список: /tenants"

	textNoStart    = "Отправь /start, чтобы начать настройку."
	textUnknown    = "Не понял. Отправь /start, чтобы вернуться к меню."
	textCancelDone = "Готово, отменил. Отправь /start, чтобы открыть меню."

	// Venue management.
	textVenueMenu = `%s

Выбери раздел:`
	textVenueDenied = "Это заведение тебе не принадлежит или больше не существует."
	textVenueLink   = `Клиенты находят бота по ссылке: https://t.me/%s

Каждый клиент получает персональную карту с QR-кодом в чате с ботом - сотрудник сканирует её камерой телефона.`

	textMgmtCatalog = `Каталог «%s».
Нажми на награду, чтобы изменить её.`
	textMgmtCatalogEmpty = `Каталог пока пуст.
Добавь первую награду - она сразу появится у клиентов.`
	textMgmtStaff = `Сотрудники «%s».
Сотрудник начисляет баллы и выдаёт награды. Владелец - ты.`

	textRewardScreen = `Награда «%s».
Цена: %s.
Статус: %s.`
	textRewardMissing  = "Эта награда уже удалена."
	textRewardSaved    = "Готово! «%s» - %s. Изменения сразу видны клиентам."
	textCostInvalid    = "Цена - число от 1 до 9999. Попробуй ещё раз."
	textOnboardingBusy = "Сначала заверши настройку нового бота (или отправь /cancel)."

	textDeleteConfirm = `Удалить награду «%s»?

Она сразу исчезнет у клиентов. Действие необратимо: если кто-то уже получал
эту награду, удалить её нельзя - она останется в истории выдач.`
	textDeleteInUse = "Эту награду уже получали клиенты - удалить нельзя: она часть истории выдач."

	textRewardTitlePrompt = "Как называется награда? Например: Капучино"
	textRewardCostIntro   = `Сколько баллов стоит «%s»?
Например: 30`
	textRewardCostEdit = `Новая цена для «%s»?
Пришли число от 1 до 9999.`
	textRewardCostPrompt = `Пришли цену одним числом от 1 до 9999.
Например: 30`

	textStaffCodePrompt  = `Попроси сотрудника отправить /join в боте заведения - он получит код. Пришли код сюда, и он станет сотрудником.`
	textStaffCodeInvalid = "Такого кода нет. Проверь и пришли ещё раз."
	textStaffCodeExpired = "Код устарел - попроси сотрудника отправить /join ещё раз."
	textStaffAdded       = "Готово! %s теперь сотрудник заведения."
	textStaffMissing     = "Этот сотрудник уже удалён."

	textStats = `Статистика «%s»

Клиентов: %d
Визитов за неделю: %d
Визитов за месяц: %d
Наград выдано за месяц: %d
Баллов у клиентов: %s`

	textAdminMenu = `Платформа: все заведения и их статус. ✅ активирует подписку на 30 дней, ⏸ приостанавливает бота.`
)

// Button and keyboard definitions.
var (
	btnConsent     = tele.Btn{Unique: "consent_accept", Text: "Принимаю условия"}
	btnNewBot      = tele.Btn{Unique: "owner_new_bot", Text: "➕ Создать ещё бота"}
	btnBotFather   = tele.Btn{Text: "Открыть @BotFather", URL: "https://t.me/BotFather"}
	btnOnboardSkip = tele.Btn{Unique: "ob_cancel", Text: "❌ Отменить настройку"}
)

// onboardCancelKB is the way out of any onboarding step: it clears the
// state and returns to the owner's menu.
func onboardCancelKB() *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	kb.Inline(kb.Row(btnOnboardSkip))
	return kb
}

// maxOwnerRows caps the bots listed in the owner menu.
const maxOwnerRows = 8

// msk is the timezone of the master bot's audience, used for date labels.
var msk = time.FixedZone("MSK", 3*60*60)

// OfferVersion changes whenever the offer or the privacy policy change;
// it is stored with every consent.
const OfferVersion = "2026-12"

// consentKB is the consent screen: the accept button, the documents
// under it when their base URL is configured, and the way out.
func consentKB(legalBase string) *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	rows := []tele.Row{kb.Row(btnConsent)}
	if legalBase != "" {
		rows = append(rows, kb.Row(
			tele.Btn{Text: "Оферта", URL: legalBase + "/legal/offer"},
			tele.Btn{Text: "Политика конфиденциальности", URL: legalBase + "/legal/privacy"},
		))
	}
	rows = append(rows, kb.Row(btnOnboardSkip))
	kb.Inline(rows...)
	return kb
}

func botfatherKB() *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	kb.Inline(kb.Row(btnBotFather), kb.Row(btnOnboardSkip))
	return kb
}

// ownerKB lists the owner's bots as links, one per row, and the new-bot button.
func ownerKB(tenants []gen.Tenant) *tele.ReplyMarkup {
	kb := &tele.ReplyMarkup{}
	rows := make([]tele.Row, 0, len(tenants)+1)
	for _, t := range tenants {
		if t.Username == "" {
			continue
		}
		if len(rows) == maxOwnerRows {
			break
		}
		rows = append(rows, kb.Row(tele.Btn{Text: tenantLabel(t), URL: "https://t.me/" + t.Username}))
	}
	rows = append(rows, kb.Row(btnOwnerPay), kb.Row(btnNewBot))
	kb.Inline(rows...)
	return kb
}

// tenantLabel renders one owner-menu row with the subscription state.
func tenantLabel(t gen.Tenant) string {
	return t.Title + " · " + subscriptionLabel(t)
}

// subscriptionLabel names the current subscription state of a tenant.
func subscriptionLabel(t gen.Tenant) string {
	switch {
	case t.Status == "suspended":
		return "приостановлен"
	case t.Status == "active" && t.PaidUntil.Valid:
		return "оплачен до " + t.PaidUntil.Time.In(msk).Format("02.01")
	default:
		return "триал до " + t.TrialEndsAt.Time.In(msk).Format("02.01")
	}
}
