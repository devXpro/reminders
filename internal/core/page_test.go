package core

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/schedule"
)

// page is the row's page, checked with the hub's own parser against the module's manifest.
func (r *rig) page(t *testing.T, c Caller, lang, section, id string) contract.TabPage {
	t.Helper()
	p, err := r.s.Page(context.Background(), c, lang, section, id)
	require.NoError(t, err)
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	parsed, err := contract.ParseTabPage(raw)
	require.NoError(t, err, "the hub takes it")
	data, err := os.ReadFile("../../" + contract.ManifestFile)
	require.NoError(t, err)
	m, err := contract.Parse(data)
	require.NoError(t, err)
	require.NoError(t, contract.CheckTabPageForms(parsed, m.Forms), "its forms are the manifest's")
	return p
}

func pageActions(p contract.TabPage) []string {
	var out []string
	for _, a := range p.Actions {
		out = append(out, a.ID)
	}
	return out
}

func block(t *testing.T, p contract.TabPage, typ string) contract.TabBlock {
	t.Helper()
	for _, b := range p.Blocks {
		if b.Type == typ {
			return b
		}
	}
	t.Fatalf("no %s block", typ)
	return contract.TabBlock{}
}

func TestThePageOfAOneOff(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()
	r.seeAll(t)
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("Check Dana"), Text: ptr("Did she do the maths?\nAnd pack the bag."),
		Emoji: ptr("👧"), Schedule: onceAt(t, "2026-12-09 21:15"), Recipients: &[]string{alice.Sub, bob.Sub}})
	require.NoError(t, err)

	p := r.page(t, alice, "ru", SectionToday, v.ID)
	assert.Equal(t, "👧", p.Emoji)
	assert.Equal(t, "Check Dana", p.Title)
	assert.Equal(t, "сегодня, 21:15", p.Subtitle)
	assert.Equal(t, &contract.TabBadge{Text: "звонок", Tone: contract.ToneAccent}, p.Badge)
	people := block(t, p, contract.BlockPeople)
	assert.Equal(t, "Для кого", people.Title)
	assert.Equal(t, []contract.TabPerson{{ID: alice.Sub, Name: "Вы", Initial: "A", Me: true}, {ID: bob.Sub, Name: "Даша"}}, people.People)
	text := block(t, p, contract.BlockText)
	assert.Equal(t, "Текст", text.Title)
	assert.Equal(t, "Did she do the maths?\nAnd pack the bag.", text.Text, "line breaks kept")
	facts := block(t, p, contract.BlockFacts)
	assert.Equal(t, "Когда", facts.Title)
	assert.Equal(t, []contract.TabFact{{Label: "Следующий", Value: "сегодня, 21:15"}, {Label: "Повтор", Value: "нет"},
		{Label: "Статус", Value: "ждёт"}}, facts.Facts)
	// The same ids and rules as the row's, Edit apart; Delete asks first.
	assert.Equal(t, []string{ActionDone, ActionPause, ActionDelete}, pageActions(p))
	assert.Equal(t, contract.ActionDestructive, p.Actions[2].Style)
	assert.NotEmpty(t, p.Actions[2].Confirm)
	assert.Equal(t, &contract.TabAction{ID: ActionEdit, Title: "Изменить", Form: FormEditReminder, Icon: "pencil"}, p.Edit)
	assert.LessOrEqual(t, len(p.Actions), contract.TabMaxActions)

	// The same page for a recipient; the order of people starts with the viewer.
	pb := r.page(t, bob, "en", SectionToday, v.ID)
	assert.Equal(t, []contract.TabPerson{{ID: bob.Sub, Name: "You", Initial: "Д", Me: true}, {ID: alice.Sub, Name: "Alice"}},
		block(t, pb, contract.BlockPeople).People)
}

func TestThePageWithoutTextQuietAndSnoozed(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("Water"), Alert: ptr(AlertNone), Schedule: onceAt(t, "2026-12-09 09:30")})
	require.NoError(t, err)
	p := r.page(t, alice, "pl", SectionToday, v.ID)
	assert.Equal(t, &contract.TabBadge{Text: "tylko na liście", Tone: contract.ToneNeutral}, p.Badge)
	for _, b := range p.Blocks {
		assert.NotEqual(t, contract.BlockText, b.Type, "no text: no card")
	}

	// A call that rings is snoozed, and the page says until when.
	w, err := r.s.Create(ctx, alice, Input{Title: ptr("Ring"), Schedule: onceAt(t, "2026-12-09 09:10")})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-09 09:10"))
	r.tick(t)
	p = r.page(t, alice, "en", SectionRecent, w.ID)
	assert.Equal(t, []string{ActionSnooze, ActionDelete}, pageActions(p), "the actions of the row asked for")
	_, err = r.s.TabAction(ctx, alice, "en", contract.TabActionRequest{Section: SectionRecent, Row: w.ID, Action: ActionSnooze})
	require.NoError(t, err)
	p = r.page(t, alice, "en", SectionToday, w.ID)
	assert.Contains(t, block(t, p, contract.BlockFacts).Facts, contract.TabFact{Label: "Snoozed until", Value: "Today, 09:20"})
	assert.Equal(t, []string{ActionDone, ActionPause, ActionDelete}, pageActions(p))
	// Asking with a stale section still finds the reminder.
	assert.Equal(t, "Ring", r.page(t, alice, "en", "nowhere", w.ID).Title)
}

func TestThePageOfARepeatAndAPausedOne(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()
	rep, err := r.s.Create(ctx, alice, Input{Title: ptr("Stretch"),
		Schedule: &schedule.Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY", Time: "07:30"}})
	require.NoError(t, err)
	p := r.page(t, alice, "en", SectionRepeating, rep.ID)
	assert.Equal(t, "Tomorrow, 07:30", p.Subtitle)
	assert.Contains(t, block(t, p, contract.BlockFacts).Facts, contract.TabFact{Label: "Repeat", Value: "every day at 07:30"})
	require.NotNil(t, p.Edit)
	assert.Equal(t, FormEditRepeating, p.Edit.Form, "a repeat's edit has no time")

	_, err = r.s.Action(ctx, alice, rep.ID, "pause", 0)
	require.NoError(t, err)
	p = r.page(t, alice, "en", SectionPaused, rep.ID)
	assert.Equal(t, "every day at 07:30", p.Subtitle)
	assert.Equal(t, []string{ActionResume, ActionDelete}, pageActions(p))
	assert.Contains(t, block(t, p, contract.BlockFacts).Facts, contract.TabFact{Label: "Status", Value: "paused"})

	done, err := r.s.Create(ctx, alice, Input{Title: ptr("Done"), Schedule: onceAt(t, "2026-12-10 09:00")})
	require.NoError(t, err)
	_, err = r.s.Action(ctx, alice, done.ID, "done", 0)
	require.NoError(t, err)
	p = r.page(t, alice, "en", SectionRecent, done.ID)
	assert.Nil(t, p.Edit, "a finished one is not edited")
	assert.Equal(t, "finished", p.Subtitle)
}

// A page is for whoever sees the reminder: the others, the dead and the malformed ids are gone.
func TestThePageIsGoneForWhoCannotSeeIt(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()
	r.seeAll(t)
	v, err := r.s.Create(ctx, alice, Input{Title: ptr("Mine"), Schedule: onceAt(t, "2026-12-09 18:00")})
	require.NoError(t, err)
	old, err := r.s.Create(ctx, alice, Input{Title: ptr("Old"), Schedule: onceAt(t, "2026-12-09 09:30")})
	require.NoError(t, err)
	_, err = r.s.Action(ctx, alice, old.ID, "done", 0)
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-20 09:00")) // finished long ago: on no row any more

	for name, c := range map[string]struct {
		c  Caller
		id string
	}{"another person": {bob, v.ID}, "another account": {eve, v.ID}, "not a reminder": {alice, "nope"},
		"empty": {alice, ""}, "not on the tab": {alice, old.ID}} {
		_, err := r.s.Page(ctx, c.c, "ru", SectionToday, c.id)
		var e *TabRefusal
		require.ErrorAs(t, err, &e, name)
		assert.Equal(t, http.StatusNotFound, e.Status, name)
		assert.Equal(t, "gone", e.Code, name)
		assert.Equal(t, "Этого напоминания больше нет.", e.Message, name)
	}
}

// At most 8 people on a row, ids valid, the long name cut.
func TestPeopleOfARowAreBounded(t *testing.T) {
	st := &tabState{c: alice, x: &english, names: map[string]string{"p0": strings.Repeat("n", 90)}}
	v := View{Recipients: []string{"p0", "p1", "p2", "p3", "p4", "p5", "p6", "p7", "p8", "bad id", alice.Sub}}
	got := st.persons(v)
	require.Len(t, got, contract.TabMaxPeople)
	assert.Equal(t, contract.TabPerson{ID: alice.Sub, Name: "You", Initial: "P", Me: true}, got[0], "the viewer first, with their own initial")
	assert.Equal(t, contract.TabMaxPersonName, len([]rune(got[1].Name)))
}
