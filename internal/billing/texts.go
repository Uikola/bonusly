package billing

// Messages delivered to owners and the operator through the master bot.
const (
	textTrialReminder = "Привет! Триал бота «%s» заканчивается %s (%s). Дальше — 990 ₽ в месяц за бота. Оплатить: открой мастер-бот Bonusly и отправь /pay."

	textExpiredTrial = "триал закончился %s"
	textExpiredPaid  = "оплаченный период закончился %s"
	textByOperator   = "по решению платформы (%s)"
	textNoReason     = "причина не указана"

	textSuspended = "Бот «%s» приостановлен: %s. Клиенты не смогут пользоваться программой лояльности. Оплати подписку — /pay в мастер-боте — и мы включим его обратно."
	textActivated = "Подписка бота «%s» оплачена до %s. Бот снова работает — спасибо!"

	textPaymentClaim = `Заявка на оплату:
tenant #%d «%s» (@%s)
владелец tg_id=%d
статус: %s

/activate %d — после проверки платежа.`
)
