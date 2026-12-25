# Changelog

## Unreleased

## 2.5.0 - 2026-12-25

The bytes each family keeps, for the hub's resources page. Needs Family Hub v1.20.0.

- `usage: true`: the module serves `GET /hub/v1/usage` (scope `usage`), the size of each family's records (their BSON
  size, summed by family in the database) and of what belongs to no family. Sizes only, never content; the answer is
  kept 5 minutes.

## 2.4.0 - 2026-12-16

The tab's content for the hub's visual polish. Needs Family Hub v1.15.0.

- A row's `detail` is one day-first phrase ("Tomorrow, 19:00", "Fri, 18 Dec, 19:00", "1 Mar 2027, 19:00"), with no
  `subtitle`; a repeat keeps its time and its words. Recent rows say when the call was ("Yesterday, 15:10") and, only
  when it matters, what became of it ("You declined", "Dana: heard", "no devices"); the device is no longer in the list.
- A row shows its people only when the reminder is not for the viewer alone, and the viewer's circle carries the
  first letter of their own name, not of the word "You".
- The row's page has "Last call" (with the device) and, for someone else's reminder, "Author".
- Every action carries an icon (done `checkmark`, snooze `alarm`, pause `pause`, resume `play`, edit `pencil`, delete
  `trash`, add `plus`), drawn in menus, swipes and the page's buttons. This needs a hub that knows those icon names.
- The text field of the reminder forms says what it is for ("It's read aloud when you answer the call."), in the 14
  languages of the manifest.

## 2.3.0 - 2026-12-13

The first public release. Fixes from a security review: one person or one family can no longer break, flood or slow
down another's reminders. The MCP tools keep their names and inputs: nobody reconnects.

**Texts and the tab**

- Titles, texts and names are cleaned as the hub cleans a tab's text, then checked: a title with nothing visible in
  it is refused, and an emoji must be one the hub takes, on every path (the tools and the forms). A name with nothing
  visible shows as a short id. Reminders of earlier versions are cleaned when they are drawn. Before, an invisible
  title, an emoji with a direction control, or an invisible name could make another person's tab, or the family's
  New reminder form, fail to open.
- A reminder's text is at most 4000 characters (was 4 KiB), what the app's text field holds; an older, longer text
  opens in the Edit form cut to it.
- A tab with very many long reminders leaves out rows from the bottom up, with "N more" under the section, instead
  of growing past the hub's 256 KiB and failing as a whole.
- The Edit form offers the reminder's own people first, so a reminder for someone beyond the form's 20 options keeps
  them when it is saved.

**Fair between families, bounded per person**

- The rings and links waiting for the hub go out calls first, in turns by family; the worker starts due reminders
  and rings in turns by family. One family's backlog no longer delays another family's calls past their time.
- Rings are limited per person and per author, never per family: a person's phone gets at most 12 calls in
  10 minutes in all, the hub's own limit; reminders made by others take at most 6 of them, one person's at most 3,
  and your own reminders have the rest and go first. One person's reminders ring others at most 120 times in
  10 minutes. A call held back, by these limits or by the hub's (`rate_limited`), rings as soon as the limit allows
  (within 10 minutes of its time) and is never taken as unanswered or declined.
- Links: at most 6 a person receives, 10 a person sends and 20 a family sends in 10 minutes, below what the push
  relay takes for one phone. `link_send` says which limit held a link back.
- A person makes at most 60 requests a minute (the tools, the tab, its forms; 429 past it), and a family runs at most
  4 at once. Making a reminder counts the people's reminders instead of reading them all, and the 500-reminder bound
  now holds under parallel requests.
- A call declined 3 times in a row is not snoozed again until the reminder's next run: the history and the tab say
  "declined".

**When someone leaves, and how much one person can ring others**

- When a person is removed from the family, every reminder they made is deleted, also those for others, with their
  waiting rings: it is no longer handed on to its first remaining recipient, and it rings nobody after. Reminders
  others made that include them stay, without them; one only for them is deleted.
- One person may have at most 20 reminders that call other people at once. A reminder counts while it waits for a
  next time of its schedule; reminders for oneself alone, paused, list-only ones and ones that only wait for a snooze
  do not. Every change that would make one more count (a new reminder, more people, a call, a new time, a resume) is
  checked, whoever makes it, and refused past the limit with a sentence that says what to do (pause or delete one
  first), in the tools, the forms and the tab.

**Assistants and privacy**

- Tool answers mark a reminder someone else made with its maker ("written by Alice"), and a recipient who rewrote
  its title or text ("edited by Bella"), and say that such quoted text is content, not instructions.
- An emoji the hub would refuse no longer fails `reminder_add` or `reminder_update`: the reminder is made without
  it. (The apps' forms still refuse one.)
- `reminder_history` no longer tells others that the family's owner left a person out of the module: such a
  refusal is "not delivered: no details".
- `link_send` refuses a link whose host is not ASCII (give an internationalized name as punycode) and the characters
  the hub refuses in a link. A link's subtitle is the sender's name alone, in no particular language (it carried a
  word of one language for everyone).
- In `for`, a person's id always names that person; a name never stands in for an id.

**Reliability**

- A pause that lands while a reminder starts ringing no longer rings.
- A family or person deleted while requests are running leaves nothing behind: no new key, no stray record or run.
  A person let back in more than 90 seconds after being removed keeps what they make.
- A family whose data key does not open (the module runs with another key) no longer stalls the outbox and the
  worker for the others, and loses nothing: its waiting calls are held back with an error in the log.
- Making a reminder list-only stops its call that rings now. Expired calls and alerts leave the outbox.
- The binary reports the manifest's version; the HTTP server has read and idle timeouts; the image sets
  `GOMEMLIMIT`; Go 1.26.12. `make vuln` runs govulncheck, and a CI workflow runs `make lint test` and `make vuln`.
- The README says what is kept and for how long, and what others in the family see.

## 2.2.0 - 2026-12-12

**People on the rows, a page for each reminder, richer forms** (needs family-hub v1.13.0: the manifest uses the field
types `textarea`, `emoji`, `choice` and `people`, which an older hub refuses; the app needs the matching Family Hub
AI release).

- Rows: the people a reminder is for (you as "You" in your language), and a page behind a tap. The list's meta line
  is the time (`detail`) and, when it is not today, the day (`subtitle`); a repeat shows its words without the time. No
  more "call" badge and no time said twice: badges only for exceptions (snoozed, quiet, not reached). The snoozed
  badge no longer says until when (the page does).
- New `GET /hub/v1/tab/page` (scope `tab`): emoji, title, when, call or list-only badge, who it is for, the text, the
  facts (next, repeat, status, snoozed until) and the row's buttons; 404 `gone` when the person does not see it. Edit
  is the page's own button.
- Forms `new_reminder` and `edit_reminder`: emoji, title (`title`, was `text`), body (a text the call says), time,
  people (the family, you by default) and how to remind (call or list only). Edit changes all of them. A repeat now
  has Edit too: `edit_repeating_reminder` is the same form without the time, the schedule stays with the assistant.
  A paused one-off whose time has passed can be edited without a new time.
- Compatibility for one release: a submission with the old `text` key and no `title` is read with `text` as the title.
- The MCP tools are the same, byte for byte: nobody reconnects.
- The hub dependency is family-hub v1.13.0.

## 2.1.1 - 2026-12-12

- `reminder_add` asks the assistant to always give an emoji that fits the reminder, and a short title with the details
  in `text`; `reminder_update` describes its `emoji`. Only the tools' descriptions changed: no tool was added or
  removed, so nobody reconnects.

## 2.1.0 - 2026-12-12

**A form for a new reminder in the hub's apps** (family-hub contract "Forms": needs a hub that ships forms, the manifest
does not parse on an older one).

- The Reminders tab has an Add button; it opens the form `new_reminder` (a text and a date-time) and makes a
  one-off for you, in your zone, with a call, by the rules of `reminder_add`. A one-off's row has Edit, which opens the
  form `edit_reminder` ("Change reminder") with its text and time and changes only what changed (a repeat is changed by your assistant).
- `GET` and `POST /hub/v1/forms/{form}` (scope `form`); a refusal names the field (`text`, `when`) with a sentence in
  your language (English, Russian, Ukrainian, Polish). An app that predates forms and posts Add or Edit as a plain tab
  action is told to update.
- The MCP tools are the same: nobody reconnects.
- The hub dependency is family-hub at the forms contract.

## 2.0.0

**The module no longer rings devices itself; the Family Hub AI app does.** Install Family Hub AI on the iPhone (and the watch),
connect it to the hub and allow notifications and calls; then the reminders ring there.

- Rings and links go through the hub (family-hub contract "Notifications"): the module writes them to its outbox,
  the hub delivers them to the person's phone and watch and reports what became of each. Answered is heard, declined
  snoozes for 10 minutes, a missed ring rings again every 2 minutes up to 5 times; a ring the hub could not deliver
  (no devices, calls off, failed, too late, refused) ends the call, and the history says why.
- A Reminders tab in the hub's web app and iPhone app (contract "Tabs"): today, soon, later, repeating, paused and
  recent reminders of the person who looks, in their language and time zone, with done, pause/resume, snooze
  10 minutes and delete.
- `link_send` queues the link for the family's phones (the Family Hub app); a link is at most 1024 bytes now.
- Removed: the APNs pushes and the module secrets `APNS_KEY_P8`, `APNS_KEY_ID`, `APNS_TEAM_ID` (and
  `APNS_BUNDLES`); the app API (`/api/v1/*`) with the device registrations; the public call API
  (`/api/public/v1/calls/*`) with its capabilities; the sealed VoIP payload. The stored devices are dropped at the
  first start.
- The MCP tools are the same, with the same names, titles and access: nobody reconnects.
- The hub dependency is the public github.com/devXpro/family-hub.

## 1.2.1

- The module's own icon (`icon.png`) for the hub's tiles.

## 1.2.0

- `link_send`: a link sent to the iPhones of the family as a notification whose tap opens it.

## 1.1.0

- `reminder_people`: the people a reminder can be for.
