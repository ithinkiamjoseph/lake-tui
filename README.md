# Lake

Run `lake` on its own for the home screen: Today, Agenda, Tasks, Notes, People, Stream, Health, Bible, Ask, Calendar and Library in one app. Press `1`–`9`, `0` for Library, `a` for Agenda, or `Enter` to open a view. A view's quit key (`q`, or `Ctrl+Q` in Notes and Bible) saves and returns home. Views stay open while you're away, so a note or study picks up where you left it. Press `q` on the home screen to quit.

Each view still runs on its own with `lake tasks`, `lake notes`, `lake people`, `lake stream`, `lake health`, `lake bible`, `lake ask`, `lake calendar`, `lake library`, `lake today` or `lake agenda`.

## On the Agenda

Some things matter more than the rest of what's due today. Press `*` on anything to put it on the agenda: a task (in Tasks, its detail screen or Today), a project (with it selected in the Tasks sidebar), a note (`*` in the notes list, `Alt+A` in the editor), a person, an event or a library item. It gets a ◆ before its title, and `*` again takes it off.

Run `lake agenda` (or `a` on the home screen) to see everything on the agenda in one list, in the order you added it, with finished tasks checked off at the bottom. The right side previews the selected record. `Enter` opens it in its own view, and `q` comes back; `*` takes it off the agenda; `PgUp` / `PgDn` scrolls the preview; `r` reloads. The mark is the time it was added, kept in the record's `metadata.agenda`.

## Links

People and Library list what links to the selected person or item. Press `Tab` to move into that list: `j` / `k` steps through the links, only highlighting them, and `Enter` opens one. A note opens in Notes, a task on its detail screen in Tasks, a project in Tasks, an event on its day in Calendar, and a person or library item in its view. Anything else, such as a journal entry, place or record, opens in a record view that shows its fields, its text and its own links, which open the same way. `q` (`Ctrl+Q` in Notes) then goes back to where you were, and `Esc` or `Tab` leaves the list. This works with `lake people` or `lake library` on their own too.

## Notes

In the editor, `Alt+T` types the current time as inline code, such as `11:50 AM`, and `Alt+A` puts the note on the agenda.

## Today

Run `lake today` (or `1` on the home screen) to see the day in one place: that day's weather, its readiness score and health metrics when any were logged, a link to its daily note, its events, the tasks due or scheduled (overdue ones included on today), and everything captured that day from the ring, phone, email or Lake, newest first. Select a capture to see its full text and where Concierge filed it.

| Key | Action |
| --- | --- |
| `n`, `Enter` on Daily note | Open the day's daily note, creating it if needed. In the Lake app this switches to Notes; with `lake today` on its own it opens in `$EDITOR`. |
| `c` | Capture text. `Enter` sends it to Concierge; `Alt+Enter` adds a line; `Esc` closes the box. |
| `j` / `k` | Move through tasks and captures |
| `Space` | Check off the selected task |
| `*` | Put the selected task on the agenda, or take it off |
| `h` / `l`, `t` | Previous or next day, back to today |
| `r` | Reload |

## Tasks

Run `lake tasks` (or `2` on the home screen) for Things-style views and projects. Below Today, Important lists every open task marked important with `!`, wherever it lives. In the task list:

| Key | Action |
| --- | --- |
| `Enter` | Open the task's detail screen |
| `Space` | Check off or reopen the task |
| `!` | Mark or unmark the task important (priority 1, a red `!` before its title) |
| `*` | Put the task on the agenda, or take it off (a ◆ before its title). In the sidebar, the selected project. |
| `A` | Change its areas: personal, homelife, perimeter, any mix, or none |
| `d`, `e`, `m` | Due date, notes, move to a project or heading |

The detail screen shows the task's place, areas, when, due date, reminder, importance, notes and comments. Edit them with `t` title, `s` when, `d` due, `r` reminder, `!` important, `*` agenda, `A` areas, `e` notes and `c` add a comment. Notes are typed right in the detail pane: `Enter` starts a new line and `Esc` saves and closes. `j` / `k` steps to the next task, `PgUp` / `PgDn` scrolls, and `Esc` returns to the list.

Reminders take `fri 9am`, `tomorrow 2pm`, `8:30am`, `12-24 8am` or `+2h`; a date alone means 9am. They are saved as `metadata.remind_at`, and the `send-reminders` function pushes them to your phone when they come due. A task with a reminder still to come shows ◷ and its time in the list.

## Capture

`lake capture "text"` sends text straight to Concierge, like the `lake-capture` script, and prints and notifies where it was filed. Run `lake capture` alone to type a line at a prompt. Both need `CAPTURE_SECRET`.

## Search and get, for scripts and agents

`lake search` and `lake get` print plain text, or JSON with `--json`, and never open the full-screen app, so a script or an AI agent can use them like any other command. They only read. They use your `lake login` session, so they see what you see.

```sh
lake search roof estimate
lake search "spring break" --type notes,events --since 30d
lake search dentist --area homelife --limit 5 --json
lake get e0e0e92b-8590-4fa8-9a9a-12ebd2ba7d63
```

`lake search` ranks matches across tasks, notes, journal entries, events, people, places, projects and the library with Lake's `core.search`. Each result shows its kind, title, date, a snippet with the matched words in `**bold**`, and its id. `--type` takes `tasks`, `notes`, `entries` (or `journal`), `events`, `people`, `places`, `projects` and `library`, comma-separated. `--area` takes `personal`, `homelife` or `perimeter`. `--since` takes a date (`2026-11-01`) or a span back from today (`7d`, `2w`). Search words follow web-search rules: `"exact phrase"`, `-exclude` and `or`.

`lake get <id>` prints one record: its fields, its text, and every link to or from it, such as the people an event is with or the journal entries that mention a task. Add `--type comments` for a record that search doesn't cover. `--json` prints `{"table", "record", "links"}`.

`lake search --help` and `lake get --help` are the full manual.

## Your portrait

`lake me` prints the portrait Lake keeps of you, read-only, in four parts:

- **Who you are:** your own words (`core.context` key `me.who`). Only you edit it, on the Lake page's You tab.
- **Your fixes:** what the portrait got wrong, in your words (`me.corrections`). They override Right now.
- **Right now:** how life looks right now, rebuilt each morning from the last 30 days of the lake (`me.now`). It's inferred, so its source refs are hidden unless you add `--refs`.
- **Hearted:** tasks, notes, journal entries, people, places, projects, events and library items you've marked with 1 to 3 hearts (`metadata.significance`).

```sh
lake me
lake me --part now
lake me --json
```

`--part` takes `who`, `fixes`, `now` or `hearts`. `--json` prints `{"who", "fixes", "now", "hearts"}`. An agent should read who and fixes before now, and weigh hearted things above the rest.

## Bible Study

Run `lake bible` and enter a passage, or open one directly with `lake bible proverbs30` or `lake bible prov30:1-15`. References also accept spaces and numbered books, such as `1 John 2:1-3`.

Opening a passage creates a private scratch note in Lake's existing `core.notes` table. The saved Markdown contains the World English Bible passage and your reflections under **Study Notes**. Each lookup creates a fresh study. Use `Ctrl+O` to find and resume an existing study with its notes and chat.

| Key | Action |
| --- | --- |
| `Ctrl+N` | Save the current study and open another passage |
| `Ctrl+O` | Browse saved studies. Use the arrow keys and `Enter` to reopen one. |
| `Ctrl+S` | Save your writing to Supabase |
| `Tab`, then `↑` / `↓` | Focus and scroll the reading pane. `Tab` returns to writing. |
| `Tab`, then `e` | Focus the reading pane and switch between WEB and ESV. |
| `Ctrl+X` | Ask a question about the passage. Press `Enter` to submit and resume writing. |
| `Ctrl+T` | Switch between the passage and the chat, with newest answers first |
| `Ctrl+Y` | In the chat view, insert the latest answer as a Markdown callout at the note cursor |
| `Ctrl+Q` | Save and quit |

## Install on Omarchy

From this checkout, with Go 1.24 or newer installed:

```sh
mkdir -p "$HOME/.local/bin"
go build -o "$HOME/.local/bin/lake" .
```

If Lake is already configured, its existing sign-in works. Otherwise set `LAKE_SUPABASE_URL` and `LAKE_SUPABASE_ANON_KEY` for the Supabase project that already hosts Lake's `core.notes` schema, then run `lake login`. Lake also reads `SUPABASE_URL` and `SUPABASE_ANON_KEY` from `~/.config/lake/config.json`. Use a publishable or legacy anon key. For an app launcher entry, choose **Install → TUI** in the [Omarchy menu](https://omarchy.org/manual/tuis/) and use `lake bible` as the command.

## Reading translations

Lake uses [Bible API](https://bible-api.com/) for World English Bible lookup. For ESV reading, create an API application with [Crossway](https://api.esv.org/docs/) and set `LAKE_ESV_API_KEY` in the shell used to launch Lake. Press `Tab` from the notes editor, then `e` to switch the reading pane. Set `LAKE_BIBLE_READING=esv` to start in ESV mode. Lake fetches the ESV for the active passage and displays Crossway’s attribution with the text. Both providers require internet access for new lookups.

AI chat and the passages saved in Supabase use WEB, even during ESV reading. AI questions require `OPENAI_API_KEY` in the shell used to launch Lake. `LAKE_OPENAI_MODEL` optionally overrides `gpt-6-luna`. When you submit a question, Lake sends the WEB passage, question, and up to 20 previous exchanges in that study to the [OpenAI Responses API](https://developers.openai.com/api/reference/resources/responses/methods/create). Lake saves the completed chat in the note’s Supabase metadata. An answer appears in the Markdown body when you insert it with `Ctrl+Y`.

Lake asks AI to ground answers in Scripture and answer from a Reformed Presbyterian perspective consistent with the Westminster Confession of Faith and the Larger and Shorter Catechisms.

## Health dashboard

Run `lake health` for your health in two pages. It opens on **Today**, and `Tab` switches to **Trends**. The home screen's Health line shows your latest readiness score.

**Today** is the day from your Fitbit Air, read from the rows the Google Health sync writes to `core.daily_metrics` (source `google_health`) and the score in `core.v_daily_readiness`. It refreshes every 5 minutes while it's open, and the sync brings new data every 30 minutes.

- **Readiness:** your score out of 100 (Ready, Steady or Easy), a sentence on what moved it, and its four parts: HRV and resting HR against your 30-day usual, sleep against 7h 30m, and skin temperature against your baseline. It needs 7 nights of baseline before the first score.
- **Sleep:** last night's hours, bed and wake times, the deep, REM, light and awake split, and the last 14 nights against the target.
- **Vitals:** overnight HRV, resting HR, SpO2, breathing rate and skin temperature, each marked ▲ or ▼ against your 30-day usual, with the last 14 nights of HRV.
- **Activity:** steps against 10k, Active Zone Minutes against 22 a day, calories, heart rate and the last 14 days of steps. If the Air hasn't sent anything new for 3 hours in the daytime, it says so, since that usually means the Google sign-in needs renewing.

**Trends** covers weight, steps, HRV and nutrition from Apple Health and the Air. Weight and HRV use braille line charts with a 7-day average. Steps show daily bars against a 10k goal. Nutrition shows the latest logged day's macros against your average for the range, plus a calorie history estimated from macros. When the Air and Apple Health both log steps, resting HR or sleep on the same day, the Air's number wins.

| Key | Action |
| --- | --- |
| `Tab` | Switch between Today and Trends |
| `←` / `→` | Today: step back or forward a day. Trends: switch range |
| `t` | Today: jump back to today |
| `1`–`4` | Trends range: 7 days, 30 days, 90 days, 1 year |
| `u` | Trends: switch weight between lb and kg. Set `LAKE_WEIGHT_UNIT=kg` to start in kg. |
| `r` | Reload from Supabase |
| `q` | Quit |

## People

Run `lake people` to browse everyone in Lake's `core.people` table, grouped into family, extended family and contacts. The right pane shows the selected person's details and notes.

| Key | Action |
| --- | --- |
| `j` / `k` | Select a person |
| `Tab` | Move into the person's links; `Enter` opens one (see [Links](#links)) |
| `e`, `Enter` | Edit name, relationship, birthday, email, phone, address, aliases and role. `Tab` moves between fields; `←` / `→` changes the role. |
| `n` | Edit the person's notes in `$EDITOR` |
| `*` | Put the person on the agenda, or take them off |
| `a` | Add a person. New people are private. |
| `/` | Search by name, relationship, alias or email |
| `r` | Reload from Supabase |
| `q` | Quit |

## Ask

Run `lake ask` (or `8` on the home screen) to ask questions about what's in Lake. It uses the same `ask-lake` edge function as Ask on the Lake page, authenticated with the `CAPTURE_SECRET` Lake already uses for Concierge.

Fast mode, the default, streams the answer as it's written. `Ctrl+T` switches to careful mode, which plans which records to read before answering. Each answer shows whether it came from your lake, its sources, and what to capture when the answer isn't there yet. Questions from the session stay in the left pane.

| Key | Action |
| --- | --- |
| `Enter` | Ask the typed question |
| `↑` / `↓` | Show an earlier question and its answer |
| `PgUp` / `PgDn` | Scroll a long answer |
| `Ctrl+T` | Switch between fast and careful mode |
| `Esc`, `Ctrl+Q` | Quit, or return home inside the app |

Set `LAKE_ASK_URL` to use a different endpoint. Ask runs in `us-west-2`, next to the database; set `LAKE_ASK_REGION` to change that, or to an empty value to let Supabase choose.

## Calendar

Run `lake calendar` (or `9` on the home screen) for the events in `core.calendar_events`. The left pane shows the month, with days that have events highlighted, and the next two weeks. The right pane shows the selected day's weather, then its events with their time, place and who's going.

| Key | Action |
| --- | --- |
| `h` / `l`, `j` / `k` | Previous or next day, previous or next week |
| `[` / `]` | Previous or next month |
| `t`, `g` | Today, or go to a typed date |
| `Tab`, `Enter` | Move into the day's events to select one |
| `a` | Add an event on the selected day |
| `e` | Edit the selected event |
| `n` | Edit the event's notes in `$EDITOR` |
| `x` | Delete the selected event |
| `*` | Put the selected event on the agenda, or take it off |

In the event form, leave **Start** empty for an all-day event; **End** is then the last day, such as `fri`. For a timed event, **End** is a time (`3pm`) or a length (`+90m`), and defaults to an hour. **With** takes people's names, first names or aliases, separated by commas, and saves them as attendee links. Those events then appear under the person's links in `lake people`. New events are visible to parents, like the ones Muse adds; change **Visible to** with `←` / `→`.

## Weather

Today and Calendar show the selected day's weather: conditions, high and low, chance of rain (or how much fell, for past days), and sunrise to sunset. Today adds the current temperature. Weather comes from [Open-Meteo](https://open-meteo.com/), an open-source weather API that needs no key, for zip code 30534, located with [Zippopotam.us](https://zippopotam.us/). Set `LAKE_WEATHER_ZIP` to use another US zip code.

Forecasts reach 16 days ahead; days further out show no weather. Lake keeps the forecast for 30 minutes. Days more than three months back come from Open-Meteo's historical archive.

## Library

Run `lake library` (or `0` on the home screen) for the books, video games, movies and TV shows in `core.library`, grouped by type. Other kinds of library items, such as videos, articles and podcasts, are left out. Each title shows its status: ○ want to, ◐ in progress, ● done, × dropped.

The right pane shows the selected item's picture, details, your notes, and every note, task, journal entry or event that mentions it, newest first, like links under a person.

| Key | Action |
| --- | --- |
| `j` / `k` | Select an item |
| `Tab` | Move into the item's mentions; `Enter` opens one (see [Links](#links)) |
| `e`, `Enter` | Edit title, creator, year, link, image and type. `Tab` moves between fields; `←` / `→` changes the type. |
| `s` | Step the status: want to, reading / playing / watching, done, dropped |
| `n` | Edit your notes in `$EDITOR` |
| `f` | Find details online |
| `*` | Put the item on the agenda, or take it off |
| `a` | Add an item. New items are private and start as "want to". |
| `t` | Show one type at a time: books, games, movies, TV, then all |
| `/` | Search by title, creator or alias |
| `PgUp` / `PgDn` | Scroll a long detail pane |
| `r` | Reload from Supabase |

`f` looks the item up in open sources that need no key: [Open Library](https://openlibrary.org/developers/api) for books, [TVmaze](https://www.tvmaze.com/api) for TV, and [Wikipedia](https://en.wikipedia.org/) for every type. It shows the best match first; `Tab` steps through the others, `Enter` saves the one you pick, and `Esc` cancels. The preview shows the match's cover or poster when the source has one. Saving stores the description, details (pages, cast, platforms, network and so on), year and source in the item's metadata, and fills in the creator, link and image only when they're empty. Your title and notes aren't changed.

`f` usually fills in an item's picture. To choose your own, press `e` and paste a link to it in **Image**. Lake doesn't upload or keep a copy: it saves the link as `metadata.image` and fetches the picture when you select the item, then draws it at the top of the detail pane in colored half blocks, up to 30 columns wide and 15 rows tall. That works in any truecolor terminal. PNG, JPEG, WebP and GIF links work, up to 15 MB. If a link stops working, the pane says why. Clear the field to remove the picture.
