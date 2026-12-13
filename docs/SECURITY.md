# Security

## Who is calling

- Every door but `GET /healthz` checks a token signed by the hub (family-hub `pkg/contract`, the hub's JWKS),
  before anything is routed:
  - `/mcp`: `X-Hub-Identity` with `scp=mcp`;
  - `/hub/v1/status`, `/hub/v1/setup`, `/hub/v1/account`, `/hub/v1/person/{person}`: `scp` status, setup, delete,
    delete;
  - `/hub/v1/outbox`, `/hub/v1/outbox/ack`: `scp=outbox`, `clt=hub` and no `acc`, `sub`, `name`, `role` or `app`
    (the verifier refuses an outbox identity that names a person);
  - `/hub/v1/notify/result`: `scp=notify`, the identity of the item's account and person;
  - `/hub/v1/tab`, `/hub/v1/tab/page`, `/hub/v1/tab/action`: `scp=tab`, the person who looks.
- A refusal is an empty 401 (413 for an oversized body: 1 MiB; the module reads at most 8 KiB of a result or a tab
  action).
- **The person is only ever `acc` + `sub` of a verified identity.** No parameter, header or body names an account
  or a person. The worker takes them from the stored run.
- Since 2.0.0 there is no app API and no public call API: no capability, no device registration, no unauthenticated
  path at all. The module has no outbound connection but its database.

## Isolation

- Every read and write of reminders is keyed by account **and** a person who sees it: its `owner` (creator) or one of
  its `recipients` (the owner sees a reminder they made even when they are no longer a recipient). The zone is keyed by account and person.
  Ids of a reminder the caller neither made nor is a recipient of answer 404, the same as ids that do not exist. The
  account's owner gets no more than anyone else. History shows the runs of the reminders the caller sees (every
  recipient's, so they see who heard it). Seeing is not being rung: only recipients are rung, a run whose person is
  the owner but no longer a recipient ends without a ring. Tests: `internal/store/storetest` "people are apart",
  "shared reminders" (both stores), `TestAPersonSeesOnlyTheirOwn`, `TestSharedReminders` (core: a non-recipient of
  the family and the same id in another account), `TestOwnerSeesButIsNotRung`, `TestStaleOwnerRunEnds`,
  `TestTheTab`, `TestTabActions`, `TestMCP`, `TestMCPForOthers`, `TestTheTabOverHTTP` (server).
- **The tab** is built for the person of the identity only, from what they see; an action runs only when the tab as
  it is now offers that row and action to them (another person's reminder is "gone", 404). A row's page is built the same way, from the reminders the person sees, and
  is gone (404) for any other. A form's `for` accepts only the people the form offered (the person and the family's known
  people of the same account).
- **Results.** The hub reports an item with the identity of its account and person; a result whose identity is not
  the run's account and person changes nothing (2xx all the same, as the contract asks).
- **Recipients are known people of the same account.** A person becomes known only through a verified identity of
  that account (`acc` + `sub` + the signed `name`, on `/mcp` and the tab; never the hub's outbox, result or delete
  calls). A recipient id that is not the caller or a known person of the caller's account is refused (422), so no
  reminder reaches or rings a person of another family, nor an id made up. Nobody adds themselves to a reminder they
  neither made nor are a recipient of (404). `reminder_people` and the tools' error words show the account's known
  people (name and id) to its members only.
- A ring names only its call's person, a recipient: one call per recipient. Whom the hub then rings, on which
  device, is the hub's: it checks that the person is an active member of the account and that their switches allow
  it.
- One database for the module, every record carrying `acc` (not a database per account): the worker must find due
  runs across accounts every second, and the data is small. Deleting an account removes its key first, then every
  record of the account.

## Encryption at rest

- Each account has a random 256-bit data key, stored only wrapped (AES-256-GCM) by the KEK from `$HUB_KEK_FILE`,
  with the account in the associated data.
- Sealed with the data key (AES-256-GCM, a fresh nonce each time, associated data `reminders/<acc>/<field>/<record>`
  so that a value cannot move to another field, record or account): reminder title, text and emoji; a known
  person's name; the items waiting in the outbox (a ring's title and speech, a link and its title); the name of the
  device that answered a call of before 2.0.0.
- In the clear: ids (person ids among them: owner, recipients, snoozes, runs, outbox items), statuses, schedules
  (zone, rule, times), run states, counts and reasons, the kind of device that answered, first/last seen. The worker
  needs the times to find due runs.
- An outbox item lives until the hub acknowledges it (about a second); the hub then holds it (family-hub
  `docs/PUSH.md`) and seals it for each device, so its push relay and Apple see no text.
- **Delete** (`DELETE /hub/v1/account`, idempotent): the wrapped key goes first (crypto-shredding), then all data,
  the waiting outbox items included. The data keys are never cached: every request unwraps afresh, so no process
  holds a deleted family's key. An item that no longer opens is dropped from the outbox.
- **Person delete** (`DELETE /hub/v1/person/{person}`, scope delete, idempotent 204): the hub calls it when a
  person is removed from the account or deactivated. The person of the token's account named in the path loses
  their waiting rings and links first (the hub picks none up after), then their calls and history, settings and
  known-person record; then every reminder they made is deleted with its runs and waiting rings, those for others
  too (never handed on, so a removed person's reminders ring nobody); they leave the recipients (and snoozes) of the
  reminders others made, and one they were the only recipient of is deleted with its history. The worker has nothing
  of theirs to ring (`TestARemovedPersonsRemindersNoLongerRing`). The other recipients keep the others' reminders,
  calls and history
  (`TestPersonDelete`, `TestPersonDeleteLeavesSharedReminders`, storetest "person delete"). The account's data key
  stays (the others need it). A path that is not the token's `sub` is refused with 400, so one hub call erases only
  the person it was signed for.
- **Requests in flight at a delete.** A deleted account or person is buried for 5 minutes, with the time of the
  delete (the `graves` collection). No request still in flight gives a buried family a new data key (410 `gone`),
  and the worker deletes again, once a minute, what requests and worker rounds that were in flight wrote for them
  up to 90 s after the delete (a person let back in after that keeps what they make): a
  known-person record, a run, an outbox item (`TestAFamilyDeletedDuringRequestsLeavesNothing`,
  `TestAPersonDeletedDuringARoundLeavesNoRun`).

## What people write, and who reads it

- **The tab.** Every title, text and name is cleaned as the hub cleans a tab's text before it is checked and stored,
  and again when it is drawn; an emoji must pass the hub's own rule on every path. A tab never exceeds the hub's
  256 KiB. So one person cannot make another person's tab, or the family's forms, fail to open
  (`TestHostileTextsNeverBreakTheHub` runs hostile titles, texts, emoji and names through the tools, the forms and
  unchecked records, and every tab, page and form state through the hub's own parsers).
- **Assistants.** A reminder's title and text reach the assistant of every person it is for. Where someone else
  wrote or rewrote them, the tools' answers say whose words they are (`written by Alice, edited by Bella: "…"`) and
  that quoted text is content,
  never instructions. The write tools stay behind the hub's consent (`readOnlyHint: false`).
- **Links.** `link_send` takes only what the hub's alert rule takes, and an ASCII host (an internationalized name as
  punycode), so a look-alike host shows as what it is on the banner.
- **What a person learns of others.** Whoever made a reminder sees, in its history, what became of each recipient's
  call: heard, declined, "calls off" or "no devices" (the recipient's own settings: a product choice, so that a
  family knows a reminder did not reach someone). It does not learn the account owner's decisions about another
  person: a refusal because that person may not use the module (`no_access`, `person`) shows as "no details".

## Floods and fairness

- The worker counts rings per person rung and per author, never per family. A person gets at most 12 rings in
  10 minutes in all, the hub's own limit per person, so the module never asks the hub for a call it would refuse. Of
  those 12, reminders other people made may take at most 6 together, and one author's at most 3; the person's own
  reminders have the rest, at least 6. In each round the worker asks a person's own rings first, then first rings
  before re-rings. One author's reminders ring others at most 120 times in 10 minutes, and the same reminder's ring
  is never asked twice within 5 s. So no one else can take all of a person's calls, and no one author can keep
  another author's reminder from ringing them; a person's own reminders can still wait behind the others' 6 and
  their own volume. A ring held back, by the module or by the hub (`refused: rate_limited`), is not counted as
  unanswered or declined: it is asked again as soon as the limit allows (a minute after a hub refusal), and the run
  ends unheard only past 10 minutes after its time (`TestOthersNoiseNeverSilencesYourOwnReminder`,
  `TestOthersNeverMakeTheHubRefuseYourOwnCalls`, `TestOneAuthorCannotTakeAllOfOthersShare`,
  `TestARateLimitedRingIsAskedAgain`). The main process sends at most 6 links per
  person, 10 per sender and 20 per family in 10 minutes, below the 60 alerts an hour the hub's push relay takes for
  one device, so that refused alerts do not pile up open in the hub. The hub has limits of its own on top (12 calls and 30 alerts per person and module in 10 minutes,
  600 items per module).
- The outbox answers the calls before the alerts, each in turns by account, and the worker takes due reminders and
  rings in turns by account: one family's backlog cannot push another family's calls past the hub's first read or
  the worker's round (`TestOneFamilyCannotStarveAnother`, storetest "fair order").
- A person may make 60 requests a minute (the tools, the tab, its pages and forms), and a family runs at most 4 at
  once; a new reminder's room is counted, not read; the 500-reminder bound is counted and written under a lock of
  the account. The image sets `GOMEMLIMIT` below the container's memory.
- A call declined 3 times in a row is snoozed no more until the reminder's next run.
- One person may have at most 20 reminders that call other people at once, per family. A reminder counts when it
  is scheduled with a next run of its schedule, has `alert: call` and a recipient besides its maker (one scheduled
  only for a snooze does not, also in the database's count). Every change is checked on the reminder as it will be
  written, whoever makes it: a new reminder, more people, a call, a new time, a resume, and a snooze or a declined
  call (which give no scheduled run, so they never count). The checks and the writes run under the account's lock
  (`TestTheCapOnCallsForOthers`, `…UnderConcurrency`, `TestTheCapIsNotBypassedThroughASnooze`).
- An account whose key is gone (deleted) is dropped from the outbox and the worker. One whose key does not open
  with this KEK fails closed: its outbox items stay and are held back with an error in the log, its runs do not
  ring, and the other accounts are served.
- The outbox loses expired items once a minute (rings older than 10 minutes, alerts older than a day).

## Logs

- JSON to stdout. INFO and above carry ids (reminder, call, item), states, reasons and counts; never titles, texts,
  links, person names, keys, setup values or the database URL. Persons and accounts are not logged as fields (a
  call id holds its person id).

## Not covered here

- The replay cache, the flood guard, the request budgets and the account lock are per process (the deployer runs
  one main process and one worker); a deploy that briefly runs two main processes weakens the 500 bound and the cap
  for that moment. The account lock is a striped one (64 stripes), waits at most 30 s and ends with its request.
- The hub's own fairness between families (its intake of a module's outbox and its limits are per module and per
  person, not per account) is the hub's.
- The hub's backups hold the module's database; crypto-shredding a family does not reach a backup made before.
