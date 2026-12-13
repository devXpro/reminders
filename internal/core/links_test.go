package core

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/contract"
)

// A link is one alert item per person: the title (else the site, without www.), the site under it, the sender's name
// for the others, the link to open; not urgent, kept a day by the hub.
func TestALinkIsOneAlertPerPerson(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	r.seeAll(t)
	const route = "https://www.google.com/maps/dir/?api=1&destination=Warsaw"
	sent, err := r.s.SendLink(ctx, alice, LinkInput{URL: route, Title: " To the school ", For: []string{alice.Sub, bob.Sub},
		From: "Alice"})
	require.NoError(t, err)
	assert.Equal(t, []LinkSent{{Person: alice.Sub, Name: "Alice", Me: true}, {Person: bob.Sub, Name: "Даша"}}, sent)
	items := byPerson(r.take(t))
	require.Len(t, items, 2)
	for _, p := range []string{alice.Sub, bob.Sub} {
		it := items[p]
		assert.Regexp(t, `^link:[a-z2-7]{16}:`+p+`$`, it.ID)
		assert.Equal(t, contract.OutboxItem{ID: it.ID, Account: alice.Acc, Person: p, Kind: contract.NotifyAlert,
			Title: "To the school", Subtitle: map[string]string{alice.Sub: "", bob.Sub: "Alice"}[p], Body: "google.com",
			URL: route, CreatedAt: "2026-12-01T06:00:00Z"}, it)
	}
	assert.NotEqual(t, items[alice.Sub].ID, items[bob.Sub].ID)

	// No title: the site is the title. The default is the caller alone. A long title is cut to the hub's bound.
	_, err = r.s.SendLink(ctx, bob, LinkInput{URL: "https://youtu.be/x"})
	require.NoError(t, err)
	it := r.take(t)[0]
	assert.Equal(t, bob.Sub, it.Person)
	assert.Equal(t, "youtu.be", it.Title)
	assert.Empty(t, it.Body)
	assert.Empty(t, it.Subtitle)
	_, err = r.s.SendLink(ctx, alice, LinkInput{URL: "https://example.com/", Title: strings.Repeat("я", MaxTitle)})
	require.NoError(t, err)
	it = r.take(t)[0]
	assert.Len(t, []rune(it.Title), contract.ItemMaxTitle)
}

func TestALinkIsChecked(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	r.seeAll(t)
	for name, in := range map[string]LinkInput{
		"empty":        {URL: " "},
		"http":         {URL: "http://example.com/"},
		"no host":      {URL: "https:///path"},
		"user info":    {URL: "https://user@example.com/"},
		"space":        {URL: "https://example.com/a b"},
		"too long":     {URL: "https://example.com/" + strings.Repeat("a", MaxURL)},
		"long title":   {URL: "https://example.com/", Title: strings.Repeat("t", MaxTitle+1)},
		"unknown":      {URL: "https://example.com/", For: []string{"per_nobody"}},
		"other family": {URL: "https://example.com/", For: []string{zed.Sub}},
		"unicode host": {URL: "https://ex" + string(rune(0x0430)) + "mple.com/"},
		"encoded host": {URL: "https://%C3%A9xample.com/"},
		"quote":        {URL: "https://example.com/?q=\"x\""},
		"backslash":    {URL: "https://example.com/a\\b"},
		"format char":  {URL: "https://example.com/?q=a" + string(rune(0x200B))},
		"line sep":     {URL: "https://example.com/?q=a" + string(rune(0x2028)) + "b"},
	} {
		_, err := r.s.SendLink(ctx, alice, in)
		var e *Error
		require.ErrorAs(t, err, &e, name)
		assert.Equal(t, 422, e.Status, name)
	}
	assert.Empty(t, r.pending(t), "nothing was queued")
	_, err := r.s.SendLink(ctx, alice, LinkInput{URL: "https://example.com/" + strings.Repeat("a", MaxURL-len("https://example.com/"))})
	require.NoError(t, err, "exactly the hub's bound")
	assert.Equal(t, contract.ItemMaxURLBytes, MaxURL)
}

// The links' flood guard: 20 per person in 10 minutes; one more is refused for that person alone, and the window
// moves on. A sender sends at most 20 in the window, and a family 60.
func TestTheLinkGuard(t *testing.T) {
	r := newRig(t, "2026-12-01 07:00")
	ctx := context.Background()
	r.seeAll(t)
	for i := range linkCap {
		from := []Caller{alice, carol}[i%2]
		sent, err := r.s.SendLink(ctx, from, LinkInput{URL: "https://example.com/", For: []string{bob.Sub}})
		require.NoError(t, err)
		require.Empty(t, sent[0].Limited)
	}
	sent, err := r.s.SendLink(ctx, alice, LinkInput{URL: "https://example.com/", For: []string{bob.Sub, carol.Sub}})
	require.NoError(t, err)
	assert.Equal(t, LimitPerson, sent[0].Limited)
	assert.Empty(t, sent[1].Limited, "another person has their own 20")
	assert.Len(t, r.pending(t), linkCap+1)
	r.clock.Advance(linkWindow)
	sent, err = r.s.SendLink(ctx, carol, LinkInput{URL: "https://example.com/", For: []string{bob.Sub}})
	require.NoError(t, err)
	assert.Empty(t, sent[0].Limited)

	// One sender: 20 links in the window, whoever they go to.
	r.clock.Advance(linkWindow)
	for range senderLinkCap / 2 {
		sent, err := r.s.SendLink(ctx, alice, LinkInput{URL: "https://example.com/", For: []string{bob.Sub, carol.Sub}})
		require.NoError(t, err)
		require.Empty(t, sent[0].Limited)
		require.Empty(t, sent[1].Limited)
	}
	sent, err = r.s.SendLink(ctx, alice, LinkInput{URL: "https://example.com/", For: []string{alice.Sub}})
	require.NoError(t, err)
	assert.Equal(t, LimitSender, sent[0].Limited)
	sent, err = r.s.SendLink(ctx, bob, LinkInput{URL: "https://example.com/", For: []string{alice.Sub}})
	require.NoError(t, err)
	assert.Empty(t, sent[0].Limited, "another sender")
}

// A family's links: at most accountLinkCap in the window, from all its senders together; another family is not held.
func TestTheFamilyLinkCap(t *testing.T) {
	g := newGuard()
	t0 := time.Date(2026, 12, 1, 7, 0, 0, 0, time.UTC)
	n := 0
	for s := 0; n < accountLinkCap; s++ {
		for p := 0; p < linkCap && n < accountLinkCap; p++ {
			require.Empty(t, g.link("acc_a", "per_s"+strconv.Itoa(s), "per_p"+strconv.Itoa(n), t0))
			n++
		}
	}
	assert.Equal(t, LimitAccount, g.link("acc_a", "per_new", "per_new", t0))
	assert.Empty(t, g.link("acc_b", "per_new", "per_new", t0), "another family")
	assert.Empty(t, g.link("acc_a", "per_new", "per_new", t0.Add(linkWindow)), "the window moves on")
}
