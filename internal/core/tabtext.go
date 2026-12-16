package core

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/devXpro/reminders/internal/schedule"
)

// texts are the words of the tab in one language. The tab speaks English, Russian, Ukrainian and Polish; any other
// language of the hub gets English, which the contract allows.
type texts struct {
	title                                         string
	today, soon, later, repeating, paused, recent string
	done, pause, resume, snooze, remove, confirm  string
	toastDone, toastPause, toastResume            string
	toastSnooze, toastRemove                      string
	emptyTitle, emptyText                         string
	badgeCall, badgeQuiet, badgeUnheard           string
	badgeSnoozed                                  string
	you                                           string // the viewer's own name on a row
	dayToday, dayTomorrow                         string
	weekdays                                      [7]string // Sunday first, as time.Weekday
	months                                        [12]string
	at                                            string // " at %s": the time of day of a repeat
	everyDay, everyNDays, workdays, weekends      string
	weekly, everyNWeeks                           string // %s: the days; everyNWeeks: %d, %s
	monthly, everyNMonths, lastDay                string // %s: the days of the month; everyNMonths: %d, %s
	yearly                                        string // %s: the day and month
	ringing, heard, snoozedFor, unheard, missed   string // snoozedFor: %d minutes
	silent, ended, finished, declined             string
	undelivered                                   map[string]string // a run's reason → why it was not delivered
	gone, stale, isFinished, isPaused, notYours   string
	changed, overdue, failed                      string

	// The form (new reminder, change a reminder) and its refusals.
	addAction, editAction, toastAdded, toastEdited string
	noText, longText, badWhen, pastWhen            string // longText: %d characters
	tooMany, notEditable, updateApp, noForm        string // tooMany: %d reminders
	tooManyCalls, makerTooManyCalls                string // %d: MaxCallsForOthers
	noPeople, badPeople, badAlert, badEmoji        string
	longBody                                       string // %d: characters
	untitled                                       string // a title with nothing visible in it (of an earlier version)
	more                                           string // a section's footer: %d rows left out

	// A row's page: the cards' titles, the facts' labels and values.
	pageFor, pageText, pageWhen                        string
	factNext, factRepeat, factStatus, factSnoozed      string
	statusWaiting, statusPaused, repeatNone, pageQuiet string
	factLast, factAuthor                               string // the last call and who made the reminder

	// The recent rows' short words.
	notDelivered string // %s: why (undelivered)
	dayYesterday string
	snoozedMin   string // %d minutes
	declinedYou  string // the viewer's own declined call
	heardOn      string // %s: the device
	missedShort  string // why a call was missed
}

var english = texts{
	title: "Reminders",
	today: "Today", soon: "Soon", later: "Later", repeating: "Repeating", paused: "Paused", recent: "Recent",
	done: "Done", pause: "Pause", resume: "Resume", snooze: "Snooze 10 min", remove: "Delete",
	confirm:   "Delete the reminder?",
	toastDone: "Done", toastPause: "Paused", toastResume: "Resumed", toastSnooze: "Snoozed for 10 minutes",
	toastRemove: "Deleted",
	emptyTitle:  "No reminders", emptyText: "Ask your assistant: “remind me…”",
	badgeCall: "call", badgeQuiet: "quiet", badgeUnheard: "not reached", badgeSnoozed: "snoozed",
	you:      "You",
	dayToday: "Today", dayTomorrow: "Tomorrow",
	weekdays: [7]string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"},
	months:   [12]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"},
	at:       " at %s",
	everyDay: "every day", everyNDays: "every %d days", workdays: "every weekday", weekends: "every weekend",
	weekly: "every %s", everyNWeeks: "every %d weeks on %s",
	monthly: "monthly on the %s", everyNMonths: "every %d months on the %s", lastDay: "last day",
	yearly:  "every year on %s",
	ringing: "ringing now", heard: "heard", snoozedFor: "snoozed for %d min", unheard: "nobody answered",
	missed: "missed: the hub was down", silent: "no call", ended: "stopped", finished: "finished",
	declined: "declined",
	undelivered: map[string]string{"no_devices": "no devices", "off": "calls off",
		"failed": "delivery failed", "expired": "too late",
		"refused": "refused by the hub", ReasonLimited: "too many calls",
		ReasonNoResult: "no answer from the hub"},
	gone: "This reminder is gone.", stale: "This action is no longer there. Pull to refresh.",
	isFinished: "The reminder is finished.", isPaused: "The reminder is paused: resume it first.",
	notYours: "This reminder does not ring you: there is nothing to snooze.",
	changed:  "The reminder changed just now. Try again.",
	overdue:  "Its time has passed: ask your assistant for a new time.",
	failed:   "That did not work. Try again.",

	addAction: "Add", editAction: "Edit", toastAdded: "Added", toastEdited: "Changed",
	noText: "Write what to remind about.", longText: "The title is longer than %d characters.",
	badWhen: "Pick a valid date and time.", pastWhen: "That time has passed. Pick a time in the future.",
	tooMany: "You have %d reminders, the most there may be. Delete some first.",
	tooManyCalls: "You already have %d reminders that call other people, the most there may be. " +
		"Pause or delete one of them first, or make this one list only.",
	makerTooManyCalls: "Whoever made this reminder already has %d reminders that call other people, the most there may be. " +
		"They pause or delete one of them first.",
	notEditable: "Only a one-off reminder can be changed here: ask your assistant to change this one.",
	updateApp:   "Update the app to add or change reminders here.", noForm: "There is no such form.",
	noPeople: "Pick at least one person.", badPeople: "Pick people from the list.",
	badAlert: "Pick a call or the list only.", badEmoji: "Pick one emoji.", longBody: "The text is longer than %d characters.",
	untitled: "Reminder", more: "%d more: your assistant shows the full list.",
	pageFor: "For whom", pageText: "Text", pageWhen: "When",
	factNext: "Next", factRepeat: "Repeat", factStatus: "Status", factSnoozed: "Snoozed until",
	statusWaiting: "waiting", statusPaused: "paused", repeatNone: "none", pageQuiet: "list only",

	// The recent rows and the page's last call and author.
	notDelivered: "not delivered: %s", dayYesterday: "yesterday", snoozedMin: "for %d min",
	declinedYou: "You declined", heardOn: "heard on %s", missedShort: "the hub was down",
	factLast: "Last call", factAuthor: "Author",
}

var russian = texts{
	title: "Напоминания",
	today: "Сегодня", soon: "Скоро", later: "Позже", repeating: "Повторяются", paused: "На паузе", recent: "Недавно",
	done: "Готово", pause: "Пауза", resume: "Продолжить", snooze: "Отложить на 10 мин", remove: "Удалить",
	confirm:   "Удалить напоминание?",
	toastDone: "Готово", toastPause: "На паузе", toastResume: "Продолжено", toastSnooze: "Отложено на 10 минут",
	toastRemove: "Удалено",
	emptyTitle:  "Напоминаний нет", emptyText: "Попросите ассистента: «напомни мне…»",
	badgeCall: "звонок", badgeQuiet: "тихо", badgeUnheard: "не дозвонились", badgeSnoozed: "отложено",
	you:      "Вы",
	dayToday: "сегодня", dayTomorrow: "завтра",
	weekdays: [7]string{"вс", "пн", "вт", "ср", "чт", "пт", "сб"},
	months:   [12]string{"янв", "фев", "мар", "апр", "мая", "июн", "июл", "авг", "сен", "окт", "ноя", "дек"},
	at:       " в %s",
	everyDay: "каждый день", everyNDays: "раз в %d дн.", workdays: "по будням", weekends: "по выходным",
	weekly: "еженедельно: %s", everyNWeeks: "раз в %d нед.: %s",
	monthly: "ежемесячно: %s", everyNMonths: "раз в %d мес.: %s", lastDay: "последний день",
	yearly:  "ежегодно, %s",
	ringing: "звонит сейчас", heard: "услышано", snoozedFor: "отложено на %d мин", unheard: "никто не ответил",
	missed: "пропущено: хаб был недоступен", silent: "без звонка", ended: "остановлено", finished: "завершено",
	declined: "отклонено",
	undelivered: map[string]string{"no_devices": "нет устройств", "off": "звонки выключены",
		"failed": "ошибка доставки", "expired": "слишком поздно",
		"refused": "хаб отказал", ReasonLimited: "слишком много звонков",
		ReasonNoResult: "хаб не ответил"},
	gone: "Этого напоминания больше нет.", stale: "Это действие уже недоступно. Обновите вкладку.",
	isFinished: "Напоминание уже завершено.", isPaused: "Напоминание на паузе: сначала продолжите его.",
	notYours: "Это напоминание вам не звонит: откладывать нечего.",
	changed:  "Напоминание только что изменилось. Попробуйте ещё раз.",
	overdue:  "Его время прошло: попросите ассистента задать новое.",
	failed:   "Не получилось. Попробуйте ещё раз.",

	addAction: "Добавить", editAction: "Изменить", toastAdded: "Добавлено", toastEdited: "Изменено",
	noText: "Напишите, о чём напомнить.", longText: "Заголовок длиннее %d символов.",
	badWhen: "Выберите дату и время.", pastWhen: "Это время уже прошло. Выберите время в будущем.",
	tooMany: "У вас %d напоминаний, больше нельзя. Сначала удалите лишние.",
	tooManyCalls: "У вас уже %d напоминаний со звонком для других людей, больше нельзя. " +
		"Сначала поставьте одно из них на паузу или удалите, или сделайте это напоминание без звонка.",
	makerTooManyCalls: "У автора этого напоминания уже %d напоминаний со звонком для других людей, больше нельзя. " +
		"Сначала он должен поставить одно из них на паузу или удалить.",
	notEditable: "Здесь можно изменить только разовое напоминание: попросите ассистента изменить это.",
	updateApp:   "Обновите приложение, чтобы добавлять и менять напоминания здесь.", noForm: "Такой формы нет.",
	noPeople: "Выберите хотя бы одного человека.", badPeople: "Выберите людей из списка.",
	badAlert: "Выберите звонок или только список.", badEmoji: "Выберите один эмодзи.", longBody: "Текст длиннее %d символов.",
	untitled: "Напоминание", more: "Ещё %d: полный список покажет ассистент.",
	pageFor: "Для кого", pageText: "Текст", pageWhen: "Когда",
	factNext: "Следующий", factRepeat: "Повтор", factStatus: "Статус", factSnoozed: "Отложено до",
	statusWaiting: "ждёт", statusPaused: "на паузе", repeatNone: "нет", pageQuiet: "только в списке",

	// The recent rows and the page's last call and author.
	notDelivered: "не доставлено: %s", dayYesterday: "вчера", snoozedMin: "на %d мин",
	declinedYou: "Вы отклонили", heardOn: "услышано на %s", missedShort: "хаб был недоступен",
	factLast: "Последний звонок", factAuthor: "Автор",
}

var ukrainian = texts{
	title: "Нагадування",
	today: "Сьогодні", soon: "Незабаром", later: "Пізніше", repeating: "Повторюються", paused: "На паузі",
	recent: "Нещодавно",
	done:   "Готово", pause: "Пауза", resume: "Продовжити", snooze: "Відкласти на 10 хв", remove: "Видалити",
	confirm:   "Видалити нагадування?",
	toastDone: "Готово", toastPause: "На паузі", toastResume: "Продовжено", toastSnooze: "Відкладено на 10 хвилин",
	toastRemove: "Видалено",
	emptyTitle:  "Нагадувань немає", emptyText: "Попросіть асистента: «нагадай мені…»",
	badgeCall: "дзвінок", badgeQuiet: "тихо", badgeUnheard: "не додзвонилися", badgeSnoozed: "відкладено",
	you:      "Ви",
	dayToday: "сьогодні", dayTomorrow: "завтра",
	weekdays: [7]string{"нд", "пн", "вт", "ср", "чт", "пт", "сб"},
	months:   [12]string{"січ", "лют", "бер", "кві", "тра", "чер", "лип", "сер", "вер", "жов", "лис", "гру"},
	at:       " о %s",
	everyDay: "щодня", everyNDays: "раз на %d дн.", workdays: "у будні", weekends: "у вихідні",
	weekly: "щотижня: %s", everyNWeeks: "раз на %d тиж.: %s",
	monthly: "щомісяця: %s", everyNMonths: "раз на %d міс.: %s", lastDay: "останній день",
	yearly:  "щороку, %s",
	ringing: "дзвонить зараз", heard: "почуто", snoozedFor: "відкладено на %d хв", unheard: "ніхто не відповів",
	missed: "пропущено: хаб був недоступний", silent: "без дзвінка", ended: "зупинено", finished: "завершено",
	declined: "відхилено",
	undelivered: map[string]string{"no_devices": "немає пристроїв", "off": "дзвінки вимкнено",
		"failed": "помилка доставки", "expired": "надто пізно",
		"refused": "хаб відмовив", ReasonLimited: "забагато дзвінків",
		ReasonNoResult: "хаб не відповів"},
	gone: "Цього нагадування більше немає.", stale: "Ця дія вже недоступна. Оновіть вкладку.",
	isFinished: "Нагадування вже завершено.", isPaused: "Нагадування на паузі: спершу продовжте його.",
	notYours: "Це нагадування вам не дзвонить: відкладати нічого.",
	changed:  "Нагадування щойно змінилося. Спробуйте ще раз.",
	overdue:  "Його час минув: попросіть асистента задати новий.",
	failed:   "Не вдалося. Спробуйте ще раз.",

	addAction: "Додати", editAction: "Змінити", toastAdded: "Додано", toastEdited: "Змінено",
	noText: "Напишіть, про що нагадати.", longText: "Заголовок довший за %d символів.",
	badWhen: "Виберіть дату й час.", pastWhen: "Цей час уже минув. Виберіть час у майбутньому.",
	tooMany: "У вас %d нагадувань, більше не можна. Спершу видаліть зайві.",
	tooManyCalls: "У вас уже %d нагадувань із дзвінком для інших людей, більше не можна. " +
		"Спершу призупиніть або видаліть одне з них, або зробіть це нагадування без дзвінка.",
	makerTooManyCalls: "В автора цього нагадування вже %d нагадувань із дзвінком для інших людей, більше не можна. " +
		"Спершу він має призупинити або видалити одне з них.",
	notEditable: "Тут можна змінити лише разове нагадування: попросіть асистента змінити це.",
	updateApp:   "Оновіть застосунок, щоб додавати й змінювати нагадування тут.", noForm: "Такої форми немає.",
	noPeople: "Виберіть хоча б одну людину.", badPeople: "Виберіть людей зі списку.",
	badAlert: "Виберіть дзвінок або лише список.", badEmoji: "Виберіть один емодзі.", longBody: "Текст довший за %d символів.",
	untitled: "Нагадування", more: "Ще %d: повний список покаже асистент.",
	pageFor: "Для кого", pageText: "Текст", pageWhen: "Коли",
	factNext: "Наступне", factRepeat: "Повтор", factStatus: "Статус", factSnoozed: "Відкладено до",
	statusWaiting: "чекає", statusPaused: "на паузі", repeatNone: "немає", pageQuiet: "лише в списку",

	// The recent rows and the page's last call and author.
	notDelivered: "не доставлено: %s", dayYesterday: "вчора", snoozedMin: "на %d хв",
	declinedYou: "Ви відхилили", heardOn: "почуто на %s", missedShort: "хаб був недоступний",
	factLast: "Останній дзвінок", factAuthor: "Автор",
}

var polish = texts{
	title: "Przypomnienia",
	today: "Dziś", soon: "Wkrótce", later: "Później", repeating: "Powtarzane", paused: "Wstrzymane",
	recent: "Ostatnio",
	done:   "Gotowe", pause: "Wstrzymaj", resume: "Wznów", snooze: "Odłóż o 10 min", remove: "Usuń",
	confirm:   "Usunąć przypomnienie?",
	toastDone: "Gotowe", toastPause: "Wstrzymane", toastResume: "Wznowione", toastSnooze: "Odłożone o 10 minut",
	toastRemove: "Usunięte",
	emptyTitle:  "Brak przypomnień", emptyText: "Poproś asystenta: „przypomnij mi…”",
	badgeCall: "połączenie", badgeQuiet: "cicho", badgeUnheard: "bez odpowiedzi", badgeSnoozed: "odłożone",
	you:      "Ty",
	dayToday: "dziś", dayTomorrow: "jutro",
	weekdays: [7]string{"niedz.", "pon.", "wt.", "śr.", "czw.", "pt.", "sob."},
	months:   [12]string{"sty", "lut", "mar", "kwi", "maj", "cze", "lip", "sie", "wrz", "paź", "lis", "gru"},
	at:       " o %s",
	everyDay: "codziennie", everyNDays: "co %d dni", workdays: "w dni robocze", weekends: "w weekendy",
	weekly: "co tydzień: %s", everyNWeeks: "co %d tyg.: %s",
	monthly: "co miesiąc: %s", everyNMonths: "co %d mies.: %s", lastDay: "ostatni dzień",
	yearly:  "co roku, %s",
	ringing: "dzwoni teraz", heard: "odebrane", snoozedFor: "odłożone o %d min", unheard: "nikt nie odebrał",
	missed: "pominięte: hub był niedostępny", silent: "bez połączenia", ended: "zatrzymane", finished: "zakończone",
	declined: "odrzucone",
	undelivered: map[string]string{"no_devices": "brak urządzeń", "off": "połączenia wyłączone",
		"failed": "błąd dostarczenia", "expired": "za późno",
		"refused": "hub odmówił", ReasonLimited: "za dużo połączeń",
		ReasonNoResult: "hub nie odpowiedział"},
	gone: "Tego przypomnienia już nie ma.", stale: "Ta czynność nie jest już dostępna. Odśwież kartę.",
	isFinished: "Przypomnienie jest już zakończone.", isPaused: "Przypomnienie jest wstrzymane: najpierw je wznów.",
	notYours: "To przypomnienie do ciebie nie dzwoni: nie ma czego odkładać.",
	changed:  "Przypomnienie właśnie się zmieniło. Spróbuj ponownie.",
	overdue:  "Jego czas minął: poproś asystenta o nowy.",
	failed:   "Nie udało się. Spróbuj ponownie.",

	addAction: "Dodaj", editAction: "Zmień", toastAdded: "Dodane", toastEdited: "Zmienione",
	noText: "Napisz, o czym przypomnieć.", longText: "Tytuł jest dłuższy niż %d znaków.",
	badWhen: "Wybierz datę i godzinę.", pastWhen: "Ta chwila już minęła. Wybierz czas w przyszłości.",
	tooMany: "Masz %d przypomnień, więcej nie można. Najpierw usuń zbędne.",
	tooManyCalls: "Masz już %d przypomnień z połączeniem dla innych osób, więcej nie można. " +
		"Najpierw wstrzymaj lub usuń jedno z nich albo ustaw to przypomnienie tylko na liście.",
	makerTooManyCalls: "Osoba, która utworzyła to przypomnienie, ma już %d przypomnień z połączeniem dla innych osób, więcej nie można. " +
		"Najpierw musi wstrzymać lub usunąć jedno z nich.",
	notEditable: "Tu można zmienić tylko jednorazowe przypomnienie: poproś asystenta o zmianę tego.",
	updateApp:   "Zaktualizuj aplikację, aby dodawać i zmieniać przypomnienia tutaj.", noForm: "Nie ma takiego formularza.",
	noPeople: "Wybierz co najmniej jedną osobę.", badPeople: "Wybierz osoby z listy.",
	badAlert: "Wybierz połączenie lub tylko listę.", badEmoji: "Wybierz jedno emoji.", longBody: "Tekst jest dłuższy niż %d znaków.",
	untitled: "Przypomnienie", more: "Jeszcze %d: pełną listę pokaże asystent.",
	pageFor: "Dla kogo", pageText: "Tekst", pageWhen: "Kiedy",
	factNext: "Następne", factRepeat: "Powtarzanie", factStatus: "Status", factSnoozed: "Odłożone do",
	statusWaiting: "czeka", statusPaused: "wstrzymane", repeatNone: "brak", pageQuiet: "tylko na liście",

	// The recent rows and the page's last call and author.
	notDelivered: "niedostarczone: %s", dayYesterday: "wczoraj", snoozedMin: "na %d min",
	declinedYou: "Odrzucone przez ciebie", heardOn: "odebrane na %s", missedShort: "hub był niedostępny",
	factLast: "Ostatnie połączenie", factAuthor: "Autor", //nolint:misspell // Polish
}

// textsFor picks the language of an Accept-Language value (one tag, e.g. "ru" or "pl-PL"); English otherwise.
func textsFor(acceptLanguage string) *texts {
	tag, _, _ := strings.Cut(strings.TrimSpace(acceptLanguage), ",")
	tag, _, _ = strings.Cut(tag, ";")
	primary, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(tag)), "-")
	switch primary {
	case "ru":
		return &russian
	case "uk":
		return &ukrainian
	case "pl":
		return &polish
	}
	return &english
}

// clock is the time of day of t: "07:30".
func clock(t time.Time) string { return t.Format("15:04") }

// shortDate is the day of t: "12 Dec", with the year when it is not now's.
func (x *texts) shortDate(t, now time.Time) string {
	s := strconv.Itoa(t.Day()) + " " + x.months[t.Month()-1]
	if t.Year() != now.Year() {
		s += " " + strconv.Itoa(t.Year())
	}
	return s
}

// dayOf names the day of t: today, tomorrow, else "Fri, 12 Dec" (t and now in the person's zone).
func (x *texts) dayOf(t, now time.Time) string {
	d, today := civilDay(t), civilDay(now)
	switch {
	case d.Equal(today):
		return x.dayToday
	case d.Equal(today.AddDate(0, 0, 1)):
		return x.dayTomorrow
	}
	return x.weekdays[t.Weekday()] + ", " + x.shortDate(t, now)
}

// when is a one-off's date and time: "Fri, 12 Dec, 09:00", "today, 09:00".
func (x *texts) when(t, now time.Time) string { return x.dayOf(t, now) + ", " + clock(t) }

// dayMonth is the day of t without a year: "18 Dec".
func (x *texts) dayMonth(t time.Time) string {
	return strconv.Itoa(t.Day()) + " " + x.months[t.Month()-1]
}

// capital upper-cases the first letter of s: a phrase on a row starts a sentence.
func capital(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

// rowWhen is the one phrase of a row's time, day first, in sentence case (t and now in the person's zone):
//
//	today: "19:00"; tomorrow: "Tomorrow, 19:00"; within a week: "Fri, 18 Dec, 19:00"; later: "1 Mar, 19:00",
//	with the year when it is not now's: "1 Mar 2027, 19:00".
//
// A time that has gone by is told the same way backwards, for the rows of what rang: "Yesterday, 15:10", "Mon, 15:10"
// within the week, else "14 Dec, 15:10".
func (x *texts) rowWhen(t, now time.Time) string {
	d, today := civilDay(t), civilDay(now)
	var day string
	switch {
	case d.Equal(today):
		return clock(t)
	case d.Equal(today.AddDate(0, 0, 1)):
		day = x.dayTomorrow
	case d.Equal(today.AddDate(0, 0, -1)):
		day = x.dayYesterday
	case d.After(today) && !d.After(today.AddDate(0, 0, soonDays)):
		day = x.weekdays[t.Weekday()] + ", " + x.dayMonth(t)
	case d.Before(today) && !d.Before(today.AddDate(0, 0, -soonDays+1)):
		day = x.weekdays[t.Weekday()]
	default:
		day = x.shortDate(t, now)
	}
	return capital(day) + ", " + clock(t)
}

// lastCall is the time of a call for the page's fact: "Today, 15:10", "Yesterday, 15:10", else "Mon, 14 Dec, 15:10".
func (x *texts) lastCall(t, now time.Time) string {
	d, today := civilDay(t), civilDay(now)
	switch {
	case d.Equal(today):
		return capital(x.dayToday) + ", " + clock(t)
	case d.Equal(today.AddDate(0, 0, -1)):
		return capital(x.dayYesterday) + ", " + clock(t)
	}
	return capital(x.weekdays[t.Weekday()]+", "+x.shortDate(t, now)) + ", " + clock(t)
}

func civilDay(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
}

// repeat is a repeating schedule in words of the language, with its time of day: "every weekday at 07:30". A rule
// beyond these words (numbered weekdays of a month, a count, an end) keeps the English phrase.
func (x *texts) repeat(p schedule.Parsed) string {
	at := fmt.Sprintf(x.at, p.S.Time)
	r := p.Rule
	if r.Count > 0 || r.Until != nil {
		return p.Phrase() + at
	}
	start := time.UnixMilli(p.S.Start).In(p.Loc)
	days := func(by []schedule.DayNum) (string, bool) {
		var names []string
		for _, d := range sortedWeek(by) {
			if d.N != 0 {
				return "", false
			}
			names = append(names, x.weekdays[d.Day])
		}
		return strings.Join(names, ", "), true
	}
	switch r.Freq {
	case schedule.Daily:
		if len(r.ByDay) == 0 {
			if r.Interval == 1 {
				return x.everyDay + at
			}
			return fmt.Sprintf(x.everyNDays, r.Interval) + at
		}
		if r.Interval == 1 {
			return x.weekdaysPhrase(r.ByDay, days) + at
		}
	case schedule.Weekly:
		by := r.ByDay
		if len(by) == 0 {
			by = []schedule.DayNum{{Day: start.Weekday()}}
		}
		if r.Interval == 1 {
			return x.weekdaysPhrase(by, days) + at
		}
		if list, ok := days(by); ok {
			return fmt.Sprintf(x.everyNWeeks, r.Interval, list) + at
		}
	case schedule.Monthly:
		if len(r.ByDay) > 0 {
			break
		}
		mdays := r.ByMonthDay
		if len(mdays) == 0 {
			mdays = []int{start.Day()}
		}
		var parts []string
		for _, d := range mdays {
			switch {
			case d > 0:
				parts = append(parts, strconv.Itoa(d))
			case d == -1:
				parts = append(parts, x.lastDay)
			default:
				return p.Phrase() + at
			}
		}
		if r.Interval == 1 {
			return fmt.Sprintf(x.monthly, strings.Join(parts, ", ")) + at
		}
		return fmt.Sprintf(x.everyNMonths, r.Interval, strings.Join(parts, ", ")) + at
	case schedule.Yearly:
		if r.Interval == 1 {
			return fmt.Sprintf(x.yearly, strconv.Itoa(start.Day())+" "+x.months[start.Month()-1]) + at
		}
	}
	return p.Phrase() + at
}

// weekdaysPhrase is a weekly set of days: every day, weekdays, weekends, or the days themselves.
func (x *texts) weekdaysPhrase(by []schedule.DayNum, days func([]schedule.DayNum) (string, bool)) string {
	set := map[time.Weekday]bool{}
	for _, d := range by {
		set[d.Day] = true
	}
	workdays := set[time.Monday] && set[time.Tuesday] && set[time.Wednesday] && set[time.Thursday] && set[time.Friday]
	weekend := set[time.Saturday] && set[time.Sunday]
	switch {
	case len(set) == 7:
		return x.everyDay
	case len(set) == 5 && workdays:
		return x.workdays
	case len(set) == 2 && weekend:
		return x.weekends
	}
	list, _ := days(by)
	return fmt.Sprintf(x.weekly, list)
}

// sortedWeek is the days Monday first.
func sortedWeek(by []schedule.DayNum) []schedule.DayNum {
	out := make([]schedule.DayNum, 0, len(by))
	for _, wd := range []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday,
		time.Saturday, time.Sunday} {
		for _, d := range by {
			if d.Day == wd {
				out = append(out, d)
			}
		}
	}
	return out
}

// repeatBare is a repeating schedule in words without its time of day: "every weekday".
func (x *texts) repeatBare(p schedule.Parsed) string {
	return strings.TrimSuffix(x.repeat(p), fmt.Sprintf(x.at, p.S.Time))
}
