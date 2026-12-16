package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/schedule"
)

// tab is the person's tab, checked with the hub's own parser.
func (r *rig) tab(t *testing.T, c Caller, lang string) contract.TabDocument {
	t.Helper()
	doc, err := r.s.Tab(context.Background(), c, lang)
	require.NoError(t, err)
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	_, err = contract.ParseTabDocument(raw)
	require.NoError(t, err, "the hub takes it")
	return doc
}

// row finds a row of the tab by section and reminder.
func row(t *testing.T, doc contract.TabDocument, section, id string) contract.TabRow {
	t.Helper()
	for _, s := range doc.Sections {
		if s.ID != section {
			continue
		}
		for _, r := range s.Rows {
			if r.ID == id {
				return r
			}
		}
	}
	t.Fatalf("no row %s in %s", id, section)
	return contract.TabRow{}
}

func actions(r contract.TabRow) []string {
	var out []string
	for _, a := range r.Actions {
		out = append(out, a.ID)
	}
	return out
}

func sectionTitles(doc contract.TabDocument) []string {
	var out []string
	for _, s := range doc.Sections {
		out = append(out, s.Title)
	}
	return out
}

func TestTheTab(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00") // a Wednesday
	ctx := context.Background()
	r.seeAll(t)
	add := func(c Caller, in Input) View {
		t.Helper()
		v, err := r.s.Create(ctx, c, in)
		require.NoError(t, err)
		return v
	}
	dentist := add(alice, Input{Title: ptr("Dentist"), Emoji: ptr("🦷"), Schedule: onceAt(t, "2026-12-09 18:00")})
	gift := add(alice, Input{Title: ptr("Gift"), Alert: ptr(AlertNone), Schedule: onceAt(t, "2026-12-12 09:00")})
	passport := add(alice, Input{Title: ptr("Passport"), Schedule: onceAt(t, "2027-01-20 09:00")})
	stretch := add(alice, Input{Title: ptr("Stretch"),
		Schedule: &schedule.Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR", Time: "07:30"}})
	plants := add(alice, Input{Title: ptr("Plants"), Status: ptr("paused"),
		Schedule: &schedule.Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=WEEKLY;BYDAY=SA", Time: "10:00"}})
	kids := add(alice, Input{Title: ptr("Pick up the kids"), Schedule: onceAt(t, "2026-12-10 16:00"),
		Recipients: &[]string{alice.Sub, bob.Sub}})
	forBob := add(alice, Input{Title: ptr("Call the plumber"), Schedule: onceAt(t, "2026-12-11 12:00"),
		Recipients: &[]string{bob.Sub}})
	tea := add(alice, Input{Title: ptr("Tea"), Schedule: onceAt(t, "2026-12-09 09:50")})
	gone := add(alice, Input{Title: ptr("Bins"), Schedule: onceAt(t, "2026-12-09 09:55")})

	// Tea rings at 09:50 and is answered; the bins' call is not delivered: Alice has no device.
	r.clock.Set(local(t, "2026-12-09 09:50"))
	r.tick(t)
	r.clock.Set(local(t, "2026-12-09 09:51"))
	require.NoError(t, r.s.Result(ctx, alice, contract.NotifyResult{ID: r.take(t)[0].ID, State: contract.ResultAnswered, Device: "iPhone"}))
	r.clock.Set(local(t, "2026-12-09 09:55"))
	r.tick(t)
	r.result(t, r.take(t)[0], contract.ResultNoDevices)
	r.clock.Set(local(t, "2026-12-09 10:00"))

	doc := r.tab(t, alice, "ru")
	assert.Equal(t, "Напоминания", doc.Title)
	assert.Equal(t, TabRefresh, doc.RefreshAfter)
	assert.Equal(t, &contract.TabEmpty{Title: "Напоминаний нет", Text: "Попросите ассистента: «напомни мне…»"}, doc.Empty)
	assert.Equal(t, []string{"Сегодня", "Скоро", "Позже", "Повторяются", "На паузе", "Недавно"}, sectionTitles(doc))
	assert.Equal(t, []contract.TabAction{{ID: ActionAdd, Title: "Добавить", Form: FormNewReminder, Icon: "plus"}}, doc.Actions,
		"the document's Add opens the form")

	got := row(t, doc, SectionToday, dentist.ID)
	you := contract.TabPerson{ID: alice.Sub, Name: "Вы", Initial: "A", Me: true}
	assert.Equal(t, contract.TabRow{ID: dentist.ID, Title: "Dentist", Emoji: "🦷", Detail: "18:00",
		Page: true, // no day for today, no badge for a plain call, no people when it is for the viewer alone
		Actions: []contract.TabAction{{ID: ActionDone, Title: "Готово", Icon: "checkmark"}, {ID: ActionPause, Title: "Пауза", Icon: "pause"},
			{ID: ActionEdit, Title: "Изменить", Form: FormEditReminder, Icon: "pencil"},
			{ID: ActionDelete, Title: "Удалить", Style: contract.ActionDestructive, Confirm: "Удалить напоминание?",
				Icon: "trash"}}}, got)

	got = row(t, doc, SectionSoon, gift.ID)
	assert.Empty(t, got.Subtitle)
	assert.Equal(t, "Сб, 12 дек, 09:00", got.Detail)
	assert.Equal(t, &contract.TabBadge{Text: "тихо", Tone: contract.ToneNeutral}, got.Badge)
	got = row(t, doc, SectionSoon, kids.ID)
	assert.Empty(t, got.Subtitle)
	assert.Equal(t, "Завтра, 16:00", got.Detail)
	assert.Equal(t, []contract.TabPerson{you, {ID: bob.Sub, Name: "Даша"}}, got.People, "the viewer first, in their word")
	got = row(t, doc, SectionSoon, forBob.ID)
	assert.Equal(t, "Пт, 11 дек, 12:00", got.Detail)
	assert.Equal(t, []contract.TabPerson{{ID: bob.Sub, Name: "Даша"}}, got.People, "made only for Bob")
	got = row(t, doc, SectionLater, passport.ID)
	assert.Empty(t, got.Subtitle)
	assert.Equal(t, "20 янв 2027, 09:00", got.Detail)
	got = row(t, doc, SectionRepeating, stretch.ID)
	assert.Equal(t, "по будням", got.Subtitle)
	assert.Equal(t, "07:30", got.Detail, "the time is not said twice")
	got = row(t, doc, SectionPaused, plants.ID)
	assert.Equal(t, "еженедельно: сб", got.Subtitle)
	assert.Equal(t, "10:00", got.Detail)
	assert.Equal(t, []string{ActionResume, ActionEdit, ActionDelete}, actions(got), "a repeat is edited too")
	assert.True(t, got.Page)
	assert.Nil(t, got.Badge)

	// Recent: what rang, newest first.
	var recent []string
	for _, s := range doc.Sections {
		if s.ID == SectionRecent {
			for _, x := range s.Rows {
				recent = append(recent, x.ID)
			}
		}
	}
	assert.Equal(t, []string{gone.ID, tea.ID}, recent)
	got = row(t, doc, SectionRecent, tea.ID)
	assert.Empty(t, got.Subtitle, "heard is the calm default; the device is on the page")
	assert.Equal(t, "09:50", got.Detail)
	assert.Nil(t, got.Badge)
	assert.Equal(t, []string{ActionSnooze, ActionDelete}, actions(got), "it rang 10 minutes ago: it may be snoozed")
	got = row(t, doc, SectionRecent, gone.ID)
	assert.Equal(t, "нет устройств", got.Subtitle)
	assert.Equal(t, &contract.TabBadge{Text: "не дозвонились", Tone: contract.ToneDanger}, got.Badge)

	// Bob sees what is his: the shared one and the one made for him, with Alice named, and nothing else.
	doc = r.tab(t, bob, "en")
	assert.Equal(t, []string{"Soon"}, sectionTitles(doc))
	require.Len(t, doc.Sections[0].Rows, 2)
	assert.Equal(t, "Tomorrow, 16:00", row(t, doc, SectionSoon, kids.ID).Detail)
	assert.Equal(t, []contract.TabPerson{{ID: bob.Sub, Name: "You", Initial: "Д", Me: true}, {ID: alice.Sub, Name: "Alice"}},
		row(t, doc, SectionSoon, kids.ID).People)
	assert.Equal(t, "Fri, 11 Dec, 12:00", row(t, doc, SectionSoon, forBob.ID).Detail)
	assert.Equal(t, []string{ActionDone, ActionPause, ActionEdit, ActionDelete}, actions(row(t, doc, SectionSoon, forBob.ID)),
		"a recipient may do what the owner may")

	// Carol, of the family, sees nothing: the empty state.
	doc = r.tab(t, carol, "pl")
	assert.Empty(t, doc.Sections)
	assert.Equal(t, "Brak przypomnień", doc.Empty.Title)

	// An hour later Tea may no longer be snoozed from the tab.
	r.clock.Set(local(t, "2026-12-09 11:00"))
	assert.Equal(t, []string{ActionDelete}, actions(row(t, r.tab(t, alice, "ru"), SectionRecent, tea.ID)))
}

// The tab is in the viewer's zone: a reminder at 03:00 in Warsaw is tonight's 21:00 in New York.
func TestTheTabIsInTheViewersZone(t *testing.T) {
	r := newRig(t, "2026-12-09 10:00")
	ctx := context.Background()
	r.seeAll(t)
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("Night call"), Schedule: onceAt(t, "2026-12-10 03:00"),
		Recipients: &[]string{alice.Sub, bob.Sub}})
	require.NoError(t, err)
	require.NoError(t, r.s.SetZone(ctx, bob, "America/New_York"))
	got := row(t, r.tab(t, alice, "en"), SectionSoon, v.ID)
	assert.Empty(t, got.Subtitle)
	assert.Equal(t, "Tomorrow, 03:00", got.Detail)
	got = row(t, r.tab(t, bob, "en"), SectionToday, v.ID)
	assert.Empty(t, got.Subtitle)
	assert.Equal(t, "21:00", got.Detail)
}

func TestTheTabSpeaksTheLanguage(t *testing.T) {
	r := newRig(t, "2026-12-09 10:00")
	ctx := context.Background()
	_, err := r.s.Create(ctx, alice, Input{Title: ptr("x"), Schedule: onceAt(t, "2026-12-09 18:00")})
	require.NoError(t, err)
	_, err = r.s.Create(ctx, alice, Input{Title: ptr("y"),
		Schedule: &schedule.Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY", Time: "08:00"}})
	require.NoError(t, err)
	for lang, want := range map[string][]string{
		"ru":    {"Напоминания", "Сегодня", "Повторяются", "Готово", "каждый день"},
		"ru-RU": {"Напоминания", "Сегодня", "Повторяются", "Готово", "каждый день"},
		"uk":    {"Нагадування", "Сьогодні", "Повторюються", "Готово", "щодня"},
		"pl":    {"Przypomnienia", "Dziś", "Powtarzane", "Gotowe", "codziennie"},
		"en":    {"Reminders", "Today", "Repeating", "Done", "every day"},
		"de":    {"Reminders", "Today", "Repeating", "Done", "every day"},
		"":      {"Reminders", "Today", "Repeating", "Done", "every day"},
	} {
		doc := r.tab(t, alice, lang)
		assert.Equal(t, want[0], doc.Title, lang)
		assert.Equal(t, want[1:3], sectionTitles(doc), lang)
		assert.Equal(t, want[3], doc.Sections[0].Rows[0].Actions[0].Title, lang)
		assert.Equal(t, want[4], doc.Sections[1].Rows[0].Subtitle, lang)
	}
}

func TestRepeatPhrases(t *testing.T) {
	ru, en := textsFor("ru"), textsFor("en")
	start := local(t, "2026-12-09 00:00").UnixMilli() // a Wednesday, the 9th
	for rule, want := range map[string][2]string{
		"FREQ=DAILY":                             {"каждый день в 07:30", "every day at 07:30"},
		"FREQ=DAILY;INTERVAL=3":                  {"раз в 3 дн. в 07:30", "every 3 days at 07:30"},
		"FREQ=WEEKLY;BYDAY=SA,SU":                {"по выходным в 07:30", "every weekend at 07:30"},
		"FREQ=WEEKLY;BYDAY=SU,MO,TU,WE,TH,FR,SA": {"каждый день в 07:30", "every day at 07:30"},
		"FREQ=WEEKLY;BYDAY=FR,MO":                {"еженедельно: пн, пт в 07:30", "every Mon, Fri at 07:30"},
		"FREQ=WEEKLY":                            {"еженедельно: ср в 07:30", "every Wed at 07:30"},
		"FREQ=WEEKLY;INTERVAL=2;BYDAY=TU":        {"раз в 2 нед.: вт в 07:30", "every 2 weeks on Tue at 07:30"},
		"FREQ=MONTHLY;BYMONTHDAY=1,-1":           {"ежемесячно: 1, последний день в 07:30", "monthly on the 1, last day at 07:30"},
		"FREQ=MONTHLY":                           {"ежемесячно: 9 в 07:30", "monthly on the 9 at 07:30"},
		"FREQ=MONTHLY;INTERVAL=3":                {"раз в 3 мес.: 9 в 07:30", "every 3 months on the 9 at 07:30"},
		"FREQ=YEARLY":                            {"ежегодно, 9 дек в 07:30", "every year on 9 Dec at 07:30"},
		"FREQ=MONTHLY;BYDAY=1MO":                 {"Every month on the 1st Mon в 07:30", "Every month on the 1st Mon at 07:30"},
		"FREQ=DAILY;COUNT=3":                     {"Every day, 3 times в 07:30", "Every day, 3 times at 07:30"},
	} {
		p, err := schedule.Parse(schedule.Schedule{Zone: "Europe/Warsaw", RRule: rule, Time: "07:30", Start: start})
		require.NoError(t, err, rule)
		assert.Equal(t, want[0], ru.repeat(p), rule)
		assert.Equal(t, want[1], en.repeat(p), rule)
	}
}

func TestTabActions(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()
	r.seeAll(t)
	act := func(c Caller, section, id, action string) (contract.TabActionResult, error) {
		return r.s.TabAction(ctx, c, "ru", contract.TabActionRequest{Section: section, Row: id, Action: action})
	}
	refused := func(t *testing.T, err error, status int, msg string) {
		t.Helper()
		var e *TabRefusal
		require.ErrorAs(t, err, &e)
		assert.Equal(t, status, e.Status)
		assert.Equal(t, msg, e.Message)
	}
	once, err := r.s.Create(ctx, alice, Input{Title: ptr("Oven"), Schedule: onceAt(t, "2026-12-09 09:30"),
		Recipients: &[]string{alice.Sub, bob.Sub}})
	require.NoError(t, err)

	// Pause, and the answer is the document as it is now.
	res, err := act(alice, SectionToday, once.ID, ActionPause)
	require.NoError(t, err)
	assert.Equal(t, "На паузе", res.Toast)
	require.NotNil(t, res.Document)
	row(t, *res.Document, SectionPaused, once.ID)
	_, err = act(alice, SectionToday, once.ID, ActionPause)
	refused(t, err, http.StatusConflict, "Это действие уже недоступно. Обновите вкладку.")
	_, err = act(carol, SectionPaused, once.ID, ActionResume)
	refused(t, err, http.StatusNotFound, "Этого напоминания больше нет.")
	_, err = act(alice, SectionPaused, once.ID, "explode")
	refused(t, err, http.StatusConflict, "Это действие уже недоступно. Обновите вкладку.")

	// Bob, a recipient, resumes it; it rings at 09:30; Alice snoozes her call from the tab, Bob's goes on.
	res, err = act(bob, SectionPaused, once.ID, ActionResume)
	require.NoError(t, err)
	assert.Equal(t, "Продолжено", res.Toast)
	r.clock.Set(local(t, "2026-12-09 09:30"))
	r.tick(t)
	calls := byPerson(r.take(t))
	require.Len(t, calls, 2)
	doc := r.tab(t, alice, "ru")
	got := row(t, doc, SectionRecent, once.ID)
	assert.Equal(t, []string{ActionSnooze, ActionDelete}, actions(got))
	assert.Nil(t, got.Badge, "no call badge: the subtitle says it rings")
	assert.Empty(t, got.Subtitle, "its own ringing call is the news itself")
	res, err = act(alice, SectionRecent, once.ID, ActionSnooze)
	require.NoError(t, err)
	assert.Equal(t, "Отложено на 10 минут", res.Toast)
	got = row(t, *res.Document, SectionToday, once.ID)
	assert.Equal(t, &contract.TabBadge{Text: "отложено", Tone: contract.ToneWarning}, got.Badge)
	assert.Equal(t, "snoozed", r.run(t, calls[alice.Sub]).State)
	assert.Equal(t, "ringing", r.run(t, calls[bob.Sub]).State)
	got = row(t, *res.Document, SectionRecent, once.ID)
	assert.Equal(t, "на 10 мин", got.Subtitle)

	// The owner who is not a recipient has nothing to snooze, even while it rings the others.
	forBob, err := r.s.Create(ctx, alice, Input{Title: ptr("For Dasha"), Schedule: onceAt(t, "2026-12-09 09:45"),
		Recipients: &[]string{bob.Sub}})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-09 09:45"))
	r.tick(t)
	assert.NotContains(t, actions(row(t, r.tab(t, alice, "ru"), SectionRecent, forBob.ID)), ActionSnooze)
	assert.Contains(t, actions(row(t, r.tab(t, bob, "ru"), SectionRecent, forBob.ID)), ActionSnooze)

	// Done finishes a one-off; delete removes it for everyone.
	tomorrow, err := r.s.Create(ctx, alice, Input{Title: ptr("Tomorrow"), Schedule: onceAt(t, "2026-12-10 09:00")})
	require.NoError(t, err)
	res, err = act(alice, SectionSoon, tomorrow.ID, ActionDone)
	require.NoError(t, err)
	assert.Equal(t, "Готово", res.Toast)
	assert.Empty(t, row(t, *res.Document, SectionRecent, tomorrow.ID).Subtitle)
	res, err = act(bob, SectionRecent, forBob.ID, ActionDelete)
	require.NoError(t, err)
	assert.Equal(t, "Удалено", res.Toast)
	_, err = r.s.Get(ctx, alice, forBob.ID)
	require.ErrorIs(t, err, ErrNotFound)

	// A paused one-off whose time has passed: resume is offered, and refused in words.
	late, err := r.s.Create(ctx, alice, Input{Title: ptr("Late"), Schedule: onceAt(t, "2026-12-09 10:00")})
	require.NoError(t, err)
	_, err = act(alice, SectionToday, late.ID, ActionPause)
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-09 10:30"))
	_, err = act(alice, SectionPaused, late.ID, ActionResume)
	refused(t, err, http.StatusUnprocessableEntity, "Его время прошло: попросите ассистента задать новое.")
}

// A row's emoji is the hub's kind of emoji, or it goes before the title; the title is cleaned as the hub cleans it.
func TestTheRowHead(t *testing.T) {
	assert.Equal(t, contract.TabRow{ID: "r", Title: "x", Emoji: "🎒"}, head(View{ID: "r", Title: "x", Emoji: "🎒"}, "R"))
	assert.Equal(t, contract.TabRow{ID: "r", Title: ":) x"}, head(View{ID: "r", Title: "x", Emoji: ":)"}, "R"))
	family := "👨‍👩‍👧‍👦"
	assert.Equal(t, contract.TabRow{ID: "r", Title: family + " x"}, head(View{ID: "r", Title: "x", Emoji: family}, "R"), "more than 16 bytes")
	zwsp, rlo := string(rune(0x200B)), string(rune(0x202E))
	assert.Equal(t, contract.TabRow{ID: "r", Title: "R"}, head(View{ID: "r", Title: zwsp}, "R"), "nothing visible: untitled")
	assert.Equal(t, contract.TabRow{ID: "r", Title: "x"}, head(View{ID: "r", Title: "x", Emoji: rlo}, "R"), "a bidi control is no emoji")
}

// A tab stays within the hub's 256 KiB: rows are left out from the bottom up, and the section says how many.
func TestTheTabFitsTheHubsBound(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()
	wide := strings.Repeat(string(rune(0x1D49C)), MaxTitle) // 200 characters of four bytes each
	for i := range 300 {
		_, err := r.s.Create(ctx, alice, Input{Title: ptr(wide), Schedule: &schedule.Schedule{Zone: "Europe/Warsaw",
			Once: local(t, "2026-12-20 10:00").Add(time.Duration(i) * time.Minute).UnixMilli()}})
		require.NoError(t, err)
	}
	doc := r.tab(t, alice, "en")
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(raw), contract.TabMaxDocumentBytes)
	require.Len(t, doc.Sections, 1)
	shown := len(doc.Sections[0].Rows)
	assert.Less(t, shown, 300)
	assert.Positive(t, shown)
	assert.Equal(t, fmt.Sprintf("%d more: your assistant shows the full list.", 300-shown), doc.Sections[0].Footer)
	assert.Equal(t, "20 Dec, 10:00", doc.Sections[0].Rows[0].Detail, "the first rows stay")
}
