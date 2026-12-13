package core

import (
	"context"
	"errors"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/store"
	"github.com/devXpro/reminders/internal/vault"
)

// History is one run of a reminder for one recipient, as reminder_history shows it.
type History struct {
	Call     string `json:"call"`
	Reminder string `json:"reminder"`
	Title    string `json:"title"`
	Maker    string `json:"maker"`            // who made the reminder (its owner)
	Editor   string `json:"editor,omitempty"` // a recipient who last wrote its title or text
	Person   string `json:"person"`           // whom this run rang
	At       int64  `json:"at"`
	Snooze   bool   `json:"snooze"`
	State    string `json:"state"`
	Rings    int    `json:"rings"`
	By       string `json:"by,omitempty"` // the kind of device that answered ("iPhone", "Apple Watch")
	Acted    int64  `json:"acted,omitempty"`
	Minutes  int    `json:"minutes,omitempty"`
	Reason   string `json:"reason,omitempty"` // why an unheard run was not delivered (store.Run.Reason)
}

// History returns the latest runs, newest first, of the reminders the caller sees (or of one of them, id): every
// recipient's runs, so each sees who heard it when.
func (s *Service) History(ctx context.Context, c Caller, id string, limit int) ([]History, error) {
	if id != "" && !ValidID(id) {
		return nil, ErrNotFound
	}
	if limit <= 0 || limit > maxHistoryLimit {
		limit = 10
	}
	var rs []store.Reminder
	if id != "" {
		r, err := s.st.Reminder(ctx, c.Acc, c.Sub, id)
		if errors.Is(err, store.ErrNotFound) {
			return []History{}, nil
		}
		if err != nil {
			return nil, err
		}
		rs = []store.Reminder{r}
	} else {
		var err error
		if rs, err = s.st.Reminders(ctx, c.Acc, c.Sub); err != nil {
			return nil, err
		}
	}
	ids := make([]string, 0, len(rs))
	for _, r := range rs {
		ids = append(ids, r.ID)
	}
	runs, err := s.st.Runs(ctx, c.Acc, ids, limit)
	if err != nil || len(runs) == 0 {
		return []History{}, err
	}
	b, err := s.box(ctx, c.Acc, false)
	if err != nil {
		return nil, err
	}
	titles, makers := map[string]string{}, map[string]store.Reminder{}
	for _, r := range rs {
		titles[r.ID], _ = b.OpenString(r.Title, where("title", r.ID))
		makers[r.ID] = r
	}
	out := make([]History, 0, len(runs))
	for _, run := range runs {
		reason := run.Reason
		if run.Owner != c.Sub && hiddenReason(reason) {
			reason = ReasonUndelivered
		}
		out = append(out, History{Call: run.ID, Reminder: run.Reminder, Title: titles[run.Reminder],
			Maker: makers[run.Reminder].Owner, Editor: makers[run.Reminder].Editor, Person: run.Owner, At: run.At, Snooze: run.Snooze, State: run.State,
			Rings: run.Rings - run.Refused, By: answeredOn(b, run), Acted: run.Acted, Minutes: run.Minutes, Reason: reason})
	}
	return out, nil
}

// ReasonUndelivered stands, in another person's history, for a reason that is the account owner's decision about the
// person whose run it was (contract.RefusedNoAccess, contract.RefusedPerson): the hub keeps who may use what to the
// owner, so the others learn only that it was not delivered.
const ReasonUndelivered = "undelivered"

func hiddenReason(reason string) bool {
	return reason == contract.ResultRefused+":"+contract.RefusedNoAccess || reason == contract.ResultRefused+":"+contract.RefusedPerson
}

// answeredOn names the device a run was answered or declined on: its kind, or the device's own name for a run of
// before 2.0.0 (sealed in By).
func answeredOn(b *vault.Box, run store.Run) string {
	if len(run.By) > 0 {
		name, _ := b.OpenString(run.By, "run.by/"+run.ID)
		return name
	}
	return deviceKind(run.ByDevice)
}
