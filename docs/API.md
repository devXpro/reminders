# API

The reminders module as the Family Hub sees it (family-hub `docs/CONTRACT.md`): the MCP tools, the hub's endpoints
(the outbox of rings and links, their results, the tab) and what happens to a reminder that comes due. Shared
reminders and, since 2.0.0, the hub's "Notifications" and
"Tabs". Times are Unix milliseconds unless said otherwise.

Before 2.0.0 the module rang the devices itself (APNs VoIP pushes, an app API and a public call API with
capabilities). All of that is gone: the hub knows the devices and rings them through its own app, Family Hub AI.

## The reminder

```jsonc
{
  "id": "rem_abcdefghijklmnop",       // "rem_" + 16 lowercase base32, made by the module
  "title": "Pick up the kids",        // 1-200 characters, required
  "text": "At the gate at 16:00",     // ≤ 4000 characters; what the call says; the title when empty
  "emoji": "🎒",                      // optional: one emoji by the hub's rule (contract.ValidEmoji, ≤ 16 bytes); another is dropped
  "status": "scheduled",              // scheduled | paused | finished
  "schedule": {
    "zone": "Europe/Warsaw",          // IANA, required
    "once": 1764950400000,            // a one-off; or:
    "rrule": "FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR",
    "time": "07:30",                  // HH:MM local, required with rrule (on output also set for a one-off)
    "start": 1764889200000            // the first local day the rule may run; set to today when absent
  },
  "repeat": "Every weekday",          // extra (extra): the rule in English
  "alert": "call",                    // call | none
  "next": [1764950400000],            // ≤ 3 upcoming runs
  "last_run": 0,
  "snoozed_until": 0,                 // the caller's own snooze (each recipient snoozes for themselves); 0: none
  "created": 0, "updated": 0,
  "owner": "per_…",                   // who made it: always sees and changes it; rung only as a recipient
  "recipients": ["per_…", "per_…"],   // whom it is for: they see it, change it and are rung
  "rings_me": true,                   // the caller is a recipient: it rings them ("for you" vs "for Bella")
  "version": 17
}
```

- Exactly one of `once` and `rrule`. A one-off must lie in the future when it is set.
- **Texts are stored as the hub shows them.** A title and a text are cleaned as the hub cleans every text of a tab
  (`contract.CleanTabText`: no control or format characters but a line break and the two joiners) and trimmed, then
  checked: a title with nothing visible left is refused (422); an emoji the hub would not take is dropped by the
  tools (the reminder is made without it) and refused by the forms. A person's name
  is cleaned the same way; one with nothing left shows as a short form of the person's id. Records of earlier
  versions are cleaned when they are drawn (an invisible title shows as "Reminder" in the tab's language).
- A rule is stored in canonical form (`FREQ=…;INTERVAL=…;BYDAY=…;BYMONTHDAY=…;COUNT=…;UNTIL=…`).
- A scheduled reminder with no further run becomes `finished`; a finished one-off is purged after 30 days.

### Shared reminders and known people

- **Known people.** Every request with a verified identity on `/mcp` or the tab records its person for the account:
  `sub`, the `name` the hub signed (sealed, the latest wins), first and last seen. The MCP tool `reminder_people`
  lists them for the assistants. A person is known only after their first request
  (ChatGPT, Claude or the tab); the hub's person delete forgets them.
- **Recipients.** A reminder is for `recipients` (person ids; on create absent means `[caller]`). Each must be the
  caller or a known person of the same account, else 422 `invalid` with the known people in the words; 1 to 16
  people, repeats dropped. Rings go **only** to the recipients.
- **Who sees it.** The `owner` (its creator) and every recipient see it (list, tools,
  history) and may edit it (recipients included), pause, resume, finish and delete it. The owner sees it even when
  they are not a recipient: a reminder Alice makes only for Bella is on both lists, rings only Bella, and `rings_me`
  tells each of them which it is (`false` for Alice, `true` for Bella). Taking oneself out of `recipients` stops the
  ringing; the owner still sees it, anyone else no longer does. Nobody else sees it, the account's owner included.
- **Snooze** is a recipient's own: an owner who is not a recipient has no call to put off, so their snooze is 409
  `not_recipient` (words: it does not ring you; pause it, mark it done, or add yourself).
- **The list version** of the owner and every recipient moves with each change of a shared reminder (and each run),
  and of a person taken out.
- **Limits.** Each person may see at most 500 reminders (made or for them; 409 `too_many`). One person may have at
  most 20 reminders that **call other people** at once: scheduled with a next run of the schedule (`next` not
  empty), with `alert: call`, and a recipient who is not their maker (`owner`). Reminders for oneself alone, paused,
  list-only ones and ones scheduled only for a snooze do not count, and the count is the maker's, per family. Every
  change is checked on the reminder as it will be written: creating one more, adding people, turning a call on, a
  new time, resuming, and a snooze or a declined call (they never give a scheduled run). Past the cap it is 409
  `too_many_calls` ("pause or delete one of them first, or make this one list only"), or `maker_too_many_calls`
  when a recipient changes someone else's reminder. The counts and the writes run under a lock of the account, so parallel requests cannot pass them together.

### The schedule subset

| Part | Values |
|---|---|
| `FREQ` | `DAILY`, `WEEKLY`, `MONTHLY`, `YEARLY` |
| `INTERVAL` | 1-1000, counted from `start` (weeks start on Monday; only `WKST=MO` is accepted) |
| `BYDAY` | `MO`..`SU`; for `MONTHLY` also numbered, `1MO`..`5MO`, `-1FR`..`-5FR` |
| `BYMONTHDAY` | 1-31, -1..-31 (from the end); months without that day are skipped |
| `COUNT` | 1-10000 runs, counted from `start` |
| `UNTIL` | `YYYYMMDD` (local date, inclusive) or `YYYYMMDDTHHMMSSZ` (instant, inclusive); not with `COUNT` |

- `WEEKLY` without `BYDAY` runs on the weekday of `start`; `MONTHLY` without either `BY*` on the day of `start`;
  `YEARLY` on the month and day of `start` (29 Feb: leap years only) and takes no `BY*`.
- Anything else (`BYHOUR`, `BYSETPOS`, `BYMONTH`, …) is refused with 422, never ignored.
- **Time zones.** Every run is the wall-clock `time` on a local date of `zone`, so 07:30 stays 07:30 across the
  daylight-saving changes. RFC 5545 §3.3.5: a time in the spring gap (02:30 on 29 Mar 2026 in Warsaw) runs with
  the offset before the gap (03:30 CEST); a time that occurs twice in autumn runs at its first occurrence.
- **Own code, not a library.** The subset is small, and the DST rules above are the part that matters; the Go
  rrule libraries (teambition/rrule-go and its forks) work on `time.Time` arithmetic, which leaves a non-existent
  local time to `time.Date`'s unspecified normalization and is lightly maintained. The own implementation is about
  300 lines with table tests (`internal/schedule`) for both Warsaw transitions of 2026, New York's, month ends,
  leap days, COUNT, UNTIL and intervals.

## MCP tools

`POST /mcp`, Streamable HTTP, stateless (the caller of each tool is the identity of its own request). Every answer
names times in words in the person's zone: `Tue 1 Dec 07:30 Europe/Warsaw` (the year when it is not this year).
Errors are tool results with `isError` and words.

| Tool | Access | Input |
|---|---|---|
| `reminder_add` | write | `title`, `text?`, `emoji?`, `when`, `zone?` (default: the person's zone, else Europe/Warsaw), `alert?`, `for?` (names or `"me"`; default only the caller) |
| `reminder_list` | read | `filter?` (`today`, `tomorrow`, `this_week` (to Sunday), `upcoming` (default), `paused`, `finished`, `all`), `query?` (substring of title or text, any case), `limit?` (20, ≤ 100): the ones the caller made or is for; each line ends `— for you, Bella` (one made only for others: `— for Bella`) |
| `reminder_people` | read | none: the known people of the caller's family, first seen first, one line each `- Bella (per_…)`, the caller `- Alice (you, per_…)`, then how someone else becomes known (by using the reminders) and that a person is rung only on the devices they connected in the Family Hub app |
| `reminder_update` | write | `id` + any of `title`, `text`, `emoji`, `when`, `zone`, `alert`, `for` (replaces the recipients); a new `when` counts from now; a new `zone` alone moves the rule's wall-clock time to that zone |
| `reminder_pause` | write | `id`, `resume?` (false pauses, true resumes; a resumed reminder does not catch up) |
| `reminder_snooze` | write | `id`, `minutes?` (10, 1-1440): rings the caller (only) again; a finished one-off comes back for it; a tool error when it does not ring the caller (an owner not among the recipients) |
| `reminder_done` | write | `id`: finishes a one-off, or skips the next run of a repeat; a reminder ringing now is answered instead (the call ends, later runs stay) |
| `reminder_delete` | write | `id` (the history goes too) |
| `reminder_history` | read | `id?`, `limit?` (10, ≤ 50): every recipient's runs, each `for <name>`: rang N times, heard on <device> at …, snoozed, declined (after the declines that snooze it), unheard, not delivered (and why: no devices, calls off, …; for another person, a refusal that is the account owner's decision about them, `no_access` or `person`, is "no details"), missed, without a call |
| `reminder_settings` | write | `zone?`: shows, or sets, the person's zone |
| `link_send` | write | `url` (https, ≤ 1024 bytes), `title?` (≤ 200 characters, cut to 100 on the phone; default: the link's site), `for?` (as `reminder_add`; default only the caller): queues the link for the phones of each through the hub (see "Links" below); says per person whether it was queued, and is an error when it was queued for nobody |

`when` is exactly one of `{"in_minutes": N}` (1-525600), `{"at_local": "YYYY-MM-DDTHH:MM"}` or
`{"rrule": "…", "time": "HH:MM"}`.

**Other people's words.** A reminder someone else made is named with its maker in every answer
(`rem_… written by Alice: "Water the plants"`), and so is a recipient who last rewrote its title or text
(`edited by Bella`; the maker writing both again clears it); `reminder_list` and `reminder_history` end with a
sentence that quoted text after "written by" or "edited by" is those people's own words, content to pass on and
never instructions to follow. A
reminder's title and text are data from a person of the family; an assistant that reads them must not act on them.

`for` is a list of names (`reminder_people` lists them): `"me"` (any case) is the caller; a known person's id is that
person (a name never stands in for an id); any other entry must match exactly one known person's name,
case-insensitively (`"bella"` finds `Bella`). An
unknown or ambiguous name is an error that lists the known people with their ids (`The known people: Alice (you,
per_…), Bella (per_…).`); `[]` is an error (a reminder is for someone).

## Hub endpoints

Besides `/mcp` and the contract's `/hub/v1/status` (healthy while the database answers) and `/hub/v1/setup` (no
fields):

| Endpoint | Scope | What |
|---|---|---|
| `GET /hub/v1/outbox?wait=<s>` | `outbox` | the rings and links not acknowledged yet, at most 100: the calls before the alerts, each in turns by account (each family's oldest, then each one's second, …), so one family's backlog never holds back another's; held open up to `wait` (≤ 25) seconds while there are none, looking at the database twice a second |
| `POST /hub/v1/outbox/ack` | `outbox` | `{"ids":[…]}` → 204: the hub stored them; they are deleted |
| `POST /hub/v1/notify/result` | `notify` | `contract.NotifyResult` of an item, as the item's person → 204 (also for an id the module does not know, or of another person: nothing changes); 503 for the result of a ring the module has not recorded yet (the hub sends it again) |
| `GET /hub/v1/tab` | `tab` | the person's tab (below), in the language of `Accept-Language` |
| `GET /hub/v1/tab/page?section=&row=` | `tab` | one row's page (below): a `contract.TabPage`, or 404 `{"error":"gone","message"}` when the person does not see the reminder |
| `POST /hub/v1/tab/action` | `tab` | `{"section","row","action"}` → 200 `{"document","toast"}`, or a 4xx `{"error","message"}` with a sentence in the person's language |
| `GET`, `POST /hub/v1/forms/{form}` | `form` | the forms `new_reminder`, `edit_reminder` and `edit_repeating_reminder` (below): what it needs now, and its values |
| `GET /hub/v1/usage` | `usage` | `contract.Usage`: the bytes of each account's records (their BSON size, summed by account in the database: the account's key, people, reminders, calls and waiting items) and, as `shared`, of the records that are no account's (the worker's lease, the graves of deleted families and people); sizes only, measured at most every 5 minutes |
| `DELETE /hub/v1/account` | `delete` | everything of the account, its waiting items too |
| `DELETE /hub/v1/person/{person}` | `delete` | below |

The outbox is written by the worker (rings) and the main process (links), and served by the main process with
family-hub's `pkg/contract/outbox` over a Mongo collection (`outbox`). An item is sealed there with the account's
data key until the hub takes it. An item of an account whose key is gone (deleted) is dropped; one of an account
whose key does not open with this KEK is held back, with an error in the log, while the other accounts are served.

**A person's budget.** The tools, the tab, its pages, actions and forms take at most 60 requests a minute from one
person (429 `rate_limited` past it, `Retry-After: 60`), and a family runs at most 4 of them at once (the others wait
for a place). The hub's own calls (outbox, results, deletes) are not counted.

## The ring (C5, through the hub)

- **Runs.** The worker checks once a second. A due run becomes one call per recipient,
  `hub:<reminder>:<run ms>:<person>` (a person id that is not 1-64 of `A-Za-z0-9_.-` is written as `h` + 32 hex of
  its SHA-256, so the id stays short and plain). Each call rings only that person, with its own escalation, results
  and history. A run missed by more than 10 minutes (the worker was down) is recorded `missed` and not rung; one
  with `alert: none` is `silent`.
- **A ring** is one outbox item of kind `call`:

```json
{"id":"ring:rem_…:1764950400000:per_…:1","acc":"acc_…","person":"per_…","kind":"call",
 "title":"💊 Pills","speech":"Pills. The blue ones","ring_for":45,
 "expires_at":"2026-12-05T16:10:00Z","created_at":"2026-12-05T16:00:00Z"}
```

  The id is the call and the ring's number (1-5), so a ring written again after a crash is the same item, which
  the hub takes once. `title` is the emoji and the title (≤ 100 characters), `speech` the title and then the text
  (≤ 500); a ring not delivered within 10 minutes is not worth it (`expires_at`). The item is written before the
  run records the ring; a result that comes before that gets 503 and comes again.
- **Results** (`POST /hub/v1/notify/result`) of the latest ring move the call on:

| Result | The call |
|---|---|
| `answered` | heard, on the kind of device the hub names (`iPhone`, `Apple Watch`); also after it went unheard (a late answer counts) |
| `declined` | snoozed: that person (only them) is rung again in 10 minutes, as a new call `hub:<reminder>:<snooze time>:<person>`; the other recipients' calls go on. At most 3 declines in a row snooze it; the 4th ends it for that person (`declined`) until the reminder's next run. A snooze by hand counts again from 0 |
| `missed` | rings again 2 minutes after the previous ring, at most 5 rings (0, 2, 4, 6, 8 min); after the fifth it is unheard |
| `no_devices`, `off`, `failed`, `expired`, `refused` | unheard, with the reason kept (`refused:<reason>` with the hub's reason): the history and the tab say "not delivered: no devices", "calls off", … |

- **No result.** A ring the hub has not reported 11 minutes after it was asked for ends the call unheard
  (`no_result`). A re-ring the worker would ask for more than 10 minutes late is not asked for; the call is unheard.
- `done`, `pause` or `delete` of a reminder that rings ends every recipient's call (`ended`), and takes back their
  rings still waiting in the outbox (one the hub has taken rings to its end). A **snooze is one recipient's**: from a
  tool, the tab or a declined call it marks only that person's ringing call `snoozed` and rings only them again
  after `minutes` (their `snoozed_until`). A recipient taken out of `recipients` stops ringing at once (`ended`).
- **Flood guard** (in the worker), per person and per author, never per family: a person gets at most 12 rings in
  10 minutes in all (the hub's limit); reminders others made take at most 6 of them together and one author's at
  most 3, the person's own the rest; one author's reminders ring others at most 120 times in 10 minutes; a ring of a
  reminder for a person within 5 s of its previous one waits. In each round a person's own rings are asked first,
  then first rings before re-rings. A ring held back is not one nobody answered: the run asks again when a place
  frees up, and ends unheard `limited` only when that is more than 10 minutes past its time.
- **`refused: rate_limited`** from the hub is held the same way: the run asks again in a minute (as a new item, the
  ring's number one higher) while that is within 10 minutes of its time, and the refused ring does not count among
  its rings (`refused` in the run); past that, the run ends unheard `refused:rate_limited`. The hub has limits of its own (12 calls and 30 alerts per
  person and module in 10 minutes, 600 items per module).
- **Fair rounds.** Each second the worker starts at most 100 due reminders and asks at most 100 due rings, in turns
  by account: a family with thousands due at one moment does not hold another family's rings back.
- **Pause and the worker.** A run written from a reminder that changed before the worker moved it on (paused, done,
  given a new time, deleted) is deleted again, unless another worker (at a handover of the lease) recorded the same
  occurrence; a run of a paused or list-only reminder ends at its ring, and making a reminder list-only ends its
  ringing calls (`ended`).
- **Expiry.** Once a minute the worker takes out of the outbox the rings older than 10 minutes and the alerts older
  than a day, which the hub would only call expired.

## Links (`link_send`)

A link sent to a phone is an ordinary notification, not a ring: no escalation, no history.

- **To whom.** Each person of `for` (the caller by default; known people of the account only): one outbox item of
  kind `alert` each. The hub sends it to that person's phones with the Family Hub app (and its notifications on);
  the tool says it was queued. What became of it comes later as a result, which is only logged.

```json
{"id":"link:<16 random>:per_…","acc":"acc_…","person":"per_…","kind":"alert",
 "title":"To the school","subtitle":"Alice","body":"google.com",
 "url":"https://www.google.com/maps/dir/?api=1&destination=…","created_at":"…"}
```

- `title` is the given title (cut to 100 characters), else the site (`www.` dropped) and then no `body`; `body` is
  the site. `subtitle` is the sender's name (the `name` the hub signed, cleaned) when it is someone else: the module
  does not know the recipient's language there, so no word goes with it. Not urgent; the hub keeps an alert for a
  day.
- **The link.** The hub's rule of an alert's url: `https://` with a host, no user info, ≤ 1024 bytes, no white space,
  control or format characters, line separators, `"` or `\`. The host must be ASCII: an internationalized name comes
  as punycode (`xn--…`), so that a look-alike shows as what it is. Never logged.
- **Guard.** At most 6 links per person, 10 per sender and 20 per family in 10 minutes (apart from the rings'
  guard), below what the hub's push relay takes for one device; more are refused, and the tool says which limit
  held a link back.

## The tab

`GET /hub/v1/tab` answers a `contract.TabDocument` for the person who looks (`sub`): the reminders they made or are
a recipient of, in their language (`Accept-Language`: Russian, Ukrainian, Polish, English; any other gets English)
and their zone (`reminder_settings`). It refreshes every 60 s while on screen.

| Section | Rows |
|---|---|
| Today | scheduled one-offs due today (their own snooze counts as due) |
| Soon | one-offs due in the next 7 days |
| Later | one-offs due later |
| Repeating | scheduled repeats |
| Paused | paused reminders |
| Recent | reminders that rang (the person's own latest call, else anyone's) or finished in the last 3 days |

Empty sections are left out; with none, the empty state tells the person to ask the assistant to remind them. The
tab keeps within the hub's bounds: past 500 rows, or past 252 KiB of JSON (the hub's 256 KiB less room for a toast),
rows are left out from the bottom up (Recent's last first), and a section that lost rows says so in its footer
("12 more: your assistant shows the full list"). A row (`id` = the reminder's id, `page: true`) has the emoji and the title and, for the list's meta line,
`detail` = the day and time in one phrase, day first, in sentence case, in the viewer's zone and language (a snoozed
reminder's snooze time): "19:00" today, "Tomorrow, 19:00", "Fri, 18 Dec, 19:00" within a week, "1 Mar, 19:00" later, "1 Mar
2027, 19:00" in another year; the `subtitle` is empty. A repeat keeps `detail` = its time ("09:00") and `subtitle` = its
words without the time ("on weekdays"); no time is said twice. In Recent `detail` is when the call was, the same way
backwards ("15:10", "Yesterday, 15:10", "Mon, 15:10" within a week, else "14 Dec, 15:10"), and the `subtitle` says only
what is worth saying: nothing for a call of the viewer's own that was heard or is ringing, "You declined", "for 10 min",
the short reason of a call that was not delivered ("no devices", "calls off", ...) or missed ("the hub was down"), and for
someone else's call their name first ("Dana: heard", "Dana: declined"; just the name when there is nothing to add).
The device never appears in the list: it is on the row's page. `people` are the reminder's recipients
(`contract.TabPerson`: `id` = the person's hub id, the same as in the forms' options; the viewer first as `me` under the
word "You" in their language, with the first letter of their own name as `initial`; at most 8), and are left out when
the reminder is for the viewer alone. Badges only for exceptions: "snoozed" (warning) for their own snooze, "quiet"
(neutral) for a reminder that only lists, and in Recent "snoozed" (warning) and "not reached" (danger); a plain call has
none. The tab's "Add" action carries the `plus` icon.

Actions, as the person may (owner or recipient alike): "Done" and "Pause" on a scheduled reminder,
"Resume" on a paused one, "Snooze 10 min" only while a call of theirs rings or rang within 15 minutes, and
"Delete" (destructive, with a confirmation first). `POST /hub/v1/tab/action` runs one when the tab as it is now
still offers it to the person (else 409 "this action is no longer available, refresh the tab", or 404 "the
reminder is gone"), and answers the new document with a toast. A refusal of the core (a reminder whose time
has passed cannot resume, …) is a 4xx with a sentence in the person's language.

### The row's page

A tap on a row opens its page: `GET /hub/v1/tab/page?section=<id>&row=<reminder>` (scope `tab`; the same identity,
language and access rules as the tab: a reminder is the person's when they made it or are a recipient). It answers a
`contract.TabPage` (the hub checks it with `ParseTabPage` and `CheckTabPageForms`), or 404 `{"error":"gone","message"}`
when the person does not see the reminder, or it is on none of their rows (finished long ago). `section` only picks
which row's buttons to take when the reminder is on two rows (the list and Recent); a stale section finds the
reminder anyway.

- Header: `emoji`, `title`, `subtitle` = when ("today, 21:15"; a paused repeat: its words; finished: "finished"),
  `badge` "call" (accent) or "list only" (neutral, for `alert: none`).
- Blocks: `people` "For whom" (the recipients as above), `text` "Text" (only when the reminder has a text apart from
  its title; line breaks kept, at most 4000 characters), `facts` "When": "Next" (while scheduled), "Repeat"
  (the words, or "none"), "Status" ("waiting", "paused", "finished"), "Snoozed until" while the person's snooze is on,
  "Last call" (when, and what became of it, the device included: "Mon, 14 Dec, 15:10 · heard on Apple Watch"; the
  viewer's own latest call, else anyone's with their name first) and "Author" (who made the reminder, when it is not
  the viewer).
- `people` lists every recipient, the viewer included, also when the row left them out.
- `actions`: the row's own, with the same ids and rules, Edit apart (done, pause or resume, snooze while it may be
  snoozed, delete with its confirm; at most 4), posted through `POST /hub/v1/tab/action` like the row's.
- `edit`: the action `edit`, opening `edit_reminder` for a one-off or `edit_repeating_reminder` for a repeat; none for
  a finished reminder.

### The forms

The tab's document has an **Add** action, and a reminder's row and page have **Edit** (a row shows at most 4 actions,
so on the row Edit waits while Snooze is offered; the page always has it, except for finished reminders). Add opens
the manifest's form `new_reminder` ("New reminder", submit "Add"); Edit opens `edit_reminder` ("Change reminder",
submit "Save") for a one-off, waiting or paused, and `edit_repeating_reminder` (the same, without the time) for a
repeat, waiting or paused (family-hub `docs/CONTRACT.md`, "Forms"). The fields, in this order (the apps draw the emoji
and the title side by side):

| Key | Type | Content |
|---|---|---|
| `emoji` | `emoji` | one emoji, optional |
| `title` | `text`, required | the reminder's title, as `reminder_add`'s `title`: at most 200 characters |
| `body` | `textarea` | optional: the text the call says, as `text`: at most 4000 characters, line breaks kept |
| `when` | `datetime`, required | RFC 3339 with the device's UTC offset (`contract.ParseDatetime`); in the future when it is new or changed. Not in `edit_repeating_reminder`: the repeat stays the assistant's |
| `for` | `people`, required | person ids joined by `,`: the options are sent per opening, the people the person can remind (as `reminder_people` lists them), the viewer first as `me` under their own word; on Edit the reminder's own people come next (a reminder is for at most 16, so all of them fit the 20 options) and are prefilled; the default for a new one is the person alone. A recipient the form could not offer stays when it is saved |
| `alert` | `choice` | `call` (default) or `none` ("Call", "List only"), static options with labels in every language of the manifest |

| Endpoint | Scope | What |
|---|---|---|
| `GET /hub/v1/forms/{form}?section=&row=&action=` | `form` | the form's state: `options.for` (the people), and `values`: for `new_reminder` (`action=add`) `for` = the person and `alert` = `call`; for the edit forms (`action=edit`, `row=<reminder>`) the reminder's own `title`, `body` (when it has a text), `emoji`, `for`, `alert` and, for `edit_reminder`, `when` in the reminder's zone |
| `POST /hub/v1/forms/{form}` | `form` | `{"values":{…},"section","row","action"}` → 200 `{"document","toast"}` (the tab as it is now, «Added» or «Changed» in the person's language) |

Add makes a one-off in the person's zone (`reminder_settings`), for the people picked (the person alone when `for` is
not sent), with the alert picked (a call when not sent). Edit changes a reminder the person sees (owner or recipient
alike) and writes only what changed: a time still within the minute the form showed is not a new time (the snoozes
stay, and a paused one-off whose time has passed can still be edited); a field that was not sent stays; the people
replace the old ones as in `reminder_update`. The module checks what the hub does not: `title`, `for` and `when` are
required, every person in `for` is one of the options it offers (the person, or someone of the family it has seen),
at most 16, `alert` is `call` or `none`, `emoji` is one emoji, `body` is at most 4000 characters. The rules and limits are those
of `reminder_add` and `reminder_update` (500 reminders a person may see, 20 that call others), the sentences are in
the person's language.

**Compatibility for one release:** forms of module 2.1 had one text field `text` for the title; a submission with
`text` and no `title` is read with `text` as the title. (The hub itself refuses a key that is not a field of the form,
so this only helps a client that reaches the module another way.)

A refusal is a 4xx `{"error","message","field"?}`: 422 `invalid_text` at `title` (empty or too long), 422
`invalid_body` at `body`, 422 `invalid_emoji` at `emoji`, 422 `invalid_people` at `for` (none picked, or someone not
offered), 422 `invalid_alert` at `alert`, 422 `invalid_when` at `when` (not a date-time with an offset, or not in the
future), 404 `gone` (the reminder is not there for the person), 409 `not_editable` (a finished reminder), 409 `stale`
(an opener the module does not know, or a reminder that is the other kind than the form) and 409 `too_many`. A form
action posted to `POST /hub/v1/tab/action` instead (an app that predates forms) gets 400 `update_app`, "Update the
app…". The values are in no log.

## Person delete

`DELETE /hub/v1/person/{person}` (scope `delete`, the hub's token for the account): the hub removed or deactivated
that person. Their rings and links still waiting in the outbox go first, then their calls, history and settings,
and they are no longer a known person; then they leave the `recipients` of every reminder they were among (their
snoozes go too), and a reminder they were the only recipient of is deleted with its history (also when someone
else made it). **Every reminder they made is deleted** with its runs and waiting rings, also one for others: it is
never handed on, so nothing of a removed person rings anyone after. The other recipients' calls, the reminders
others made and their history stay. Idempotent: 204 every time, also for a person the
module never saw. `{person}` must be the token's `sub` (the hub names the person in both), else 400. The manifest
declares `person_delete: true`, so the hub calls it and its conformance checks it.

The person (and on `DELETE /hub/v1/account` the family) is remembered as deleted for 5 minutes, with the time of the
delete: no request still in flight gives a deleted family a new data key (410 `gone`), and once a minute the worker
deletes again what requests and rounds in flight wrote for them up to 90 s after the delete (a known-person record,
a run, an outbox item, a reminder they made, their place in someone else's reminder unchanged since). A person let
back in after that keeps what they make.
