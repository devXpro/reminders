package core

import (
	"slices"
	"sync"
	"time"
)

// The flood guard: the hub has limits of its own (12 calls per person and module in 10 minutes, and per module), these
// stop a loop of this module, or one person, before they reach them. The rings are counted per person rung and per
// author (the person whose reminder rings), never per family. A person's 12 hold both their own reminders and the
// others' (so the module never asks the hub for a call it would refuse), and the others' share of them is at most
// 6, of which one author holds at most 3: no one's volume can take all of a person's calls, and no one author can
// keep another's reminder from ringing them. In each round the worker asks a person's own rings first, then first
// rings before re-rings (Tick). A ring held back is not a ring nobody answered: the run asks again as soon as the
// limit lets it (ring.go).
const (
	// duplicateWithin: a ring of a reminder for a person whose previous ring was asked for less than this long
	// before is that ring seen again, and is not asked for yet.
	duplicateWithin = 5 * time.Second
	personWindow    = 10 * time.Minute
	// personCap rings per person within personWindow, theirs and the others' together: the hub's own limit.
	personCap = 12
	// othersCap of a person's personCap may go to reminders other people made, all together; authorShare of them to
	// one author's.
	othersCap   = 6
	authorShare = 3
	// authorCap rings within personWindow of one author's reminders for other people (16 people of a shared
	// reminder that nobody answers ring 80 times).
	authorCap = 120
	// linkCap links per person within linkWindow, apart from the rings; senderLinkCap links one person sends (one
	// per recipient) and accountLinkCap links of one account, within the same window. All stay below what the
	// hub's push relay takes for one device (60 alerts an hour, docs/PUSH.md in the hub), so that alerts the relay
	// would refuse do not pile up open in the hub.
	linkCap        = 6
	senderLinkCap  = 10
	accountLinkCap = 20
	linkWindow     = 10 * time.Minute
)

// Which limit held a link back (LinkSent.Limited).
const (
	LimitPerson  = "person"  // the recipient had linkCap links lately
	LimitSender  = "sender"  // the sender sent senderLinkCap links lately
	LimitAccount = "account" // the family had accountLinkCap links lately
)

// guard remembers, in memory, what this process asked for lately. The rings are the worker's (one process, on
// the lease), the links the main process's.
type guard struct {
	mu    sync.Mutex
	last  map[string]time.Time   // account|person|reminder → when its latest ring was asked for
	rings map[string][]time.Time // "o|", "f|account|person", "fa|account|person|author", "w|account|author" → rings in personWindow
	links map[string][]time.Time // "p|…", "s|account|sender" and "a|account" → the links asked for within linkWindow
}

func newGuard() *guard {
	return &guard{last: map[string]time.Time{}, rings: map[string][]time.Time{}, links: map[string][]time.Time{}}
}

// ring reports whether a ring of reminder, made by author, for person of acc may be asked for now, and counts it when
// it may; when it may not, retry is when a place frees up.
func (g *guard) ring(acc, author, person, reminder string, now time.Time) (ok bool, retry time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for k, at := range g.last {
		if now.Sub(at) >= duplicateWithin {
			delete(g.last, k)
		}
	}
	prune(g.rings, now, personWindow)
	key := acc + "|" + person + "\x00" + reminder
	if at, seen := g.last[key]; seen {
		return false, at.Add(duplicateWithin)
	}
	own, others := "o|"+acc+"|"+person, "f|"+acc+"|"+person
	held := func(ts []time.Time, limit int) {
		if len(ts) >= limit {
			retry = later(retry, ts[len(ts)-limit].Add(personWindow))
		}
	}
	all := append(slices.Clone(g.rings[own]), g.rings[others]...)
	slices.SortFunc(all, func(a, b time.Time) int { return a.Compare(b) })
	held(all, personCap)
	keys := []string{own}
	if author != person {
		share, sent := "fa|"+acc+"|"+person+"|"+author, "w|"+acc+"|"+author
		held(g.rings[others], othersCap)
		held(g.rings[share], authorShare)
		held(g.rings[sent], authorCap)
		keys = []string{others, share, sent}
	}
	if !retry.IsZero() {
		return false, retry
	}
	g.last[key] = now
	for _, k := range keys {
		g.rings[k] = append(g.rings[k], now)
	}
	return true, time.Time{}
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// link reports which limit holds back a link from sender to person of acc now ("" when none does), and counts it
// when none does.
func (g *guard) link(acc, sender, person string, now time.Time) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	prune(g.links, now, linkWindow)
	pk, sk, ak := "p|"+acc+"|"+person, "s|"+acc+"|"+sender, "a|"+acc
	switch {
	case len(g.links[ak]) >= accountLinkCap:
		return LimitAccount
	case len(g.links[sk]) >= senderLinkCap:
		return LimitSender
	case len(g.links[pk]) >= linkCap:
		return LimitPerson
	}
	for _, k := range []string{pk, sk, ak} {
		g.links[k] = append(g.links[k], now)
	}
	return ""
}

// prune forgets the times older than window.
func prune(m map[string][]time.Time, now time.Time, window time.Duration) {
	for k, ts := range m {
		ts = slices.DeleteFunc(ts, func(at time.Time) bool { return now.Sub(at) >= window })
		if len(ts) == 0 {
			delete(m, k)
		} else {
			m[k] = ts
		}
	}
}
