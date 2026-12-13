package core

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/devXpro/reminders/internal/store"
)

// MaxRecipients is the most people one reminder is for.
const MaxRecipients = 16

// maxPersonName bounds a known person's name (bytes); the hub's names are far shorter.
const maxPersonName = 256

// See writes a person whose name did not change at most once in seenEvery; it remembers at most about maxSeen people.
const (
	seenEvery = time.Minute
	maxSeen   = 4096
)

// Me is the word for the caller among the names of the MCP tools' "for".
const Me = "me"

// Known is a person of the caller's account the module has seen in a verified identity (GET /v1/people).
type Known struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Me   bool   `json:"me"`
}

func personWhere(sub string) string { return "person.name/" + sub }

// See records that the caller was seen in a verified identity under name: from then on the caller is a known
// person of the account, whom others may make reminders for. The name is cleaned as the hub cleans a tab's text
// (one with nothing visible left is no name: the tab shows a short id) and sealed; the latest one counts.
//
// Every request of a person calls it: a person whose name has not changed is written at most once in seenEvery.
func (s *Service) See(ctx context.Context, c Caller, name string) error {
	name = clip(cleanText(strings.ToValidUTF8(name, "")), maxPersonName)
	now, key := s.now(), c.Acc+"|"+c.Sub
	s.seenMu.Lock()
	last, ok := s.seen[key]
	s.seenMu.Unlock()
	if ok && last.name == name && now.Sub(last.at) < seenEvery && !now.Before(last.at) {
		return nil
	}
	b, err := s.box(ctx, c.Acc, true)
	if err != nil {
		return err
	}
	if err := s.st.SeePerson(ctx, c.Acc, c.Sub, b.SealString(name, personWhere(c.Sub)), now.UnixMilli()); err != nil {
		return err
	}
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	if len(s.seen) >= maxSeen {
		for k, v := range s.seen {
			if now.Sub(v.at) >= seenEvery {
				delete(s.seen, k)
			}
		}
	}
	s.seen[key] = seenAt{name: name, at: now}
	return nil
}

// forget drops what See remembers of the account (sub "") or of one person of it.
func (s *Service) forget(acc, sub string) {
	s.seenMu.Lock()
	defer s.seenMu.Unlock()
	for k := range s.seen {
		if a, p, _ := strings.Cut(k, "|"); a == acc && (sub == "" || p == sub) {
			delete(s.seen, k)
		}
	}
}

// People lists the known people of the caller's account, first seen first; the caller is Me.
func (s *Service) People(ctx context.Context, c Caller) ([]Known, error) {
	ps, err := s.st.People(ctx, c.Acc)
	if err != nil || len(ps) == 0 {
		return []Known{}, err
	}
	b, err := s.box(ctx, c.Acc, false)
	if err != nil {
		return nil, err
	}
	out := make([]Known, 0, len(ps))
	for _, p := range ps {
		name, err := b.OpenString(p.Name, personWhere(p.Sub))
		if err != nil {
			return nil, err
		}
		out = append(out, Known{ID: p.Sub, Name: cleanText(name), Me: p.Sub == c.Sub})
	}
	return out, nil
}

// knownWords lists the known people for an error: "Alice (you, per_…), Bella (per_…)".
func knownWords(people []Known) string {
	if len(people) == 0 {
		return "Nobody is known here yet: a person is known once they have used the reminders (ChatGPT, Claude or the app)."
	}
	parts := make([]string, 0, len(people))
	for _, p := range people {
		name := p.Name
		if name == "" {
			name = "(no name)"
		}
		if p.Me {
			parts = append(parts, fmt.Sprintf("%s (you, %s)", name, p.ID))
		} else {
			parts = append(parts, fmt.Sprintf("%s (%s)", name, p.ID))
		}
	}
	return "The known people: " + strings.Join(parts, ", ") + "."
}

// Resolve turns names into person ids for the MCP tools: "me" (any case) is the caller; a known person's id is that
// person, whatever names others have (a name never stands in for an id); any other name must match exactly one known
// person's name, case-insensitively. An unknown or ambiguous name is a refusal that lists the known people.
func (s *Service) Resolve(ctx context.Context, c Caller, names []string) ([]string, error) {
	people, err := s.People(ctx, c)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(names))
	for _, n := range names {
		n = strings.TrimSpace(n)
		if strings.EqualFold(n, Me) {
			ids = append(ids, c.Sub)
			continue
		}
		var hits []Known
		for _, p := range people {
			if p.ID == n {
				hits = append(hits, p)
			}
		}
		if len(hits) == 0 {
			for _, p := range people {
				if p.Name != "" && strings.EqualFold(p.Name, n) {
					hits = append(hits, p)
				}
			}
		}
		switch len(hits) {
		case 0:
			return nil, invalid("Nobody called %q is known here. %s", n, knownWords(people))
		case 1:
			ids = append(ids, hits[0].ID)
		default:
			return nil, invalid("%q fits more than one person: name them by id. %s", n, knownWords(hits))
		}
	}
	return ids, nil
}

// checkRecipients validates the people a reminder is for: at least one, at most MaxRecipients, each the caller or
// a known person of the caller's account. Repeats are dropped; the order stays.
func (s *Service) checkRecipients(ctx context.Context, c Caller, ids []string) ([]string, error) {
	var out []string
	for _, id := range ids {
		if !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	switch {
	case len(out) == 0:
		return nil, invalid("A reminder is for at least one person.")
	case len(out) > MaxRecipients:
		return nil, invalid("A reminder is for at most %d people.", MaxRecipients)
	}
	ps, err := s.st.People(ctx, c.Acc)
	if err != nil {
		return nil, err
	}
	for _, id := range out {
		if id == c.Sub || slices.ContainsFunc(ps, func(p store.Person) bool { return p.Sub == id }) {
			continue
		}
		people, err := s.People(ctx, c)
		if err != nil {
			return nil, err
		}
		return nil, invalid("%q is not a known person of this family. %s", clip(id, 64), knownWords(people))
	}
	return out, nil
}

// bumpAll moves the list version of every person named in lists, once each.
func (s *Service) bumpAll(ctx context.Context, acc string, lists ...[]string) error {
	var done []string
	for _, l := range lists {
		for _, p := range l {
			if slices.Contains(done, p) {
				continue
			}
			done = append(done, p)
			if _, err := s.st.Bump(ctx, acc, p); err != nil {
				return err
			}
		}
	}
	return nil
}

// DeletePerson deletes everything of one person of the account (the hub removed or deactivated them): the
// rings and links for them still waiting in the outbox first, so the hub picks none up after, then their calls and
// history and their settings; then every reminder they made is deleted with its history and its waiting rings, also
// one for others (it is never handed on: a removed person's reminders must not keep ringing anyone); they leave the
// recipients of every reminder someone else made, and one they were the only recipient of is deleted with its
// history. The worker finds nothing more to ring for them, nor for their reminders. The other recipients keep the
// reminders made by others, their calls and history.
//
// The person is buried first (store.Store.Bury): Sweep deletes again what requests and worker rounds still in flight
// write for them after.
func (s *Service) DeletePerson(ctx context.Context, acc, sub string) error {
	s.forget(acc, sub)
	now := s.now()
	if err := s.st.Bury(ctx, acc, sub, now.UnixMilli(), now.Add(GraveFor).UnixMilli()); err != nil {
		return err
	}
	return s.erasePerson(ctx, acc, sub, now.UnixMilli())
}

// erasePerson is DeletePerson without the grave, of what was written up to before (Unix ms): the person's records,
// the reminders they made up to then, and their place in the others' reminders not changed since.
func (s *Service) erasePerson(ctx context.Context, acc, sub string, before int64) error {
	if err := s.st.DeletePerson(ctx, acc, sub, before); err != nil {
		return err
	}
	rs, err := s.st.Reminders(ctx, acc, sub)
	if err != nil {
		return err
	}
	for _, r := range rs {
		// Made by them up to before, or holding them unchanged since: of the person as they were deleted.
		if r.Owner == sub && r.Created > before || r.Owner != sub && r.Updated > before {
			continue
		}
		if err := s.leave(ctx, r, sub); err != nil {
			return err
		}
	}
	return nil
}

// leave deletes r when sub made it or was its only recipient (its runs and waiting rings go with it), else takes sub
// out of its recipients.
func (s *Service) leave(ctx context.Context, r store.Reminder, sub string) error {
	for range 5 {
		rest := slices.DeleteFunc(slices.Clone(r.Recipients), func(p string) bool { return p == sub })
		if r.Owner == sub || len(rest) == 0 {
			if err := s.st.DeleteReminder(ctx, r.Acc, sub, r.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
			if err := s.st.DeleteRuns(ctx, r.Acc, r.ID); err != nil {
				return err
			}
			return s.bumpAll(ctx, r.Acc, rest)
		}
		next := r
		next.Recipients = rest
		next.Snoozes = slices.DeleteFunc(slices.Clone(r.Snoozes), func(z store.Snooze) bool { return z.Person == sub })
		next.Version++
		next.Updated = s.now().UnixMilli()
		s.arm(&next)
		err := s.st.ReplaceReminder(ctx, next, r.Version)
		if err == nil {
			return s.bumpAll(ctx, r.Acc, rest, []string{next.Owner})
		}
		if !errors.Is(err, store.ErrConflict) {
			return err
		}
		if r, err = s.st.Reminder(ctx, r.Acc, sub, r.ID); err != nil { // changed meanwhile: read it again
			if errors.Is(err, store.ErrNotFound) {
				return nil
			}
			return err
		}
	}
	return fmt.Errorf("core: reminder %s kept changing", r.ID)
}
