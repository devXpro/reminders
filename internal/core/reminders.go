package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/devXpro/reminders/internal/schedule"
	"github.com/devXpro/reminders/internal/store"
	"github.com/devXpro/reminders/internal/vault"
)

// View is a reminder as the API shows it, plus Repeat, the rule in words.
type View struct {
	ID           string            `json:"id"`
	Title        string            `json:"title"`
	Text         string            `json:"text"`
	Emoji        string            `json:"emoji,omitempty"`
	Status       string            `json:"status"`
	Schedule     schedule.Schedule `json:"schedule"`
	Repeat       string            `json:"repeat"`
	Alert        string            `json:"alert"`
	Next         []int64           `json:"next"`
	LastRun      int64             `json:"last_run"`
	SnoozedUntil int64             `json:"snoozed_until"`
	Created      int64             `json:"created"`
	Updated      int64             `json:"updated"`
	Owner        string            `json:"owner"`            // who made it: sees and changes it, rung only as a recipient
	Editor       string            `json:"editor,omitempty"` // a recipient who last wrote its title or text; "": the owner
	Recipients   []string          `json:"recipients"`       // the people it is for: they see it, change it and are rung
	RingsMe      bool              `json:"rings_me"`         // the viewer is a recipient: it rings them
	Version      int64             `json:"version"`
}

// Input is a reminder to create, or the fields of one to change: an absent field stays as it is.
type Input struct {
	Title    *string            `json:"title"`
	Text     *string            `json:"text"`
	Emoji    *string            `json:"emoji"`
	Status   *string            `json:"status"` // scheduled or paused
	Schedule *schedule.Schedule `json:"schedule"`
	Alert    *string            `json:"alert"`
	// Recipients are the people it is for (person ids); absent on create: the caller alone.
	Recipients *[]string `json:"recipients"`
	// Version, when set on an update, is the version the change was made on: another version is a 409.
	Version *int64 `json:"version"`
}

func where(field, id string) string { return "reminder." + field + "/" + id }

// snoozeOf is when person's snooze of r rings them again; 0: they did not snooze it.
func snoozeOf(r store.Reminder, person string) int64 {
	for _, z := range r.Snoozes {
		if z.Person == person {
			return z.Until
		}
	}
	return 0
}

// view opens a stored reminder for me, its owner or one of its recipients: SnoozedUntil is their own snooze, RingsMe
// whether it rings them.
func view(b *vault.Box, r store.Reminder, me string) (View, error) {
	title, err := b.OpenString(r.Title, where("title", r.ID))
	if err != nil {
		return View{}, err
	}
	text, err := b.OpenString(r.Text, where("text", r.ID))
	if err != nil {
		return View{}, err
	}
	emoji, err := b.OpenString(r.Emoji, where("emoji", r.ID))
	if err != nil {
		return View{}, err
	}
	if text == "" {
		text = title
	}
	v := View{ID: r.ID, Title: title, Text: text, Emoji: emoji, Status: r.Status, Schedule: r.Schedule, Alert: r.Alert,
		Next: r.Next, LastRun: r.LastRun, SnoozedUntil: snoozeOf(r, me), Created: r.Created, Updated: r.Updated,
		Owner: r.Owner, Editor: r.Editor, Recipients: slices.Clone(r.Recipients), RingsMe: r.For(me), Version: r.Version}
	if v.Next == nil {
		v.Next = []int64{}
	}
	if v.Recipients == nil {
		v.Recipients = []string{}
	}
	if p, err := schedule.Parse(r.Schedule); err == nil {
		v.Repeat = p.Phrase()
		if p.IsOnce() { // the time of day of a one-off, for clients that show one
			v.Schedule.Time = time.UnixMilli(r.Schedule.Once).In(p.Loc).Format("15:04")
		}
	}
	return v, nil
}

// arm computes the next runs and when the worker acts next. A scheduled reminder that will never run again is
// finished.
func (s *Service) arm(r *store.Reminder) {
	r.Next, r.Due = nil, 0
	if r.Status != store.StatusScheduled {
		r.Snoozes = nil
		return
	}
	p, err := schedule.Parse(r.Schedule)
	if err != nil { // stored schedules are valid; a broken one never rings
		s.log.Error("a stored schedule does not parse", "reminder", r.ID)
		return
	}
	for _, t := range p.After(time.UnixMilli(r.Cursor), nextCount) {
		r.Next = append(r.Next, t.UnixMilli())
	}
	if len(r.Next) > 0 {
		r.Due = r.Next[0]
	}
	for _, z := range r.Snoozes {
		if r.Due == 0 || z.Until < r.Due {
			r.Due = z.Until
		}
	}
	if r.Due == 0 {
		r.Status, r.Finished = store.StatusFinished, s.now().UnixMilli()
	}
}

// save writes r over the stored version, bumps the list version of the owner and every recipient (and of those in
// before, the recipients it had) and returns the view for me.
func (s *Service) save(ctx context.Context, b *vault.Box, r store.Reminder, me string, before []string) (View, error) {
	prev := r.Version
	r.Version++
	r.Updated = s.now().UnixMilli()
	s.arm(&r)
	if err := s.st.ReplaceReminder(ctx, r, prev); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return View{}, conflict("changed", "The reminder changed meanwhile. Read it again and retry.")
		}
		return View{}, err
	}
	if err := s.bumpAll(ctx, r.Acc, r.Recipients, before, []string{r.Owner}); err != nil {
		return View{}, err
	}
	return view(b, r, me)
}

// roomFor refuses when one of people sees MaxReminders already. It counts, and reads no reminder. The caller holds
// the account's lock (lockAccount) until the new reminder is written, so that parallel requests cannot pass the
// bound together.
func (s *Service) roomFor(ctx context.Context, c Caller, people []string) error {
	for _, p := range people {
		n, err := s.st.CountReminders(ctx, c.Acc, p)
		if err != nil {
			return err
		}
		if n < MaxReminders {
			continue
		}
		if p == c.Sub {
			return conflict("too_many", fmt.Sprintf("You have %d reminders, the most there may be. Delete some first.", MaxReminders))
		}
		return conflict("too_many", fmt.Sprintf("Someone it is for has %d reminders, the most there may be.", MaxReminders))
	}
	return nil
}

// MaxCallsForOthers is how many of one person's reminders may ring other people at once, per family: scheduled, with
// a call, for someone besides their maker. Reminders a person makes for themselves alone, paused ones and list-only
// ones do not count: the bound is on how much one person can make others' phones ring.
const MaxCallsForOthers = 20

// capCalls is roomToCall on r as it will be written (armed: its next runs computed), so that any change that gives a
// reminder that calls others a next run again (a new time, a resume, more people, a call) is counted, whoever makes
// it and however (was: r counted as it was stored).
func (s *Service) capCalls(ctx context.Context, c Caller, r store.Reminder, was bool) error {
	s.arm(&r)
	return s.roomToCall(ctx, c, r, was)
}

// roomToCall refuses when r would ring others (store.Reminder.CallsOthers) and its maker has MaxCallsForOthers such
// reminders already; was says that r counted before the change, so it is not counted twice. The caller holds the
// account's lock (lockAccount) until r is written.
func (s *Service) roomToCall(ctx context.Context, c Caller, r store.Reminder, was bool) error {
	if was || !r.CallsOthers() {
		return nil
	}
	n, err := s.st.CountCallsForOthers(ctx, r.Acc, r.Owner)
	switch {
	case err != nil:
		return err
	case n < MaxCallsForOthers:
		return nil
	case r.Owner == c.Sub:
		return conflict("too_many_calls", fmt.Sprintf(english.tooManyCalls, MaxCallsForOthers))
	}
	return conflict("maker_too_many_calls", fmt.Sprintf(english.makerTooManyCalls, MaxCallsForOthers))
}

// Create makes a reminder of the caller (its owner, who sees it whether or not they are a recipient), for its
// recipients (the caller alone when none are given).
func (s *Service) Create(ctx context.Context, c Caller, in Input) (View, error) {
	if in.Title == nil || in.Schedule == nil {
		return View{}, invalid("A reminder needs a title and a schedule.")
	}
	title, err := checkTitle(*in.Title)
	if err != nil {
		return View{}, err
	}
	var text, emoji string
	if in.Text != nil {
		if text, err = checkText(*in.Text); err != nil {
			return View{}, err
		}
	}
	if in.Emoji != nil {
		emoji = emojiOf(*in.Emoji)
	}
	alert := AlertCall
	if in.Alert != nil {
		if alert, err = checkAlert(*in.Alert); err != nil {
			return View{}, err
		}
	}
	status := store.StatusScheduled
	if in.Status != nil {
		if *in.Status != store.StatusScheduled && *in.Status != store.StatusPaused {
			return View{}, invalid("A new reminder is scheduled or paused.")
		}
		status = *in.Status
	}
	p, err := s.parseSchedule(*in.Schedule)
	if err != nil {
		return View{}, err
	}
	recipients := []string{c.Sub}
	if in.Recipients != nil {
		if recipients, err = s.checkRecipients(ctx, c, *in.Recipients); err != nil {
			return View{}, err
		}
	}
	unlock, err := s.lockAccount(ctx, c.Acc)
	if err != nil {
		return View{}, err
	}
	defer unlock()
	if err := s.roomFor(ctx, c, union(recipients, c.Sub)); err != nil {
		return View{}, err
	}
	b, err := s.box(ctx, c.Acc, true)
	if err != nil {
		return View{}, err
	}
	now := s.now().UnixMilli()
	r := store.Reminder{ID: newID(), Acc: c.Acc, Owner: c.Sub, Recipients: recipients, Status: status, Schedule: p.S,
		Alert: alert, Cursor: now, Created: now, Updated: now, Version: 1}
	r.Title = b.SealString(title, where("title", r.ID))
	r.Text = b.SealString(text, where("text", r.ID))
	r.Emoji = b.SealString(emoji, where("emoji", r.ID))
	s.arm(&r)
	if err := s.roomToCall(ctx, c, r, false); err != nil {
		return View{}, err
	}
	if err := s.st.InsertReminder(ctx, r); err != nil {
		return View{}, err
	}
	if err := s.bumpAll(ctx, c.Acc, recipients, []string{c.Sub}); err != nil {
		return View{}, err
	}
	s.log.Info("reminder created", "reminder", r.ID, "recipients", len(recipients))
	return view(b, r, c.Sub)
}

// load returns a reminder the caller sees (its owner or a recipient), and the account's box.
func (s *Service) load(ctx context.Context, c Caller, id string) (store.Reminder, *vault.Box, error) {
	if !ValidID(id) {
		return store.Reminder{}, nil, ErrNotFound
	}
	r, err := s.st.Reminder(ctx, c.Acc, c.Sub, id)
	if errors.Is(err, store.ErrNotFound) {
		return r, nil, ErrNotFound
	}
	if err != nil {
		return r, nil, err
	}
	b, err := s.box(ctx, c.Acc, false)
	return r, b, err
}

// Get returns a reminder the caller sees.
func (s *Service) Get(ctx context.Context, c Caller, id string) (View, error) {
	r, b, err := s.load(ctx, c, id)
	if err != nil {
		return View{}, err
	}
	return view(b, r, c.Sub)
}

// Update changes the given fields of a reminder the caller sees. A new schedule starts from now: runs before now do
// not count. New recipients replace the old ones: one taken out stops ringing (their call ends) and no longer sees
// it, unless they are its owner, who always sees it.
func (s *Service) Update(ctx context.Context, c Caller, id string, in Input) (View, error) {
	// People or a call may be added: counted and written under the account's lock.
	unlock, err := s.lockAccount(ctx, c.Acc)
	if err != nil {
		return View{}, err
	}
	defer unlock()
	r, b, err := s.load(ctx, c, id)
	if err != nil {
		return View{}, err
	}
	was := r.CallsOthers()
	if in.Version != nil && *in.Version != r.Version {
		return View{}, conflict("changed", "The reminder changed meanwhile. Read it again and retry.")
	}
	if in.Title != nil {
		t, err := checkTitle(*in.Title)
		if err != nil {
			return View{}, err
		}
		r.Title = b.SealString(t, where("title", r.ID))
	}
	if in.Text != nil {
		t, err := checkText(*in.Text)
		if err != nil {
			return View{}, err
		}
		r.Text = b.SealString(t, where("text", r.ID))
	}
	switch { // whose words the title and the text are now
	case (in.Title != nil || in.Text != nil) && c.Sub != r.Owner:
		r.Editor = c.Sub
	case in.Title != nil && in.Text != nil:
		r.Editor = "" // the owner wrote both again
	}
	if in.Emoji != nil {
		r.Emoji = b.SealString(emojiOf(*in.Emoji), where("emoji", r.ID))
	}
	if in.Alert != nil {
		if r.Alert, err = checkAlert(*in.Alert); err != nil {
			return View{}, err
		}
		if r.Alert == AlertNone {
			s.endRinging(ctx, r, store.RunEnded, 0) // list only from now: a call that rings now stops
		}
	}
	if in.Schedule != nil {
		p, err := s.parseSchedule(*in.Schedule)
		if err != nil {
			return View{}, err
		}
		r.Schedule, r.Cursor, r.Snoozes, r.Finished = p.S, s.now().UnixMilli(), nil, 0
		if r.Status == store.StatusFinished {
			r.Status = store.StatusScheduled
		}
	}
	before := slices.Clone(r.Recipients)
	if in.Recipients != nil {
		next, err := s.checkRecipients(ctx, c, *in.Recipients)
		if err != nil {
			return View{}, err
		}
		var added, removed []string
		for _, p := range next {
			if !r.Sees(p) { // the owner sees it already: not one more for them
				added = append(added, p)
			}
		}
		for _, p := range r.Recipients {
			if !slices.Contains(next, p) {
				removed = append(removed, p)
			}
		}
		if err := s.roomFor(ctx, c, added); err != nil {
			return View{}, err
		}
		if len(removed) > 0 {
			s.endRinging(ctx, r, store.RunEnded, 0, removed...)
			r.Snoozes = slices.DeleteFunc(r.Snoozes, func(z store.Snooze) bool { return slices.Contains(removed, z.Person) })
		}
		r.Recipients = next
	}
	if in.Status != nil {
		switch *in.Status {
		case r.Status:
		case store.StatusPaused:
			err = s.pause(ctx, &r)
		case store.StatusScheduled:
			err = s.resume(&r)
		default:
			return View{}, invalid("The status changes to scheduled or paused; done finishes a reminder.")
		}
		if err != nil {
			return View{}, err
		}
	}
	if err := s.capCalls(ctx, c, r, was); err != nil {
		return View{}, err
	}
	return s.save(ctx, b, r, c.Sub, before)
}

// Action runs pause, resume, done or snooze (minutes; 0 is the default 10) on a reminder the caller sees. Pause,
// resume and done are the reminder's, for every recipient; a snooze is the caller's alone, so only a recipient may
// snooze (the owner who is not one has no call to put off: 409 not_recipient).
//
// Each is checked against MaxCallsForOthers (capCalls): resume can give a reminder a next run again.
func (s *Service) Action(ctx context.Context, c Caller, id, action string, minutes int) (View, error) {
	unlock, err := s.lockAccount(ctx, c.Acc)
	if err != nil {
		return View{}, err
	}
	defer unlock()
	r, b, err := s.load(ctx, c, id)
	if err != nil {
		return View{}, err
	}
	was := r.CallsOthers()
	switch action {
	case "pause":
		err = s.pause(ctx, &r)
	case "resume":
		err = s.resume(&r)
	case "done":
		err = s.done(ctx, &r)
	case "snooze":
		err = s.snooze(ctx, &r, c.Sub, minutes, 0)
	default:
		return View{}, invalid("The action is pause, resume, done or snooze.")
	}
	if err == nil {
		err = s.capCalls(ctx, c, r, was)
	}
	if err != nil {
		return View{}, err
	}
	return s.save(ctx, b, r, c.Sub, nil)
}

// union is people with person added when missing.
func union(people []string, person string) []string {
	if slices.Contains(people, person) {
		return people
	}
	return append(slices.Clone(people), person)
}

// pause pauses r; its calls end for everyone.
func (s *Service) pause(ctx context.Context, r *store.Reminder) error {
	if r.Status == store.StatusFinished {
		return conflict("finished", "The reminder is finished; give it a new time instead.")
	}
	r.Status = store.StatusPaused
	s.endRinging(ctx, *r, store.RunEnded, 0)
	return nil
}

// resume schedules a paused r again from now; it does not catch up.
func (s *Service) resume(r *store.Reminder) error {
	switch r.Status {
	case store.StatusFinished:
		return conflict("finished", "The reminder is finished; give it a new time instead.")
	case store.StatusPaused:
	default:
		return nil
	}
	if p, err := schedule.Parse(r.Schedule); err == nil && len(p.After(s.now(), 1)) == 0 {
		return invalid("Its time has passed: give the reminder a new time.")
	}
	r.Status, r.Cursor = store.StatusScheduled, s.now().UnixMilli()
	return nil
}

// done finishes a one-off, or skips the next run of a repeat. A reminder that rings now is answered instead:
// the calls end (every recipient's) and the following runs stay. The snoozes go.
func (s *Service) done(ctx context.Context, r *store.Reminder) error {
	ringing := s.endRinging(ctx, *r, store.RunEnded, 0)
	r.Snoozes = nil
	p, err := schedule.Parse(r.Schedule)
	switch {
	case err != nil || p.IsOnce():
		r.Status, r.Finished = store.StatusFinished, s.now().UnixMilli()
	case ringing:
	case r.Status == store.StatusScheduled && len(r.Next) > 0:
		r.Cursor = r.Next[0]
	case r.Status == store.StatusScheduled:
		r.Status, r.Finished = store.StatusFinished, s.now().UnixMilli()
	default:
		return conflict(r.Status, "The reminder is "+r.Status+": nothing to skip.")
	}
	return nil
}

// snooze rings person (a recipient) again in minutes, and ends their call that rings now; the other recipients'
// calls and snoozes stay as they are. A finished one-off comes back for it; a paused reminder does not. One who is
// not a recipient (an owner who made it for others) has nothing to snooze. declines is the declined calls in a row
// that led to it (0: a snooze by hand).
func (s *Service) snooze(ctx context.Context, r *store.Reminder, person string, minutes, declines int) error {
	if !r.For(person) {
		return conflict("not_recipient", "This reminder does not ring you, so there is nothing to snooze: it is for the others. "+
			"Pause it, mark it done, or add yourself to the people it is for.")
	}
	if minutes == 0 {
		minutes = DefaultSnooze
	}
	if minutes < 1 || minutes > MaxSnooze {
		return invalid("A snooze is 1 to %d minutes.", MaxSnooze)
	}
	if r.Status == store.StatusPaused {
		return conflict("paused", "The reminder is paused: resume it first.")
	}
	s.endRinging(ctx, *r, store.RunSnoozed, minutes, person)
	if r.Status == store.StatusFinished {
		r.Status, r.Finished, r.Cursor = store.StatusScheduled, 0, s.now().UnixMilli()
	}
	until := s.now().Add(time.Duration(minutes) * time.Minute).UnixMilli()
	r.Snoozes = append(slices.DeleteFunc(r.Snoozes, func(z store.Snooze) bool { return z.Person == person }),
		store.Snooze{Person: person, Until: until, Declines: declines})
	return nil
}

// endRinging ends the runs of r that ring now, in state (a snooze: for minutes), and reports whether there were
// any: the runs of people, or of every recipient when none are named. Their rings that wait in the outbox go back;
// a ring the hub has picked up already rings to its end.
func (s *Service) endRinging(ctx context.Context, r store.Reminder, state string, minutes int, people ...string) bool {
	runs, err := s.st.Runs(ctx, r.Acc, []string{r.ID}, 10*MaxRecipients)
	if err != nil {
		s.log.Warn("the runs of a reminder could not be read", "reminder", r.ID, "err", err)
		return false
	}
	var ended []string
	for _, run := range runs {
		if run.State != store.RunRinging || len(people) > 0 && !slices.Contains(people, run.Owner) {
			continue
		}
		ended = append(ended, run.ID)
		next := run
		next.State, next.NextRing, next.Await, next.Acted, next.Minutes = state, 0, false, s.now().UnixMilli(), minutes
		if err := s.st.ReplaceRun(ctx, next, run.State, run.Rings); err != nil && !errors.Is(err, store.ErrConflict) {
			s.log.Warn("a run could not be ended", "call", run.ID, "err", err)
		}
	}
	if err := s.st.DropRunItems(ctx, ended); err != nil {
		s.log.Warn("the rings of a reminder could not be taken back", "reminder", r.ID, "err", err)
	}
	return len(ended) > 0
}

// Delete removes a reminder the caller sees, for everyone, with its history.
func (s *Service) Delete(ctx context.Context, c Caller, id string) error {
	r, _, err := s.load(ctx, c, id)
	if err != nil {
		return err
	}
	if err := s.st.DeleteReminder(ctx, c.Acc, c.Sub, id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	if err := s.st.DeleteRuns(ctx, c.Acc, id); err != nil {
		return err
	}
	err = s.bumpAll(ctx, c.Acc, r.Recipients, []string{r.Owner})
	s.log.Info("reminder deleted", "reminder", id)
	return err
}

// List is the reminders the caller sees (made or is a recipient of), with the caller's list version and zone.
type List struct {
	Version int64  `json:"version"`
	Items   []View `json:"items"`
	Zone    string `json:"zone"`
}

// Version is the caller's list version.
func (s *Service) Version(ctx context.Context, c Caller) (int64, error) {
	p, err := s.st.Person(ctx, c.Acc, c.Sub)
	if errors.Is(err, store.ErrNotFound) {
		return 0, nil
	}
	return p.Version, err
}

// List returns every reminder the caller sees (made or is a recipient of), oldest first.
func (s *Service) List(ctx context.Context, c Caller) (List, error) {
	version, err := s.Version(ctx, c)
	if err != nil {
		return List{}, err
	}
	zone, err := s.Zone(ctx, c)
	if err != nil {
		return List{}, err
	}
	out := List{Version: version, Items: []View{}, Zone: zone}
	rs, err := s.st.Reminders(ctx, c.Acc, c.Sub)
	if err != nil || len(rs) == 0 {
		return out, err
	}
	b, err := s.box(ctx, c.Acc, false)
	if err != nil {
		return List{}, err
	}
	for _, r := range rs {
		v, err := view(b, r, c.Sub)
		if err != nil {
			return List{}, err
		}
		out.Items = append(out.Items, v)
	}
	return out, nil
}
