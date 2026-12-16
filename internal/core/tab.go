package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/schedule"
	"github.com/devXpro/reminders/internal/store"
)

// The tab (family-hub docs/CONTRACT.md, "Tabs"): every person's reminders, in their language and their zone, with
// what they may do with each (the owner and the recipients alike, as for the tools; a snooze only for a call of
// theirs that rings or just rang).

// Sections of the tab, in their order.
const (
	SectionToday     = "today"     // one-offs due today
	SectionSoon      = "soon"      // one-offs due in the next 7 days
	SectionLater     = "later"     // one-offs due later
	SectionRepeating = "repeating" // scheduled repeats
	SectionPaused    = "paused"
	SectionRecent    = "recent" // rung or finished in the last RecentFor
)

// Actions of a row.
const (
	ActionDone   = "done"
	ActionPause  = "pause"
	ActionResume = "resume"
	ActionSnooze = "snooze"
	ActionDelete = "delete"
)

// Icons of the actions (names of the hub's TabIcons), drawn in menus, swipes and the page's buttons.
const (
	IconDone   = "checkmark"
	IconSnooze = "alarm"
	IconPause  = "pause"
	IconResume = "play"
	IconEdit   = "pencil"
	IconDelete = "trash"
	IconAdd    = "plus"
)

// Timing of the tab.
const (
	RecentFor    = 3 * 24 * time.Hour // how far back "Recent" looks
	JustRang     = 15 * time.Minute   // a call of the person this recent may still be snoozed from the tab
	TabSnooze    = 10                 // minutes
	TabRefresh   = 60                 // seconds: refresh_after
	soonDays     = 7
	tabRunsLimit = 2000 // the latest runs the tab looks at
)

// TabRefusal is an action the module refuses, with a sentence for the person in their language.
type TabRefusal struct {
	Status  int
	Code    string
	Message string
}

func (e *TabRefusal) Error() string { return e.Message }

// tabState is what one person's tab is made of.
type tabState struct {
	c     Caller
	x     *texts
	now   time.Time // in the person's zone
	loc   *time.Location
	names map[string]string
	own   map[string]store.Run // reminder → the person's own latest run
	last  map[string]store.Run // reminder → the latest run of anyone
}

// Tab is the tab of the person c, in the language of acceptLanguage.
func (s *Service) Tab(ctx context.Context, c Caller, acceptLanguage string) (contract.TabDocument, error) {
	return s.tab(ctx, c, textsFor(acceptLanguage))
}

func (s *Service) tab(ctx context.Context, c Caller, x *texts) (contract.TabDocument, error) {
	st, items, err := s.tabState(ctx, c, x)
	if err != nil {
		return contract.TabDocument{}, err
	}
	return st.document(items), nil
}

// tabState reads what the person's tab is made of, and the reminders they see.
func (s *Service) tabState(ctx context.Context, c Caller, x *texts) (*tabState, []View, error) {
	l, err := s.List(ctx, c)
	if err != nil {
		return nil, nil, err
	}
	loc, err := schedule.LoadZone(l.Zone)
	if err != nil {
		loc, _ = schedule.LoadZone(schedule.DefaultZone)
	}
	st := tabState{c: c, x: x, now: s.now().In(loc), loc: loc, names: map[string]string{},
		own: map[string]store.Run{}, last: map[string]store.Run{}}
	people, err := s.People(ctx, c)
	if err != nil {
		return nil, nil, err
	}
	for _, p := range people {
		st.names[p.ID] = p.Name
	}
	ids := make([]string, 0, len(l.Items))
	for _, v := range l.Items {
		ids = append(ids, v.ID)
	}
	runs, err := s.st.Runs(ctx, c.Acc, ids, tabRunsLimit)
	if err != nil {
		return nil, nil, err
	}
	for _, run := range runs { // newest first
		if _, ok := st.last[run.Reminder]; !ok {
			st.last[run.Reminder] = run
		}
		if _, ok := st.own[run.Reminder]; !ok && run.Owner == c.Sub {
			st.own[run.Reminder] = run
		}
	}
	return &st, l.Items, nil
}

// document lays the reminders out in sections; empty sections are left out.
func (st *tabState) document(items []View) contract.TabDocument {
	x := st.x
	type row struct {
		sort int64
		row  contract.TabRow
	}
	rows := map[string][]row{}
	today := civilDay(st.now)
	for _, v := range items {
		d := due(v)
		switch {
		case v.Status == store.StatusPaused:
			rows[SectionPaused] = append(rows[SectionPaused], row{v.Created, st.upcoming(v, 0)})
		case v.Status == store.StatusScheduled && d > 0:
			section := SectionRepeating
			if v.Schedule.RRule == "" {
				day := civilDay(time.UnixMilli(d).In(st.loc))
				switch {
				case !day.After(today):
					section = SectionToday
				case !day.After(today.AddDate(0, 0, soonDays)):
					section = SectionSoon
				default:
					section = SectionLater
				}
			}
			rows[section] = append(rows[section], row{d, st.upcoming(v, d)})
		}
		if r, at, ok := st.recent(v); ok {
			rows[SectionRecent] = append(rows[SectionRecent], row{-at, r})
		}
	}
	doc := contract.TabDocument{Version: contract.TabDocumentVersion, Title: x.title, Sections: []contract.TabSection{},
		Empty: &contract.TabEmpty{Title: x.emptyTitle, Text: x.emptyText}, RefreshAfter: TabRefresh,
		Actions: []contract.TabAction{{ID: ActionAdd, Title: x.addAction, Form: FormNewReminder, Icon: IconAdd}}}
	for _, sec := range []struct{ id, title string }{{SectionToday, x.today}, {SectionSoon, x.soon},
		{SectionLater, x.later}, {SectionRepeating, x.repeating}, {SectionPaused, x.paused}, {SectionRecent, x.recent}} {
		rs := rows[sec.id]
		if len(rs) == 0 {
			continue
		}
		slices.SortStableFunc(rs, func(a, b row) int {
			switch {
			case a.sort < b.sort:
				return -1
			case a.sort > b.sort:
				return 1
			}
			return 0
		})
		out := make([]contract.TabRow, 0, len(rs))
		for _, r := range rs {
			out = append(out, r.row)
		}
		doc.Sections = append(doc.Sections, contract.TabSection{ID: sec.id, Title: sec.title, Rows: out})
	}
	fit(&doc, x)
	return doc
}

// tabBudget is the most bytes a tab may take: the hub's bound, less room for the footers and a tab action's toast.
const tabBudget = contract.TabMaxDocumentBytes - 4<<10

// fit keeps the document within the hub's bounds: at most contract.TabMaxRows rows, and at most tabBudget bytes of
// JSON, by leaving out rows from the bottom up (the last section's last row first). A section that lost rows says how
// many in its footer, and the assistant still lists them all.
func fit(doc *contract.TabDocument, x *texts) {
	cut := make([]int, len(doc.Sections))
	total := 0
	for i := range doc.Sections {
		s := &doc.Sections[i]
		keep := max(0, min(len(s.Rows), contract.TabMaxRows-total))
		cut[i], s.Rows, total = len(s.Rows)-keep, s.Rows[:keep], total+keep
	}
	if size := jsonSize(doc); size > tabBudget {
		for i := len(doc.Sections) - 1; i >= 0 && size > tabBudget; i-- {
			s := &doc.Sections[i]
			for len(s.Rows) > 0 && size > tabBudget {
				size -= jsonSize(s.Rows[len(s.Rows)-1]) + 1 // and its comma
				s.Rows = s.Rows[:len(s.Rows)-1]
				cut[i]++
			}
		}
	}
	for i, n := range cut {
		if n > 0 {
			doc.Sections[i].Footer = clipChars(fmt.Sprintf(x.more, n), contract.TabMaxFooter)
		}
	}
}

// jsonSize is how many bytes v takes in JSON, at most: the server writes HTML characters unescaped, in fewer bytes.
func jsonSize(v any) int {
	raw, err := json.Marshal(v)
	if err != nil {
		return 0
	}
	return len(raw)
}

// head is a row's id, emoji and title, cleaned as the hub cleans them; a title with nothing visible left is untitled.
// An emoji the hub would not take as one (contract.ValidEmoji) goes before the title instead.
func head(v View, untitled string) contract.TabRow {
	title := cleanText(v.Title)
	if title == "" {
		title = untitled
	}
	r := contract.TabRow{ID: v.ID, Title: title}
	if e := strings.TrimSpace(v.Emoji); contract.ValidEmoji(e) {
		r.Emoji = e
	} else if e = cleanText(e); e != "" {
		r.Title = e + " " + title
	}
	r.Title = clipChars(r.Title, contract.TabMaxText)
	return r
}

// upcoming is the row of a scheduled or paused reminder: its day and time in one phrase (detail; a repeat's time of
// day, with its words as the subtitle), for whom, and what the person may do with it.
func (st *tabState) upcoming(v View, d int64) contract.TabRow {
	x := st.x
	r := head(v, x.untitled)
	r.People, r.Page = st.rowPersons(v), true
	if p, err := schedule.Parse(v.Schedule); err == nil && v.Schedule.RRule != "" {
		r.Subtitle = x.repeatBare(p)
		r.Detail = p.S.Time
		if d > 0 {
			r.Detail = clock(time.UnixMilli(d).In(st.loc))
		}
	} else if at := oneOffTime(v, d); at > 0 {
		r.Detail = x.rowWhen(time.UnixMilli(at).In(st.loc), st.now)
	}
	r.Subtitle = clipChars(r.Subtitle, contract.TabMaxSubtitle)
	if v.Status == store.StatusPaused {
		r.Actions = []contract.TabAction{{ID: ActionResume, Title: x.resume, Icon: IconResume}}
		if kind := editForm(v); kind != "" {
			r.Actions = append(r.Actions, st.editAction(kind))
		}
		r.Actions = append(r.Actions, st.deleteAction())
		return r
	}
	switch {
	case v.SnoozedUntil > st.now.UnixMilli():
		r.Badge = &contract.TabBadge{Text: x.badgeSnoozed, Tone: contract.ToneWarning}
	case v.Alert == AlertNone:
		r.Badge = &contract.TabBadge{Text: x.badgeQuiet, Tone: contract.ToneNeutral}
	}
	r.Actions = []contract.TabAction{{ID: ActionDone, Title: x.done, Icon: IconDone}, {ID: ActionPause, Title: x.pause, Icon: IconPause}}
	if st.canSnooze(v) {
		r.Actions = append(r.Actions, contract.TabAction{ID: ActionSnooze, Title: x.snooze, Icon: IconSnooze})
	} else if kind := editForm(v); kind != "" { // a row has at most contract.TabMaxActions: Edit waits while Snooze is offered
		r.Actions = append(r.Actions, st.editAction(kind))
	}
	r.Actions = append(r.Actions, st.deleteAction())
	return r
}

// oneOffTime is when a one-off rings (d), or, for a paused one with no next run, when it was set to.
func oneOffTime(v View, d int64) int64 {
	if d > 0 {
		return d
	}
	return v.Schedule.Once
}

// rowPersons is the people of a row: none when the reminder is for the viewer alone (a row of one's own says nothing
// of it), else everyone it is for (persons).
func (st *tabState) rowPersons(v View) []contract.TabPerson {
	out := st.persons(v)
	if len(out) == 1 && out[0].Me {
		return nil
	}
	return out
}

// persons is whom the reminder is for, the viewer first under their own word but with their own initial; at most
// contract.TabMaxPeople.
func (st *tabState) persons(v View) []contract.TabPerson {
	var out []contract.TabPerson
	add := func(id string) {
		if !contract.ValidTabID(id) || len(out) >= contract.TabMaxPeople ||
			slices.ContainsFunc(out, func(p contract.TabPerson) bool { return p.ID == id }) {
			return
		}
		p := contract.TabPerson{ID: id, Name: clipChars(st.name(id), contract.TabMaxPersonName)}
		if id == st.c.Sub {
			p.Initial, p.Name, p.Me = initialOf(st.name(id)), st.x.you, true
		}
		out = append(out, p)
	}
	if slices.Contains(v.Recipients, st.c.Sub) {
		add(st.c.Sub)
	}
	for _, id := range v.Recipients {
		add(id)
	}
	return out
}

// initialOf is the first character (grapheme) of a name, upper-cased: the letter of a person's circle. A name that
// begins with something the hub would not take as one character gives its first rune.
func initialOf(name string) string {
	rs := []rune(strings.TrimSpace(name))
	if len(rs) == 0 {
		return ""
	}
	isFlag := func(r rune) bool { return r >= 0x1F1E6 && r <= 0x1F1FF }
	end := 1
	if isFlag(rs[0]) && len(rs) > 1 && isFlag(rs[1]) {
		end = 2
	}
join:
	for end < len(rs) {
		r := rs[end]
		switch {
		case r == 0x200D && end+1 < len(rs): // a joiner and what it joins
			end += 2
		case unicode.In(r, unicode.Mn, unicode.Me, unicode.Mc) || r == 0xFE0F || r >= 0x1F3FB && r <= 0x1F3FF:
			end++
		default:
			break join
		}
	}
	g := strings.ToUpper(string(rs[:end]))
	if len(g) > maxInitialBytes || strings.ContainsFunc(g, unicode.IsSpace) {
		g = strings.ToUpper(string(rs[0]))
	}
	return g
}

// maxInitialBytes is the most bytes the hub takes in a person's initial.
const maxInitialBytes = 16

// recent is the row of a reminder that rang, or finished, within RecentFor, and when that was. Its detail is when;
// its subtitle says only what is worth saying (runNote), and never the device: that is on the page.
func (st *tabState) recent(v View) (contract.TabRow, int64, bool) {
	x := st.x
	since := st.now.Add(-RecentFor).UnixMilli()
	run, ok := st.own[v.ID]
	if !ok || run.At < since {
		run, ok = st.last[v.ID]
	}
	if ok && run.At < since {
		ok = false
	}
	finished := v.Status == store.StatusFinished && v.Updated >= since
	if !ok && !finished {
		return contract.TabRow{}, 0, false
	}
	r := head(v, x.untitled)
	r.People, r.Page = st.rowPersons(v), true
	at := v.Updated
	if ok {
		at = run.At
		r.Subtitle = clipChars(st.runLine(run, st.runNote(run)), contract.TabMaxSubtitle)
		switch run.State {
		case store.RunUnheard:
			r.Badge = &contract.TabBadge{Text: x.badgeUnheard, Tone: contract.ToneDanger}
		case store.RunSnoozed:
			r.Badge = &contract.TabBadge{Text: x.badgeSnoozed, Tone: contract.ToneWarning}
		}
	}
	r.Detail = x.rowWhen(time.UnixMilli(at).In(st.loc), st.now)
	if st.canSnooze(v) {
		r.Actions = append(r.Actions, contract.TabAction{ID: ActionSnooze, Title: x.snooze, Icon: IconSnooze})
	}
	r.Actions = append(r.Actions, st.deleteAction())
	return r, at, true
}

// runLine puts the name of the person whose run it is before what became of it ("Dana: heard"); the viewer's own run
// is the note alone.
func (st *tabState) runLine(run store.Run, note string) string {
	if run.Owner == st.c.Sub {
		return note
	}
	if note == "" {
		return st.name(run.Owner)
	}
	return st.name(run.Owner) + ": " + note
}

// runNote is what is worth saying of a run on a row of "recent": nothing for a call of the viewer's own that was heard,
// is ringing, or was not rung (the calm default), else the short word of what became of it.
func (st *tabState) runNote(run store.Run) string {
	x := st.x
	switch run.State {
	case store.RunHeard:
		if run.Owner != st.c.Sub {
			return x.heard // the viewer's own heard call is the calm default
		}
	case store.RunSnoozed:
		return fmt.Sprintf(x.snoozedMin, run.Minutes)
	case store.RunDeclined:
		if run.Owner == st.c.Sub {
			return x.declinedYou
		}
		return x.declined
	case store.RunUnheard:
		reason, _, _ := strings.Cut(run.Reason, ":")
		return x.undelivered[reason] // nobody answered: the badge says it
	case store.RunMissed:
		return x.missedShort
	case store.RunEnded:
		return x.ended
	}
	return ""
}

// outcome is what became of a run, in words, with the device that answered it.
func (st *tabState) outcome(run store.Run) string {
	x := st.x
	switch run.State {
	case store.RunRinging:
		return x.ringing
	case store.RunHeard:
		if d := deviceKind(run.ByDevice); d != "" {
			return fmt.Sprintf(x.heardOn, d)
		}
		return x.heard
	case store.RunSnoozed:
		return fmt.Sprintf(x.snoozedFor, run.Minutes)
	case store.RunUnheard:
		reason, _, _ := strings.Cut(run.Reason, ":")
		if w, ok := x.undelivered[reason]; ok {
			return fmt.Sprintf(x.notDelivered, w)
		}
		return x.unheard
	case store.RunMissed:
		return x.missed
	case store.RunSilent:
		return x.silent
	case store.RunDeclined:
		return x.declined
	}
	return x.ended
}

// name is a person of the family by their name; one the module never saw named keeps a short form of the id.
func (st *tabState) name(id string) string { return displayName(st.names[id], id) }

// displayName is a person's name as the hub shows it (cleaned), or a short form of their id when nothing is left of it.
func displayName(name, id string) string {
	if n := cleanText(name); n != "" {
		return n
	}
	return clipChars(id, 12)
}

// canSnooze: the reminder rings the person, and a call of theirs rings now or rang within JustRang.
func (st *tabState) canSnooze(v View) bool {
	run, ok := st.own[v.ID]
	if !v.RingsMe || v.Status == store.StatusPaused || !ok {
		return false
	}
	switch run.State {
	case store.RunRinging:
		return true
	case store.RunHeard, store.RunUnheard:
		return run.Rings > 0 && st.now.Sub(time.UnixMilli(run.T0)) <= JustRang
	}
	return false
}

func (st *tabState) deleteAction() contract.TabAction {
	return contract.TabAction{ID: ActionDelete, Title: st.x.remove, Style: contract.ActionDestructive, Confirm: st.x.confirm, Icon: IconDelete}
}

// editAction opens the form of kind (FormEditReminder or FormEditRepeating).
func (st *tabState) editAction(form string) contract.TabAction {
	return contract.TabAction{ID: ActionEdit, Title: st.x.editAction, Form: form, Icon: IconEdit}
}

// TabAction runs an action of a row of the person's tab, when the tab as it is now still has that row and that
// action for them, and answers the tab as it is after it, with a short confirmation. A refusal is a *TabRefusal.
// Add and Edit open a form: an app that posts them here instead does not know forms yet.
func (s *Service) TabAction(ctx context.Context, c Caller, acceptLanguage string, req contract.TabActionRequest) (contract.TabActionResult, error) {
	x := textsFor(acceptLanguage)
	if req.Action == ActionAdd || req.Action == ActionEdit {
		return contract.TabActionResult{}, &TabRefusal{Status: http.StatusBadRequest, Code: "update_app", Message: x.updateApp}
	}
	doc, err := s.tab(ctx, c, x)
	if err != nil {
		return contract.TabActionResult{}, err
	}
	if !offered(doc, req) {
		if _, err := s.Get(ctx, c, req.Row); errors.Is(err, ErrNotFound) {
			return contract.TabActionResult{}, &TabRefusal{Status: http.StatusNotFound, Code: "gone", Message: x.gone}
		}
		return contract.TabActionResult{}, &TabRefusal{Status: http.StatusConflict, Code: "stale", Message: x.stale}
	}
	var toast string
	switch req.Action {
	case ActionDelete:
		err, toast = s.Delete(ctx, c, req.Row), x.toastRemove
	case ActionSnooze:
		_, err = s.Action(ctx, c, req.Row, "snooze", TabSnooze)
		toast = x.toastSnooze
	case ActionDone:
		_, err = s.Action(ctx, c, req.Row, "done", 0)
		toast = x.toastDone
	case ActionPause:
		_, err = s.Action(ctx, c, req.Row, "pause", 0)
		toast = x.toastPause
	case ActionResume:
		_, err = s.Action(ctx, c, req.Row, "resume", 0)
		toast = x.toastResume
	}
	if err != nil {
		return contract.TabActionResult{}, refusal(err, x)
	}
	s.log.Info("tab action", "reminder", req.Row, "action", req.Action)
	doc, err = s.tab(ctx, c, x)
	if err != nil {
		return contract.TabActionResult{Toast: toast}, nil // done; the hub loads the tab again
	}
	return contract.TabActionResult{Document: &doc, Toast: toast}, nil
}

// offered reports whether the document has the row in the section with the action.
func offered(doc contract.TabDocument, req contract.TabActionRequest) bool {
	for _, sec := range doc.Sections {
		if sec.ID != req.Section {
			continue
		}
		for _, r := range sec.Rows {
			if r.ID == req.Row {
				return slices.ContainsFunc(r.Actions, func(a contract.TabAction) bool { return a.ID == req.Action })
			}
		}
	}
	return false
}

// refusal turns a refusal of the core into a sentence of the tab's language; anything else stays an error.
func refusal(err error, x *texts) error {
	var e *Error
	if !errors.As(err, &e) {
		return err
	}
	msg := x.failed
	switch e.Code {
	case "not_found":
		msg = x.gone
	case "finished":
		msg = x.isFinished
	case "paused":
		msg = x.isPaused
	case "not_recipient":
		msg = x.notYours
	case "changed":
		msg = x.changed
	case "too_many_calls":
		msg = fmt.Sprintf(x.tooManyCalls, MaxCallsForOthers)
	case "maker_too_many_calls":
		msg = fmt.Sprintf(x.makerTooManyCalls, MaxCallsForOthers)
	case "invalid":
		msg = x.overdue // the one refusal of the tab's actions: resuming a reminder whose time has passed
	}
	return &TabRefusal{Status: e.Status, Code: e.Code, Message: msg}
}

// due is when the reminder rings the person next: its next run or their snooze, whichever comes first; 0: never.
func due(v View) int64 {
	d := int64(0)
	if len(v.Next) > 0 {
		d = v.Next[0]
	}
	if v.SnoozedUntil > 0 && (d == 0 || v.SnoozedUntil < d) {
		d = v.SnoozedUntil
	}
	return d
}
