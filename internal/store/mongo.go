package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Mongo is the Store of the module, in the database the deployer runs for it.
type Mongo struct {
	client *mongo.Client
	db     *mongo.Database
}

var _ Store = (*Mongo)(nil)

// DefaultDatabase is the database name when the URL names none.
const DefaultDatabase = "reminders"

// OpenMongo connects to url, uses database name and makes sure the indexes exist. The error never holds the URL,
// which holds the credentials.
func OpenMongo(ctx context.Context, url, name string) (*Mongo, error) {
	client, err := mongo.Connect(options.Client().ApplyURI(url).SetServerSelectionTimeout(10 * time.Second).SetTimeout(30 * time.Second))
	if err != nil {
		return nil, errors.New("store: the database URL is not usable")
	}
	m := &Mongo{client: client, db: client.Database(name)}
	if err := m.Ping(ctx); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, err
	}
	if err := m.indexes(ctx); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, err
	}
	if err := m.migrate(ctx); err != nil {
		_ = client.Disconnect(context.Background())
		return nil, err
	}
	return m, nil
}

// migrate brings records of earlier versions up to date. Every step is idempotent: the main process and the
// worker both open the store, in any order.
//   - A reminder without recipients (before shared reminders) is for its owner alone: recipients = [owner].
//   - Its one snoozed_until (before per-recipient snoozes) becomes the owner's snooze.
//   - The devices and the flags (the APNs state) of before 2.0.0 go: the module rang the devices itself then;
//     now the hub does.
func (m *Mongo) migrate(ctx context.Context) error {
	for _, coll := range []string{"devices", "flags"} {
		if err := m.c(coll).Drop(ctx); err != nil { // a collection that is not there drops without an error
			return fmt.Errorf("store: dropping %s: %w", coll, err)
		}
	}
	if _, err := m.c("reminders").UpdateMany(ctx, bson.M{"recipients": bson.M{"$exists": false}},
		bson.A{bson.M{"$set": bson.M{"recipients": bson.A{"$owner"}}}}); err != nil {
		return fmt.Errorf("store: migrating recipients: %w", err)
	}
	if _, err := m.c("reminders").UpdateMany(ctx, bson.M{"snoozed_until": bson.M{"$exists": true}}, bson.A{
		bson.M{"$set": bson.M{"snoozes": bson.M{"$cond": bson.A{
			bson.M{"$gt": bson.A{"$snoozed_until", 0}},
			bson.A{bson.M{"person": "$owner", "until": "$snoozed_until"}},
			"$$REMOVE",
		}}}},
		bson.M{"$unset": "snoozed_until"},
	}); err != nil {
		return fmt.Errorf("store: migrating snoozes: %w", err)
	}
	return nil
}

// Close disconnects.
func (m *Mongo) Close(ctx context.Context) error { return m.client.Disconnect(ctx) }

// Drop removes the whole database (tests).
func (m *Mongo) Drop(ctx context.Context) error { return m.db.Drop(ctx) }

// indexConflict is Mongo's IndexOptionsConflict: an index of the same keys exists under another name.
const indexConflict = 85

func (m *Mongo) indexes(ctx context.Context) error {
	// A fresh options builder per model: the driver writes the generated name into the one it gets, so one shared
	// builder named the second unique index after the first (and a reopen then failed on the map's order).
	unique := func() *options.IndexOptionsBuilder { return options.Index().SetUnique(true) }
	for coll, models := range map[string][]mongo.IndexModel{
		"persons":   {{Keys: bson.D{{Key: "acc", Value: 1}, {Key: "sub", Value: 1}}, Options: unique()}},
		"reminders": {{Keys: bson.D{{Key: "acc", Value: 1}, {Key: "recipients", Value: 1}}}, {Keys: bson.D{{Key: "acc", Value: 1}, {Key: "owner", Value: 1}}}, {Keys: bson.D{{Key: "status", Value: 1}, {Key: "due", Value: 1}}}, {Keys: bson.D{{Key: "status", Value: 1}, {Key: "finished", Value: 1}}}},
		"runs":      {{Keys: bson.D{{Key: "acc", Value: 1}, {Key: "owner", Value: 1}, {Key: "at", Value: -1}}}, {Keys: bson.D{{Key: "acc", Value: 1}, {Key: "reminder", Value: 1}, {Key: "at", Value: -1}}}, {Keys: bson.D{{Key: "state", Value: 1}, {Key: "next_ring", Value: 1}}}, {Keys: bson.D{{Key: "created", Value: 1}}}},
		"outbox":    {{Keys: bson.D{{Key: "created", Value: 1}, {Key: "_id", Value: 1}}}, {Keys: bson.D{{Key: "acc", Value: 1}, {Key: "person", Value: 1}}}, {Keys: bson.D{{Key: "acc", Value: 1}, {Key: "reminder", Value: 1}}}, {Keys: bson.D{{Key: "run", Value: 1}}}},
	} {
		for _, model := range models {
			_, err := m.db.Collection(coll).Indexes().CreateOne(ctx, model)
			var ce mongo.CommandError
			if errors.As(err, &ce) && ce.Code == indexConflict {
				continue // made by an earlier version under the other unique index's name: the same keys, kept
			}
			if err != nil {
				return fmt.Errorf("store: indexes of %s: %w", coll, err)
			}
		}
	}
	return nil
}

func (m *Mongo) c(name string) *mongo.Collection { return m.db.Collection(name) }

func notFound(err error) error {
	if errors.Is(err, mongo.ErrNoDocuments) {
		return ErrNotFound
	}
	return err
}

func conflict(err error) error {
	if mongo.IsDuplicateKeyError(err) {
		return ErrConflict
	}
	return err
}

// Ping implements Store.
func (m *Mongo) Ping(ctx context.Context) error {
	if err := m.client.Ping(ctx, nil); err != nil {
		return errors.New("store: the database does not answer")
	}
	return nil
}

// Account implements Store.
func (m *Mongo) Account(ctx context.Context, acc string) (Account, error) {
	var a Account
	err := m.c("accounts").FindOne(ctx, bson.M{"_id": acc}).Decode(&a)
	return a, notFound(err)
}

// CreateAccount implements Store.
func (m *Mongo) CreateAccount(ctx context.Context, a Account) error {
	_, err := m.c("accounts").InsertOne(ctx, a)
	return conflict(err)
}

// DeleteAccount implements Store: the key goes first, so a failure halfway leaves only unreadable data.
func (m *Mongo) DeleteAccount(ctx context.Context, acc string) error {
	if _, err := m.c("accounts").DeleteOne(ctx, bson.M{"_id": acc}); err != nil {
		return err
	}
	for _, coll := range []string{"outbox", "persons", "reminders", "runs"} {
		if _, err := m.c(coll).DeleteMany(ctx, bson.M{"acc": acc}); err != nil {
			return err
		}
	}
	return nil
}

// DeletePerson implements Store.
func (m *Mongo) DeletePerson(ctx context.Context, acc, sub string, before int64) error {
	upTo := bson.M{"$lte": before}
	if _, err := m.c("outbox").DeleteMany(ctx, bson.M{"acc": acc, "person": sub, "created": upTo}); err != nil {
		return err
	}
	if _, err := m.c("runs").DeleteMany(ctx, bson.M{"acc": acc, "owner": sub, "created": upTo}); err != nil {
		return err
	}
	_, err := m.c("persons").DeleteMany(ctx, bson.M{"acc": acc, "sub": sub,
		"$or": bson.A{bson.M{"last": upTo}, bson.M{"last": bson.M{"$exists": false}}}})
	return err
}

// Person implements Store.
func (m *Mongo) Person(ctx context.Context, acc, sub string) (Person, error) {
	var p Person
	err := m.c("persons").FindOne(ctx, bson.M{"acc": acc, "sub": sub}).Decode(&p)
	return p, notFound(err)
}

// SetZone implements Store.
func (m *Mongo) SetZone(ctx context.Context, acc, sub, zone string) error {
	_, err := m.c("persons").UpdateOne(ctx, bson.M{"acc": acc, "sub": sub},
		bson.M{"$set": bson.M{"zone": zone}, "$setOnInsert": bson.M{"version": int64(0)}}, options.UpdateOne().SetUpsert(true))
	return err
}

// Bump implements Store.
func (m *Mongo) Bump(ctx context.Context, acc, sub string) (int64, error) {
	var p Person
	err := m.c("persons").FindOneAndUpdate(ctx, bson.M{"acc": acc, "sub": sub}, bson.M{"$inc": bson.M{"version": int64(1)}},
		options.FindOneAndUpdate().SetUpsert(true).SetReturnDocument(options.After)).Decode(&p)
	return p.Version, err
}

// SeePerson implements Store.
func (m *Mongo) SeePerson(ctx context.Context, acc, sub string, name []byte, now int64) error {
	_, err := m.c("persons").UpdateOne(ctx, bson.M{"acc": acc, "sub": sub}, bson.M{
		"$set": bson.M{"name": name, "last": now}, "$min": bson.M{"first": now},
		"$setOnInsert": bson.M{"version": int64(0)}}, options.UpdateOne().SetUpsert(true))
	return err
}

// People implements Store.
func (m *Mongo) People(ctx context.Context, acc string) ([]Person, error) {
	cur, err := m.c("persons").Find(ctx, bson.M{"acc": acc, "first": bson.M{"$gt": 0}},
		options.Find().SetSort(bson.D{{Key: "first", Value: 1}, {Key: "sub", Value: 1}}))
	return decodeAll[Person](ctx, cur, err)
}

// InsertReminder implements Store.
func (m *Mongo) InsertReminder(ctx context.Context, r Reminder) error {
	_, err := m.c("reminders").InsertOne(ctx, r)
	return conflict(err)
}

// sees matches the reminders person sees: those they made and those they are a recipient of.
func sees(person string) bson.A {
	return bson.A{bson.M{"owner": person}, bson.M{"recipients": person}}
}

// Reminder implements Store.
func (m *Mongo) Reminder(ctx context.Context, acc, person, id string) (Reminder, error) {
	var r Reminder
	err := m.c("reminders").FindOne(ctx, bson.M{"_id": id, "acc": acc, "$or": sees(person)}).Decode(&r)
	return r, notFound(err)
}

func decodeAll[T any](ctx context.Context, cur *mongo.Cursor, err error) ([]T, error) {
	if err != nil {
		return nil, err
	}
	var out []T
	if err := cur.All(ctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// Reminders implements Store.
func (m *Mongo) Reminders(ctx context.Context, acc, person string) ([]Reminder, error) {
	cur, err := m.c("reminders").Find(ctx, bson.M{"acc": acc, "$or": sees(person)},
		options.Find().SetSort(bson.D{{Key: "created", Value: 1}, {Key: "_id", Value: 1}}))
	return decodeAll[Reminder](ctx, cur, err)
}

// CountReminders implements Store.
func (m *Mongo) CountReminders(ctx context.Context, acc, person string) (int, error) {
	n, err := m.c("reminders").CountDocuments(ctx, bson.M{"acc": acc, "$or": sees(person)})
	return int(n), err
}

// CountCallsForOthers implements Store.
func (m *Mongo) CountCallsForOthers(ctx context.Context, acc, owner string) (int, error) {
	n, err := m.c("reminders").CountDocuments(ctx, bson.M{"acc": acc, "owner": owner, "status": StatusScheduled,
		"next.0": bson.M{"$exists": true}, "alert": "call", "recipients": bson.M{"$elemMatch": bson.M{"$ne": owner}}})
	return int(n), err
}

// ReplaceReminder implements Store.
func (m *Mongo) ReplaceReminder(ctx context.Context, r Reminder, version int64) error {
	res, err := m.c("reminders").ReplaceOne(ctx, bson.M{"_id": r.ID, "acc": r.Acc, "version": version}, r)
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return ErrConflict
	}
	return nil
}

// DeleteReminder implements Store.
func (m *Mongo) DeleteReminder(ctx context.Context, acc, person, id string) error {
	res, err := m.c("reminders").DeleteOne(ctx, bson.M{"_id": id, "acc": acc, "$or": sees(person)})
	if err != nil {
		return err
	}
	if res.DeletedCount == 0 {
		return ErrNotFound
	}
	return nil
}

// fair is the pipeline of the documents of match taken in turns by account (Store's "fair order"): each account's
// first by order, then each one's second, and so on, at most limit. With first, the documents are ordered by that
// field before the turns, and an account's turns count across it. The rank is the document's place among the first
// limit of its account ($firstN, MongoDB 5.2 or newer; the hub runs 8.0), so an account's backlog is never read whole.
func fair(match bson.M, first bson.M, order bson.D, limit int) mongo.Pipeline {
	p := mongo.Pipeline{{{Key: "$match", Value: match}}}
	within, across := order, append(bson.D{{Key: "_rank", Value: 1}}, order...)
	if first != nil {
		p = append(p, bson.D{{Key: "$addFields", Value: first}})
		key := bson.E{Key: firstKey(first), Value: 1}
		within = append(bson.D{key}, order...)
		across = append(bson.D{key, {Key: "_rank", Value: 1}}, order...)
	}
	return append(p,
		bson.D{{Key: "$sort", Value: append(bson.D{{Key: "acc", Value: 1}}, within...)}},
		bson.D{{Key: "$group", Value: bson.M{"_id": "$acc",
			"docs": bson.M{"$firstN": bson.M{"n": int64(limit), "input": "$$ROOT"}}}}},
		bson.D{{Key: "$unwind", Value: bson.M{"path": "$docs", "includeArrayIndex": "_rank"}}},
		bson.D{{Key: "$replaceRoot", Value: bson.M{"newRoot": bson.M{"$mergeObjects": bson.A{"$docs", bson.M{"_rank": "$_rank"}}}}}},
		bson.D{{Key: "$sort", Value: across}},
		bson.D{{Key: "$limit", Value: int64(limit)}},
		bson.D{{Key: "$unset", Value: bson.A{"_rank", firstKey(first)}}},
	)
}

// firstKey is the one field first adds; "_first" when there is none (unset is then a no-op).
func firstKey(first bson.M) string {
	for k := range first {
		return k
	}
	return "_first"
}

// DueReminders implements Store.
func (m *Mongo) DueReminders(ctx context.Context, now int64, limit int) ([]Reminder, error) {
	cur, err := m.c("reminders").Aggregate(ctx, fair(bson.M{"status": StatusScheduled, "due": bson.M{"$gt": 0, "$lte": now}},
		nil, bson.D{{Key: "due", Value: 1}, {Key: "_id", Value: 1}}, limit))
	return decodeAll[Reminder](ctx, cur, err)
}

// PurgeReminders implements Store.
func (m *Mongo) PurgeReminders(ctx context.Context, finishedBefore int64) (int, error) {
	res, err := m.c("reminders").DeleteMany(ctx, bson.M{"status": StatusFinished, "finished": bson.M{"$gt": 0, "$lt": finishedBefore}})
	if err != nil {
		return 0, err
	}
	return int(res.DeletedCount), nil
}

// InsertRun implements Store.
func (m *Mongo) InsertRun(ctx context.Context, r Run) error {
	_, err := m.c("runs").InsertOne(ctx, r)
	return conflict(err)
}

// Run implements Store.
func (m *Mongo) Run(ctx context.Context, id string) (Run, error) {
	var r Run
	err := m.c("runs").FindOne(ctx, bson.M{"_id": id}).Decode(&r)
	return r, notFound(err)
}

// Runs implements Store.
func (m *Mongo) Runs(ctx context.Context, acc string, reminders []string, limit int) ([]Run, error) {
	if len(reminders) == 0 {
		return nil, nil
	}
	filter := bson.M{"acc": acc, "reminder": bson.M{"$in": reminders}}
	opts := options.Find().SetSort(bson.D{{Key: "at", Value: -1}, {Key: "_id", Value: -1}})
	if limit > 0 {
		opts.SetLimit(int64(limit))
	}
	cur, err := m.c("runs").Find(ctx, filter, opts)
	return decodeAll[Run](ctx, cur, err)
}

// DueRings implements Store.
func (m *Mongo) DueRings(ctx context.Context, now int64, limit int) ([]Run, error) {
	cur, err := m.c("runs").Aggregate(ctx, fair(bson.M{"state": RunRinging, "next_ring": bson.M{"$gt": 0, "$lte": now}},
		nil, bson.D{{Key: "next_ring", Value: 1}, {Key: "_id", Value: 1}}, limit))
	return decodeAll[Run](ctx, cur, err)
}

// ReplaceRun implements Store.
func (m *Mongo) ReplaceRun(ctx context.Context, r Run, state string, rings int) error {
	res, err := m.c("runs").ReplaceOne(ctx, bson.M{"_id": r.ID, "state": state, "rings": rings}, r)
	if err != nil {
		return err
	}
	if res.MatchedCount == 0 {
		return ErrConflict
	}
	return nil
}

// DeleteRun implements Store.
func (m *Mongo) DeleteRun(ctx context.Context, id string) error {
	if _, err := m.c("outbox").DeleteMany(ctx, bson.M{"run": id}); err != nil {
		return err
	}
	_, err := m.c("runs").DeleteOne(ctx, bson.M{"_id": id})
	return err
}

// DeleteRuns implements Store.
func (m *Mongo) DeleteRuns(ctx context.Context, acc, reminder string) error {
	if _, err := m.c("outbox").DeleteMany(ctx, bson.M{"acc": acc, "reminder": reminder}); err != nil {
		return err
	}
	_, err := m.c("runs").DeleteMany(ctx, bson.M{"acc": acc, "reminder": reminder})
	return err
}

// AddItem implements Store.
func (m *Mongo) AddItem(ctx context.Context, it Item) error {
	_, err := m.c("outbox").InsertOne(ctx, it)
	if mongo.IsDuplicateKeyError(err) {
		return nil // written before: the first one stays
	}
	return err
}

// Items implements Store: the calls (items with a run) first, then the alerts, each in turns by account.
func (m *Mongo) Items(ctx context.Context, limit int) ([]Item, error) {
	alert := bson.M{"_alert": bson.M{"$eq": bson.A{bson.M{"$ifNull": bson.A{"$run", ""}}, ""}}}
	cur, err := m.c("outbox").Aggregate(ctx, fair(bson.M{}, alert, bson.D{{Key: "created", Value: 1}, {Key: "_id", Value: 1}}, limit))
	return decodeAll[Item](ctx, cur, err)
}

// AckItems implements Store.
func (m *Mongo) AckItems(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := m.c("outbox").DeleteMany(ctx, bson.M{"_id": bson.M{"$in": ids}})
	return err
}

// PurgeItems implements Store.
func (m *Mongo) PurgeItems(ctx context.Context, ringsBefore, alertsBefore int64) (int, error) {
	res, err := m.c("outbox").DeleteMany(ctx, bson.M{"$or": bson.A{
		bson.M{"run": bson.M{"$exists": true}, "created": bson.M{"$lt": ringsBefore}},
		bson.M{"run": bson.M{"$exists": false}, "created": bson.M{"$lt": alertsBefore}},
	}})
	if err != nil {
		return 0, err
	}
	return int(res.DeletedCount), nil
}

// DropRunItems implements Store.
func (m *Mongo) DropRunItems(ctx context.Context, runs []string) error {
	if len(runs) == 0 {
		return nil
	}
	_, err := m.c("outbox").DeleteMany(ctx, bson.M{"run": bson.M{"$in": runs}})
	return err
}

// PurgeRuns implements Store.
func (m *Mongo) PurgeRuns(ctx context.Context, createdBefore int64) (int, error) {
	res, err := m.c("runs").DeleteMany(ctx, bson.M{"created": bson.M{"$lt": createdBefore}, "state": bson.M{"$ne": RunRinging}})
	if err != nil {
		return 0, err
	}
	return int(res.DeletedCount), nil
}

// Bury implements Store.
func (m *Mongo) Bury(ctx context.Context, acc, sub string, at, until int64) error {
	_, err := m.c("graves").UpdateOne(ctx, bson.M{"_id": acc + "|" + sub},
		bson.M{"$set": Grave{Acc: acc, Sub: sub, At: at, Until: until}}, options.UpdateOne().SetUpsert(true))
	return err
}

// Buried implements Store.
func (m *Mongo) Buried(ctx context.Context, acc string, now int64) (bool, error) {
	n, err := m.c("graves").CountDocuments(ctx, bson.M{"_id": acc + "|", "until": bson.M{"$gt": now}})
	return n > 0, err
}

// Graves implements Store.
func (m *Mongo) Graves(ctx context.Context, now int64) ([]Grave, error) {
	if _, err := m.c("graves").DeleteMany(ctx, bson.M{"until": bson.M{"$lte": now}}); err != nil {
		return nil, err
	}
	cur, err := m.c("graves").Find(ctx, bson.M{})
	return decodeAll[Grave](ctx, cur, err)
}

// usageAccount is the field that names the account in each collection; a collection not here (leases, graves, any
// other) is no account's.
var usageAccount = map[string]string{"accounts": "$_id", "persons": "$acc", "reminders": "$acc", "runs": "$acc", "outbox": "$acc"}

// Usage implements Store: per collection, the BSON size of its documents summed by account on the server.
func (m *Mongo) Usage(ctx context.Context) (Usage, error) {
	names, err := m.db.ListCollectionNames(ctx, bson.M{"type": "collection"})
	if err != nil {
		return Usage{}, fmt.Errorf("store: usage: %w", err)
	}
	u := Usage{Accounts: map[string]int64{}}
	for _, name := range names {
		var by any // nil: the whole collection in one group
		if field, ok := usageAccount[name]; ok {
			by = field
		}
		cur, err := m.c(name).Aggregate(ctx, mongo.Pipeline{
			{{Key: "$group", Value: bson.M{"_id": by, "bytes": bson.M{"$sum": bson.M{"$bsonSize": "$$ROOT"}}}}},
		})
		groups, err := decodeAll[struct {
			Acc   any   `bson:"_id"`
			Bytes int64 `bson:"bytes"`
		}](ctx, cur, err)
		if err != nil {
			return Usage{}, fmt.Errorf("store: usage of %s: %w", name, err)
		}
		for _, g := range groups {
			if acc, ok := g.Acc.(string); ok && acc != "" {
				u.Accounts[acc] += g.Bytes
			} else {
				u.Shared += g.Bytes
			}
		}
	}
	return u, nil
}

// Lease implements Store.
func (m *Mongo) Lease(ctx context.Context, name, holder string, now, until int64) (bool, error) {
	_, err := m.c("leases").UpdateOne(ctx,
		bson.M{"_id": name, "$or": bson.A{bson.M{"holder": holder}, bson.M{"until": bson.M{"$lt": now}}}},
		bson.M{"$set": bson.M{"holder": holder, "until": until}}, options.UpdateOne().SetUpsert(true))
	if mongo.IsDuplicateKeyError(err) {
		return false, nil // held by another holder: the upsert met its document
	}
	return err == nil, err
}
