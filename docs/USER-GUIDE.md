# tally user guide

This guide covers every screen of the web UI, how tally decides what to suggest, how it handles time zones, the command line, and what to do when something is wrong. For installation and a short tour, see the [README](../README.md). For the data directory, backups, updates and the security model, see [OPERATIONS.md](OPERATIONS.md).

Contents: [Opening the UI](#opening-the-ui) · [Day](#day) · [Week](#week) · [Projects](#projects) · [Rules](#rules) · [Sources](#sources) · [Integrations](#integrations) · [Claude (MCP)](#claude-mcp) · [Codex](#codex) · [Live](#live) · [System](#system) · [Preferences](#preferences) · [How inference works](#how-inference-works) · [Time zones and DST](#time-zones-and-dst) · [Command reference](#command-reference) · [Troubleshooting](#troubleshooting)

## Opening the UI

Run `tally open`. It starts the daemon if it is not running, asks it for a one-time sign-in link (valid for 60 seconds, usable once) and opens your browser on it. The daemon answers with a session cookie that lasts 7 days and slides forward each time you use the UI, so you rarely need `tally open` again: bookmark `http://127.0.0.1:47615/` and it keeps working across restarts and updates. (If port 47615 was busy the daemon picked another port; see [port in use](#the-port-is-in-use).)

- `tally open --print` prints the link instead of opening a browser.
- `tally open --sign-out-all` signs every browser out by rotating the session key.
- A browser without a session sees a small page that says to run `tally open`.

The UI lives at `http://127.0.0.1:<port>/` and only answers to the host names `127.0.0.1` and `localhost` (`localhost` is redirected to `127.0.0.1`). Screens are addressed with hash routes, such as `#/day/2026-11-03`. The top bar has Day, Week and Live, then a **Settings** gear (on a narrow window, the gear alone) and a light/dark theme switch. Day and Week show a "ready for review" mark when the review time has passed and the day is not approved.

Settings holds everything else, as sections listed down its left side (above the page on a narrow window): [Preferences](#preferences), [Projects](#projects), [Rules](#rules), [Sources](#sources), [Integrations](#integrations) and [System](#system). The gear opens Preferences. The sections' older addresses (`#/projects`, `#/rules`, `#/sources`, `#/integrations`, `#/system`) still work and open the section.

## Day

Route `#/day/<date>`. The home page is today.

### Header

| Control | What it does |
|---|---|
| Previous day, Today, Next day | Move between days |
| Open / Approved badge | The day's status |
| Ready for review badge | Shown once the `review_time` setting (5:30 pm by default) has passed on an open day |
| Undo, Redo | Undo or redo the last action (also Ctrl/Cmd+Z and Ctrl/Cmd+Shift+Z) |
| Keyboard shortcuts | Opens the shortcut list (also `?`) |
| Zoom: 8 am–5 pm / 24 h | **8 am–5 pm** (the default) draws the day at a scale where 8 am to 5 pm fills the timeline's width, with a little room at each end; the rest of the day is a horizontal scroll away (scroll sideways, Shift+wheel, or the scrollbar). **24 h** fits the whole day into the width with no scrolling. A day opens at 8 am–5 pm, scrolled to 8 am; on today outside those hours it opens with the current time in view, and on a day whose blocks all lie outside 8 am–5 pm it opens at the first of them |
| Snap grid | 5, 6, 10, 15, 30 or 60 minutes. This is a view choice for the open day; the default comes from the `grid_minutes` setting. Changing it never moves existing entries |
| Review | Review mode (below), with the number of unresolved items. While it is on, the space between the snap grid and the toggle says what is left |
| Accept all suggestions | Turns every suggestion on the day into an entry, as one undoable step. Disabled when there is nothing left to accept or the day is approved. The Suggested lane has the same button |
| Approve day / Reopen day | Lock or unlock the day. On an approved day **Reopen day** takes the place of **Approve day** |
| Export | Exports this day (needs the day to be approved); a notice shows the file's path |

The header keeps one height whatever the day's state, so the timeline never moves when you save, approve, reopen, export or turn review mode on or off.

### Weekly pace

Open the bar above the timeline to see tracked hours and planned hours by day. Set **Weekly goal (hours)** under **Settings → Preferences → Work week**. The default is 40 hours. Each day with work hours gets an equal share, even if the work windows differ in length.

The balance shows how far ahead or behind you were at the start of the day. Only timesheet entries count, including entries on open days and days off. The daily goal stays fixed as you log time. Correcting an earlier day updates the goal.

For example, after 18 h 15 min on Monday and Tuesday, you have 21 h 45 min left. **Spread evenly** gives you 7 h 15 min each on Wednesday, Thursday and Friday. You can put the difference on the first or last remaining workday instead. Starting Wednesday at 8:45 am gives a 4:00 pm finish with even pacing, before breaks.

The purple **8 h** label above the timeline marks eight hours with a dotted line. The green **Adjusted** label below the timesheet marks your daily target for the weekly pace with a dashed line. When the times coincide, the two labels share one line. Click an arrow at the edge of the timeline to bring an offscreen marker into view. The estimate uses your first entry or suggestion, falling back to the start of your work hours. You can override **Start** in the bar. Time marked as a break, personal or non-billable extends the estimate. Select **Account for unmarked gaps** to also exclude time without entries or suggestions, including gaps left unknown. The line turns solid with a check once elapsed entries cover your goal. This tab remembers your pacing choice for the week and your start and gap choices for each date. Planning never creates entries.

### Lanes

From top to bottom, the evidence tally gathered (calendar, repos and folders), then, under a **Your day** label, the two lanes you act on (Suggested and Timesheet). Those two have a tinted background and a bold heading, so the evidence above them reads as input. With larger text a lane grows to fit its heading.

The lanes cover the whole day, midnight to midnight (23 or 25 hours on a daylight-saving change). At the default zoom the day is wider than the screen: the time axis, the lanes and the current-time line scroll sideways together, while the lane names on the left stay put. A block you reach with the keyboard scrolls into view. When blocks lie out of sight, a small count at that end of the time axis says how many (**‹ 2** earlier, **3 ›** later); click it to scroll to the nearest.

1. **Calendar**: meetings from your calendar sources.
2. **One lane per repo or folder with Claude or Codex activity (worktrees folded in)**, headed by the folder's name (never the full path) and one small glyph per agent that worked in it: a terminal for Claude, a code square for [Codex](#codex) (hover it for the agent's name). The lane shows the Claude activity in that repo or folder as full-height bars, one per stretch of work. Turns that overlap or touch (parallel sessions, subagents, worktrees) merge, and turns separated by a short pause join the same bar: a pause up to the `idle_threshold` setting (10 min by default) between any of the folder's sessions, whether or not tally counted it, as long as no other project's attention falls in it; or a pause of any length that tally's attention covers for the bar's project. tally itself only bridges pauses within one session (and counts them); joining a bar is display only, and the snap grid does not change it. An entry made from the bar covers its pauses. A bar covers the whole stretch, pauses included, and its hover says how long Claude activity ran in it, for example "8:03–9:23 am · 14 turns · 52 min active": the time of its turns plus the attention inside it, not the pauses, and not weighted the way `split_even` weights shared time. Where the project, task or billable setting the time counts toward changes, the bar ends; if the next piece starts right away the two sit flush, so the run still reads as one bar. Commits are not drawn: a bar's hover counts the commits made during it ("3 commits") and its popover lists up to three. Where this folder's sessions overlap each other, each piece follows tally's own attribution of that time (see [How inference works](#how-inference-works): with `parallel_attribution` set to `last_prompt`, overlapping time goes to the session you prompted most recently). With `split_even`, time two projects shared is its own piece with no project of its own. Time a session in another folder won keeps this folder's mapping (the most recently started turn's). Attention that no bar covers (for example another project's, in a pause between two bars) shows as a lighter band in the client's colour. When the recorded checkout root is exactly `<repo>/.claude/worktrees/<name>` and tally knows the parent repo, the turn shares its parent’s day lane. The activity popover lists each folded checkout’s recorded path, even when two checkouts use the same branch. A commit both checkouts logged counts once in the lane. Two different folders with the same name get separate lanes, told apart by their parent folder, for example `api (acme)` and `api (globex)`. A repo with commits but no Claude activity that day has no lane. Its commits are not suggestion evidence either (a suggestion only cites commits of repos whose Claude activity it covers), but an entry's evidence lists every commit made during it, from any repo. Hover the header to see the folders behind it. Screen readers announce the lane as "Claude activity in `<name>`", and each bar as "activity" with its folder, branches, time, number of turns, active minutes, commits and project ("Activity in acme-api on main, …"). Everything here about Claude activity holds for Codex activity too: Claude and Codex work in one folder share its lane, and the lane's glyphs and name say which agents worked in it (screen readers hear "Codex activity in `<name>`" or "Claude and Codex activity in `<name>`"); a bar itself does not name its agent.
3. **Suggested**: each block shows the suggested client’s name from the colour legend. Unassigned suggestions show **No client**. The border style shows confidence. To accept one, select it and press `A`, or choose **Accept** in its popover or **Accept suggestion** from its context menu. Accepting joins touching timesheet entries with the same project, task, and billable status into one block. It retains their descriptions in time order. Undo restores the original pieces and the suggestion. Both places also offer dismissal (or select it and press `Delete`). A dismissed suggestion stays gone: tally does not suggest the same project in that time again, even when later activity changes the suggestion's length. New time around it, such as a session that keeps going, is still suggested. So is a different project in the same time, for example after a new rule maps the activity elsewhere. Undo brings a dismissed suggestion back. **Accept all** under the lane name accepts every suggestion on the day, exactly like the toolbar's Accept all suggestions (one undo step); it is disabled when there is nothing left to accept or the day is approved. In review mode it accepts only the suggestions the lane shows, and says how many (**Accept 2**); the toolbar's button still accepts all.
4. **Timesheet**: your entries, as solid editable blocks. An entry that still needs a project is grey with a dashed border and a question mark. Hatched regions inside work hours are **gaps**; a gap you marked shows its kind's icon (a cup for a break, a person for personal, a wallet for non-billable, a dashed circle for left unknown).

When both Claude and Codex worked in a repo or folder, use the chevron beside its lane name to show two small rows labelled **Claude** and **Codex**. Each row shows when that agent's turns ran, with overlapping turns merged. In Review, the rows show only the time covered by visible activity bars. If the lane has no visible bars, the chevron and rows are hidden. The rows are for viewing and arrow-key navigation still moves between the main lanes. The lane starts collapsed each time you open the day.

Each client has one colour across meetings, coding activity, suggestions and timesheet entries. The day summary lists the colours used that day. Projects with no parent client use their own name and colour. Shared activity shows a band for each client, and grey marks unassigned work. Suggestions and timesheet entries display the name. Hover a block to see what it is: a meeting's title and time, a bar's project, branches, time, number of turns, active minutes and commits, or a suggestion's or entry's description and project; click it to open its details. Screen readers read each block's full name. While you move or resize an entry (with the pointer, or grabbed with the keyboard), its times show in a small label above it (for several entries moving together, how many and the time they span). A meeting that does not count (declined, or shown as free) is faded with a dashed border and a line drawn through it; a bar capped at the unattended limit shows a timer icon.

A conflict is drawn with a red outline, a hatch pattern and a warning icon, never by colour alone. A bar of Claude activity (or piece of one) is flagged when a conflict of one of its turns falls inside it. The line for the current time moves live on today's view, and the day refreshes when new activity arrives.

### Pointer gestures

| Gesture | Result |
|---|---|
| Click a block | Open its details. Click the same block again to close them |
| Drag a timesheet block | Move it, snapped to the grid. Hold **Alt** for 1-minute precision |
| Drag a block's edge | Resize it (snapped) |
| Drag on empty timesheet space | Create an entry and pick its project |
| Drag a meeting, a bar of Claude activity or a suggestion onto the timesheet lane | Create an entry from it, with its mapped project. A bar gives an entry over its whole range, pauses included; where a run is split by project, you get the piece you dragged; a piece that projects shared asks for a project |
| Shift-click | Add or remove a block from the selection |
| Shift-drag on empty space | Marquee selection |
| Right-click | Open the block’s actions. When several selected blocks include entries or suggestions, the menu shows counts and bulk actions |
| Click a gap | Open the gap popover (below) |

Clicking outside the popover closes it. The same press can start a drag. Scrolling the timeline also closes the popover. With several entries selected, the arrow keys shift all of them by one grid step.

While you drag, holding the pointer at the left or right edge of the visible lanes for a moment scrolls the day, so a move, resize, create or marquee can reach past what is on screen. A drag that only reaches 8 am or 5 pm, or that starts at the edge, does not scroll. Moving an entry with the keyboard keeps it in view.

### Keyboard

Every action works from the keyboard. Each lane is one tab stop. The Suggested lane's **Accept all** is not a tab stop: use the toolbar's **Accept all suggestions**, or select suggestions (Shift+Space) and press **A**.

| Keys | Action |
|---|---|
| Tab | Next lane |
| Left, Right | Previous or next block in the lane |
| Up, Down | Lane above or below |
| Home, End | First or last block |
| Enter, Space | Open block details. When several selected blocks include entries or suggestions, open the selection’s counts and actions |
| Shift+Space | Add the block to the selection or remove it |
| Esc | Close details and return focus to the block. Press again to clear the selection. While grabbed, cancel the grab |
| Shift+Enter | Grab an entry. While grabbed, Left/Right move it one grid step, Shift+Left/Right resize the end, Alt+Left/Right resize the start, and Enter saves |
| S | Split at the midpoint (or at the pointer) |
| M | Merge with the next entry |
| D | Duplicate |
| Delete | Delete an entry, or dismiss a suggestion |
| G | Snap the selected entries to the grid |
| N | New entry (on the timesheet lane) |
| A | Accept the selected suggestion |
| Shift+F10 | Context menu |
| Ctrl/Cmd+Z, Ctrl/Cmd+Shift+Z | Undo, redo |
| ? | Shortcut list |

The entry popover’s Start and End fields are the non-drag alternative for changing times. Results are announced in a polite live region for screen readers, and each block has a full label such as "acme-api, 9:00–10:15 am, overlaps Standup".

The web UI shows clock times on a 12-hour clock with am/pm: `9:05 am`, `12:00 pm`, and a range as `9:00–10:15 am` (the first am/pm is left out when both ends share it, less than 12 hours apart on the same day) or `11:30 am–1:00 pm`. In the hour that repeats when the clocks go back, a time also carries its zone, as in `1:30 am CST`. Typed times (Start and End in the entry popover, and the time settings) show the same 12-hour form and accept it loosely, in any case, with or without a space or minutes (`9am`, `9:30 pm`, `9:30p`, `12 am`); 24-hour `13:30` and `09:30` also work. A time without am/pm whose hour is 1 to 12 with no leading zero, such as `2:30` or a two-digit `10:00` to `12:59`, could be either, so: the entry popover takes the reading that makes a valid range with the other field, and if both do, the one nearer the time already in the field (`2:30` over `1:00 pm` is 2:30 pm, `11:45` over `1:00 pm` is 11:45 am); the settings ask you to add am or pm. In an end field, `12 am` (or `24:00`) is the end of the day. When the clocks go back, a time in the repeated hour gets a CDT/CST-style choice beside the field.

### Block details

Click a block or press **Enter** or **Space** to open its popover. When you add an entry on the timeline, it opens with the project picker focused. On approved days, you can view details and **Reopen day** enables editing again.

- **Entries** offer project and task, description, billable status, start and end times, evidence, and **Remember this**. The popover also offers split, merge, duplicate and delete.
- **Suggestions** show their mapping and confidence, the evidence that contributed to the suggestion, **Accept**, **Dismiss**, and **Remember this**.
- **Activity and meetings** show the source and time range. Activity also shows active minutes, branches, mapping and up to three of its most recent commits. When both agents have turns in the bar, a line such as **Claude 0:14 · Codex 0:48 · 0:14 overlap** shows each agent's recorded turn time within the bar's active intervals, rounded to the nearest minute and displayed as hours and minutes. Overlapping turns from the same agent count once. Time when both agents ran appears in both figures and is labelled **overlap**. Overlap under a minute appears as **<1 min overlap**. The active total counts shared time once and also includes any attention tally counted between turns. Use the project picker with **Create entry** or **Remember this**.
- **Gap marks** show their kind and range and offer **Remove mark**.
- **Several selected blocks** that include entries or suggestions show counts and totals, with actions to snap or delete entries, or accept or dismiss suggestions.

An entry created from a suggestion keeps its origin and evidence snapshot.

### Day summary

The Day summary below the timeline always shows the day’s entry and suggested time by project, with a total row and the conflicts drawer. On narrow screens the drawer sits below the table.

### Gaps and the gap popover

A gap is time inside your work hours with no entry, no suggestion and no gap mark. Click it (or press Enter on it) for a popover:

- recent projects (the latest entries on the days you have viewed, one per project and task),
- **Another project**, a picker of the catalog,
- **Break**, **Personal**, **Non-billable** (marks, not entries),
- **Leave unknown** (acknowledge the gap and keep it unbilled).

Each choice fills exactly the gap and is one undoable step. Break, Personal and Non-billable create a gap mark; the others create an entry.

### Conflicts drawer

The drawer shows **No conflicts** on a clean day and a warning icon beside the count when conflicts exist. It shows one card per conflict (as many cards side by side as the panel has room for). Each card is titled **Conflict**. Under **Give to…** it lists the projects that can take the time, one button per line in the project's client colour from the timeline, followed by **Split evenly** and **Ignore**. A card with no project to give the time to shows the conflict's kind, time and detail instead. When two candidates map to the same project, the button adds the candidate's label, such as "Acme API (acme-api · main)". Screen readers hear the kind and time of each conflict, and button names say what they do, such as "Give 9:30–10:00 am to Internal meetings · Stand-ups". The kinds are:

| Kind | Meaning |
|---|---|
| Claude during a meeting | You prompted Claude while a meeting was on, with meeting precedence set to **Agent over meeting** or `conflict`. For Codex it reads **Codex during a meeting**, or **Claude and Codex during a meeting**. The default, **Meeting over agent**, gives the meeting the time and raises no card |
| Overlapping entries | Two of your entries overlap |
| Fragmented time | Three or more projects competed inside one grid cell |
| Needs a project | Activity that no rule maps to a project |
| Meeting without a project | A meeting no rule maps to a project |

With **Client work takes precedence over internal work** on, tally settles a meeting overlap when billable work for a single client project and task overlaps mapped internal work. Internal work includes non-billable time and projects without a client. For example, two minutes of Initech coding during a 30-minute Northwind Internal meeting yield a two-minute Initech suggestion and 28 minutes of meeting suggestions. Internal coding during a 30-minute Initech meeting leaves all 30 minutes with Initech. Entries and gap marks are removed first. Concurrent turns for the same client project and task count overlapping minutes once. Overlapping meetings must share a key. For an internal meeting, any internal coding must match its project, task and billable status. For a client meeting, all remaining coding must share one internal key. If these conditions fail, your meeting precedence setting applies to the whole contest. Its conflict card and any previous Ignore still apply.

Use **Give to** on overlaps and conflicts that list candidates. **Split evenly** needs at least two parties. For conflicts with no parties, use **Ignore** or edit the affected blocks. A resolution takes one undo step. On an approved day, **Ignore** is available. Reopen the day to give or split time. Each **Give to** button selects its own candidate, even when several candidates map to the same project and rule. If the conflict, the selected candidate, or the set of candidates to split changed, you’ll see “This conflict changed; here is the latest” and the day refreshes.

Live updates and window focus refresh the drawer in the background. Your own edits temporarily pause its actions while they save. If a refresh fails, the drawer keeps showing the last loaded day and displays a short status note.

### Review mode

The **Review** toggle (header) shows only unresolved blocks. "Unresolved" means gaps, conflicts (including needs-a-project), your entries that have no project, and low-confidence suggestions. While it is on, the header's second row says what is left ("3 gaps and 1 conflict left", "Nothing left to resolve: ready to approve", or "This day is approved"); the line has room of its own at any window width (in a window narrower than about 1000 px the row may wrap, review mode or not), and when it is cut short, hover for all of it. The toggle's count also shows how many items remain. Approve with the header's **Approve day**, whether or not items remain; press **Review** again to leave review mode. The mode is kept in the address as `?review=1`.

### Approve, reopen, export

- **Approve day** locks the day. It approves exactly the entries you are looking at: if anything changed meanwhile, the approve is refused with a refresh, and you press it again. Future days cannot be approved (an empty past day can).
- On an approved day every edit is refused (the header shows **Approved**, and **Reopen day** in place of **Approve day**; the timeline is read-only) until **Reopen day**. If you try to edit, the UI offers to reopen and retries the edit.
- **Export** writes the day to `<data>/exports/` and shows the file path in a notice at the bottom right for 15 seconds. Exporting the same approved day again reuses the existing file ("Already exported"). The week view's **Export** works differently: it keeps the path on the page, in its Export box ("Written to …").

### Remember this

Open a block’s details and choose a project to use **Remember this**. The dialog shows the rule’s target and priority and lets you edit the match kind and value. Your draft stays open if new activity refreshes the timeline. If tally refuses the rule, for example because an identical rule exists, the dialog shows the reason. It uses the longest Claude or Codex turn under the block (in a bar of activity, the longest of its turns that count toward the project the bar shows): a turn in a repo gives a repo rule, a turn outside git gives a directory rule. A turn in a Claude Code worktree outside git gives a directory rule for the folder the worktree belongs to. A turn in a git worktree gives a repo rule for the main repo when tally knows that repo (it is listed in Settings → Sources), so the rule outlives the worktree; otherwise the rule targets the worktree's own repo and stops matching once the worktree is deleted. A directory rule is **broad** when it is a file system root, your home directory or a folder above it, or a folder that holds a known repo; the dialog says what else it would match, and creates it **disabled** so you can test it on a day in Settings → Rules before you enable it (the same rule as [broad directory rules](#broad-directory-rules) in chat). Without Claude or Codex activity it uses the longest meeting's title. The default priority is 100 for activity and 110 for meetings.

## Week

Route `#/week/<ISO week>`, for example `#/week/2026-W45`. A table of hours per project and day, a status chip (open or approved), the unresolved count and the ready-for-review mark for each day, with a link into each day. Previous, next and "this week" buttons move between weeks. **Export** exports the week's approved days as CSV or JSON; days that are not approved are skipped and listed, and exporting again reuses the existing file.

## Projects

Settings → Projects, route `#/settings/projects`. The catalog is a tree of clients, projects and tasks, each with a code and a name, and a "billable by default" flag. Internal non-billable work (admin, learning) is an ordinary project with billable off.

- Codes are unique among active items (case-insensitive): per client for projects, per project for tasks. A duplicate is refused with the server's message.
- Items are archived, not deleted, so old entries keep their project, and an archived client or project is not offered for new work. Archiving affects only that item: a client's projects and a project's tasks keep their own state, and rules keep pointing at an archived project (they still map time to it), but you cannot point a new or changed rule at it.
- Archive is reversible. Turn on **Show archived** to list archived items, marked **Archived**, then press **Unarchive** on one to make it active again. Unarchive restores only that item, so a task you archived on its own stays archived when you unarchive its project. If another active item took the same code while it was archived, unarchive is refused with the server's message. Archived items cannot be edited, so rename (or archive) the active one first, then unarchive. A project cannot be moved under an archived client, so the project dialog does not offer archived clients. The API is `POST /api/clients/{id}/unarchive` (and `…/projects/…`, `…/tasks/…`); unarchiving an active item does nothing.
- **External ids** are `exporter=id` lines (for example `bizinta=123`), kept for future exporters. A more specific item overrides its parent when a key appears at several levels.
- If someone else changed an item while your dialog was open, you get a conflict toast and the list reloads.

## Rules

Settings → Rules, route `#/settings/rules`. Rules map activity and meetings to a project. They are evaluated in descending priority, and the first match wins.

| Match kind | Matches |
|---|---|
| Repository | Claude or Codex activity in that git repository |
| Directory | Activity in that directory or below (for work outside git) |
| Branch (regex) | A Go regular expression against the branch name, optionally scoped to one repo |
| File path (glob) | Files touched in a turn; `**` crosses folders. Optionally scoped to one repo. Claude turns only: tally does not record which files Codex touched |
| Meeting title (regex) | A Go regular expression against the meeting title |
| Meeting organizer | The organizer's email, case-insensitive |

The page lists rules in priority order with an enable switch and raise and lower buttons. Create, edit and delete are in dialogs. Two rules at the same priority that both match are a configuration error: the list shows a warning badge, and the day shows a conflict until you separate them (raising or lowering a rule repairs ties).

**Test on a day** runs a rule against a past day and shows which turns and meetings it maps and how many seconds, which higher-priority rule shadows it, and which equal-priority rules tie with it. A rule whose project was archived can still be disabled or reprioritised.

## Sources

Settings → Sources, route `#/settings/sources`: calendars, repositories and your identity emails.

### Calendars

Add a calendar with the **Add a calendar** form: choose a kind, give it a name, fill in its location, press **Test**, then save.

| Kind | Location | Notes |
|---|---|---|
| ICS URL | A Google "secret address", an Outlook published link or any `webcal` or `https` ICS feed | Polled at the `calendar_poll` interval (10 minutes by default). The URL is a secret and is kept in the keychain |
| Local .ics file | A file path | Watched for changes |
| CalDAV | The server URL, a user name and a password | For iCloud use `https://caldav.icloud.com` and an app-specific password; Fastmail and Nextcloud also work. The password is kept in the keychain |

tally reads from 21 days back to 2 days ahead. Past meetings never disappear from approved days when they age out of that window.

**Redirect hosts.** A calendar may only connect to its own host. If the server redirects to another host, **Test** reports it, and you must tick **Approve `<host>`** for each one before you can save. Test again after approving, because a second redirect may name another host. Approved hosts are listed on the calendar and can be revoked there. tally never sends a request to a host you have not approved, and it strips `Referer`, `Authorization` and cookies on redirects.

**Allow a private (LAN) address.** CalDAV sources have a switch for servers on a private address with a normal DNS name (a self-hosted server). It is off by default and applies to the source's own host only, never to approved redirect hosts.

Each calendar shows its sync status and has **Sync now**, **Rename** and **Remove** (past meetings stay on approved days).

### Repositories

Repos appear when Claude Code or Codex is used in them. Each has an **Ignore** switch: an ignored repo is not scanned for commits. (Its Claude and Codex activity is still captured; map or leave it with rules.)

Each discovered worktree has its own row, ignore setting and commit scan, using its own Git email. Folding matches the recorded spelling of the parent path and `.claude/worktrees`, including case. Windows paths can use either slash. Checkout names beginning with `~` keep their own lane. For a turn folded into its parent’s lane, tally tries the checkout’s rules first and falls back to the parent’s repo rules. Directory rules use the actual working directory. “Remember this” drafts a repo rule for the parent.

### Identity emails

Extra email addresses (one per line, **Save emails**) that tally uses to find your commits (`git log --author`) and your RSVP in calendar invitations. Each repo's `git config user.email` is added automatically. **If tally knows no email for a repo it skips the repo** instead of matching every author; `tally doctor` says which repos were skipped.

## Integrations

Settings → Integrations, route `#/settings/integrations`. The state of the Claude Code plugin, then a card for Codex. The Claude cards show:

- health (`ok`, `degraded`, `broken`) and advice,
- the Claude CLI (found, path, version), the marketplace and the plugin (installed, enabled, scope, version),
- three version signals: **rendered** (the plugin on disk), **installed** (what `claude plugin list` reports) and **observed** (the version the hooks actually reported), with sessions still running an older plugin,
- policy blockers (managed settings such as `allowManagedHooksOnly`, `disableAllHooks`, or `tally@tally-local` disabled) and plugin errors,
- **Install**, **Repair** and **Uninstall** (uninstall asks to confirm). If the `claude` CLI cannot be found, an action shows the exact commands to run by hand,
- **Transcript retention**: Claude Code deletes transcripts after `cleanupPeriodDays` (30 by default). The page shows the current value and offers a one-click raise to 365. It backs up `~/.claude/settings.json`, edits only that key and needs explicit confirmation; it only raises the value.
- **Claude MCP access**: the switch **Claude can read and edit your timesheet (MCP)**, which sets `mcp.enabled`, with a line saying whether it is on. See [Claude (MCP)](#claude-mcp). The setting also covers Codex.

A daemon follows one Claude profile for life: the `CLAUDE_CONFIG_DIR` of whatever started it. If you use several profiles, the advice on this page names the one tally tracks.

The **Codex** card shows:

- the switch **Read Codex sessions as activity** (the `codex.enabled` setting), with a badge saying whether it is reading,
- the Codex home and whether it has sessions, the threads and session files read, the last Codex activity, and the newest Codex version seen. A version newer than the one tally was tested with gets an **Untested Codex version** badge and a warning,
- files that could not be read, with the last error,
- **MCP access**: whether tally's MCP server is registered in Codex, with **Register** and **Unregister**. When Codex has another server named `tally`, the buttons are **Replace with tally's** and **Remove it**, each behind a confirmation. If the `codex` CLI is not found, the card says so.

See [Codex](#codex).

## Claude (MCP)

The Claude plugin also gives Claude Code an MCP server, `tally mcp`, so you can work on your timesheet in a Claude conversation: "what is still open on Tuesday?", "book 2 to 3:30 pm yesterday to ACME-API", "remember that this repo is ACME". Claude calls tally's tools, and the tools call the same local API as the web UI. So the same rules apply: an approved day is locked, an edit based on an old view is refused, and every change is an ordinary event that an open Day screen shows at once.

### On with the plugin

The server is on whenever the Claude plugin is installed. The plugin declares it in `<data>/claude-marketplace/plugins/tally/.mcp.json`, and Claude Code starts it at the start of each session. `/mcp` lists it as `plugin:tally:tally`, and its tools are named `mcp__plugin_tally_tally__<tool>`. Once the plugin declares the server, `tally install` says so in one line after the plugin step.

The setting behind it is `mcp.enabled` (on by default). To turn it off, use any of these:

- `tally install --no-mcp`. It turns the setting off before the plugin is rendered, and a later reinstall without the flag keeps it off. If the daemon is slow to update the plugin, the install warns and carries on; its own plugin render then leaves the server out.
- The **Claude can read and edit your timesheet (MCP)** switch in Settings → [Integrations](#integrations).
- `tally claude mcp off`. `tally claude mcp on` turns it back on, and `tally claude mcp status` shows the state.

Off removes `.mcp.json` from the plugin. The change applies to new Claude sessions, or to a running session after `/reload-plugins`. A server that is already running refuses every tool except `status` within 30 seconds, and tells Claude that only you can turn it back on.

### What Claude can do

There are 25 tools in four tiers. As with any MCP tool, Claude Code asks for your permission before it runs one, unless you have allowed it ([below](#a-read-only-setup) is a snippet that allows the read tools and denies the rest).

**Read.** These change nothing.

| Tool | In plain words |
|---|---|
| `status` | tally's version and the server's, the time zone, today, the ISO week, the snap grid, and whether MCP is on. It works while MCP is off |
| `get_day` | One day: entries, suggestions, gaps, gap marks, conflicts, totals, the status and the count of unresolved items. With `detail: full` it also lists meetings, Claude and Codex activity per repo, branch and agent, and commits |
| `get_week` | One ISO week: each day's status, minutes, unresolved count and time per project |
| `list_projects` | Clients, projects and tasks with their codes (archived ones on request) |
| `list_rules` | Rules in priority order, ties, and the repos tally knows |
| `test_rule` | What a rule would map on a day, as if it were enabled, and which rules shadow it or tie with it |
| `suggest_rule` | Drafts a rule from the evidence under an entry or a suggestion: step 1 of [Remember this](#remember-this-in-chat). It saves nothing |

**Timesheet writes.** Each one except `export` returns a `correlation_id`, and `undo` reverses it ([below](#writes-and-undo)). `export` only writes a file, so there is nothing to undo.

| Tool | In plain words |
|---|---|
| `accept_suggestions` | Turn suggestions into entries, by id or all of the day's |
| `dismiss_suggestions` | Hide suggestions, or show dismissed ones again. Ids must be the day's current (or dismissed) suggestions; one already in the asked-for state is left alone with a note |
| `create_entry` | Add an entry. `HH:MM` times are on the given day, in its time zone; for an entry that crosses midnight, Claude gives the end as a full date and time, and the entry becomes two, one per day |
| `update_entry` | Move or resize an entry, assign, change or clear its project and task, or change its description or billable flag |
| `split_entry` | Cut an entry in two |
| `merge_entries` | Merge entries into the earliest one; the others are deleted |
| `delete_entries` | Delete entries |
| `fill_gap` | Book part of a gap to a project, or mark it as break, personal, non-billable or unknown |
| `unmark_gap` | Remove a gap mark |
| `resolve_conflict` | Give a conflict's time to one party, split it evenly, ignore it or show it again, as the [conflicts drawer](#conflicts-drawer) does. For Give, copy `candidate_id` from `get_day`, or use `entry_id` for an overlap. For a candidate split, pass the `candidate_ids` you reviewed in `get_day`. If the set changed, call `get_day` again and review the new set. Omitting the field splits among the current parties. Ignore and show again check the conflict id the same way dismiss does |
| `undo` | Undo one write by its `correlation_id`, or redo it |
| `export` | Export approved days to a CSV or JSON file in `<data>/exports/`. Claude gets the file's path and counts, not its content |

**Catalog and rule writes.** `undo` does not cover these (it covers entries and days, as in the UI). Reverse one with another edit: archive what you created, disable a rule, rename back.

| Tool | In plain words |
|---|---|
| `create_project` | Add a client, a project or a task |
| `update_project` | Rename or recode a client, project or task, change its billable default or external ids, or move a project to another client. An archived item is refused: unarchive it first |
| `archive_project` | Archive a client, project or task, or unarchive it with `restore`. Archive is reversible, as on [Projects](#projects); Claude is told to confirm with you before archiving |
| `create_rule` | Save a rule: step 2 of Remember this. It can be saved disabled and tested on a past day first; a broad directory rule can only be saved that way ([below](#broad-directory-rules)) |
| `update_rule` | Enable, disable, reprioritise, rematch or retarget a rule. Rules cannot be deleted through MCP; disable one instead, or delete it on [Rules](#rules). It will not turn an enabled rule into a broad directory rule |

**Gated.**

| Tool | In plain words |
|---|---|
| `set_day_status` | Approve a day, or reopen an approved one. It always asks you first (below) |

There is also one prompt, `review_day`, which asks Claude to walk you through a day's gaps, conflicts, suggestions that need a project and low-confidence suggestions, propose the tool calls, and wait for your go-ahead. Claude Code offers MCP prompts as slash commands.

Some things are deliberately out of reach: settings, calendars, the Claude plugin itself, updates, backups, purge, rebuild, the event log, and deleting rules. Use the UI or the command line for those.

### Approve and reopen always ask

`set_day_status` carries Claude Code's `requiresUserInteraction` flag, so Claude Code asks you on every call, in every permission mode (including `bypassPermissions`), with no "don't ask again"; allow rules do not skip it. Where no one can answer the question (`dontAsk` mode, and headless `claude -p` runs), the call is denied. Claude is also told never to approve or reopen a day unless you asked for it in the conversation.

Approving approves the entries as they are when the call runs, not as they were when you reviewed them. Claude is told to read the day again just before, and to check with you if anything changed since your review. (The UI's Approve day is stricter: it is refused if the day changed since the screen loaded.)

To be asked even if the flag ever stops working, add an `ask` rule to your Claude Code settings (`~/.claude/settings.json`). Ask rules beat allow rules and also prompt in `bypassPermissions` mode:

```json
{
  "permissions": {
    "ask": ["mcp__plugin_tally_tally__set_day_status"]
  }
}
```

### Writes and undo

Every timesheet write except `export` returns a `correlation_id` (unless it changed nothing). Ask Claude to undo it ("undo that"), and it calls `undo` with that id; `redo` puts it back. As in the UI, undo is refused when the change was already undone, when a later change touched the same fields, or when the day has been approved since (reopen it first). Undo does not cover the catalog and rule writes; see above.

tally never repeats a write that may have been applied. If the connection to the daemon breaks during a write, Claude is told the change may or may not have been applied, and to read the day before trying again. The one write tally sends a second time is the [accept retry](#accepting-suggestions-on-today), and only after the daemon refused the first one (so it was not applied). Once a write has been applied, the tool reports it, with its `correlation_id`, even if reading the day back afterwards fails; the note then tells Claude not to repeat the call.

Dismissing, restoring, ignoring and showing again check the ids against the day first. A made-up id, or one from another day, is refused with the valid ids listed, and nothing is written. Repeating one of these (dismissing an already dismissed suggestion, say) does nothing and says so.

### Remember this in chat

The chat version of [Remember this](#remember-this) takes two steps, and you confirm in between:

1. Claude calls `suggest_rule` on an entry or a suggestion. tally drafts the rule from the evidence under it: the Claude or Codex activity that overlaps it most gives a repository rule, or a directory rule for work outside git; otherwise the counted meeting that overlaps it most gives a meeting-title rule. The draft maps to the item's project unless you name another one, and it says whether an identical rule already exists.
2. Claude shows you the draft. Once you agree, it calls `create_rule` with it.

Any rule can be tried before it changes anything: Claude creates it **disabled** with a past day to test on (`create_rule` with `enabled: false` and `test_on`), shows you what it would map, then enables it (`update_rule enabled: true`).

#### Broad directory rules

A directory rule matches all Claude and Codex activity at or below its folder, repos included. A rule on your home directory would tie with every repo rule under it (leaving that time unmapped) and take over repos that have no rule. So tally treats a directory rule as **broad** when it is `/` (or a drive root), your home directory or a folder above it, or a known repo's root or a folder above one, and it insists on the test-first flow:

- `suggest_rule` drafts a broad directory rule disabled, with a day to test it on, and a `warning` that names the repos it would also match.
- `create_rule` refuses to create a broad directory rule enabled, even with `test_on`; create it disabled, look at the matches, then enable it.
- `update_rule` refuses to change an enabled rule's match into a broad directory, unless the same call disables it. Enabling a broad rule whose match did not change is allowed (that is the last step of the flow), and the result carries a `warning` saying what else it matches.

Directory values are stored absolute: `~` and `~/…` are expanded to your home directory when the rule is saved, and a relative value is refused.

### Accepting suggestions on today

On today's date, Claude's own tool calls are recorded as Claude activity while you talk to it (below), so today's suggestions can change between Claude reading the day and accepting. `accept_suggestions` handles that: if the day changed, it reads it again once, and retries if every suggestion you asked for is still there with the same description and confidence. If one is gone or changed, nothing is accepted and Claude gets the current suggestions to choose from. With "accept all", the retry accepts only the suggestions of the first read, never one that appeared since.

### Timesheet work in Claude shows up as activity

The plugin's hooks record MCP calls like any other Claude tool call, so time spent on your timesheet in Claude is tracked as Claude activity, in the repo you started Claude in (or the directory, outside git). That is real time. If you always do your timesheet from the same directory, a [directory rule](#rules) on it maps that time to an admin project (if that directory is your home directory or holds repos, it is [broad](#broad-directory-rules), so test it first). Editing a past day adds activity to today, not to the day you edited.

For these calls the hooks keep the tool's name, a `description` argument cut to 512 bytes (in the redacted hook payload, which retention purges), and the size of the result, never the result itself. It all stays on your machine.

### What is sent to your model provider

What a tool returns goes into the conversation, so Claude Code sends it to your Claude model provider, as it does with any tool result. `tally mcp` itself talks only to the local daemon.

- **Sent when Claude calls a tool (it is the timesheet):** project, client and task names, codes and external ids; entry descriptions, times and minutes; meeting titles, times, status and your RSVP; repo names and root paths, directory paths and branch names; commit subjects and short hashes; rules with their match values (including an organizer address you typed into a rule); totals and day statuses.
- **Never sent:**
  - Checked by a test, which plants marker values and checks that no tool's output contains them: the text of your prompts and commands and Claude's last messages; meeting links (they can carry passcodes) and meeting organizers; your repos' git email and remote URL; your identity emails.
  - Never read by the MCP server at all: errors, compaction summaries and other stored text (no API endpoint serves stored text); calendar URLs and passwords and attendee addresses (the server never calls the calendar API, and its meeting output has no link, organizer or attendee field); the event log; the settings snapshot (`status` gives only the time zone, today, the grid and whether MCP is on).

There is no setting that exposes more. To send nothing, turn MCP off.

### A read-only setup

There is no read-only mode in tally; Claude Code's permission rules do it. Deny rules beat allow rules, so deny each write tool by name. In `~/.claude/settings.json`:

```json
{
  "permissions": {
    "allow": [
      "mcp__plugin_tally_tally__status",
      "mcp__plugin_tally_tally__get_day",
      "mcp__plugin_tally_tally__get_week",
      "mcp__plugin_tally_tally__list_projects",
      "mcp__plugin_tally_tally__list_rules",
      "mcp__plugin_tally_tally__test_rule",
      "mcp__plugin_tally_tally__suggest_rule"
    ],
    "deny": [
      "mcp__plugin_tally_tally__accept_suggestions",
      "mcp__plugin_tally_tally__dismiss_suggestions",
      "mcp__plugin_tally_tally__create_entry",
      "mcp__plugin_tally_tally__update_entry",
      "mcp__plugin_tally_tally__split_entry",
      "mcp__plugin_tally_tally__merge_entries",
      "mcp__plugin_tally_tally__delete_entries",
      "mcp__plugin_tally_tally__fill_gap",
      "mcp__plugin_tally_tally__unmark_gap",
      "mcp__plugin_tally_tally__resolve_conflict",
      "mcp__plugin_tally_tally__undo",
      "mcp__plugin_tally_tally__export",
      "mcp__plugin_tally_tally__create_project",
      "mcp__plugin_tally_tally__update_project",
      "mcp__plugin_tally_tally__archive_project",
      "mcp__plugin_tally_tally__create_rule",
      "mcp__plugin_tally_tally__update_rule",
      "mcp__plugin_tally_tally__set_day_status"
    ]
  }
}
```

The `allow` list only saves you the questions for the read tools; leave it out to be asked for those too. Do not deny `mcp__plugin_tally_tally__*` and allow the read tools: the deny would win.

### Other MCP clients (works, unsupported)

Codex is supported and set up for you; see [Codex and MCP](#codex-and-mcp). `tally mcp` is a plain stdio MCP server, so other MCP clients (Claude Desktop, other agents) can run it. tally does not configure them for you, and only the Claude Code plugin is tested. Point the client at the installed binary:

```json
{
  "mcpServers": {
    "tally": {
      "command": "/Users/me/Library/Application Support/tally/bin/tally",
      "args": ["mcp"]
    }
  }
}
```

Use `<data>/bin/tally` (`tally.exe` on Windows, with backslashes escaped in JSON) and add `"--data-dir", "<data>"` to `args` if you use a data directory other than the default. In such a client:

- `mcp.enabled` still applies: with it off, every tool but `status` refuses.
- Turning MCP off does not remove the server from that client's config; remove it yourself.
- `requiresUserInteraction` is a Claude Code feature. Other clients see `set_day_status` marked as destructive, plus the server's instructions, but may not ask you. Check what yours does before you allow it.
- What the client sends to its model is up to that client.

## Codex

tally also reads activity from OpenAI's Codex CLI. Codex turns become suggestions the same way Claude turns do: they land in the same repo and folder lanes, map through the same [rules](#rules), and share the same attention model, so a Claude session and a Codex session running at once are split like two Claude sessions.

### What tally reads

Codex writes one session file per conversation thread under `<codex home>/sessions/YYYY/MM/DD/`, compresses older ones to `.jsonl.zst`, and moves archived ones to `<codex home>/archived_sessions/`. The Codex home is `$CODEX_HOME` as the daemon sees it, else `~/.codex` (`%USERPROFILE%\.codex` on Windows). tally reads those files and nothing else. It installs no hooks and changes nothing in Codex, apart from the optional [MCP registration](#codex-and-mcp). There is nothing to set up: once tally is running, Codex time shows up.

- **History.** The first time, tally reads every session file it finds, compressed and archived ones included, so earlier Codex work appears on past days too.
- **Live.** tally watches today's and yesterday's folders, so a new line shows up within a few seconds, and it rescans the whole tree every 2 minutes. A file it has read is never imported twice, also after Codex compresses or archives it.
- **What it takes.** When each turn you typed started and ended, the working directory (and each change of it, including the folder each command ran in), the git repo and branch, and whether the session was interactive or a `codex exec` run (unattended). Helper agents that Codex starts add activity to the turn that started them; they never count as turns of their own, so parallel helpers are not counted twice.
- **What it keeps as text.** Your prompt, each command Codex ran, and Codex's last message of each turn, handled exactly like Claude's prompt, command and last-message text: separate deletable blobs, kept for `prompt_retention_days` (90 days by default; `0` stores none), purged with the rest, never served by the API or the MCP server. On the first read, text older than the retention window is not stored at all. Nothing else in the files is decoded: not Codex's reasoning or other messages, not tool output, not file contents. tally never opens Codex's `history.jsonl`, `auth.json` or its SQLite stores.

### Turning it off

The setting is `codex.enabled` (on by default). Turn it off with the **Read Codex sessions as activity** switch in Settings → [Integrations](#integrations). While it is off, tally does not look at the Codex home at all. Codex time it already read stays on your days. Turned back on, it carries on where it stopped and reads what Codex wrote meanwhile.

### A Codex home elsewhere

If the daemon cannot see your Codex home (you set `CODEX_HOME` in your shell, but the daemon was started by launchd, systemd or the Run key, which do not read your shell profile), set `codex.home` to its absolute path. Empty means the default. There is no field for it in the UI yet; set it through the settings API with the CLI's token, for example on macOS:

```sh
curl -X PUT -H "Authorization: Bearer $(cat "$HOME/Library/Application Support/tally/auth.token")" \
  -H 'Content-Type: application/json' -d '{"codex":{"home":"/Users/me/work/.codex"}}' \
  http://127.0.0.1:47615/api/settings
```

Use your own data directory and port (`daemon.json` in the data directory has the port). The reader picks up the new home at its next rescan, within 2 minutes. The Codex card in Settings → Integrations shows the home it reads, and its **Register** and **Unregister** run `codex` with `CODEX_HOME` set to that same home.

### Codex on the timeline and in Live

- On the Day timeline, Claude and Codex activity in the same repo or folder shares a lane. Expand a mixed lane to see the agents' turns on separate rows. Open an activity bar with turns from both agents to see their recorded time and any overlap. Turn descriptions and suggestion evidence identify Codex turns by name. See [Lanes](#lanes) and [Block details](#block-details).
- **Meetings:** under **Agent over meeting** or `conflict`, an unresolved Codex prompt during a meeting raises **Codex during a meeting**, as for Claude. The meeting precedence [setting](#preferences) applies to both agents; its options read **Meeting over agent** and **Agent over meeting** (stored as `meeting_over_claude` and `claude_over_meeting`).
- **Live:** each Codex session shows a **Codex** badge, its repo, branch and folder, the running turn, its last event (a session-file line kind such as `turn_started` or `activity`) and "Recorded from: Codex session files" instead of a plugin version. `codex exec` sessions are marked unattended.

### Codex and MCP

Codex can use the same MCP server as Claude ([Claude (MCP)](#claude-mcp)), with the same tools and the same rules. When the `codex` CLI is found, `tally install` registers it:

```
codex mcp add tally -- <data>/bin/tally mcp --data-dir <data>
```

That is the one change tally makes to Codex, and it goes through the `codex` CLI: tally never edits `~/.codex/config.toml` itself. New Codex sessions load the server.

- `tally install --no-codex` skips the step and never runs `codex`.
- If tally's server is already registered, install leaves it. An entry that runs `tally mcp` for the same data directory from another tally binary (the downloaded copy, say) is pointed at the installed one without asking.
- If Codex already has a different server named `tally`, install asks before replacing it. Without a terminal to ask in, it leaves the entry and says so; `tally codex mcp on --replace` replaces it later.
- While `mcp.enabled` is off (`tally install --no-mcp`, or turned off earlier), install registers nothing. An entry that is already there stays, and refuses every tool but `status`; `tally codex mcp off` removes it.
- `tally uninstall` removes the entry when it is this install's, and leaves another server named `tally` alone.

`tally codex status` shows the `codex` CLI it found, the registration, the command tally registers and the `mcp.enabled` setting, with advice. `tally codex mcp on` registers the server and `tally codex mcp off` removes it; both take `--replace` to replace or remove a `tally` entry that is not this install's. The Codex card in Settings → [Integrations](#integrations) does the same. `tally status` has a `codex:` line with the registration (`codex_mcp` in `--json`).

Points that differ from Claude:

- **One switch for both agents.** `mcp.enabled` (the **Claude can read and edit your timesheet (MCP)** switch, `tally claude mcp on|off`, `tally install --no-mcp`) covers Codex too: while it is off, the server Codex runs refuses every tool except `status`. `tally codex mcp on|off` only adds or removes the Codex entry and never changes the setting.
- **What is sent.** What a tool returns goes into the Codex conversation, so Codex sends it to your Codex model provider. The lists in [What is sent to your model provider](#what-is-sent-to-your-model-provider) apply unchanged.
- **Approve and reopen.** The ask-every-time flag on `set_day_status` is a Claude Code feature. Codex sees the tool marked as destructive, and the server's instructions tell it never to approve or reopen a day unless you asked, but whether Codex asks you first depends on your Codex approval settings. Check what yours does before you rely on it.
- **Activity.** Timesheet work in a Codex session is Codex activity in the folder you started Codex in, as in [Timesheet work in Claude shows up as activity](#timesheet-work-in-claude-shows-up-as-activity).
- **After an update** a running Codex session keeps the server it started with, and `status` reports `version_skew`; start a new Codex session.

### Known limits

- **No session end.** Codex writes nothing when a session closes, so Live keeps a Codex session for 12 hours after its last line. Turn time is not affected: a turn ends when Codex records its end.
- **Opening Codex without typing is not tracked.** Codex creates the session file at your first prompt, so a session you opened and left has no time, as with an idle Claude session.
- **Resumed threads in older folders.** Resuming an old thread appends to its original file in its old date folder, which is not watched, so that activity shows up at the next rescan, within 2 minutes, not within seconds.
- **Turn ends are whole seconds.** Codex records turn ends in whole seconds, so a turn's end can be up to a second early.
- **No file paths.** tally does not record which files Codex touched, so File path (`path_glob`) rules never match Codex time. Use repository, directory or branch rules.
- **Automatic continuations.** A turn Codex starts by itself after your turn has ended is not counted.
- **Codex worktrees** follow the same checkout-root rule as Claude Code. A Codex turn in a named `.claude/worktrees` checkout can share its known parent’s lane. Other linked worktrees keep their recorded attribution.
- **Tested with Codex 0.169.0.** The session files are internal to Codex and have no published format. Newer versions are read best-effort: `tally doctor` warns, and the Codex card shows **Untested Codex version**, when tally sees one. If Codex time looks wrong or missing after a Codex update, update tally.

## Live

Route `#/live`. What is being tracked right now: each open Claude or Codex session with an agent badge, its repo, branch, a ticking turn timer, the last hook event, and the plugin version (flagged when older than the daemon). A Codex session shows its last session-file event and "Codex session files" instead of a plugin version, and stays listed for 12 hours after its last activity ([Codex](#codex)). It updates as events arrive.

## System

Settings → System, route `#/settings/system`.

- **Version and updates:** the running version, the update source and channel (`off` by default in v0.1.0; see [self-update](OPERATIONS.md#self-update)), whether a newer release exists, its release notes, and **Check for updates**, **Apply** and **Roll back** (each asks to confirm, and each restarts the daemon). **Roll back** is available for 7 days after an update.
- **Data:** the data directory, database size, schema version, event count, spool backlog and quarantine count, plus **Rebuild projections** and **Purge old prompts and commands** (confirmed). Rebuild replays the event log into every projection; nothing is lost. Purge deletes prompt and command text older than the retention set in [Preferences](#preferences); events stay.
- **Backups:** the list, newest first, and **Back up now**.
- **Event log:** the audit log, with First, Older, Newer and Latest paging.
- **Doctor:** the same checks as `tally doctor`, run on demand.

## Preferences

Settings → Preferences, route `#/settings/preferences`. Change fields, then **Save settings** (or **Discard changes**). Each field shows its range, a **Reset** to the default, and the server's message if a value is refused. Only the keys you changed are sent. The daemon reloads settings as they change and every day view is refreshed (a poll interval applies from its next cycle); the preferred port applies at the next start.

| Group | Setting (key) | Default | Range or options |
|---|---|---|---|
| Grid and inference | Grid (`grid_minutes`) | 15 | 5, 6, 10, 15, 30, 60 |
| | Minimum cell fill (`min_cell_fill`) | 0.34 | 0.1 to 1 |
| | Lead-in (`lead_in`) | 2m | 0 to 10m |
| | Tail after stop (`tail_after_stop`) | 3m | 0 to 15m |
| | Idle threshold (`idle_threshold`) | 10m | 2m to 60m |
| | Longest unattended turn (`max_unattended_turn`) | 30m | 5m to 4h |
| | Parallel sessions (`parallel_attribution`) | `last_prompt` | `last_prompt`, `split_even`, `longest` |
| | Client work takes precedence over internal work (`conflicts.prefer_client`) | on | Billable work on a project linked to a catalog client wins its overlap with mapped internal work. Turn off to use meeting precedence alone. |
| | Meeting precedence (`meeting_precedence`) | Meeting over agent (`meeting_over_claude`) | Meeting over agent, Agent over meeting (`claude_over_meeting`), `conflict`. Applies to Claude and Codex |
| | Count tentative meetings (`count_tentative`) | on | on or off |
| Work week | Weekly goal (hours) (`weekly_goal_hours`) | 40 | 1 to 168, including fractions |
| | Time zone (`timezone`) | `system` | An IANA name such as `Europe/Berlin`, or `system` |
| | Review time (`review_time`) | 5:30 pm | Any time of day, typed as `5:30 pm` or `17:30` (stored as `17:30`) |
| | Work hours (`work_hours`) | Mon to Fri 8:00 am to 6:00 pm | Per weekday, any number of sorted, non-overlapping ranges (`12 am` as an end is the end of the day; stored as `HH:MM`, `24:00`) |
| Descriptions and identity | Ticket pattern (`ticket_regex`) | `[A-Z][A-Z0-9]+-\d+` | A regular expression |
| | Your emails (`identity.emails`) | none | One email per line |
| | Description template (`description_template`) | `{repo} · {branch_ticket\|branch} — {top_commit_subjects\|top_paths}` | Not empty |
| Privacy | Keep prompts and commands (`prompt_retention_days`) | 90 | -1 (forever), 0 (store none) or a number of days |
| Sources | Calendar poll interval (`calendar_poll`) | 10m | 5m to 1h |
| | Git scan interval (`git_scan`) | 15m | 5m to 1h |
| Updates | Update source (`update.source`) | The build's default: `off` in v0.1.0 (also in dev and snapshot builds) | `github://owner/repo`, `https://host/path/`, `file:///abs/dir` or `off` |
| | Update channel (`update.channel`) | `stable` | `stable`, `beta` |
| | Check for updates every (`update.check_interval`) | 24h | 1h to 7d |
| Server and backups | Preferred port (`server.preferred_port`) | 47615 | 1024 to 65535 (next start) |
| | Daily backups to keep (`backups.daily_keep`) | 7 | 1 to 60 |

Three settings are not on this page. `mcp.enabled` (on by default) decides whether Claude and Codex can read and edit your timesheet through MCP. Its switch is in Settings → [Integrations](#integrations), and `tally claude mcp on|off` sets it too; see [Claude (MCP)](#claude-mcp). `codex.enabled` (on by default) turns the Codex reader on or off, from the Codex card in Settings → Integrations, and `codex.home` names a Codex home other than the default; see [Codex](#codex).

Durations are written like `90s`, `10m`, `1h30m` or `7d`. Setting the retention to 0 means new prompts and commands are not stored at all; lowering it purges older text within hours.

## How inference works

For each local day, tally combines four kinds of evidence and proposes blocks of time. Nothing is booked until you accept it, and what you enter always wins.

1. **Turns.** A turn starts when you submit a prompt to Claude Code and ends at Claude's `Stop`. A [Codex](#codex) turn starts at your prompt and ends when Codex records it complete or interrupted. tally counts the time from `lead_in` (2 minutes) before the prompt to `tail_after_stop` (3 minutes) after the end. If the next prompt of the same session comes within `idle_threshold` (10 minutes), the gap is bridged, because you were probably reading or thinking. An interrupted Claude turn (Esc) leaves no end event, so tally ends it at the earliest of your next prompt, the session end, Claude's idle notification, or a minute after the last activity. An interactive Claude or Codex turn can count past `max_unattended_turn` (30 minutes) when it has a recorded end and each gap between the prompt, recorded activity, and the end is shorter than `idle_threshold`. That activity can come from tools, subagents, or other turn heartbeats. Otherwise tally limits the turn to 30 minutes by default, then adds the tail. The timer icon on a shortened turn is informational. Other activity or entries can still account for the rest of that time.
2. **Attention.** You cannot attend to two sessions at once. When sessions overlap, the `parallel_attribution` setting decides who gets the time: `last_prompt` (the session you prompted most recently), `split_even`, or `longest`. Sleep and suspend periods that the daemon detected are removed.
3. **Meetings.** A meeting counts as busy time when it is not all-day, not cancelled, not declined, not marked free, and not an unanswered invitation from someone else. Tentative meetings count only if `count_tentative` is on, and with low confidence. Client precedence applies first. For remaining overlaps with Claude or Codex, `meeting_precedence` decides: the meeting wins (default, with no conflict), the agent wins (prompting during the meeting raises a "Claude during a meeting" or "Codex during a meeting" conflict), or neither wins and you decide.
4. **Commits.** Commits you authored are point evidence. They do not create time by themselves; they feed descriptions and confidence.

**Projects.** Each piece of activity and each meeting is mapped to a project by your [rules](#rules). Anything unmapped becomes "needs project".

**The grid.** The day is cut into `grid_minutes` cells. In each cell, the project with the most coverage wins if it covers at least `min_cell_fill` (34%) of the cell. Adjacent cells with the same project merge into one suggestion. Time already covered by one of your entries or gap marks is left alone, and client precedence keeps the exact edges of the time it settles.

**Confidence.** *High*: one source (only coding-agent activity, or only a meeting), at least 80% average cell coverage, no conflicts. *Low*: a tentative meeting, a fragmented cell, or no project. *Medium*: everything else. Open a suggestion to see its evidence, with the exact minutes each source contributed.

**Descriptions** come from a template, never from an LLM, so no text leaves your machine. The default is the repo, then the branch's ticket id (or the branch name), then the top commit subjects (or the top touched paths). Meetings use their title.

**Gaps and conflicts.** A gap is a stretch of work hours with nothing in it. Conflicts are listed in the [conflicts drawer](#conflicts-drawer).

The result is deterministic: the same evidence and settings always give the same suggestions, and changing a setting only changes suggestions, never your entries.

## Time zones and DST

- Everything is stored as UTC instants. Days, cells and work hours are computed in the `timezone` setting. `system` follows the zone the daemon resolved from the operating system (`resolved_timezone` in `GET /api/settings`); set an IANA name to pin it (for example when travelling).
- On a daylight-saving change the day is 23 or 25 hours long, and grid cells follow the wall clock.
- An entry that crosses local midnight is split at midnight when you create it. Moving or resizing an entry cannot carry it across midnight; split it first.
- Changing the time zone does not edit existing entries. Each stores its instants and the date it was booked on (it keeps that date even if it would now fall on another local day), and is shown in the zone you have set now.
- After a time zone change, **snap** and **merge** answer 422 for an entry that would then span the new local midnight; split it first. A multi-entry snap skips such entries and snaps the rest.
- Calendar recurring events whose time does not exist on a spring-forward day show after the jump (as Google Calendar and Outlook do); a time that repeats on a fall-back day shows at its first occurrence. Known limitation: an hourly recurrence across spring-forward collapses one instance.
- `tally purge --before 2026-10-01` means midnight of that date in the `timezone` setting.
- If `timezone` is `system` and the zone cannot be resolved (the operating system's zone has no IANA name, as on some Windows machines, or the `TZ` environment variable is unusable), the day cannot be built, and the Day screen says to set the time zone. Set it in Settings → Preferences, Work week, Time zone. See [troubleshooting](#windows-the-day-screen-asks-for-a-time-zone).

## Command reference

The commands below are the user-facing ones; `tally <command> --help` shows every flag. Almost every command takes `--data-dir <dir>` (or the `TALLY_DATA_DIR` environment variable) to use a data directory other than the default. `tally --version` prints the version. `tally completion` generates shell completions.

**Install and lifecycle**

| Command | What it does | Key flags |
|---|---|---|
| `tally install` | Copy the binary to `<data>/bin`, put it on PATH, register autostart, start the daemon, render (and optionally install) the Claude plugin, register tally's MCP server with Codex when the `codex` CLI is found, open the UI | `--claude`, `--no-claude`, `--no-open`, `--no-mcp` (turn off [Claude's MCP access](#claude-mcp) before the plugin is rendered; a later reinstall keeps it off; nothing is registered with Codex either), `--no-codex` (do not [register with Codex](#codex-and-mcp)) |
| `tally uninstall` | Reverse install: Claude plugin first, then tally's MCP server in Codex (only when it is this install's), autostart, daemon, PATH and `<data>/bin` | `--purge-data` (also delete the data directory), `-y` (do not ask) |
| `tally start`, `stop`, `restart` | Start, stop or restart the daemon. `stop` exits cleanly, so launchd and systemd leave it stopped until the next login, `tally start` or Claude session | |
| `tally status` | Daemon status, and a `codex:` line with the MCP registration in Codex | `--json` (`codex_mcp`: `registered`, `not_registered`, `other`, `codex_not_found` or `unknown`) |
| `tally open` | Open the UI with a one-time sign-in link | `--print`, `--sign-out-all`, `--dev`, `--vite-port` |
| `tally doctor` | Check the installation (data directory, token, daemon, lock, autostart, binary and PATH, spool, logs, clock and time zone, database, settings, ingest counters, calendar secrets, Claude plugin, transcripts, git scanner, the Codex reader and MCP registration) | `--json`, `--bundle <file.zip>` |
| `tally daemon` | Run the daemon in the foreground (what the service managers run) | `--port`, `--dev`, `--vite-port` |

**Claude plugin**

| Command | What it does | Key flags |
|---|---|---|
| `tally claude status` | Show the plugin state (health, versions, errors, advice) | `--json` |
| `tally claude install` | Register the local marketplace and install `tally@tally-local` at user scope | |
| `tally claude repair` | Re-render the plugin, re-add the marketplace, reinstall and enable | |
| `tally claude uninstall` | Uninstall the plugin and remove the marketplace | |
| `tally claude mcp on`, `off` | Turn [Claude's MCP access](#claude-mcp) on or off (the `mcp.enabled` setting). Starts the daemon if needed, waits up to 10 s for it to re-render the plugin, and says whether it did. Applies to new Claude sessions, or after `/reload-plugins` | |
| `tally claude mcp status` | `mcp: on\|off\|unknown, rendered: yes\|no`, the `.mcp.json` path when the file is rendered, and advice when the two disagree | |
| `tally mcp` | The MCP server itself, over stdin and stdout. The plugin runs it; you only run it by hand for [another MCP client](#other-mcp-clients-works-unsupported). It starts the daemon when it is down | `--data-dir` |

These run in your shell's environment (your PATH and `CLAUDE_CONFIG_DIR`). `tally claude status` also prints the MCP line, in its text output only: `--json` (and the model behind Settings → Integrations) has no MCP fields yet, a known gap; use `tally claude mcp status`.

**Codex**

| Command | What it does | Key flags |
|---|---|---|
| `tally codex status` | The `codex` CLI tally found, whether tally's MCP server is registered in Codex, the command tally registers, the `mcp.enabled` setting, and advice | `--json` |
| `tally codex mcp on` | Register tally's MCP server with Codex (`codex mcp add tally -- …`). New Codex sessions load it. Does not change `mcp.enabled` | `--replace` (replace a server named `tally` that is not this install's) |
| `tally codex mcp off` | Remove it (`codex mcp remove tally`). Does not change `mcp.enabled` | `--replace` (remove a `tally` entry that is not this install's anyway) |

The Codex reader itself needs no command; see [Codex](#codex). These commands run `codex` from your home directory with your shell's PATH. They use the Codex home the daemon reads when `codex.home` is set, else your shell's `CODEX_HOME`, else `~/.codex`. If you use a non-default Codex home, set `codex.home` so the commands, the reader and Settings → Integrations all agree.

**Updates**

| Command | What it does | Key flags |
|---|---|---|
| `tally update check` | Look for a newer signed release (reads release metadata only) | `--json`, `--source`, `--channel` |
| `tally update apply` | Download, verify and install the newest release (needs an update source; the default is `off`). Restart the daemon afterwards if it was not restarted for you | `--source`, `--channel` |
| `tally update rollback` | Return to the previous binary and the pre-migration database, keeping newer events (the daemon must be stopped). Only within 7 days after an update | `--backup <file>`, `--db-only` |
| `tally update --from-file <archive>` | Install a downloaded release archive (offline; this is how you update with updates off); `checksums.txt` and `checksums.txt.minisig` must sit next to it | |

**Data**

| Command | What it does | Key flags |
|---|---|---|
| `tally rebuild` | Delete the rows of every projection (or those named) and replay the event log into them. Run it with the daemon stopped; while it runs, use System, Rebuild instead | `--projection <name>` (repeatable) |
| `tally purge` | Delete stored free text older than a date. Events stay | `--kind <kind>` (repeatable, or `text` for every text kind), `--before <date or RFC 3339; not in the future>` |
| `tally export-events` | Write every event as JSON lines. Free text is not included (events carry only blob ids) | `--format jsonl`, `-o <file>` (`-` for stdout) |
| `tally events tail` | Print the newest events as JSON lines | `-n <count>`, `-f` (follow), `--interval` |
| `tally events types` | Print the event catalog (the same content as [EVENTS.md](EVENTS.md)) | `--format md\|json` |

**Internal and developer commands**

`tally hook` is what Claude Code runs on each hook event; it never prints and always exits 0. `tally openapi` prints the OpenAPI 3.1 specification of the daemon's API. `tally dev gen-year` (hidden) generates a synthetic year of events for performance work.

## Troubleshooting

Start with `tally doctor`. Each check shows ok, warn, fail or skip, with a fix. `tally doctor --bundle report.zip` writes a local zip of the report and the logs to attach to a bug report; nothing is uploaded and the bundle holds no database, token or prompts.

### The Claude plugin is broken

`tally claude status` (or Settings → Integrations) says why. Then `tally claude repair`. Common causes:

- *The plugin folder is missing* (`cache-miss`): the folder `<data>/claude-marketplace` was removed or is being rewritten. Repair re-renders it.
- *The plugin is not installed or is disabled*: `tally claude install`, or enable it in Claude Code.
- *A policy blocks it*: managed settings with `allowManagedHooksOnly`, `disableAllHooks` or similar. The page names the setting. tally still reads transcripts, so you get suggestions, but without live capture.
- *The CLI cannot be found*: see [below](#the-claude-cli-is-not-found-by-the-daemon).
- After an install or update, **sessions that were already open keep the old hooks**; they pick up the new plugin when they next start.
- *"Another plugin action is running"*: plugin install, repair, uninstall and the daemon's re-render after an MCP switch share one lock (`<data>/claude-plugin.lock`). Commands and the Integrations buttons wait up to 2 seconds for it; if another action holds it longer, try again when that one finishes.

### Claude does not have the tally tools

`/mcp` in Claude Code should list `plugin:tally:tally`. If it does not:

1. `tally claude mcp status`. `mcp: off` means the setting is off: `tally claude mcp on`, or the switch in Settings → Integrations. `mcp: on, rendered: no` means the plugin has not caught up: `tally restart` re-renders it.
2. Start a new Claude session, or run `/reload-plugins` in the open one. Claude Code reads the plugin's servers when a session starts.
3. `tally claude status` (or Integrations): the plugin must be installed and enabled. If it is not, see [the plugin is broken](#the-claude-plugin-is-broken).
4. `tally doctor`: the `claude_plugin` check ends with `mcp: on, rendered: yes` and warns, with `tally restart` as the fix, when the setting and the plugin disagree.

If the tools are listed but every one except `status` answers "tally's MCP access is turned off", the setting is off; only you can turn it back on.

### A tally tool says the daemon is not running

The message reads "tally's daemon is not running and could not be started: … Run `tally start` or `tally doctor`." `tally mcp` starts the daemon by itself when it is down, so this means the start failed. Run `tally start` and read its error, or `tally doctor`, then ask Claude again. After a failed start, the server waits about 5 seconds before it tries again.

### Claude's tally tools are behind after an update

A running Claude session keeps the `tally mcp` it started with, so after `tally update` it still runs the old version. That keeps working, because the daemon's API only ever adds things, but the session does not see new tools or fixes. The `status` tool reports `version_skew: true` in that case. Start a new Claude Code or Codex session to get the new server.

### Codex time is missing

1. The Codex card in Settings → [Integrations](#integrations): is **Read Codex sessions as activity** on, and is the Codex home the one Codex uses, marked "(found)"? If not, see [A Codex home elsewhere](#a-codex-home-elsewhere).
2. `tally doctor`: the `codex_sessions` check warns when files could not be read, when the reader has not finished a scan in 10 minutes, or when Codex is newer than the version tally was tested with.
3. `tally events tail -f`, then type a prompt in Codex. `codex.rollout_seen` lines should appear within a few seconds (within 2 minutes for a resumed thread in an older folder).
4. Remember the [known limits](#known-limits): a session where you typed nothing has no file, and `path_glob` rules do not match Codex time.

### Codex does not have the tally tools

`tally codex status` says whether tally's server is registered. `tally codex mcp on` registers it (`--replace` if another server named `tally` is in the way), then start a new Codex session. If the tools are listed but every one except `status` says MCP access is turned off, `mcp.enabled` is off: `tally claude mcp on`, or the switch in Settings → Integrations. The doctor's `codex_mcp` check names the same fixes.

### No events are arriving

1. `tally doctor`: is the daemon running, and is the spool backlog or quarantine count growing?
2. `tally events tail -f`, then use Claude Code. A `claude.hook` line should appear for each event.
3. `tally claude status`: is the plugin installed and enabled? Is its `last_event` recent?
4. Remember what is not captured: Claude Code on the web, the desktop app in WSL, and anything run by an account whose user hooks are blocked by policy. Headless sessions (`claude -p`) are recorded but marked unattended.
5. If the daemon was down, nothing is lost: hooks write to the spool and the daemon ingests it at its next start. Transcripts fill the rest (Claude keeps them for 30 days unless you raise it in Settings → Integrations).

### Windows: the Day screen asks for a time zone

The operating system's zone has no IANA name, so `timezone = system` cannot be resolved (the API answers 409). Open Settings → Preferences, Work week, Time zone, and enter an IANA name such as `America/Chicago`.

### The port is in use

tally prefers `127.0.0.1:47615`. If that port is taken it binds a random free port and records it in `daemon.json`; `tally open` always finds it, but a bookmark to the old port will not work. To choose another preferred port, set it in Settings → Preferences (applies at the next start), or run `tally daemon --port <n>` (or `TALLY_PORT`). To see who holds the default port: `lsof -i :47615` (macOS, Linux) or `netstat -ano | findstr 47615` (Windows).

### The `claude` CLI is not found by the daemon

A daemon started by launchd or systemd has a minimal PATH, and the daemon ignores relative PATH entries and `node_modules` directories. A `claude` installed by yarn classic globally is therefore not found (a known limitation); install it another way or use `tally claude install` from your shell. Besides PATH, tally looks in fixed places: `~/.claude/local`, `~/.local/bin`, `~/.npm-global/bin`, `~/.bun/bin`, `/opt/homebrew/bin`, `/usr/local/bin` and `/usr/bin` (on Windows `%APPDATA%\npm`, `%LOCALAPPDATA%\Programs\claude`, WinGet links and `~/.claude/local`). If Claude is installed elsewhere, run `tally claude install` or `tally claude repair` from your own shell instead; those commands use your PATH. Settings → Integrations also lists the commands to run by hand.

### The browser says "Run tally open"

Your session cookie is missing or expired (it lasts 7 days from your last visit), or you signed out everywhere. Run `tally open`.

### Suggestions are missing or odd

- No suggestions at all: check **Live** and `tally events tail`, and that the day is in the `timezone` you expect.
- Commits are missing: the repo may have no known email (add yours in Settings → Sources, Identity emails; `tally doctor` lists skipped repos), or the repo is ignored.
- Meetings are missing: open Settings → Sources and press **Sync now**; check that the meeting is accepted and not marked free.
- Everything says "needs project": add [rules](#rules).

### macOS or Windows refuses to run the download

Binaries are unsigned. On macOS clear the quarantine attribute (`xattr -d com.apple.quarantine ./tally`). On Windows, SmartScreen or Defender may warn about an unsigned download; allow it, or install with a tool that does not set the Mark of the Web.

### Linux: tally stops when I log out

systemd stops user services at logout. Run `loginctl enable-linger $USER` to keep tally running; otherwise it restarts at your next login or Claude Code session.
