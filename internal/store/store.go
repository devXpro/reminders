// Package store keeps the module's data: accounts and their wrapped data keys, people's settings and list
// versions, reminders, runs (calls) and the outbox of notifications for the hub. Two implementations share one
// behaviour, checked by the same suite (storetest): Mongo for the module, memory for tests. Sensitive fields arrive
// here sealed (package vault); the store never sees a key.
//
// Every query of a person's data names the account and the person: nothing here lists across people except the
// worker's due queries, which return what the worker must ring, and the outbox, which the hub reads as a whole.
package store

import (
	"context"
	"errors"
	"slices"

	"github.com/devXpro/reminders/internal/schedule"
)

// ErrNotFound is returned when the record does not exist (for that account and person).
var ErrNotFound = errors.New("store: not found")

// ErrConflict is returned when a conditional write lost against another one, or a record exists already.
var ErrConflict = errors.New("store: conflict")

// Reminder statuses.
const (
	StatusScheduled = "scheduled"
	StatusPaused    = "paused"
	StatusFinished  = "finished"
)

// Run states. A run is one time a reminder came due: it rings until heard or snoozed, at most MaxRings times.
const (
	RunRinging = "ringing"
	RunHeard   = "heard"
	RunSnoozed = "snoozed"
	RunUnheard = "unheard" // rang MaxRings times and nobody answered, or could not be delivered (Run.Reason)
	RunMissed  = "missed"  // came due while the worker was down, more than the catch-up limit ago: not rung
	RunEnded   = "ended"   // ended by a change: the reminder was done, paused or deleted while it rang
	RunSilent  = "silent"  // came due with alert none: recorded, not rung
	// RunDeclined: declined once more after the declines in a row that snooze it (core.MaxDeclines): not rung again
	// until the reminder's next run.
	RunDeclined = "declined"
)

// Account is a family: its data key, wrapped by the KEK.
type Account struct {
	ID      string `bson:"_id"`
	Wrapped []byte `bson:"wrapped"`
	Created int64  `bson:"created"`
}

// Person is one person's settings and the version of their reminder list, and, once the module saw the person in
// a verified identity, their name (sealed) and when it saw them first and last: the account's known people.
type Person struct {
	Acc     string `bson:"acc"`
	Sub     string `bson:"sub"`
	Zone    string `bson:"zone,omitempty"`
	Version int64  `bson:"version"`
	Name    []byte `bson:"name,omitempty"`
	First   int64  `bson:"first,omitempty"` // 0: never seen in an identity (only settings or a list version)
	Last    int64  `bson:"last,omitempty"`
}

// Reminder is a stored reminder. Title, Text and Emoji are sealed. Owner made it; Recipients are the people of the
// account it is for. The owner and every recipient see it and may change it; only the recipients are rung by it
// (the owner too when they are one). A reminder stored before recipients existed is migrated to [Owner] when the
// store opens.
type Reminder struct {
	ID         string   `bson:"_id"`
	Acc        string   `bson:"acc"`
	Owner      string   `bson:"owner"`
	Recipients []string `bson:"recipients"`
	// Editor is the recipient who last wrote its title or text, when that was not its owner; "": the owner's words.
	Editor   string            `bson:"editor,omitempty"`
	Title    []byte            `bson:"title"`
	Text     []byte            `bson:"text,omitempty"`
	Emoji    []byte            `bson:"emoji,omitempty"`
	Status   string            `bson:"status"`
	Schedule schedule.Schedule `bson:"schedule"`
	Alert    string            `bson:"alert"`
	// Cursor: the runs that count come strictly after it (Unix ms). A run that came due moves it.
	Cursor  int64   `bson:"cursor"`
	Next    []int64 `bson:"next,omitempty"`
	Due     int64   `bson:"due"` // when the worker acts next: the first of Next and the snoozes; 0: never
	LastRun int64   `bson:"last_run"`
	// Snoozes are the recipients who snoozed it: each of them alone is rung again at their Until.
	Snoozes  []Snooze `bson:"snoozes,omitempty"`
	Created  int64    `bson:"created"`
	Updated  int64    `bson:"updated"`
	Finished int64    `bson:"finished"`
	Version  int64    `bson:"version"`
}

// Snooze is one recipient's snooze of a reminder: that person is rung again at Until (Unix ms). Declines counts the
// declined calls in a row that led to it (0: snoozed by hand).
type Snooze struct {
	Person   string `bson:"person"`
	Until    int64  `bson:"until"`
	Declines int    `bson:"declines,omitempty"`
}

// CallsOthers reports whether r rings someone besides its owner at a time of its schedule: scheduled, with a next
// run, with alert "call", and a recipient who is not its owner (Store.CountCallsForOthers counts these). One that is
// scheduled only for a snooze does not.
func (r Reminder) CallsOthers() bool {
	return r.Status == StatusScheduled && len(r.Next) > 0 && r.Alert == "call" &&
		slices.ContainsFunc(r.Recipients, func(p string) bool { return p != r.Owner })
}

// For reports whether person is one of r's recipients.
func (r Reminder) For(person string) bool { return slices.Contains(r.Recipients, person) }

// Sees reports whether person sees r: they made it or are one of its recipients.
func (r Reminder) Sees(person string) bool { return r.Owner == person || r.For(person) }

// Run is one time a reminder came due for one recipient: the call "hub:<reminder>:<at>:<person>" (a run made
// before recipients existed is "hub:<reminder>:<at>"). Owner is the person it rings, whoever made the reminder.
// Each ring of it is one call item in the outbox; the hub's result for the latest ring moves it on.
type Run struct {
	ID       string `bson:"_id"`
	Acc      string `bson:"acc"`
	Owner    string `bson:"owner"`
	Reminder string `bson:"reminder"`
	At       int64  `bson:"at"`
	Snooze   bool   `bson:"snooze"` // the run of a snooze, not of the schedule
	// Own: the person it rings made the reminder (the worker asks such rings first).
	Own bool `bson:"own,omitempty"`
	// Declines is the declined calls in a row before this run (the snooze's Declines).
	Declines int    `bson:"declines,omitempty"`
	State    string `bson:"state"`
	Rings    int    `bson:"rings"` // the rings asked of the hub so far, the refused ones included (each its own item)
	// Refused is how many of them the hub refused as rate_limited: asked again, they do not count as rings.
	Refused  int   `bson:"refused,omitempty"`
	T0       int64 `bson:"t0"`        // when the latest ring was asked for
	NextRing int64 `bson:"next_ring"` // when the worker looks at the run again; 0: never
	// Await: the hub's result of the latest ring has not come yet. A run still awaiting it at NextRing ends unheard.
	Await bool `bson:"await,omitempty"`
	// ByDevice is the kind of device that answered ("iPhone", "Apple Watch"); a run of before 2.0.0 holds the
	// device's id here and its name, sealed, in By.
	ByDevice string `bson:"by_device,omitempty"`
	By       []byte `bson:"by,omitempty"`
	Acted    int64  `bson:"acted,omitempty"` // when it was heard or snoozed
	Minutes  int    `bson:"minutes,omitempty"`
	// Reason is why an unheard run was not delivered: the hub's result (no_devices, off, failed, expired,
	// refused:<reason>), or the module's own (limited, no_result); empty: it rang and nobody answered.
	Reason  string `bson:"reason,omitempty"`
	Created int64  `bson:"created"`
}

// Item is one notification the module asked the hub to deliver: an entry of the outbox, kept until the hub
// acknowledges it. Body is the contract's item (JSON), sealed with the account's data key; Run and Reminder name
// the run a ring belongs to, so that a run that ends takes its ring back while the hub has not picked it up.
type Item struct {
	ID       string `bson:"_id"`
	Acc      string `bson:"acc"`
	Person   string `bson:"person"`
	Reminder string `bson:"reminder,omitempty"`
	Run      string `bson:"run,omitempty"`
	Created  int64  `bson:"created"` // Unix ms: the outbox's order
	Body     []byte `bson:"body"`
}

// Grave is a deleted account (Sub "") or person, deleted at At and remembered until Until (Unix ms).
type Grave struct {
	Acc   string `bson:"acc"`
	Sub   string `bson:"sub"`
	At    int64  `bson:"at"`
	Until int64  `bson:"until"`
}

// Store is the module's data.
//
// The worker's queues and the outbox are shared by every account; they come in a fair order, so that one account's
// backlog never starves another's: in turns by account, each account's first (by the queue's own order), then each
// one's second, and so on. An account with nothing waiting takes no turn; one alone takes every place.
type Store interface {
	Ping(ctx context.Context) error

	Account(ctx context.Context, acc string) (Account, error)
	CreateAccount(ctx context.Context, a Account) error // ErrConflict when it exists
	// DeleteAccount removes the account's key first (crypto-shredding), then everything else of the account, its
	// waiting outbox items included.
	DeleteAccount(ctx context.Context, acc string) error
	// DeletePerson removes what is the person's alone and was written at or before (Unix ms): their waiting outbox
	// items first (no ring reaches them after), then their runs (by Created), and their settings and known-person
	// record (by Last seen). Their place among the recipients (and as owner) of reminders is the caller's to undo
	// (package core). A person with nothing kept is no error.
	DeletePerson(ctx context.Context, acc, sub string, before int64) error

	Person(ctx context.Context, acc, sub string) (Person, error)
	SetZone(ctx context.Context, acc, sub, zone string) error
	Bump(ctx context.Context, acc, sub string) (int64, error) // the person's list version, plus one
	// SeePerson records that the person was seen now with name (sealed): First stays, Name and Last change.
	SeePerson(ctx context.Context, acc, sub string, name []byte, now int64) error
	// People lists the account's known people (seen at least once), first seen first.
	People(ctx context.Context, acc string) ([]Person, error)

	InsertReminder(ctx context.Context, r Reminder) error
	// Reminder is the reminder id of the account when person sees it (its owner or one of its recipients).
	Reminder(ctx context.Context, acc, person, id string) (Reminder, error)
	// Reminders lists the account's reminders person sees (owns or is a recipient of), oldest first.
	Reminders(ctx context.Context, acc, person string) ([]Reminder, error)
	// CountReminders is how many of the account's reminders person sees (owns or is a recipient of).
	CountReminders(ctx context.Context, acc, person string) (int, error)
	// CountCallsForOthers is how many of the account's reminders owner made ring someone else (Reminder.CallsOthers):
	// scheduled, with a next run, with alert "call", and a recipient who is not owner.
	CountCallsForOthers(ctx context.Context, acc, owner string) (int, error)
	// ReplaceReminder writes r when the stored one of r's account still has version; else ErrConflict.
	ReplaceReminder(ctx context.Context, r Reminder, version int64) error
	// DeleteReminder deletes the reminder id when person sees it (its owner or one of its recipients).
	DeleteReminder(ctx context.Context, acc, person, id string) error
	// DueReminders lists the scheduled reminders due at now in the fair order (by due), at most limit.
	DueReminders(ctx context.Context, now int64, limit int) ([]Reminder, error)
	PurgeReminders(ctx context.Context, finishedBefore int64) (int, error)

	InsertRun(ctx context.Context, r Run) error // ErrConflict when the call exists
	Run(ctx context.Context, id string) (Run, error)
	// Runs lists the runs of the given reminders of the account, every recipient's, newest first.
	Runs(ctx context.Context, acc string, reminders []string, limit int) ([]Run, error)
	// DueRings lists the ringing runs whose ring is due at now in the fair order (by next ring), at most limit.
	DueRings(ctx context.Context, now int64, limit int) ([]Run, error)
	// ReplaceRun writes r when the stored one still has state and rings; else ErrConflict.
	ReplaceRun(ctx context.Context, r Run, state string, rings int) error
	// DeleteRun deletes one run and its waiting outbox items; a run that is not there is no error.
	DeleteRun(ctx context.Context, id string) error
	// DeleteRuns deletes the runs of a reminder, every recipient's, and their waiting outbox items.
	DeleteRuns(ctx context.Context, acc, reminder string) error
	PurgeRuns(ctx context.Context, createdBefore int64) (int, error)

	// AddItem puts an item in the outbox. An item whose id is there already stays as it is (no error): an item
	// written again after a crash is written once.
	AddItem(ctx context.Context, it Item) error
	// Items lists the outbox, at most limit: the calls (items of a run) before the alerts, each in the fair order
	// (oldest first by Created, then id).
	Items(ctx context.Context, limit int) ([]Item, error)
	// AckItems deletes the items with these ids; an id the outbox does not hold is no error.
	AckItems(ctx context.Context, ids []string) error
	// PurgeItems deletes the waiting items the hub would only call expired: rings (items of a run) created before
	// ringsBefore, alerts created before alertsBefore.
	PurgeItems(ctx context.Context, ringsBefore, alertsBefore int64) (int, error)
	// DropRunItems deletes the waiting items of these runs: rings the hub has not picked up yet.
	DropRunItems(ctx context.Context, runs []string) error

	// Bury records that the account (sub "") or one person of it was deleted at at, until the given time: what a
	// request or a worker round still in flight writes for them after the delete is deleted again (package core,
	// Sweep). Burying again replaces both times.
	Bury(ctx context.Context, acc, sub string, at, until int64) error
	// Buried reports whether the account (not one person of it) is buried at now.
	Buried(ctx context.Context, acc string, now int64) (bool, error)
	// Graves lists what is buried at now, and forgets what is not any more.
	Graves(ctx context.Context, now int64) ([]Grave, error)

	// Lease takes or renews the named lease for holder until the given time, when it is free, expired or its own.
	Lease(ctx context.Context, name, holder string, now, until int64) (bool, error)

	// Usage is the bytes of the stored records (their BSON size) by account, and of those that are no account's.
	// It reads every record once: the caller keeps the answer a while.
	Usage(ctx context.Context) (Usage, error)
}

// Usage is the size of the module's records: Accounts by account id (only accounts that hold records), Shared
// the records that belong to no account (leases, graves of deleted accounts and people).
type Usage struct {
	Accounts map[string]int64
	Shared   int64
}
