//go:build integration

package store_test

import (
	"context"
	"crypto/rand"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/devXpro/reminders/internal/store"
	"github.com/devXpro/reminders/internal/store/storetest"
	"github.com/devXpro/reminders/internal/testmongo"
)

func TestMain(m *testing.M) { os.Exit(testmongo.Main(m)) }

func TestMongo(t *testing.T) {
	storetest.Run(t, func(t *testing.T) store.Store {
		ctx := context.Background()
		name := "rt_" + strings.ToLower(rand.Text()[:10])
		s, err := store.OpenMongo(ctx, testmongo.URL(), name)
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = s.Drop(context.Background())
			_ = s.Close(context.Background())
		})
		return s
	})
}

// A reminder stored before shared reminders (no recipients, one snoozed_until) is for its owner alone, with the
// owner's snooze, once the store opens; opening again changes nothing.
func TestMongoMigratesOldReminders(t *testing.T) {
	ctx := context.Background()
	name := "rt_" + strings.ToLower(rand.Text()[:10])
	client, err := mongo.Connect(options.Client().ApplyURI(testmongo.URL()))
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = client.Database(name).Drop(context.Background())
		_ = client.Disconnect(context.Background())
	})
	_, err = client.Database(name).Collection("reminders").InsertMany(ctx, []any{
		bson.M{"_id": "rem_old", "acc": "acc_a", "owner": "per_a", "title": []byte("t"), "status": store.StatusScheduled,
			"schedule": bson.M{"zone": "Europe/Warsaw", "once": int64(2_000_000_000_000)}, "due": int64(1_900_000_000_000),
			"snoozed_until": int64(1_900_000_000_000), "version": int64(3)},
		bson.M{"_id": "rem_plain", "acc": "acc_a", "owner": "per_a", "title": []byte("t"), "status": store.StatusPaused,
			"schedule": bson.M{"zone": "Europe/Warsaw", "once": int64(2_000_000_000_000)}, "snoozed_until": int64(0), "version": int64(1)},
	})
	require.NoError(t, err)

	for range 2 {
		s, err := store.OpenMongo(ctx, testmongo.URL(), name)
		require.NoError(t, err)
		old, err := s.Reminder(ctx, "acc_a", "per_a", "rem_old")
		require.NoError(t, err)
		require.Equal(t, []string{"per_a"}, old.Recipients)
		require.Equal(t, []store.Snooze{{Person: "per_a", Until: 1_900_000_000_000}}, old.Snoozes)
		require.Equal(t, int64(3), old.Version)
		plain, err := s.Reminder(ctx, "acc_a", "per_a", "rem_plain")
		require.NoError(t, err)
		require.Equal(t, []string{"per_a"}, plain.Recipients)
		require.Empty(t, plain.Snoozes)
		n, err := client.Database(name).Collection("reminders").CountDocuments(ctx, bson.M{"snoozed_until": bson.M{"$exists": true}})
		require.NoError(t, err)
		require.Zero(t, n, "the old field is gone")
		require.NoError(t, s.Close(ctx))
	}
}

// The store opens again and again on the same database, also over the misnamed unique index an earlier version
// made (one shared options builder named the persons index after the devices one). The devices and the flags of
// before 2.0.0 go at the first open; later opens find nothing to drop.
func TestMongoReopens(t *testing.T) {
	ctx := context.Background()
	name := "rt_" + strings.ToLower(rand.Text()[:10])
	client, err := mongo.Connect(options.Client().ApplyURI(testmongo.URL()))
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = client.Database(name).Drop(context.Background())
		_ = client.Disconnect(context.Background())
	})
	db := client.Database(name)
	_, err = db.Collection("persons").Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys:    bson.D{{Key: "acc", Value: 1}, {Key: "sub", Value: 1}},
		Options: options.Index().SetUnique(true).SetName("acc_1_owner_1_device_1")})
	require.NoError(t, err)
	_, err = db.Collection("devices").InsertOne(ctx, bson.M{"acc": "acc_a", "owner": "per_a", "device": "watch", "token": []byte{1}})
	require.NoError(t, err)
	_, err = db.Collection("flags").InsertOne(ctx, bson.M{"_id": "apns", "value": "off"})
	require.NoError(t, err)
	for range 6 {
		s, err := store.OpenMongo(ctx, testmongo.URL(), name)
		require.NoError(t, err)
		names, err := db.ListCollectionNames(ctx, bson.M{"name": bson.M{"$in": bson.A{"devices", "flags"}}})
		require.NoError(t, err)
		require.Empty(t, names, "the devices and the flags are dropped")
		require.NoError(t, s.Close(ctx))
	}
}
