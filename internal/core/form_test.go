package core

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/schedule"
	"github.com/devXpro/reminders/internal/store"
)

var (
	addOpener = contract.TabActionRequest{Action: ActionAdd}
)

func editOpener(id string) contract.TabActionRequest {
	return contract.TabActionRequest{Section: SectionSoon, Row: id, Action: ActionEdit}
}

func submit(r *rig, c Caller, lang string, opener contract.TabActionRequest, text, when string) (contract.TabActionResult, error) {
	return r.s.FormSubmit(context.Background(), c, lang, formOf(opener), contract.FormRequest{
		Values:  map[string]string{FieldTitle: text, FieldWhen: when},
		Section: opener.Section, Row: opener.Row, Action: opener.Action})
}

// wantRefusal checks that err is the form's refusal with the status, code and field.
func wantRefusal(t *testing.T, err error, status int, code, field string) string {
	t.Helper()
	var e *FormRefusal
	require.ErrorAs(t, err, &e)
	assert.Equal(t, status, e.Status)
	assert.Equal(t, code, e.Code)
	assert.Equal(t, field, e.Field)
	assert.NotEmpty(t, e.Message, "the person is told")
	return e.Message
}

// Add makes a one-off for the person alone, in their zone, by the rules of reminder_add, and answers the tab.
func TestFormAdd(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()

	st, err := r.s.Form(ctx, alice, "en", FormNewReminder, addOpener)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{FieldFor: alice.Sub, FieldAlert: AlertCall}, st.Values, "the person alone, a call")
	assert.Equal(t, []contract.FormOption{{ID: alice.Sub, Label: "You", Me: true}}, st.Options[FieldFor])

	// The device's own offset and Zulu time name the same instant: the zone of the reminder is the person's.
	res, err := submit(r, alice, "ru", addOpener, "  Call the school ", "2026-12-10T09:30:00+01:00")
	require.NoError(t, err)
	assert.Equal(t, "Добавлено", res.Toast)
	require.NotNil(t, res.Document)
	l, err := r.s.List(ctx, alice)
	require.NoError(t, err)
	require.Len(t, l.Items, 1)
	v := l.Items[0]
	assert.Equal(t, "Call the school", v.Title)
	assert.Equal(t, store.StatusScheduled, v.Status)
	assert.Equal(t, schedule.Schedule{Zone: "Europe/Warsaw", Once: local(t, "2026-12-10 09:30").UnixMilli(), Time: "09:30"}, v.Schedule)
	assert.Equal(t, []string{alice.Sub}, v.Recipients)
	assert.Equal(t, AlertCall, v.Alert)
	assert.Equal(t, []string{ActionDone, ActionPause, ActionEdit, ActionDelete}, actions(row(t, *res.Document, SectionSoon, v.ID)))

	_, err = submit(r, alice, "en", addOpener, "Zulu", "2026-12-10T08:30Z")
	require.NoError(t, err)
	l, err = r.s.List(ctx, alice)
	require.NoError(t, err)
	require.Len(t, l.Items, 2)
	assert.Equal(t, l.Items[0].Schedule.Once, l.Items[1].Schedule.Once)

	// A person's own zone is the reminder's zone.
	require.NoError(t, r.s.SetZone(ctx, bob, "Europe/London"))
	_, err = submit(r, bob, "en", addOpener, "Kettle", "2026-12-10T09:30+01:00")
	require.NoError(t, err)
	l, err = r.s.List(ctx, bob)
	require.NoError(t, err)
	require.Len(t, l.Items, 1)
	assert.Equal(t, "Europe/London", l.Items[0].Schedule.Zone)
	assert.Equal(t, "08:30", l.Items[0].Schedule.Time)
}

func TestFormAddRefusals(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()
	const ok = "2026-12-10T09:30+01:00"

	_, err := submit(r, alice, "en", addOpener, "  ", ok)
	msg := wantRefusal(t, err, http.StatusUnprocessableEntity, "invalid_text", FieldTitle)
	assert.Equal(t, "Write what to remind about.", msg)
	long := make([]rune, MaxTitle+1)
	for i := range long {
		long[i] = 'я'
	}
	_, err = submit(r, alice, "ru", addOpener, string(long), ok)
	msg = wantRefusal(t, err, http.StatusUnprocessableEntity, "invalid_text", FieldTitle)
	assert.Equal(t, "Заголовок длиннее 200 символов.", msg)
	_, err = submit(r, alice, "en", addOpener, "x", "")
	wantRefusal(t, err, http.StatusUnprocessableEntity, "invalid_when", FieldWhen)
	_, err = submit(r, alice, "en", addOpener, "x", "2026-12-10T09:30") // no offset: the hub never lets it through
	wantRefusal(t, err, http.StatusUnprocessableEntity, "invalid_when", FieldWhen)
	_, err = submit(r, alice, "pl", addOpener, "x", "2026-12-09T09:00:00+01:00") // now is not in the future
	msg = wantRefusal(t, err, http.StatusUnprocessableEntity, "invalid_when", FieldWhen)
	assert.Equal(t, "Ta chwila już minęła. Wybierz czas w przyszłości.", msg)

	// The form and its opener are the module's own.
	_, err = r.s.Form(ctx, alice, "en", "other", addOpener)
	wantRefusal(t, err, http.StatusNotFound, "not_found", "")
	// Each form has its own opener: Add opens the new reminder only, Edit the change only.
	_, err = r.s.Form(ctx, alice, "en", FormEditReminder, addOpener)
	wantRefusal(t, err, http.StatusConflict, "stale", "")
	_, err = r.s.Form(ctx, alice, "en", FormNewReminder, editOpener("rem_x"))
	wantRefusal(t, err, http.StatusConflict, "stale", "")
	_, err = r.s.FormSubmit(ctx, alice, "en", FormEditReminder, contract.FormRequest{
		Values: map[string]string{FieldTitle: "x", FieldWhen: "2026-12-10T09:30+01:00"}, Action: ActionAdd})
	wantRefusal(t, err, http.StatusConflict, "stale", "")
	_, err = r.s.Form(ctx, alice, "en", FormNewReminder, contract.TabActionRequest{Action: "explode"})
	wantRefusal(t, err, http.StatusConflict, "stale", "")
	_, err = r.s.Form(ctx, alice, "en", FormNewReminder, contract.TabActionRequest{Section: SectionToday, Row: "rem_x", Action: ActionAdd})
	wantRefusal(t, err, http.StatusConflict, "stale", "")
	_, err = submit(r, alice, "en", contract.TabActionRequest{Action: ActionEdit}, "x", ok)
	wantRefusal(t, err, http.StatusConflict, "stale", "")
	l, err := r.s.List(ctx, alice)
	require.NoError(t, err)
	assert.Empty(t, l.Items, "nothing was made")

	// The most a person may have.
	for i := range MaxReminders {
		_, err := r.s.Create(ctx, alice, Input{Title: ptr("n" + strconv.Itoa(i)), Schedule: onceAt(t, "2026-12-20 09:00")})
		require.NoError(t, err)
	}
	_, err = submit(r, alice, "en", addOpener, "one more", ok)
	msg = wantRefusal(t, err, http.StatusConflict, "too_many", "")
	assert.Equal(t, "You have 500 reminders, the most there may be. Delete some first.", msg)
}

// Edit shows a one-off's own words and time, changes what changed, and is for whoever sees the reminder.
func TestFormEdit(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()
	r.seeAll(t)
	once, err := r.s.Create(ctx, alice, Input{Title: ptr("Dentist"), Schedule: onceAt(t, "2026-12-10 16:00"),
		Recipients: &[]string{alice.Sub, bob.Sub}})
	require.NoError(t, err)

	st, err := r.s.Form(ctx, alice, "en", FormEditReminder, editOpener(once.ID))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{FieldTitle: "Dentist", FieldWhen: "2026-12-10T16:00+01:00",
		FieldFor: alice.Sub + "," + bob.Sub, FieldAlert: AlertCall}, st.Values)
	assert.Equal(t, contract.FormOption{ID: alice.Sub, Label: "You", Me: true}, st.Options[FieldFor][0], "the viewer first")
	assert.Contains(t, st.Options[FieldFor], contract.FormOption{ID: bob.Sub, Label: "Даша"})

	// The form as it was shown, sent back: nothing changes, nothing is written.
	res, err := submit(r, alice, "en", editOpener(once.ID), "Dentist", "2026-12-10T16:00+01:00")
	require.NoError(t, err)
	assert.Equal(t, "Changed", res.Toast)
	v, err := r.s.Get(ctx, alice, once.ID)
	require.NoError(t, err)
	assert.Equal(t, once.Version, v.Version)

	// Bob, a recipient, changes the title only: the time and Alice's call stay.
	_, err = submit(r, bob, "en", editOpener(once.ID), "Dentist, 2nd floor", "2026-12-10T15:00Z")
	require.NoError(t, err)
	v, err = r.s.Get(ctx, alice, once.ID)
	require.NoError(t, err)
	assert.Equal(t, "Dentist, 2nd floor", v.Title)
	assert.Equal(t, once.Schedule.Once, v.Schedule.Once)
	assert.Equal(t, []string{alice.Sub, bob.Sub}, v.Recipients)

	// A new time replaces the old one in the reminder's zone.
	res, err = submit(r, alice, "ru", editOpener(once.ID), "Dentist, 2nd floor", "2027-01-20T09:00+01:00")
	require.NoError(t, err)
	assert.Equal(t, "Изменено", res.Toast)
	require.NotNil(t, res.Document)
	assert.Equal(t, "20 янв 2027, 09:00", row(t, *res.Document, SectionLater, once.ID).Detail)
	v, err = r.s.Get(ctx, alice, once.ID)
	require.NoError(t, err)
	assert.Equal(t, local(t, "2027-01-20 09:00").UnixMilli(), v.Schedule.Once)
	assert.Equal(t, "Europe/Warsaw", v.Schedule.Zone)

	// The same rules as for a new one.
	_, err = submit(r, alice, "en", editOpener(once.ID), "", "2027-01-20T09:00+01:00")
	wantRefusal(t, err, http.StatusUnprocessableEntity, "invalid_text", FieldTitle)
	_, err = submit(r, alice, "en", editOpener(once.ID), "x", "2026-12-08T09:00+01:00")
	wantRefusal(t, err, http.StatusUnprocessableEntity, "invalid_when", FieldWhen)

	// Someone who does not see it, and a reminder that is not there, are gone.
	_, err = r.s.Form(ctx, carol, "en", FormEditReminder, editOpener(once.ID))
	wantRefusal(t, err, http.StatusNotFound, "gone", "")
	_, err = submit(r, carol, "en", editOpener(once.ID), "Mine now", "2027-01-20T09:00+01:00")
	wantRefusal(t, err, http.StatusNotFound, "gone", "")
	require.NoError(t, r.s.Delete(ctx, alice, once.ID))
	_, err = r.s.Form(ctx, alice, "en", FormEditReminder, editOpener(once.ID))
	wantRefusal(t, err, http.StatusNotFound, "gone", "")
}

// A paused one-off is changed and stays paused; a repeat, a finished one-off and a bare row are not the form's.
func TestFormEditWhatIsEditable(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()
	paused, err := r.s.Create(ctx, alice, Input{Title: ptr("Later"), Status: ptr(store.StatusPaused), Schedule: onceAt(t, "2026-12-10 09:00")})
	require.NoError(t, err)
	repeat, err := r.s.Create(ctx, alice, Input{Title: ptr("Stretch"),
		Schedule: &schedule.Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=DAILY", Time: "07:30"}})
	require.NoError(t, err)
	once, err := r.s.Create(ctx, alice, Input{Title: ptr("Once"), Schedule: onceAt(t, "2026-12-10 09:00")})
	require.NoError(t, err)
	done, err := r.s.Create(ctx, alice, Input{Title: ptr("Done"), Schedule: onceAt(t, "2026-12-10 09:00")})
	require.NoError(t, err)
	_, err = r.s.Action(ctx, alice, done.ID, "done", 0)
	require.NoError(t, err)

	doc := r.tab(t, alice, "en")
	assert.Equal(t, []string{ActionResume, ActionEdit, ActionDelete}, actions(row(t, doc, SectionPaused, paused.ID)))
	assert.Contains(t, actions(row(t, doc, SectionRepeating, repeat.ID)), ActionEdit, "a repeat is edited too")
	assert.NotContains(t, actions(row(t, doc, SectionRecent, done.ID)), ActionEdit)

	res, err := submit(r, alice, "en", editOpener(paused.ID), "Later still", "2026-12-11T09:00+01:00")
	require.NoError(t, err)
	row(t, *res.Document, SectionPaused, paused.ID)
	v, err := r.s.Get(ctx, alice, paused.ID)
	require.NoError(t, err)
	assert.Equal(t, store.StatusPaused, v.Status)
	assert.Equal(t, local(t, "2026-12-11 09:00").UnixMilli(), v.Schedule.Once)

	// A finished one is not the form's; each kind has its own form.
	_, err = r.s.Form(ctx, alice, "en", FormEditReminder, editOpener(done.ID))
	msg := wantRefusal(t, err, http.StatusConflict, "not_editable", "")
	assert.Equal(t, "Only a one-off reminder can be changed here: ask your assistant to change this one.", msg)
	_, err = submit(r, alice, "en", editOpener(done.ID), "x", "2026-12-11T09:00+01:00")
	wantRefusal(t, err, http.StatusConflict, "not_editable", "")
	_, err = r.s.Form(ctx, alice, "en", FormEditReminder, editOpener(repeat.ID))
	wantRefusal(t, err, http.StatusConflict, "stale", "")
	_, err = submit(r, alice, "en", editOpener(repeat.ID), "x", "2026-12-11T09:00+01:00")
	wantRefusal(t, err, http.StatusConflict, "stale", "")
	_, err = r.s.Form(ctx, alice, "en", FormEditRepeating, editOpener(once.ID))
	wantRefusal(t, err, http.StatusConflict, "stale", "")
}

// An app that predates forms posts Add and Edit as ordinary actions: it is told to update, nothing is touched.
func TestFormActionPostedAsAnAction(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()
	once, err := r.s.Create(ctx, alice, Input{Title: ptr("Dentist"), Schedule: onceAt(t, "2026-12-10 16:00")})
	require.NoError(t, err)
	for _, req := range []contract.TabActionRequest{{Action: ActionAdd}, {Section: SectionSoon, Row: once.ID, Action: ActionEdit}} {
		_, err = r.s.TabAction(ctx, alice, "ru", req)
		var e *TabRefusal
		require.ErrorAs(t, err, &e)
		assert.Equal(t, http.StatusBadRequest, e.Status)
		assert.Equal(t, "update_app", e.Code)
		assert.Equal(t, "Обновите приложение, чтобы добавлять и менять напоминания здесь.", e.Message)
	}
	v, err := r.s.Get(ctx, alice, once.ID)
	require.NoError(t, err)
	assert.Equal(t, once.Version, v.Version)
}

// formOf is the form an opener opens: Add opens the new reminder, Edit the change.
func formOf(opener contract.TabActionRequest) string {
	if opener.Action == ActionEdit {
		return FormEditReminder
	}
	return FormNewReminder
}

// values posts a form's values as the hub would after its own checks.
func post(r *rig, c Caller, lang, form string, opener contract.TabActionRequest, values map[string]string) (contract.TabActionResult, error) {
	return r.s.FormSubmit(context.Background(), c, lang, form, contract.FormRequest{
		Values: values, Section: opener.Section, Row: opener.Row, Action: opener.Action})
}

// The new form carries every field: emoji, title, body, people and how to remind.
func TestFormAddEveryField(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()
	r.seeAll(t)

	st, err := r.s.Form(ctx, alice, "ru", FormNewReminder, addOpener)
	require.NoError(t, err)
	opts := st.Options[FieldFor]
	require.GreaterOrEqual(t, len(opts), 3)
	assert.Equal(t, contract.FormOption{ID: alice.Sub, Label: "Вы", Me: true}, opts[0], "the viewer first, in their word")
	assert.Contains(t, opts, contract.FormOption{ID: bob.Sub, Label: "Даша"})
	assert.NotContains(t, opts, contract.FormOption{ID: zed.Sub, Label: "Zed"}, "another account's people are not offered")

	res, err := post(r, alice, "en", FormNewReminder, addOpener, map[string]string{
		FieldEmoji: "👧", FieldTitle: " Check Dana ", FieldBody: "  Maths first.\nThen the bag. ", FieldWhen: "2026-12-10T09:30+01:00",
		FieldFor: alice.Sub + "," + bob.Sub, FieldAlert: AlertNone})
	require.NoError(t, err)
	require.NotNil(t, res.Document)
	l, err := r.s.List(ctx, alice)
	require.NoError(t, err)
	require.Len(t, l.Items, 1)
	v := l.Items[0]
	assert.Equal(t, "Check Dana", v.Title)
	assert.Equal(t, "Maths first.\nThen the bag.", v.Text)
	assert.Equal(t, "👧", v.Emoji)
	assert.Equal(t, AlertNone, v.Alert)
	assert.Equal(t, []string{alice.Sub, bob.Sub}, v.Recipients)

	// Nothing but a title and a time: the person alone, a call.
	_, err = post(r, alice, "en", FormNewReminder, addOpener, map[string]string{FieldTitle: "Plain", FieldWhen: "2026-12-10T10:30+01:00"})
	require.NoError(t, err)
	l, err = r.s.List(ctx, alice)
	require.NoError(t, err)
	require.Len(t, l.Items, 2)
	for _, it := range l.Items {
		if it.Title == "Plain" {
			assert.Equal(t, []string{alice.Sub}, it.Recipients)
			assert.Equal(t, AlertCall, it.Alert)
			assert.Empty(t, it.Emoji)
		}
	}
}

// An app of the 2.1 forms posts "text" for the title: it still works.
func TestFormAddOldTextKey(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()
	_, err := post(r, alice, "en", FormNewReminder, addOpener, map[string]string{FieldText: "Old app", FieldWhen: "2026-12-10T09:30+01:00"})
	require.NoError(t, err)
	l, err := r.s.List(ctx, alice)
	require.NoError(t, err)
	require.Len(t, l.Items, 1)
	assert.Equal(t, "Old app", l.Items[0].Title)
	assert.Equal(t, []string{alice.Sub}, l.Items[0].Recipients)

	once := l.Items[0]
	_, err = post(r, alice, "en", FormEditReminder, editOpener(once.ID), map[string]string{FieldText: "Old app 2", FieldWhen: "2026-12-10T09:30+01:00"})
	require.NoError(t, err)
	v, err := r.s.Get(ctx, alice, once.ID)
	require.NoError(t, err)
	assert.Equal(t, "Old app 2", v.Title)
	// The title wins when both are sent.
	_, err = post(r, alice, "en", FormEditReminder, editOpener(once.ID), map[string]string{FieldText: "ignored", FieldTitle: "New app", FieldWhen: "2026-12-10T09:30+01:00"})
	require.NoError(t, err)
	v, err = r.s.Get(ctx, alice, once.ID)
	require.NoError(t, err)
	assert.Equal(t, "New app", v.Title)
}

func TestFormFieldRefusals(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()
	r.seeAll(t)
	base := func(k, v string) map[string]string {
		m := map[string]string{FieldTitle: "x", FieldWhen: "2026-12-10T09:30+01:00", FieldFor: alice.Sub, FieldAlert: AlertCall}
		m[k] = v
		return m
	}
	for name, c := range map[string]struct {
		k, v, code, field string
	}{
		"no people":       {FieldFor, "", "invalid_people", FieldFor},
		"only commas":     {FieldFor, " , ", "invalid_people", FieldFor},
		"unknown person":  {FieldFor, alice.Sub + ",per_nobody", "invalid_people", FieldFor},
		"another account": {FieldFor, zed.Sub, "invalid_people", FieldFor},
		"bad alert":       {FieldAlert, "sms", "invalid_alert", FieldAlert},
		"bad emoji":       {FieldEmoji, "ab", "invalid_emoji", FieldEmoji},
		"long body":       {FieldBody, strings.Repeat("ż", MaxText+1), "invalid_body", FieldBody},
		"invisible title": {FieldTitle, string(rune(0x2060)) + " " + string(rune(0x200B)), "invalid_text", FieldTitle},
		"broken body":     {FieldBody, "\xff", "invalid_body", FieldBody},
	} {
		_, err := post(r, alice, "en", FormNewReminder, addOpener, base(c.k, c.v))
		wantRefusal(t, err, http.StatusUnprocessableEntity, c.code, c.field)
		assert.Empty(t, mustList(t, r, alice), name+": nothing was made")
	}
	// The most a body may be: 4000 characters, as the hub's text area holds.
	_, err := post(r, alice, "en", FormNewReminder, addOpener, base(FieldBody, strings.Repeat("a", MaxText)))
	require.NoError(t, err)
	_, err = post(r, alice, "en", FormNewReminder, addOpener, base(FieldBody, strings.Repeat("a", MaxText+1)))
	msg := wantRefusal(t, err, http.StatusUnprocessableEntity, "invalid_body", FieldBody)
	assert.Equal(t, "The text is longer than 4000 characters.", msg)
	_ = ctx
}

func mustList(t *testing.T, r *rig, c Caller) []View {
	t.Helper()
	l, err := r.s.List(context.Background(), c)
	require.NoError(t, err)
	return l.Items
}

// A repeat is edited in all but its schedule, with a form that has no time.
func TestFormEditRepeating(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()
	r.seeAll(t)
	rep, err := r.s.Create(ctx, alice, Input{Title: ptr("Stretch"), Text: ptr("Back first"),
		Schedule: &schedule.Schedule{Zone: "Europe/Warsaw", RRule: "FREQ=WEEKLY;BYDAY=MO,WE", Time: "07:30"}})
	require.NoError(t, err)

	st, err := r.s.Form(ctx, alice, "en", FormEditRepeating, editOpener(rep.ID))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{FieldTitle: "Stretch", FieldBody: "Back first", FieldFor: alice.Sub, FieldAlert: AlertCall}, st.Values,
		"no time to prefill")

	// A time that arrives anyway never moves the schedule.
	res, err := post(r, alice, "en", FormEditRepeating, editOpener(rep.ID), map[string]string{
		FieldEmoji: "🧘", FieldTitle: "Stretch well", FieldBody: "", FieldWhen: "2027-05-05T05:00+02:00",
		FieldFor: alice.Sub + "," + bob.Sub, FieldAlert: AlertNone})
	require.NoError(t, err)
	assert.Equal(t, "Changed", res.Toast)
	v, err := r.s.Get(ctx, alice, rep.ID)
	require.NoError(t, err)
	assert.Equal(t, "Stretch well", v.Title)
	assert.Equal(t, "🧘", v.Emoji)
	assert.Equal(t, AlertNone, v.Alert)
	assert.Equal(t, []string{alice.Sub, bob.Sub}, v.Recipients)
	assert.Equal(t, rep.Schedule, v.Schedule, "the repeat stays")
	assert.Equal(t, rep.Next, v.Next)
	assert.Equal(t, "Stretch well", v.Text, "an emptied body falls back to the title")

	// Without a time in the form it is not required; a title is.
	_, err = post(r, alice, "en", FormEditRepeating, editOpener(rep.ID), map[string]string{FieldTitle: " "})
	wantRefusal(t, err, http.StatusUnprocessableEntity, "invalid_text", FieldTitle)
	// A repeat that is paused is edited too, and stays paused.
	_, err = r.s.Action(ctx, alice, rep.ID, "pause", 0)
	require.NoError(t, err)
	_, err = post(r, alice, "en", FormEditRepeating, editOpener(rep.ID), map[string]string{FieldTitle: "Stretch, paused"})
	require.NoError(t, err)
	v, err = r.s.Get(ctx, alice, rep.ID)
	require.NoError(t, err)
	assert.Equal(t, store.StatusPaused, v.Status)
	assert.Equal(t, "Stretch, paused", v.Title)
	assert.Equal(t, []string{alice.Sub, bob.Sub}, v.Recipients, "what was not sent stays")
}

// Edit changes the body, people and alert of a one-off; a title change of a paused one whose time passed still saves.
func TestFormEditOneOffFields(t *testing.T) {
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()
	r.seeAll(t)
	paused, err := r.s.Create(ctx, alice, Input{Title: ptr("Later"), Status: ptr(store.StatusPaused), Schedule: onceAt(t, "2026-12-10 09:00")})
	require.NoError(t, err)
	r.clock.Set(local(t, "2026-12-11 12:00")) // its time has passed

	same := "2026-12-10T09:00+01:00"
	_, err = post(r, alice, "en", FormEditReminder, editOpener(paused.ID), map[string]string{
		FieldTitle: "Later still", FieldBody: "Some words", FieldWhen: same, FieldFor: alice.Sub + "," + bob.Sub, FieldAlert: AlertNone})
	require.NoError(t, err, "the time did not change: it is not checked for the future")
	v, err := r.s.Get(ctx, alice, paused.ID)
	require.NoError(t, err)
	assert.Equal(t, "Later still", v.Title)
	assert.Equal(t, "Some words", v.Text)
	assert.Equal(t, AlertNone, v.Alert)
	assert.Equal(t, []string{alice.Sub, bob.Sub}, v.Recipients)
	assert.Equal(t, store.StatusPaused, v.Status)

	st, err := r.s.Form(ctx, bob, "en", FormEditReminder, editOpener(paused.ID))
	require.NoError(t, err)
	assert.Equal(t, "Some words", st.Values[FieldBody])
	assert.Equal(t, bob.Sub+","+alice.Sub, st.Values[FieldFor], "prefill names the offered people")

	// A new time in the past is still refused.
	_, err = post(r, alice, "en", FormEditReminder, editOpener(paused.ID), map[string]string{FieldTitle: "x", FieldWhen: "2026-12-10T10:00+01:00"})
	wantRefusal(t, err, http.StatusUnprocessableEntity, "invalid_when", FieldWhen)
}
