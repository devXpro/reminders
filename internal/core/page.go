package core

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/schedule"
	"github.com/devXpro/reminders/internal/store"
)

// The row's page (family-hub docs/CONTRACT.md, "Row pages"): what a tap on a row of the tab opens. It is the person's
// own view of one reminder they see, with the buttons the row has (Edit apart, which the page draws at the top).

// Page is the page of the reminder row of the person c, in the language of acceptLanguage. A reminder the person
// does not see, or that is on no row of their tab, is a *TabRefusal 404 gone. The section only picks which row's
// buttons to take when the reminder is on two rows (the list and "recent").
func (s *Service) Page(ctx context.Context, c Caller, acceptLanguage, section, row string) (contract.TabPage, error) {
	x := textsFor(acceptLanguage)
	gone := &TabRefusal{Status: http.StatusNotFound, Code: "gone", Message: x.gone}
	st, items, err := s.tabState(ctx, c, x)
	if err != nil {
		return contract.TabPage{}, err
	}
	vi := slices.IndexFunc(items, func(v View) bool { return v.ID == row })
	if vi < 0 {
		return contract.TabPage{}, gone
	}
	v := items[vi]
	doc := st.document(items)
	var tr contract.TabRow
	found := false
	for _, pass := range []bool{true, false} { // the requested section first, then any
		for _, sec := range doc.Sections {
			if found || (pass && sec.ID != section) {
				continue
			}
			if i := slices.IndexFunc(sec.Rows, func(r contract.TabRow) bool { return r.ID == row }); i >= 0 {
				tr, found = sec.Rows[i], true
			}
		}
	}
	if !found {
		return contract.TabPage{}, gone
	}

	h := head(v, x.untitled)
	p := contract.TabPage{Version: contract.TabDocumentVersion, Emoji: h.Emoji, Title: h.Title}
	p.Subtitle = st.pageWhen(v)
	if v.Alert == AlertNone {
		p.Badge = &contract.TabBadge{Text: x.pageQuiet, Tone: contract.ToneNeutral}
	} else {
		p.Badge = &contract.TabBadge{Text: x.badgeCall, Tone: contract.ToneAccent}
	}
	if people := st.persons(v); len(people) > 0 { // every recipient, the viewer too: the row leaves them out when alone
		p.Blocks = append(p.Blocks, contract.TabBlock{Type: contract.BlockPeople, Title: x.pageFor, People: people})
	}
	if text := cleanText(v.Text); text != "" && v.Text != v.Title { // the model shows the title where there is no text
		p.Blocks = append(p.Blocks, contract.TabBlock{Type: contract.BlockText, Title: x.pageText,
			Text: clipChars(text, contract.TabMaxBlockText)})
	}
	p.Blocks = append(p.Blocks, contract.TabBlock{Type: contract.BlockFacts, Title: x.pageWhen, Facts: st.pageFacts(v)})
	for _, a := range tr.Actions {
		if a.ID != ActionEdit {
			p.Actions = append(p.Actions, a)
		}
	}
	if form := editForm(v); form != "" {
		e := st.editAction(form)
		p.Edit = &e
	}
	return p, nil
}

// pageWhen is the page's subtitle: when the reminder rings next ("today, 21:15"), its repeat when it is paused, or
// that it is finished.
func (st *tabState) pageWhen(v View) string {
	x := st.x
	switch {
	case v.Status == store.StatusScheduled && len(v.Next) > 0:
		return x.when(time.UnixMilli(v.Next[0]).In(st.loc), st.now)
	case v.Status == store.StatusFinished:
		return x.finished
	}
	if p, err := schedule.Parse(v.Schedule); err == nil {
		if v.Schedule.RRule != "" {
			return x.repeat(p)
		}
		return x.when(time.UnixMilli(v.Schedule.Once).In(st.loc), st.now)
	}
	return ""
}

// pageFacts are the lines of the "when" card: the next run, the repeat, the state, and a snooze that is on.
func (st *tabState) pageFacts(v View) []contract.TabFact {
	x := st.x
	var facts []contract.TabFact
	if v.Status == store.StatusScheduled && len(v.Next) > 0 {
		facts = append(facts, contract.TabFact{Label: x.factNext, Value: x.when(time.UnixMilli(v.Next[0]).In(st.loc), st.now)})
	}
	repeat := x.repeatNone
	if p, err := schedule.Parse(v.Schedule); err == nil && v.Schedule.RRule != "" {
		repeat = x.repeat(p)
	}
	status := x.statusWaiting
	switch v.Status {
	case store.StatusPaused:
		status = x.statusPaused
	case store.StatusFinished:
		status = x.finished
	}
	facts = append(facts, contract.TabFact{Label: x.factRepeat, Value: clipChars(repeat, contract.TabMaxFactValue)},
		contract.TabFact{Label: x.factStatus, Value: status})
	if v.SnoozedUntil > st.now.UnixMilli() {
		facts = append(facts, contract.TabFact{Label: x.factSnoozed,
			Value: x.when(time.UnixMilli(v.SnoozedUntil).In(st.loc), st.now)})
	}
	if run, ok := st.lastRun(v); ok {
		line := x.lastCall(time.UnixMilli(run.At).In(st.loc), st.now) + " · " + st.runLine(run, st.outcome(run))
		facts = append(facts, contract.TabFact{Label: x.factLast, Value: clipChars(line, contract.TabMaxFactValue)})
	}
	if v.Owner != st.c.Sub {
		facts = append(facts, contract.TabFact{Label: x.factAuthor,
			Value: clipChars(st.name(v.Owner), contract.TabMaxFactValue)})
	}
	return facts
}

// lastRun is the latest call of the reminder: the viewer's own, else anyone's.
func (st *tabState) lastRun(v View) (store.Run, bool) {
	if run, ok := st.own[v.ID]; ok {
		return run, true
	}
	run, ok := st.last[v.ID]
	return run, ok
}
