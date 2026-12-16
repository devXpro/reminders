package core

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/schedule"
	"github.com/devXpro/reminders/internal/store"
)

// The one phrase of a row's time: day first, sentence case, in the person's zone and language, also across the turn of
// the year.
func TestTheRowsTimePhrase(t *testing.T) {
	loc := local(t, "2026-12-30 10:00").Location()
	at := func(s string) time.Time { return local(t, s).In(loc) }
	now := at("2026-12-30 10:00") // a Wednesday
	for _, c := range []struct {
		when, en, ru, pl string
	}{
		// What is to come.
		{"2026-12-30 19:00", "19:00", "19:00", "19:00"},
		{"2026-12-30 09:00", "09:00", "09:00", "09:00"},
		{"2026-12-31 19:00", "Tomorrow, 19:00", "Завтра, 19:00", "Jutro, 19:00"},
		{"2027-01-02 19:00", "Sat, 2 Jan, 19:00", "Сб, 2 янв, 19:00", "Sob., 2 sty, 19:00"},
		{"2027-01-06 07:30", "Wed, 6 Jan, 07:30", "Ср, 6 янв, 07:30", "Śr., 6 sty, 07:30"},
		{"2027-01-07 19:00", "7 Jan 2027, 19:00", "7 янв 2027, 19:00", "7 sty 2027, 19:00"},
		{"2027-03-01 19:00", "1 Mar 2027, 19:00", "1 мар 2027, 19:00", "1 mar 2027, 19:00"},
		// What went by.
		{"2026-12-29 15:10", "Yesterday, 15:10", "Вчера, 15:10", "Wczoraj, 15:10"},
		{"2026-12-28 15:10", "Mon, 15:10", "Пн, 15:10", "Pon., 15:10"},
		{"2026-12-24 15:10", "Thu, 15:10", "Чт, 15:10", "Czw., 15:10"},
		{"2026-12-23 15:10", "23 Dec, 15:10", "23 дек, 15:10", "23 gru, 15:10"},
	} {
		tm := at(c.when)
		assert.Equal(t, c.en, english.rowWhen(tm, now), c.when+" en")
		assert.Equal(t, c.ru, russian.rowWhen(tm, now), c.when+" ru")
		assert.Equal(t, c.pl, polish.rowWhen(tm, now), c.when+" pl")
	}

	// The first days of a year, looking back across the turn.
	now = at("2027-01-02 10:00")
	for when, want := range map[string]string{
		"2027-01-01 15:10": "Yesterday, 15:10",
		"2026-12-31 15:10": "Thu, 15:10",
		"2026-12-27 15:10": "Sun, 15:10",
		"2026-12-26 15:10": "26 Dec 2026, 15:10",
	} {
		assert.Equal(t, want, english.rowWhen(at(when), now), when)
	}
	assert.Equal(t, "Today, 15:10", english.lastCall(at("2027-01-02 15:10"), now))
	assert.Equal(t, "Yesterday, 15:10", english.lastCall(at("2027-01-01 15:10"), now))
	assert.Equal(t, "Mon, 14 Dec 2026, 15:10", english.lastCall(at("2026-12-14 15:10"), now))
	assert.Equal(t, "Пн, 14 дек 2026, 15:10", russian.lastCall(at("2026-12-14 15:10"), now))
}

// The phrase reaches every kind of row: a one-off of each distance, a repeat (its own words), a paused one.
func TestTheTabsTimePhrases(t *testing.T) {
	r := newRig(t, "2026-12-30 10:00")
	ctx := context.Background()
	r.seeAll(t)
	mk := func(title, when string) View {
		t.Helper()
		v, err := r.s.Create(ctx, alice, Input{Title: ptr(title), Schedule: onceAt(t, when)})
		require.NoError(t, err)
		return v
	}
	today, tomorrow := mk("a", "2026-12-30 19:00"), mk("b", "2026-12-31 19:00")
	week, nextYear := mk("c", "2027-01-04 19:00"), mk("d", "2027-03-01 19:00")
	paused := mk("e", "2027-01-05 08:00")
	_, err := r.s.Action(ctx, alice, paused.ID, "pause", 0)
	require.NoError(t, err)
	repeat, err := r.s.Create(ctx, alice, Input{Title: ptr("f"), Schedule: &schedule.Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY", Time: "09:00"}})
	require.NoError(t, err)

	doc := r.tab(t, alice, "ru")
	for _, c := range []struct {
		section, id, detail string
	}{
		{SectionToday, today.ID, "19:00"},
		{SectionSoon, tomorrow.ID, "Завтра, 19:00"},
		{SectionSoon, week.ID, "Пн, 4 янв, 19:00"},
		{SectionLater, nextYear.ID, "1 мар 2027, 19:00"},
		{SectionPaused, paused.ID, "Вт, 5 янв, 08:00"},
	} {
		got := row(t, doc, c.section, c.id)
		assert.Equal(t, c.detail, got.Detail, c.id)
		assert.Empty(t, got.Subtitle, c.id)
	}
	got := row(t, doc, SectionRepeating, repeat.ID)
	assert.Equal(t, "09:00", got.Detail)
	assert.Equal(t, "каждый день", got.Subtitle)
}

// A row shows people only when the reminder is not for the viewer alone; the circle carries the viewer's own initial.
func TestPeopleOnRows(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()
	r.seeAll(t)
	mk := func(c Caller, title string, who ...string) View {
		t.Helper()
		v, err := r.s.Create(ctx, c, Input{Title: ptr(title), Schedule: onceAt(t, "2026-12-09 18:00"), Recipients: &who})
		require.NoError(t, err)
		return v
	}
	own := mk(alice, "own", alice.Sub)
	shared := mk(alice, "shared", alice.Sub, bob.Sub)
	forBob := mk(alice, "for bob", bob.Sub)
	twice := mk(alice, "twice", alice.Sub, alice.Sub)

	doc := r.tab(t, alice, "en")
	assert.Empty(t, row(t, doc, SectionToday, own.ID).People, "only you: nobody to name")
	assert.Empty(t, row(t, doc, SectionToday, twice.ID).People, "the same person twice is still only you")
	assert.Equal(t, []contract.TabPerson{{ID: alice.Sub, Name: "You", Initial: "A", Me: true}, {ID: bob.Sub, Name: "Даша"}},
		row(t, doc, SectionToday, shared.ID).People, "shared: everyone, the viewer first with the initial of their own name")
	assert.Equal(t, []contract.TabPerson{{ID: bob.Sub, Name: "Даша"}}, row(t, doc, SectionToday, forBob.ID).People,
		"made for someone else: just them")

	// Bob sees the same shared row from his side: his own name's letter, not the word's.
	doc = r.tab(t, bob, "ru")
	assert.Equal(t, []contract.TabPerson{{ID: bob.Sub, Name: "Вы", Initial: "Д", Me: true}, {ID: alice.Sub, Name: "Alice"}},
		row(t, doc, SectionToday, shared.ID).People)
	assert.Empty(t, row(t, doc, SectionToday, forBob.ID).People, "made for Dasha alone: for the viewer alone, from her side")

	// A page keeps listing every recipient, the viewer included, even when the row says nothing.
	p := r.page(t, alice, "ru", SectionToday, own.ID)
	assert.Equal(t, []contract.TabPerson{{ID: alice.Sub, Name: "Вы", Initial: "A", Me: true}},
		block(t, p, contract.BlockPeople).People)
}

func TestTheViewersInitial(t *testing.T) {
	for name, want := range map[string]string{
		"Alice": "A", "alice": "A", "Даша": "Д", "даша": "Д", "  Ola": "O", "Émile": "É", "Łukasz": "Ł",
		"Éva":       "É", // a letter and its combining accent
		"🇵🇱 Poland": "🇵🇱", "👩‍👧 Family": "👩‍👧", "": "",
	} {
		got := initialOf(name)
		assert.Equal(t, want, got, name)
		if got != "" {
			_, err := contract.ParseTabDocument([]byte(fmt.Sprintf(
				`{"version":1,"sections":[{"id":"s","title":"s","rows":[{"id":"r","title":"t","people":[{"id":"p","name":"N","initial":%q}]}]}]}`, got)))
			assert.NoError(t, err, "the hub takes it: "+name)
		}
	}
	long := "🧑🏽‍🤝‍🧑🏿‍👩‍👩‍👧‍👦‍👨‍👨‍👦‍👦 x" // a sequence beyond what the hub takes as one character
	assert.LessOrEqual(t, len(initialOf(long)), 16)
}

// A row of "recent" says only what is worth saying, with the name of whoever's call it was; never the device.
func TestRecentSubtitles(t *testing.T) {
	r := newRig(t, "2026-12-09 12:00")
	ctx := context.Background()
	r.seeAll(t)
	n := 0
	// recentRow makes a reminder for the recipients and gives it a run, 30 minutes ago, of the person's.
	recentRow := func(viewer Caller, lang string, who []string, run store.Run) contract.TabRow {
		t.Helper()
		n++
		v, err := r.s.Create(ctx, alice, Input{Title: ptr(fmt.Sprintf("r%d", n)), Schedule: onceAt(t, "2026-12-20 20:00"),
			Recipients: &who})
		require.NoError(t, err)
		run.ID, run.Acc, run.Reminder = fmt.Sprintf("hub:%s:1:%s", v.ID, run.Owner), alice.Acc, v.ID
		run.At = local(t, "2026-12-09 11:30").UnixMilli()
		require.NoError(t, r.st.InsertRun(ctx, run))
		return row(t, r.tab(t, viewer, lang), SectionRecent, v.ID)
	}
	mine, hers := []string{alice.Sub}, []string{bob.Sub}
	for _, c := range []struct {
		name   string
		run    store.Run
		own    string // the viewer's own run
		other  string // someone else's
		badge  string
		device string
	}{
		{"ringing", store.Run{State: store.RunRinging}, "", "Даша", "", ""},
		{"heard", store.Run{State: store.RunHeard, ByDevice: "Apple Watch"}, "", "Даша: heard", "", "Apple Watch"},
		{"silent", store.Run{State: store.RunSilent}, "", "Даша", "", ""},
		{"snoozed", store.Run{State: store.RunSnoozed, Minutes: 10}, "for 10 min", "Даша: for 10 min", "snoozed", ""},
		{"declined", store.Run{State: store.RunDeclined}, "You declined", "Даша: declined", "", ""},
		{"nobody answered", store.Run{State: store.RunUnheard}, "", "Даша", "not reached", ""},
		{"no devices", store.Run{State: store.RunUnheard, Reason: "no_devices"}, "no devices", "Даша: no devices", "not reached", ""},
		{"refused", store.Run{State: store.RunUnheard, Reason: "refused:no_access"}, "refused by the hub",
			"Даша: refused by the hub", "not reached", ""},
		{"limited", store.Run{State: store.RunUnheard, Reason: ReasonLimited}, "too many calls", "Даша: too many calls", "not reached", ""},
		{"missed", store.Run{State: store.RunMissed}, "the hub was down", "Даша: the hub was down", "", ""},
	} {
		own, other := c.run, c.run
		own.Owner, other.Owner = alice.Sub, bob.Sub
		got := recentRow(alice, "en", mine, own)
		assert.Equal(t, c.own, got.Subtitle, c.name+", own")
		assert.Equal(t, "11:30", got.Detail, c.name)
		if c.badge == "" {
			assert.Nil(t, got.Badge, c.name)
		} else {
			require.NotNil(t, got.Badge, c.name)
			assert.Equal(t, c.badge, got.Badge.Text, c.name)
		}
		got = recentRow(alice, "en", hers, other)
		assert.Equal(t, c.other, got.Subtitle, c.name+", someone else's")
		assert.NotContains(t, got.Subtitle+got.Detail, "Watch", "the device stays off the list: "+c.name)
	}

	// Russian words, and the day in front of the time.
	r.clock.Set(local(t, "2026-12-10 12:00"))
	got := recentRow(alice, "ru", mine, store.Run{Owner: alice.Sub, State: store.RunDeclined})
	assert.Equal(t, "Вы отклонили", got.Subtitle)
	assert.Equal(t, "Вчера, 11:30", got.Detail, "the run was yesterday")

	// A finished one-off with no run says nothing more.
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("fin"), Schedule: onceAt(t, "2026-12-11 09:00")})
	require.NoError(t, err)
	_, err = r.s.Action(ctx, alice, v.ID, "done", 0)
	require.NoError(t, err)
	got = row(t, r.tab(t, alice, "en"), SectionRecent, v.ID)
	assert.Empty(t, got.Subtitle)
	assert.Equal(t, "12:00", got.Detail)
}

// The page keeps what the list left out: the device of the last call, and who made the reminder.
func TestThePageFacts(t *testing.T) {
	r := newRig(t, "2026-12-14 12:00")
	ctx := context.Background()
	r.seeAll(t)
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("Water"), Schedule: onceAt(t, "2026-12-14 15:10"),
		Recipients: &[]string{alice.Sub, bob.Sub}})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-14 15:10"))
	r.tick(t)
	calls := byPerson(r.take(t))
	r.clock.Set(local(t, "2026-12-14 15:11"))
	require.NoError(t, r.s.Result(ctx, bob, contract.NotifyResult{ID: calls[bob.Sub].ID, State: contract.ResultAnswered, Device: "Apple Watch"}))
	r.clock.Set(local(t, "2026-12-16 09:00")) // a Wednesday: the call was on a Monday

	facts := func(c Caller, lang string) []contract.TabFact {
		return block(t, r.page(t, c, lang, SectionRecent, v.ID), contract.BlockFacts).Facts
	}
	// Bob: his own call, a Monday, answered on the watch; Alice made the reminder.
	assert.Contains(t, facts(bob, "ru"), contract.TabFact{Label: "Последний звонок", Value: "Пн, 14 дек, 15:10 · услышано на Apple Watch"})
	assert.Contains(t, facts(bob, "ru"), contract.TabFact{Label: "Автор", Value: "Alice"})
	assert.Contains(t, facts(bob, "en"), contract.TabFact{Label: "Last call", Value: "Mon, 14 Dec, 15:10 · heard on Apple Watch"})
	assert.Contains(t, facts(bob, "en"), contract.TabFact{Label: "Author", Value: "Alice"})

	// Alice: her call was not answered (no run of hers answered), so she sees it as hers, and she made it herself.
	got := facts(alice, "en")
	assert.Contains(t, got, contract.TabFact{Label: "Last call", Value: "Mon, 14 Dec, 15:10 · ringing now"})
	for _, f := range got {
		assert.NotEqual(t, "Author", f.Label, "the viewer made it: no author line")
	}

	// A reminder that never rang has no last call.
	w, err := r.s.Create(ctx, alice, Input{Title: ptr("New"), Schedule: onceAt(t, "2026-12-17 09:00")})
	require.NoError(t, err)
	for _, f := range block(t, r.page(t, alice, "en", SectionSoon, w.ID), contract.BlockFacts).Facts {
		assert.NotEqual(t, "Last call", f.Label)
	}
}

// Every action of a row and of a page carries the icon of its kind, one of the hub's TabIcons.
func TestActionIcons(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()
	r.seeAll(t)
	_, err := r.s.Create(ctx, alice, Input{Title: ptr("rang"), Schedule: onceAt(t, "2026-12-09 09:05")})
	require.NoError(t, err)
	paused, err := r.s.Create(ctx, alice, Input{Title: ptr("paused"), Schedule: onceAt(t, "2026-12-09 18:00")})
	require.NoError(t, err)
	_, err = r.s.Action(ctx, alice, paused.ID, "pause", 0)
	require.NoError(t, err)
	_, err = r.s.Create(ctx, alice, Input{Title: ptr("plain"), Schedule: onceAt(t, "2026-12-09 19:00")})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-09 09:05"))
	r.tick(t)

	want := map[string]string{ActionDone: "checkmark", ActionSnooze: "alarm", ActionPause: "pause", ActionResume: "play",
		ActionEdit: "pencil", ActionDelete: "trash"}
	seen := map[string]bool{}
	check := func(as ...contract.TabAction) {
		for _, a := range as {
			assert.Equal(t, want[a.ID], a.Icon, a.ID)
			assert.Contains(t, contract.TabIcons, a.Icon)
			seen[a.ID] = true
		}
	}
	doc := r.tab(t, alice, "en")
	for _, s := range doc.Sections {
		for _, row := range s.Rows {
			check(row.Actions...)
			p := r.page(t, alice, "en", s.ID, row.ID)
			check(p.Actions...)
			if p.Edit != nil {
				check(*p.Edit)
			}
		}
	}
	for id := range want {
		assert.True(t, seen[id], id+" is offered somewhere in this tab")
	}
	assert.Equal(t, "plus", doc.Actions[0].Icon)
}

// The reminder's text field tells what the text is for, in the 14 languages of the manifest.
func TestTheTextFieldsHelp(t *testing.T) {
	data, err := os.ReadFile("../../" + contract.ManifestFile)
	require.NoError(t, err)
	m, err := contract.Parse(data)
	require.NoError(t, err)
	langs := make([]string, 0, len(m.Tab.Title))
	for lang := range m.Tab.Title {
		langs = append(langs, lang)
	}
	require.Len(t, langs, 14)
	for name, form := range m.Forms {
		for _, f := range form.Fields {
			if f.Key != "body" {
				continue
			}
			assert.Equal(t, "It's read aloud when you answer the call.", f.Help["en"], name)
			assert.Equal(t, "Его прочитают вслух, когда ответишь на звонок.", f.Help["ru"], name)
			for _, lang := range langs {
				assert.NotEmpty(t, f.Help[lang], name+" "+lang)
			}
			assert.Len(t, f.Help, 14, name)
		}
	}
}
