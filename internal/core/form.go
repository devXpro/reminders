package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/schedule"
	"github.com/devXpro/reminders/internal/store"
)

// The forms (family-hub docs/CONTRACT.md, "Forms"): "New reminder" is opened by the tab's document action Add, and
// "Change reminder", with the same fields, prefilled, by the Edit action of a one-off's row or page. A repeating
// reminder's Edit opens "Change reminder" without the time: the repeat stays with the assistant. They make or change
// a reminder by the same rules and limits as the tools reminder_add and reminder_update.

// The form and what opens it.
const (
	FormNewReminder   = "new_reminder"            // opened by Add
	FormEditReminder  = "edit_reminder"           // opened by Edit of a one-off
	FormEditRepeating = "edit_repeating_reminder" // opened by Edit of a repeating reminder
	ActionAdd         = "add"                     // the document's action
	ActionEdit        = "edit"                    // a row's (and a page's) action
)

// The keys of the form's fields, in their order.
const (
	FieldEmoji = "emoji" // a contract.FieldEmoji
	FieldTitle = "title" // the reminder's title
	FieldBody  = "body"  // a contract.FieldTextarea: the text the call says
	FieldWhen  = "when"  // a contract.FieldDatetime
	FieldFor   = "for"   // a contract.FieldPeople: person ids joined by ","
	FieldAlert = "alert" // a contract.FieldChoice: AlertCall or AlertNone
	// FieldText is the key of the title in the forms of module 2.1 (one text and a time); an app that still posts it
	// is answered as before: it is the title when "title" is absent.
	FieldText = "text"
)

// FormRefusal is a form the module refuses, with a sentence for the person in their language and, when it is about
// one field, the key of that field.
type FormRefusal struct {
	Status  int
	Code    string
	Message string
	Field   string
}

func (e *FormRefusal) Error() string { return e.Message }

func formRefusal(status int, code, message, field string) error {
	return &FormRefusal{Status: status, Code: code, Message: message, Field: field}
}

// editForm is the form the Edit action of v opens: a one-off that waits or is paused changes in full, a repeating
// reminder in all but its time; "" for a reminder that cannot be changed here (finished).
func editForm(v View) string {
	if v.Status != store.StatusScheduled && v.Status != store.StatusPaused {
		return ""
	}
	switch {
	case v.Schedule.RRule != "":
		return FormEditRepeating
	case v.Schedule.Once > 0:
		return FormEditReminder
	}
	return ""
}

// opener checks the action that opened the form, as the tab checks an action of its own: Add is the whole
// document's (no section, no row), Edit a row of a reminder the person sees. It answers that reminder for Edit.
func (s *Service) opener(ctx context.Context, c Caller, x *texts, form string, req contract.TabActionRequest) (View, error) {
	switch {
	case form == FormNewReminder && req.Action == ActionAdd && req.Section == "" && req.Row == "":
		return View{}, nil
	case (form == FormEditReminder || form == FormEditRepeating) && req.Action == ActionEdit && req.Row != "":
		v, err := s.Get(ctx, c, req.Row)
		switch {
		case errors.Is(err, ErrNotFound):
			return View{}, formRefusal(http.StatusNotFound, "gone", x.gone, "")
		case err != nil:
			return View{}, err
		case editForm(v) == "":
			return View{}, formRefusal(http.StatusConflict, "not_editable", x.notEditable, "")
		case editForm(v) != form: // it became another kind since the page was drawn
			return View{}, formRefusal(http.StatusConflict, "stale", x.stale, "")
		}
		return v, nil
	case form != FormNewReminder && form != FormEditReminder && form != FormEditRepeating:
		return View{}, formRefusal(http.StatusNotFound, "not_found", x.noForm, "")
	}
	return View{}, formRefusal(http.StatusConflict, "stale", x.stale, "")
}

// peopleOptions are the people the person may remind, as reminder_people lists them: the viewer first, under their
// own word, then the people of first (a reminder's recipients, so that its Edit offers every one of them: a reminder
// is for at most MaxRecipients, fewer than the options), then the others by name; at most contract.FormMaxOptions.
func (s *Service) peopleOptions(ctx context.Context, c Caller, x *texts, first []string) ([]contract.FormOption, error) {
	people, err := s.People(ctx, c)
	if err != nil {
		return nil, err
	}
	out := []contract.FormOption{{ID: c.Sub, Label: x.you, Me: true}}
	add := func(p Known) {
		if p.ID == c.Sub || !contract.ValidTabID(p.ID) || len(out) >= contract.FormMaxOptions ||
			slices.ContainsFunc(out, func(o contract.FormOption) bool { return o.ID == p.ID }) {
			return
		}
		out = append(out, contract.FormOption{ID: p.ID, Label: clipChars(displayName(p.Name, p.ID), contract.TabMaxPersonName)})
	}
	for _, p := range people {
		if slices.Contains(first, p.ID) {
			add(p)
		}
	}
	for _, p := range people {
		add(p)
	}
	return out, nil
}

// Form is what the form needs now: the people to pick from, and the prefill: for Add the person alone with a call,
// for Edit the reminder's own fields. The time goes in the zone of the reminder, in the hub's date-time shape, and
// the hub's apps show it in the person's device zone.
func (s *Service) Form(ctx context.Context, c Caller, acceptLanguage, form string, req contract.TabActionRequest) (contract.FormState, error) {
	x := textsFor(acceptLanguage)
	v, err := s.opener(ctx, c, x, form, req)
	if err != nil {
		return contract.FormState{}, err
	}
	opts, err := s.peopleOptions(ctx, c, x, v.Recipients)
	if err != nil {
		return contract.FormState{}, err
	}
	st := contract.FormState{Options: map[string][]contract.FormOption{FieldFor: opts},
		Values: map[string]string{FieldFor: c.Sub, FieldAlert: AlertCall}}
	if v.ID == "" {
		return st, nil
	}
	var who []string
	for _, o := range opts {
		if slices.Contains(v.Recipients, o.ID) {
			who = append(who, o.ID)
		}
	}
	st.Values = map[string]string{FieldTitle: v.Title, FieldFor: strings.Join(who, ","), FieldAlert: v.Alert}
	if v.Emoji != "" && contract.ValidEmoji(v.Emoji) {
		st.Values[FieldEmoji] = v.Emoji
	}
	if v.Text != v.Title { // the model shows the title where there is no text
		st.Values[FieldBody] = clipChars(cleanText(v.Text), MaxText) // a text of an earlier version could be longer
	}
	if form == FormEditReminder {
		loc, err := schedule.LoadZone(v.Schedule.Zone)
		if err != nil {
			return contract.FormState{}, err
		}
		st.Values[FieldWhen] = time.UnixMilli(v.Schedule.Once).In(loc).Format("2006-01-02T15:04Z07:00")
	}
	return st, nil
}

// formValues are the checked values of a submission; a nil pointer or slice is a field that was not sent.
type formValues struct {
	title   string
	body    *string
	emoji   *string
	alert   *string
	people  []string
	offered []string  // the people the form offered
	when    time.Time // zero when the form has no time
}

// FormSubmit makes the reminder, or changes the one the form was opened for, and answers the tab as it is now with a
// short confirmation. A refusal is a *FormRefusal.
func (s *Service) FormSubmit(ctx context.Context, c Caller, acceptLanguage, form string, req contract.FormRequest) (contract.TabActionResult, error) {
	x := textsFor(acceptLanguage)
	v, err := s.opener(ctx, c, x, form, contract.TabActionRequest{Section: req.Section, Row: req.Row, Action: req.Action})
	if err != nil {
		return contract.TabActionResult{}, err
	}
	f, err := s.checkForm(ctx, c, x, form, req.Values, v.Recipients)
	if err != nil {
		return contract.TabActionResult{}, err
	}
	toast := x.toastAdded
	if v.ID == "" {
		err = s.formCreate(ctx, c, x, f)
	} else {
		toast = x.toastEdited
		err = s.formChange(ctx, c, x, v, f)
	}
	if err != nil {
		return contract.TabActionResult{}, err
	}
	s.log.Info("form submitted", "form", form, "action", req.Action)
	doc, err := s.tab(ctx, c, x)
	if err != nil {
		return contract.TabActionResult{Toast: toast}, nil // done; the hub loads the tab again
	}
	return contract.TabActionResult{Document: &doc, Toast: toast}, nil
}

// checkForm checks what the person sent by the rules of reminder_add and reminder_update. The hub checked only the
// shapes: required fields, the people offered and the time being in the future are ours to check.
func (s *Service) checkForm(ctx context.Context, c Caller, x *texts, form string, values map[string]string, recipients []string) (formValues, error) {
	var f formValues
	var err error
	if e, ok := values[FieldEmoji]; ok {
		if e = strings.TrimSpace(e); e != "" && !contract.ValidEmoji(e) {
			return f, formRefusal(http.StatusUnprocessableEntity, "invalid_emoji", x.badEmoji, FieldEmoji)
		}
		f.emoji = &e
	}
	title, ok := values[FieldTitle]
	if !ok {
		title = values[FieldText]
	}
	if f.title, err = formTitle(x, title); err != nil {
		return f, err
	}
	if b, ok := values[FieldBody]; ok {
		if b, err = formBody(x, b); err != nil {
			return f, err
		}
		f.body = &b
	}
	if form != FormEditRepeating {
		if f.when, err = parseWhen(x, values[FieldWhen]); err != nil {
			return f, err
		}
	}
	if w, ok := values[FieldFor]; ok {
		if f.people, f.offered, err = s.formPeople(ctx, c, x, w, recipients); err != nil {
			return f, err
		}
	}
	if a, ok := values[FieldAlert]; ok {
		if a != AlertCall && a != AlertNone {
			return f, formRefusal(http.StatusUnprocessableEntity, "invalid_alert", x.badAlert, FieldAlert)
		}
		f.alert = &a
	}
	return f, nil
}

// formCreate makes a reminder: a one-off at f.when, for the people picked (the person alone when none were sent).
func (s *Service) formCreate(ctx context.Context, c Caller, x *texts, f formValues) error {
	if err := s.futureWhen(x, f.when); err != nil {
		return err
	}
	zone, err := s.Zone(ctx, c)
	if err != nil {
		return err
	}
	in := Input{Title: &f.title, Text: f.body, Emoji: f.emoji, Alert: f.alert,
		Schedule: &schedule.Schedule{Zone: zone, Once: f.when.UnixMilli()}}
	if f.people != nil {
		in.Recipients = &f.people
	}
	if _, err := s.Create(ctx, c, in); err != nil {
		return formError(err, x)
	}
	return nil
}

// formChange gives the reminder v what the form changed; what stays as it was is not written again (a new time
// starts the reminder from now and drops its snoozes). A repeating reminder's schedule is never touched.
func (s *Service) formChange(ctx context.Context, c Caller, x *texts, v View, f formValues) error {
	in := Input{Version: &v.Version}
	changed := false
	set := func(on bool, apply func()) {
		if on {
			apply()
			changed = true
		}
	}
	set(f.title != v.Title, func() { in.Title = &f.title })
	body := ""
	if v.Text != v.Title { // the model shows the title where there is no text
		body = v.Text
	}
	set(f.body != nil && *f.body != body, func() { in.Text = f.body })
	set(f.emoji != nil && *f.emoji != v.Emoji, func() { in.Emoji = f.emoji })
	set(f.alert != nil && *f.alert != v.Alert, func() { in.Alert = f.alert })
	if f.people != nil { // a recipient the form could not offer stays: the form cannot have taken them out
		for _, p := range v.Recipients {
			if !slices.Contains(f.offered, p) && !slices.Contains(f.people, p) {
				f.people = append(f.people, p)
			}
		}
	}
	set(f.people != nil && !sameSet(f.people, v.Recipients), func() { in.Recipients = &f.people })
	// The form shows the time to the minute: a time that is still that minute is not a new time.
	if !f.when.IsZero() && f.when.UnixMilli() != v.Schedule.Once/time.Minute.Milliseconds()*time.Minute.Milliseconds() {
		if err := s.futureWhen(x, f.when); err != nil {
			return err
		}
		set(true, func() { in.Schedule = &schedule.Schedule{Zone: v.Schedule.Zone, Once: f.when.UnixMilli()} })
	}
	if !changed {
		return nil
	}
	if _, err := s.Update(ctx, c, v.ID, in); err != nil {
		return formError(err, x)
	}
	return nil
}

// sameSet reports whether a and b hold the same ids, in any order.
func sameSet(a, b []string) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(id string) bool { return !slices.Contains(b, id) })
}

// formTitle checks the title field as the tools check a title: cleaned as the hub cleans a tab's text, then not empty.
func formTitle(x *texts, text string) (string, error) {
	title := cleanText(text)
	switch {
	case title == "" || !utf8.ValidString(text):
		return "", formRefusal(http.StatusUnprocessableEntity, "invalid_text", x.noText, FieldTitle)
	case utf8.RuneCountInString(title) > MaxTitle:
		return "", formRefusal(http.StatusUnprocessableEntity, "invalid_text", fmt.Sprintf(x.longText, MaxTitle), FieldTitle)
	}
	return title, nil
}

// formBody checks the body field as the tools check a text: cleaned, at most MaxText characters.
func formBody(x *texts, text string) (string, error) {
	body := cleanText(text)
	switch {
	case !utf8.ValidString(text):
		return "", formRefusal(http.StatusUnprocessableEntity, "invalid_body", x.noText, FieldBody)
	case utf8.RuneCountInString(body) > MaxText:
		return "", formRefusal(http.StatusUnprocessableEntity, "invalid_body", fmt.Sprintf(x.longBody, MaxText), FieldBody)
	}
	return body, nil
}

// formPeople checks the people field: at least one, each of them one of the people offered (the person, or someone
// of the family the module has seen; recipients, those of the reminder being changed, first), at most MaxRecipients.
// It also answers the ids offered.
func (s *Service) formPeople(ctx context.Context, c Caller, x *texts, raw string, recipients []string) ([]string, []string, error) {
	var ids []string
	for _, id := range strings.Split(raw, ",") {
		if id = strings.TrimSpace(id); id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, nil, formRefusal(http.StatusUnprocessableEntity, "invalid_people", x.noPeople, FieldFor)
	}
	opts, err := s.peopleOptions(ctx, c, x, recipients)
	if err != nil {
		return nil, nil, err
	}
	offered := make([]string, 0, len(opts))
	for _, o := range opts {
		offered = append(offered, o.ID)
	}
	if len(ids) > MaxRecipients || slices.ContainsFunc(ids, func(id string) bool { return !slices.Contains(offered, id) }) {
		return nil, nil, formRefusal(http.StatusUnprocessableEntity, "invalid_people", x.badPeople, FieldFor)
	}
	return ids, offered, nil
}

// parseWhen reads the when field: a date-time with its offset.
func parseWhen(x *texts, when string) (time.Time, error) {
	at, err := contract.ParseDatetime(when)
	if err != nil {
		return time.Time{}, formRefusal(http.StatusUnprocessableEntity, "invalid_when", x.badWhen, FieldWhen)
	}
	return at, nil
}

// futureWhen refuses a time that has passed.
func (s *Service) futureWhen(x *texts, at time.Time) error {
	if !at.After(s.now()) {
		return formRefusal(http.StatusUnprocessableEntity, "invalid_when", x.pastWhen, FieldWhen)
	}
	return nil
}

// formError turns a refusal of the core into a sentence of the form's language; anything else stays an error.
func formError(err error, x *texts) error {
	var e *Error
	if !errors.As(err, &e) {
		return err
	}
	switch e.Code {
	case "not_found":
		return formRefusal(e.Status, e.Code, x.gone, "")
	case "too_many":
		return formRefusal(e.Status, e.Code, fmt.Sprintf(x.tooMany, MaxReminders), "")
	case "changed":
		return formRefusal(e.Status, e.Code, x.changed, "")
	case "too_many_calls":
		return formRefusal(e.Status, e.Code, fmt.Sprintf(x.tooManyCalls, MaxCallsForOthers), "")
	case "maker_too_many_calls":
		return formRefusal(e.Status, e.Code, fmt.Sprintf(x.makerTooManyCalls, MaxCallsForOthers), "")
	}
	return formRefusal(e.Status, e.Code, x.failed, "")
}
