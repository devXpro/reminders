package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/devXpro/family-hub/pkg/contract"

	"github.com/devXpro/reminders/internal/schedule"
	"github.com/devXpro/reminders/internal/store"
)

// The module never answers a document the hub refuses, whatever people write: titles, texts, emoji and names made of
// invisible, bidirectional, control and other hostile characters go through every way in (the tools, the forms, and
// records of earlier versions that were stored unchecked), and every tab, page and form state the module answers is
// checked with the hub's own parsers (the vendored family-hub pkg/contract). The code points are written as numbers,
// so that no invisible character stands in this file.

// hostileRunes are the characters the strings are made of.
var hostileRunes = []rune{
	'a', 'Z', '7', ' ', '\n', '\t', '"', '\\', '<', ':', ')',
	0x00AD, 0x0085, 0x009B, 0x0301, 0x061C, 0x200B, 0x200C, 0x200D, 0x200E, 0x2028, 0x202E, 0x2060, 0x2066,
	0xFE0F, 0xFEFF, 0xFFFD, 0xE0041, 0x0436, 0x05D0, 0x1F392, 0x1F468, 0x1F1F5, 0x1F1F1,
}

// emojiCandidates are emoji the hub takes and ones it does not.
var emojiCandidates = []string{
	"", runes(0x1F392), runes(0x1F1F5, 0x1F1F1), runes(0x1F468, 0x200D, 0x1F469, 0x200D, 0x1F467),
	runes(0x202E), runes(0x2066), runes(0x009B), runes(0xFFFD), "ab", runes(0x1F392, 0x202E), runes(0x200B),
	runes(0x1F392, 0x1F392, 0x1F392, 0x1F392, 0x1F392),
}

func runes(cs ...rune) string { return string(cs) }

func hostile(rng *rand.Rand, maxLen int) string {
	n := rng.IntN(maxLen + 1)
	var b strings.Builder
	for range n {
		b.WriteRune(hostileRunes[rng.IntN(len(hostileRunes))])
	}
	return b.String()
}

func hostileEmoji(rng *rand.Rand) string {
	if rng.IntN(3) == 0 {
		return hostile(rng, 4)
	}
	return emojiCandidates[rng.IntN(len(emojiCandidates))]
}

// hubJSON is a module answer as the server writes it.
func hubJSON(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	require.NoError(t, enc.Encode(v))
	return buf.Bytes()
}

func moduleManifest(t *testing.T) contract.Manifest {
	t.Helper()
	data, err := os.ReadFile("../../" + contract.ManifestFile)
	require.NoError(t, err)
	m, err := contract.Parse(data)
	require.NoError(t, err)
	return m
}

// refusedOrOK fails the test on anything but a refusal of the module's own kind.
func refusedOrOK(t *testing.T, err error) {
	t.Helper()
	var e *Error
	var f *FormRefusal
	if err != nil && !errors.As(err, &e) && !errors.As(err, &f) {
		require.NoError(t, err)
	}
}

// checkEverything reads every document of c and runs it through the hub's parsers.
func checkEverything(t *testing.T, r *rig, m contract.Manifest, c Caller) {
	t.Helper()
	ctx := context.Background()
	for _, lang := range []string{"en", "ru"} {
		doc, err := r.s.Tab(ctx, c, lang)
		require.NoError(t, err)
		raw := hubJSON(t, doc)
		parsed, err := contract.ParseTabDocument(raw)
		require.NoError(t, err, "the hub takes the tab")
		require.NoError(t, contract.CheckTabForms(parsed, m.Forms))
		for _, sec := range doc.Sections {
			for _, row := range sec.Rows {
				p, err := r.s.Page(ctx, c, lang, sec.ID, row.ID)
				require.NoError(t, err)
				_, err = contract.ParseTabPage(hubJSON(t, p))
				require.NoError(t, err, "the hub takes the page")
				for _, a := range append(row.Actions, p.Actions...) {
					if a.Form == "" {
						continue
					}
					st, err := r.s.Form(ctx, c, lang, a.Form, contract.TabActionRequest{Section: sec.ID, Row: row.ID, Action: a.ID})
					require.NoError(t, err)
					_, err = contract.ParseFormState(hubJSON(t, st), m.Forms[a.Form])
					require.NoError(t, err, "the hub takes the edit form")
				}
			}
		}
		st, err := r.s.Form(ctx, c, lang, FormNewReminder, contract.TabActionRequest{Action: ActionAdd})
		require.NoError(t, err)
		_, err = contract.ParseFormState(hubJSON(t, st), m.Forms[FormNewReminder])
		require.NoError(t, err, "the hub takes the new form")
	}
}

// checkItem checks an outbox item by the hub's rules of its texts: after the hub's cleaning, a title of 1 to
// contract.ItemMaxTitle characters, and the other texts within their bounds.
func checkItem(t *testing.T, it contract.OutboxItem) {
	t.Helper()
	for _, s := range []string{it.Title, it.Subtitle, it.Body, it.Speech} {
		require.True(t, utf8.ValidString(s))
	}
	title := strings.TrimSpace(contract.CleanTabText(it.Title))
	require.NotEmpty(t, title, "an item has a title the hub keeps")
	require.LessOrEqual(t, utf8.RuneCountInString(it.Title), contract.ItemMaxTitle)
	require.LessOrEqual(t, utf8.RuneCountInString(it.Subtitle), contract.ItemMaxSubtitle)
	require.LessOrEqual(t, utf8.RuneCountInString(it.Body), contract.ItemMaxBody)
	require.LessOrEqual(t, utf8.RuneCountInString(it.Speech), contract.ItemMaxSpeech)
}

func TestHostileTextsNeverBreakTheHub(t *testing.T) {
	m := moduleManifest(t)
	rng := rand.New(rand.NewPCG(2026, 12)) //nolint:gosec // G404: a fixed seed, so that a failure repeats
	sam := Caller{Acc: "acc_family", Sub: "per_sam"}
	bella := Caller{Acc: "acc_family", Sub: "per_bella"}
	for i := range 150 {
		r := newRig(t, "2026-12-09 09:00")
		ctx := context.Background()
		require.NoError(t, r.s.See(ctx, sam, hostile(rng, 6)))
		require.NoError(t, r.s.See(ctx, bella, hostile(rng, 6)))
		people := []string{sam.Sub, bella.Sub}
		when := []*schedule.Schedule{onceAt(t, "2026-12-09 09:30"), onceAt(t, "2026-12-12 10:00"),
			onceAt(t, "2027-03-01 10:00"), {Zone: "Europe/Warsaw", RRule: "FREQ=DAILY", Time: "09:45"}}
		for j := range 6 {
			title, text, emoji := hostile(rng, 12), hostile(rng, 40), hostileEmoji(rng)
			_, err := r.s.Create(ctx, sam, Input{Title: &title, Text: &text, Emoji: &emoji, Recipients: &people,
				Schedule: when[j%len(when)]})
			refusedOrOK(t, err)
			_, err = post(r, sam, []string{"en", "ru", "pl"}[j%3], FormNewReminder, addOpener, map[string]string{FieldTitle: hostile(rng, 12),
				FieldBody: hostile(rng, 40), FieldEmoji: hostileEmoji(rng), FieldFor: sam.Sub + "," + bella.Sub,
				FieldWhen: "2026-12-10T09:30+01:00", FieldAlert: AlertCall})
			refusedOrOK(t, err)
		}
		// Records of an earlier version, stored as they came: the module must still draw them.
		b, err := r.s.box(ctx, sam.Acc, true)
		require.NoError(t, err)
		now := r.clock.Now().UnixMilli()
		legacy := store.Reminder{ID: newID(), Acc: sam.Acc, Owner: sam.Sub, Recipients: people,
			Status: store.StatusScheduled, Schedule: *onceAt(t, "2026-12-09 09:40"), Alert: AlertCall, Cursor: now,
			Created: now, Updated: now, Version: 1}
		legacy.Title = b.SealString(hostile(rng, 8), where("title", legacy.ID))
		legacy.Text = b.SealString(hostile(rng, 8)+strings.Repeat("a", 4096), where("text", legacy.ID))
		legacy.Emoji = b.SealString(hostileEmoji(rng), where("emoji", legacy.ID))
		r.s.arm(&legacy)
		require.NoError(t, r.st.InsertReminder(ctx, legacy))
		require.NoError(t, r.st.SeePerson(ctx, sam.Acc, sam.Sub, b.SealString(hostile(rng, 4), personWhere(sam.Sub)), now))

		checkEverything(t, r, m, bella)
		checkEverything(t, r, m, sam)

		// The rings that come due carry texts the hub keeps.
		r.clock.Advance(50 * time.Minute)
		r.tick(t)
		for _, it := range r.take(t) {
			checkItem(t, it)
		}
		if t.Failed() {
			t.Fatalf("iteration %d", i)
		}
	}
}

// The cases of the security review, one by one: an invisible title, an emoji that is no emoji, an invisible name.
func TestInvisibleTitlesEmojiAndNames(t *testing.T) {
	m := moduleManifest(t)
	r := newRig(t, "2026-12-09 09:00")
	ctx := context.Background()
	sam := Caller{Acc: "acc_family", Sub: "per_sam"}
	bella := Caller{Acc: "acc_family", Sub: "per_bella"}
	require.NoError(t, r.s.See(ctx, sam, string(rune(0x200B))))
	require.NoError(t, r.s.See(ctx, bella, "Bella"))
	both := []string{sam.Sub, bella.Sub}

	for _, title := range []string{string(rune(0x200B)), string(rune(0x2060)), string(rune(0xFEFF)) + " " + string(rune(0x00AD))} {
		_, err := r.s.Create(ctx, sam, Input{Title: &title, Recipients: &both, Schedule: onceAt(t, "2026-12-10 10:00")})
		var e *Error
		require.ErrorAs(t, err, &e, "an invisible title is refused")
		_, err = post(r, sam, "en", FormNewReminder, addOpener, map[string]string{FieldTitle: title,
			FieldWhen: "2026-12-10T09:30+01:00", FieldFor: sam.Sub})
		wantRefusal(t, err, 422, "invalid_text", FieldTitle)
	}
	for _, emoji := range []rune{0x202E, 0x2066, 0x009B, 0xFFFD} {
		e := runes(0x1F392, emoji)
		v, err := r.s.Create(ctx, sam, Input{Title: ptr("x"), Emoji: &e, Recipients: &both, Schedule: onceAt(t, "2026-12-10 10:00")})
		require.NoError(t, err, "the reminder is made")
		require.Empty(t, v.Emoji, "without the emoji the hub refuses")
		require.NoError(t, r.s.Delete(ctx, sam, v.ID))
	}
	v, err := r.s.Create(ctx, sam, Input{Title: ptr("Pick up the parcel"), Recipients: &both, Schedule: onceAt(t, "2026-12-10 10:00")})
	require.NoError(t, err)
	checkEverything(t, r, m, bella)
	checkEverything(t, r, m, sam)
	doc := r.tab(t, bella, "en")
	got := row(t, doc, SectionSoon, v.ID).People
	require.Len(t, got, 2)
	require.Equal(t, "per_sam", got[1].Name, "an invisible name falls back to a short id")
	st, err := r.s.Form(ctx, bella, "en", FormNewReminder, addOpener)
	require.NoError(t, err)
	require.Equal(t, "per_sam", st.Options[FieldFor][1].Label)
}
