# Reminders

A [Family Hub](https://github.com/devXpro/family-hub) module: reminders that ring.

Ask ChatGPT or Claude to remind you of something, once or on a repeat, for yourself or for others in your family.
When it is due, the Family Hub AI app on the iPhone and Apple Watch of each person it is for rings like an incoming
call. Answer to hear it, decline to snooze it for 10 minutes. Nobody picked up? It rings again every 2 minutes, up to
5 times, and the history records who heard it.

## What it does

- **Calls.** A due reminder rings through the Family Hub AI app on the iPhone and the Apple Watch (CallKit), through
  the hub's push relay. The module never talks to Apple or to a device itself.
- **Ordinary alerts.** A reminder can be "list only" (no call), and `link_send` sends a link (a map route, a video)
  to the family's phones as a notification whose tap opens it.
- **The Reminders tab.** In the hub's web app and the iPhone app, each person sees their own reminders in sections
  (Today, Soon, Later, Repeating, Paused, Recent), with the people each is for, a page behind every row (when, what
  it says, repeat, status), buttons (done, pause or resume, snooze, delete) and forms to add and change a reminder.
  The tab speaks English, Russian, Ukrainian and Polish; the manifest's titles and forms have 14 languages.
- **Assistant tools** (the hub's MCP connector for ChatGPT and Claude): `reminder_add`, `reminder_list`,
  `reminder_people`, `reminder_update`, `reminder_pause`, `reminder_snooze`, `reminder_done`, `reminder_delete`,
  `reminder_history`, `reminder_settings` (your time zone) and `link_send`. See [docs/API.md](docs/API.md).
- **Shared reminders.** A reminder can be for several people of the family; each of them is rung.

Screenshots:

- The Reminders tab: `docs/screenshots/tab.png` (TODO)
- A reminder's page: `docs/screenshots/page.png` (TODO)
- The Add form: `docs/screenshots/form.png` (TODO)
- An incoming reminder call on iPhone and Apple Watch: `docs/screenshots/call.png` (TODO)

## Requirements

- A Family Hub **v1.13.0 or newer**: the manifest uses the form field types `textarea`, `emoji`, `choice` and
  `people`, which an older hub refuses.
- The **Family Hub AI** app (iPhone, and optionally Apple Watch) signed in to the hub, with notifications and calls
  allowed, to be rung. Without it the reminders still work in the tab and through the assistant.
- A hub with a push relay to ring devices; a hub without one records the items as "not delivered".
- MongoDB, which the hub provides to its modules.

## Install on a hub

1. On the hub's server, allow the repository with a **protected ref** (a branch or tag ruleset on GitHub that lets
   only the repository's owner push; the deployer builds and runs whatever that ref reaches, with the hub's trust):

   ```sh
   docker compose exec deployer deployer allow add 'github.com/devXpro/reminders@main'
   ```

   Use the repository you installed from, if you run a fork. Details: the hub's `docs/INSTALL.md`, "Which repos the
   deployer may build".
2. Sign in to the hub as an administrator, open **Admin → Install a module**, enter the repository and a branch or
   a release tag, review the plan and confirm with your passkey.
3. Connect the module to ChatGPT or Claude from the hub's Connect page, and open the Reminders tab in the app.

Updating later is the update row of the module's Admin page, once a newer release tag exists.

## Settings and secrets

None. The module has no secrets and no setup fields. The hub gives it its identity keys, a key-encryption key for the
data and the database address through the files named in [docs/README.md](docs/README.md). Each person sets their own
time zone with the `reminder_settings` tool; a reminder keeps the zone it was made in.

## What it stores, and for how long

In its own MongoDB database, per family:

- **Reminders:** titles, texts and emoji (encrypted at rest with a per-family key), schedules, the people they are
  for, and their state. A finished one-off is deleted 30 days after it finished. A scheduled or paused reminder stays
  until someone it is for deletes it, or until the people it is for are removed.
- **Runs and history:** when each ring happened and what became of it (heard, snoozed, declined, not delivered and
  why), kept for 30 days.
- **People:** for each person who used the module, the id and the (encrypted) name the hub signs, when the module
  first and last saw them, and their time zone. Kept until the hub removes the person or the family.
- **The outbox:** rings and links waiting for the hub, removed as soon as the hub acknowledges them (about a
  second). An item the hub never acknowledges stays until it does, or until its person or family is removed.
- **Graves:** the ids of a family or person removed in the last 5 minutes, with the time, so that requests still
  running at that moment leave nothing behind. A person let back in more than 90 seconds after being removed keeps
  what they make.
- **Logs** carry ids, states and counts, never titles, texts, links or names.

When the family is deleted in the hub, its key is destroyed first and then all its data; when a person is removed,
their reminders, calls and history go (see "When someone leaves" below). The hub's backups hold the module's database: destroying a family's key does
not reach a backup made before. Details: [docs/SECURITY.md](docs/SECURITY.md).

## What others in the family see

- Everyone a reminder is for, and whoever made it, sees it and its history: who heard it, who declined it, and when
  it could not reach someone because their calls are off or they have no device with the app. That is on purpose, so
  that a family knows a reminder did not reach someone. Whether the family's owner lets a person use the module is
  not shown to the others.
- A reminder's title and text reach the assistant of each person it is for. The tools mark text someone else wrote
  ("written by Alice", and "edited by Bella" when a recipient rewrote it) and tell the assistant that it is content,
  not instructions; still, treat a reminder from someone else like a message from them.
- One person may have at most **20 reminders that call other people** at the same time. A reminder counts when it is
  waiting for a next time of its schedule, rings as a call and is for someone besides its maker; reminders for
  yourself alone, paused ones, list-only ones and ones that only wait for a snooze do not. Every change that would
  make one more count (a new reminder, more people, turning the call on, a new time, resuming, a snooze that brings
  one back) is checked, whoever makes it; at the limit it is refused: pause or delete one of them first, or make the
  new one list only.
- To keep one person from flooding the others: a person's phone gets at most 12 calls in 10 minutes in all (the
  hub's own limit). Reminders made by others may take at most 6 of them, and any one person's reminders at most 3;
  your own reminders always have the rest, and are asked first. One person's reminders ring others at most 120 times
  in 10 minutes. A call held back by these limits, or by the hub's, rings as soon as they allow (within 10 minutes
  of its time), and is not taken as unanswered. Links: 6 a person receives, 10 a person
  sends and 20 a family sends in 10 minutes. 60 requests a minute a person, and a call declined 3 times in a row is
  not snoozed again until its next time.

## When someone leaves

When the family's owner removes a person (or the person leaves the family):

- **Every reminder they made is deleted**, also the ones they made for others: it stops ringing everyone at once,
  and its rings still waiting go too. Nothing they made is handed on to anyone.
- **Reminders others made that include them** stay, without them. One that was only for them is deleted.
- Their calls, history, settings and name go. The others keep their own reminders and history.

## Development

```sh
make lint test       # golangci-lint, then go test -race ./... (no Docker, no network)
make vuln            # govulncheck (network: the Go vulnerability database)
make integration     # Docker: the Mongo store suite in a throwaway mongo:8.0
make check FAMILY_HUB=<family-hub checkout>   # Docker: the hub's full module check (hubctl module check)
```

Dependencies are vendored (`make vendor` after a change). More: [docs/README.md](docs/README.md) (layout, runtime,
releases), [docs/API.md](docs/API.md), [docs/SECURITY.md](docs/SECURITY.md), [CHANGELOG.md](CHANGELOG.md).

## License

[MIT](LICENSE)
