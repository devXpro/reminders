package store

import (
	"context"
	"errors"
	"slices"
	"sort"
	"sync"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// Memory is a Store in memory, for tests. It copies every record in and out, as a database would.
type Memory struct {
	mu        sync.Mutex
	accounts  map[string]Account
	persons   map[string]Person
	reminders map[string]Reminder
	runs      map[string]Run
	items     map[string]Item
	leases    map[string]lease
	graves    map[string]Grave
}

type lease struct {
	holder string
	until  int64
}

var _ Store = (*Memory)(nil)

// NewMemory returns an empty store.
func NewMemory() *Memory {
	return &Memory{accounts: map[string]Account{}, persons: map[string]Person{}, reminders: map[string]Reminder{},
		runs: map[string]Run{}, items: map[string]Item{}, leases: map[string]lease{}, graves: map[string]Grave{}}
}

func personKey(acc, sub string) string { return acc + "\x00" + sub }

func cloneReminder(r Reminder) Reminder {
	r.Title, r.Text, r.Emoji, r.Next = slices.Clone(r.Title), slices.Clone(r.Text), slices.Clone(r.Emoji), slices.Clone(r.Next)
	r.Recipients, r.Snoozes = slices.Clone(r.Recipients), slices.Clone(r.Snoozes)
	return r
}

func cloneRun(r Run) Run {
	r.By = slices.Clone(r.By)
	return r
}

func cloneItem(it Item) Item {
	it.Body = slices.Clone(it.Body)
	return it
}

// Ping implements Store.
func (m *Memory) Ping(context.Context) error { return nil }

// Account implements Store.
func (m *Memory) Account(_ context.Context, acc string) (Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.accounts[acc]
	if !ok {
		return Account{}, ErrNotFound
	}
	a.Wrapped = slices.Clone(a.Wrapped)
	return a, nil
}

// CreateAccount implements Store.
func (m *Memory) CreateAccount(_ context.Context, a Account) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.accounts[a.ID]; ok {
		return ErrConflict
	}
	a.Wrapped = slices.Clone(a.Wrapped)
	m.accounts[a.ID] = a
	return nil
}

// DeleteAccount implements Store.
func (m *Memory) DeleteAccount(_ context.Context, acc string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.accounts, acc)
	for k, p := range m.persons {
		if p.Acc == acc {
			delete(m.persons, k)
		}
	}
	for k, r := range m.reminders {
		if r.Acc == acc {
			delete(m.reminders, k)
		}
	}
	for k, r := range m.runs {
		if r.Acc == acc {
			delete(m.runs, k)
		}
	}
	for k, it := range m.items {
		if it.Acc == acc {
			delete(m.items, k)
		}
	}
	return nil
}

// DeletePerson implements Store.
func (m *Memory) DeletePerson(_ context.Context, acc, sub string, before int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, it := range m.items {
		if it.Acc == acc && it.Person == sub && it.Created <= before {
			delete(m.items, k)
		}
	}
	for k, r := range m.runs {
		if r.Acc == acc && r.Owner == sub && r.Created <= before {
			delete(m.runs, k)
		}
	}
	if p, ok := m.persons[personKey(acc, sub)]; ok && p.Last <= before {
		delete(m.persons, personKey(acc, sub))
	}
	return nil
}

// Person implements Store.
func (m *Memory) Person(_ context.Context, acc, sub string) (Person, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.persons[personKey(acc, sub)]
	if !ok {
		return Person{}, ErrNotFound
	}
	return p, nil
}

// SetZone implements Store.
func (m *Memory) SetZone(_ context.Context, acc, sub, zone string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := personKey(acc, sub)
	p := m.persons[k]
	p.Acc, p.Sub, p.Zone = acc, sub, zone
	m.persons[k] = p
	return nil
}

// Bump implements Store.
func (m *Memory) Bump(_ context.Context, acc, sub string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := personKey(acc, sub)
	p := m.persons[k]
	p.Acc, p.Sub = acc, sub
	p.Version++
	m.persons[k] = p
	return p.Version, nil
}

// SeePerson implements Store.
func (m *Memory) SeePerson(_ context.Context, acc, sub string, name []byte, now int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := personKey(acc, sub)
	p := m.persons[k]
	p.Acc, p.Sub, p.Name, p.Last = acc, sub, slices.Clone(name), now
	if p.First == 0 || now < p.First {
		p.First = now
	}
	m.persons[k] = p
	return nil
}

// People implements Store.
func (m *Memory) People(_ context.Context, acc string) ([]Person, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Person
	for _, p := range m.persons {
		if p.Acc == acc && p.First > 0 {
			p.Name = slices.Clone(p.Name)
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].First < out[j].First || out[i].First == out[j].First && out[i].Sub < out[j].Sub
	})
	return out, nil
}

// InsertReminder implements Store.
func (m *Memory) InsertReminder(_ context.Context, r Reminder) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.reminders[r.ID]; ok {
		return ErrConflict
	}
	m.reminders[r.ID] = cloneReminder(r)
	return nil
}

// Reminder implements Store.
func (m *Memory) Reminder(_ context.Context, acc, person, id string) (Reminder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.reminders[id]
	if !ok || r.Acc != acc || !r.Sees(person) {
		return Reminder{}, ErrNotFound
	}
	return cloneReminder(r), nil
}

// Reminders implements Store.
func (m *Memory) Reminders(_ context.Context, acc, person string) ([]Reminder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Reminder
	for _, r := range m.reminders {
		if r.Acc == acc && r.Sees(person) {
			out = append(out, cloneReminder(r))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Created < out[j].Created || out[i].Created == out[j].Created && out[i].ID < out[j].ID
	})
	return out, nil
}

// CountReminders implements Store.
func (m *Memory) CountReminders(_ context.Context, acc, person string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.reminders {
		if r.Acc == acc && r.Sees(person) {
			n++
		}
	}
	return n, nil
}

// CountCallsForOthers implements Store.
func (m *Memory) CountCallsForOthers(_ context.Context, acc, owner string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.reminders {
		if r.Acc == acc && r.Owner == owner && r.CallsOthers() {
			n++
		}
	}
	return n, nil
}

// ReplaceReminder implements Store.
func (m *Memory) ReplaceReminder(_ context.Context, r Reminder, version int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.reminders[r.ID]
	if !ok || old.Acc != r.Acc || old.Version != version {
		return ErrConflict
	}
	m.reminders[r.ID] = cloneReminder(r)
	return nil
}

// DeleteReminder implements Store.
func (m *Memory) DeleteReminder(_ context.Context, acc, person, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.reminders[id]
	if !ok || r.Acc != acc || !r.Sees(person) {
		return ErrNotFound
	}
	delete(m.reminders, id)
	return nil
}

// DueReminders implements Store.
func (m *Memory) DueReminders(_ context.Context, now int64, limit int) ([]Reminder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Reminder
	for _, r := range m.reminders {
		if r.Status == StatusScheduled && r.Due > 0 && r.Due <= now {
			out = append(out, cloneReminder(r))
		}
	}
	return fairOrder(out, func(r Reminder) string { return r.Acc }, nil, func(a, b Reminder) bool {
		return a.Due < b.Due || a.Due == b.Due && a.ID < b.ID
	}, limit), nil
}

// fairOrder is list in Store's fair order: in turns by account (acc), each account's first by less, then each one's
// second, and so on, at most limit. With group, the documents are ordered by it before the turns, and an account's
// turns count across the groups. It is what the Mongo store's pipeline (fair) does.
func fairOrder[T any](list []T, acc func(T) string, group func(T) int, less func(a, b T) bool, limit int) []T {
	if group == nil {
		group = func(T) int { return 0 }
	}
	sort.SliceStable(list, func(i, j int) bool {
		gi, gj := group(list[i]), group(list[j])
		return gi < gj || gi == gj && less(list[i], list[j])
	})
	rank := make([]int, len(list))
	seen := map[string]int{}
	for i, v := range list {
		seen[acc(v)]++
		rank[i] = seen[acc(v)]
	}
	idx := make([]int, len(list))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		i, j := idx[a], idx[b]
		gi, gj := group(list[i]), group(list[j])
		switch {
		case gi != gj:
			return gi < gj
		case rank[i] != rank[j]:
			return rank[i] < rank[j]
		}
		return less(list[i], list[j])
	})
	out := make([]T, 0, min(len(list), limit))
	for _, i := range idx {
		if len(out) == limit {
			break
		}
		out = append(out, list[i])
	}
	return out
}

// PurgeReminders implements Store.
func (m *Memory) PurgeReminders(_ context.Context, finishedBefore int64) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for k, r := range m.reminders {
		if r.Status == StatusFinished && r.Finished > 0 && r.Finished < finishedBefore {
			delete(m.reminders, k)
			n++
		}
	}
	return n, nil
}

// InsertRun implements Store.
func (m *Memory) InsertRun(_ context.Context, r Run) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.runs[r.ID]; ok {
		return ErrConflict
	}
	m.runs[r.ID] = cloneRun(r)
	return nil
}

// Run implements Store.
func (m *Memory) Run(_ context.Context, id string) (Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.runs[id]
	if !ok {
		return Run{}, ErrNotFound
	}
	return cloneRun(r), nil
}

// Runs implements Store.
func (m *Memory) Runs(_ context.Context, acc string, reminders []string, limit int) ([]Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Run
	for _, r := range m.runs {
		if r.Acc == acc && slices.Contains(reminders, r.Reminder) {
			out = append(out, cloneRun(r))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At > out[j].At || out[i].At == out[j].At && out[i].ID > out[j].ID })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// DueRings implements Store.
func (m *Memory) DueRings(_ context.Context, now int64, limit int) ([]Run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Run
	for _, r := range m.runs {
		if r.State == RunRinging && r.NextRing > 0 && r.NextRing <= now {
			out = append(out, cloneRun(r))
		}
	}
	return fairOrder(out, func(r Run) string { return r.Acc }, nil, func(a, b Run) bool {
		return a.NextRing < b.NextRing || a.NextRing == b.NextRing && a.ID < b.ID
	}, limit), nil
}

// ReplaceRun implements Store.
func (m *Memory) ReplaceRun(_ context.Context, r Run, state string, rings int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	old, ok := m.runs[r.ID]
	if !ok || old.State != state || old.Rings != rings {
		return ErrConflict
	}
	m.runs[r.ID] = cloneRun(r)
	return nil
}

// DeleteRun implements Store.
func (m *Memory) DeleteRun(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.runs, id)
	for k, it := range m.items {
		if it.Run == id {
			delete(m.items, k)
		}
	}
	return nil
}

// DeleteRuns implements Store.
func (m *Memory) DeleteRuns(_ context.Context, acc, reminder string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, r := range m.runs {
		if r.Acc == acc && r.Reminder == reminder {
			delete(m.runs, k)
		}
	}
	for k, it := range m.items {
		if it.Acc == acc && it.Reminder == reminder {
			delete(m.items, k)
		}
	}
	return nil
}

// AddItem implements Store.
func (m *Memory) AddItem(_ context.Context, it Item) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.items[it.ID]; !ok {
		m.items[it.ID] = cloneItem(it)
	}
	return nil
}

// Items implements Store.
func (m *Memory) Items(_ context.Context, limit int) ([]Item, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Item, 0, len(m.items))
	for _, it := range m.items {
		out = append(out, cloneItem(it))
	}
	if limit <= 0 {
		limit = len(out)
	}
	alert := func(it Item) int {
		if it.Run == "" {
			return 1
		}
		return 0
	}
	return fairOrder(out, func(it Item) string { return it.Acc }, alert, func(a, b Item) bool {
		return a.Created < b.Created || a.Created == b.Created && a.ID < b.ID
	}, limit), nil
}

// AckItems implements Store.
func (m *Memory) AckItems(_ context.Context, ids []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, id := range ids {
		delete(m.items, id)
	}
	return nil
}

// PurgeItems implements Store.
func (m *Memory) PurgeItems(_ context.Context, ringsBefore, alertsBefore int64) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for k, it := range m.items {
		if it.Run != "" && it.Created < ringsBefore || it.Run == "" && it.Created < alertsBefore {
			delete(m.items, k)
			n++
		}
	}
	return n, nil
}

// DropRunItems implements Store.
func (m *Memory) DropRunItems(_ context.Context, runs []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, it := range m.items {
		if it.Run != "" && slices.Contains(runs, it.Run) {
			delete(m.items, k)
		}
	}
	return nil
}

// PurgeRuns implements Store.
func (m *Memory) PurgeRuns(_ context.Context, createdBefore int64) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for k, r := range m.runs {
		if r.Created < createdBefore && r.State != RunRinging {
			delete(m.runs, k)
			n++
		}
	}
	return n, nil
}

// Bury implements Store.
func (m *Memory) Bury(_ context.Context, acc, sub string, at, until int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.graves[acc+"|"+sub] = Grave{Acc: acc, Sub: sub, At: at, Until: until}
	return nil
}

// Buried implements Store.
func (m *Memory) Buried(_ context.Context, acc string, now int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.graves[acc+"|"]
	return ok && g.Until > now, nil
}

// Graves implements Store.
func (m *Memory) Graves(_ context.Context, now int64) ([]Grave, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Grave
	for k, g := range m.graves {
		if g.Until <= now {
			delete(m.graves, k)
			continue
		}
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Acc+"|"+out[i].Sub < out[j].Acc+"|"+out[j].Sub })
	return out, nil
}

// Lease implements Store.
func (m *Memory) Lease(_ context.Context, name, holder string, now, until int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.leases[name]
	if ok && l.holder != holder && l.until >= now {
		return false, nil
	}
	m.leases[name] = lease{holder: holder, until: until}
	return true, nil
}

// Usage implements Store: the BSON size each record would have in the database.
func (m *Memory) Usage(context.Context) (Usage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := Usage{Accounts: map[string]int64{}}
	add := func(acc string, doc any) error {
		b, err := bson.Marshal(doc)
		if err != nil {
			return err
		}
		if acc == "" {
			u.Shared += int64(len(b))
		} else {
			u.Accounts[acc] += int64(len(b))
		}
		return nil
	}
	var errs []error
	for _, a := range m.accounts {
		errs = append(errs, add(a.ID, a))
	}
	for _, p := range m.persons {
		errs = append(errs, add(p.Acc, p))
	}
	for _, r := range m.reminders {
		errs = append(errs, add(r.Acc, r))
	}
	for _, r := range m.runs {
		errs = append(errs, add(r.Acc, r))
	}
	for _, it := range m.items {
		errs = append(errs, add(it.Acc, it))
	}
	for name, l := range m.leases {
		errs = append(errs, add("", bson.M{"_id": name, "holder": l.holder, "until": l.until}))
	}
	for k, g := range m.graves {
		errs = append(errs, add("", bson.M{"_id": k, "acc": g.Acc, "sub": g.Sub, "at": g.At, "until": g.Until}))
	}
	if err := errors.Join(errs...); err != nil {
		return Usage{}, err
	}
	return u, nil
}
