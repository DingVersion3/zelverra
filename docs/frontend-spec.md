# Zelverra Frontend Spec

The repo copy of the frontend spec, for agents that cannot open claude.ai. The source of truth is the Zelverra Frontend Spec doc; when they differ, ask in the pull request.

Zelverra's dashboard is modern and minimalist, with light and dark modes the user chooses between. Ding reviews every screen before its phase counts as done.

## Who builds what

OpenCode builds every screen. Claude builds every backend service, writes OpenCode's tickets and reviews its pull requests. Ding reviews everything before a phase is done. Five screens handle personal data: for those, OpenCode only wires fields and buttons to stub services with fake data, so it never sees anyone's real details.

| Screen | Backend service | Personal data |
| --- | --- | --- |
| Home | `HomeService` | No |
| Postings list, posting detail | `PostingService` | No |
| Ghost and evergreen lists | `GhostService` | No |
| Review queue | `ReviewService` | No |
| Tracker | `TrackerService` | No |
| Rules, companies | `RulesService` | No |
| Sources | `SourceService` | No |
| AI providers and router | `RouterService` | No |
| Local model | `LocalModelService` | No |
| Tracking and data settings, theme switcher | `SettingsService` | No |
| Fact bank editor | `FactBankService` | Yes |
| First-run resume import | `ImportService` | Yes |
| Cloud opt-in warning | `ConsentService` | Yes |
| Copy panel | `CopyPanelService` | Yes |
| Alerts settings | `AlertService` | No (public job info only) |
| First-run setup | `FirstRunService`, plus each step's own service | Step 4 only |

Service names are working names until each contract lands in `internal/services/`.

## Look and feel

Neutral greys, one accent colour and plenty of whitespace, so the job data is the loudest thing on screen.

| Decision | Choice |
| --- | --- |
| Theme | Full light and dark themes. A switcher offers Light, Dark and System; System is the default, and the choice is saved through `SettingsService` (`GetTheme` / `SetTheme`) |
| Neutrals | Zinc grey scale for backgrounds, borders and text. Dark mode uses near-black (zinc-950), never pure black |
| Accent colour | Indigo, used only for primary buttons, links, focus rings and the selected nav item |
| Typeface | Inter, bundled with the app (the frontend makes no network calls, so no font downloads); tabular numbers in tables and counts |
| Type scale | 13 px for tables and secondary text, 14 px body, 16 px section titles, 20 to 24 px page titles; weights 400 and 600 only |
| Spacing | 4 px grid; 16 to 24 px padding inside panels, 32 px between page sections |
| Corners, borders, shadows | 8 px corners; 1 px borders separate areas; shadows only on menus, dialogs and popovers |
| Navigation | Left sidebar that collapses to icons, with settings screens grouped under one Settings entry and the theme switcher at its foot |
| Component library | shadcn/ui on Radix primitives: accessible, minimal by default, and its code lives in the repo |
| Styling | Tailwind CSS with theme colours as CSS variables, so one class on the root element switches light and dark |
| Icons | Lucide, 16 px in tables and 20 px in navigation, 1.5 px stroke |
| Motion | Fades and short slides of 150 ms or less, switched off when the system asks for reduced motion |
| Smallest window | 1024 × 700 px |
| Reference feel | Linear and the Vercel dashboard: quiet chrome, content first |

**Status colours.** Each chip is a soft tint with the status word in readable text, so colour is never the only signal.

| Status | Colour |
| --- | --- |
| Found | Grey |
| Filtered out | Grey, dimmed |
| Needs your call | Amber |
| Shortlisted | Indigo |
| Ready | Indigo |
| Applied | Blue |
| Interviewing | Violet |
| Rejected | Red |
| Offer | Green |
| No response | Grey, dimmed |

**Design rules**

- Text meets WCAG AA contrast (4.5:1) in both themes. Every screen is checked in light and dark before its pull request opens, with a screenshot of each, shared with Ding directly and never posted on GitHub.
- One primary button per view; other actions are secondary or ghost buttons.
- Lists of postings and applications are tables; cards are only for the summaries on Home.
- No decorative images, gradients or illustrations. Empty states use one icon and one sentence.
- Every interactive element shows a visible focus ring.
- Background events (new matches, cooldowns) appear as quiet toasts; source failures also get the banner.

## Screen map

17 screens in three sidebar groups. Indented screens open from the one above.

- **Daily work:** Home · Postings list → Posting detail · Review queue · Tracker · Ghost and evergreen
- **Settings:** Rules · Companies · Sources · AI providers and router → Local model · Tracking and data settings
- **Personal data:** First-run resume import (fills) → Fact bank editor (feeds) → Copy panel · Cloud opt-in warning · Alerts settings

The tracker opens the copy panel beside a job.

## Screens

Each screen lists what it shows, what the user can do there, and any state beyond the shared loading, empty and error states. Field names come from the generated Go types, not from this doc.

### First run

A new user goes through five steps in this order, with a progress indicator. Every step except rules can be skipped and finished later in Settings.

1. **Rules:** the job the user wants (title, location, work mode, seniority).
2. **Sources:** turn on built-in sources and paste any keys they need.
3. **AI:** the hardware check, then a local model or cloud slots.
4. **Resume import:** read by the local model, by a cloud model after the opt-in warning, or kept as plain text, depending on step 3.
5. **Alerts:** optional; skipping leaves every alert off.

- **Service (phase 8):** `FirstRunService.GetFirstRun()` says whether setup is `done` and which `step` to show, with all five `steps` in order and the `finished` and `skipped` ones for the progress indicator. While `done` is false the app shows first-run setup instead of Home and the sidebar; existing installs and finished setups open on Home.
- **Moving through it:** `FinishStep(step)` and `SkipStep(step)` return the new view; a Back button calls `GoBack(step)` on the step before. Rules can't be skipped, and finishing it needs at least one saved rule (the backend's error says so). Finishing or skipping the last step opens Home.
- **Each step reuses its screen's service and parts:** Rules (`RulesService`), Sources (`SourceService`), AI (`LocalModelService` for the hardware check and local model, with an "Use a cloud provider instead" path to Add provider on `RouterService`), Resume import (`ImportService`, `ConsentService`), Alerts (`AlertService`). The step says in one sentence what it is for and where to change it later in Settings.
- **States:** each step has its own loading, empty and error states, as on its full screen. "Remove all my data" starts first-run setup again.

### Tray menu

Four items: Open Zelverra, Check now (polls every source at once), Pause checking or Resume checking, and Quit.

- The tray icon shows while Zelverra runs. Closing the window quits Zelverra, as Quit does; the tray never keeps it running on its own.
- Clicking the icon opens the window where the platform reports clicks; the menu opens on a right-click. Where the desktop has no tray (some Linux desktops), Zelverra runs without one.
- Pause checking stops the background schedule and is kept across restarts. Check now, and a single source's retry, still check while paused and leave the pause on. Resume checking checks every source that fell due while paused at once. Removing all data resumes checking.
- The pause state is `SourceService.GetCheckingPaused` and `SetCheckingPaused`; every change, from the tray or a screen, fires `sources:paused` with `CheckingPausedEvent`. The Sources screen shows a note while checking is paused and a Pause checking / Resume checking button, and follows the event.

### Home

- **Shows:** new matches since the last visit, the number of questions waiting in the review queue, counts by status, any failing source, and which AI slot is active or cooling down.
- **Actions:** jump to the review queue, the postings list, or a failing source.
- **States:** first visit before any source has run shows a prompt to set up rules and sources.

### Postings list

- **Shows:** postings that passed the user's rules, one row each: title, company, company tier, locations and work modes, salary, date found, status, and an evergreen label where `evergreen` is true. Ghost-flagged postings (`ghostFlagged`) are hidden here; the backend leaves them out and ranks evergreen postings lower.
- **Actions:** sort, filter by status, tier or work mode, search by title or company, open a posting, shortlist it, and paste a link to a posting found anywhere (manual link source).
- **Pasted links:** a link on Greenhouse, Lever, Ashby or SmartRecruiters is read through that board's public API. Any other site (LinkedIn included) is never fetched, so the user also types the job title and company.
- **Hidden by rules:** postings the user's rules filter out are hidden by default.
  - When the rules hide any, a quiet line above the table says how many, with a "Show them" action that filters by the Filtered out status.
  - A filtered-out row shows the backend's plain-words reason, for example "The title contains "senior"".
  - The tier column shows Tier 1, Big, Nonprofit or Mid-size and small as a neutral label, not a status colour. A blocked company only appears when filtered-out postings are shown.
- **States:** a posting that has left its board is hidden unless the user turns on "Show closed". New postings found in the background appear as a quiet toast with a Refresh action; the list never reorders under the user.
- **Page size (phase 4):** the list shows 25 postings a page by default. A picker beside the page controls offers 25, 50 or 100, sent as `PostingQuery.limit`. The choice is remembered between visits, and changing it returns to page 1.

### Posting detail

- **Shows:** the extracted facts (seniority, years required, stack, work modes, locations, salary), the posting link, the posting's full text, the version history (first seen, edited, closed, reopened, each with the text as it was then), the ghost score (`ghost.score`, 0 to 100, flagged at 60) with each signal's points and plain-words detail, and the evergreen phrases found (`evergreen.phrases`).
- **Actions:** open the posting in the browser, shortlist, and report a bad posting as misread, wrong match or scam.
- **States:**
  - A posting with no AI extraction yet shows its title and link, with the facts marked as pending.
  - The facts panel follows `PostingFacts.state`:
    - **done:** shows the facts, plus which model read them and when. Years show `yearsText` ("No experience required", "6 months", "3 years" or "Not stated"); a null salary shows "Salary not found".
    - **pending:** waiting for a model.
    - **failed:** shows the error, with a **Read again** action (`ReadPostingAgain`).
    - **skipped:** the rules hid the posting before any AI call, so it wasn't read.
    - **no_model:** no AI model is set up yet, with a link to AI providers and router.
  - Facts update without a reload when `postings:facts` fires.
  - Each ambiguity shows its exact quoted phrase and its plain-words question beside the fact it is about. They become review-queue questions in phase 5.
  - A posting the rules hide says why near the top, with a link to Rules (or to Companies when a company choice hid it).

### Review queue

- **Shows:** one question per ambiguity, quoting the exact phrase from the posting (for example "backend-leaning generalist") with a link to the posting. A phrase used for the same fact in several postings is asked once, listing each posting. The backend writes each question from the fact and the phrase (for example "Is this work mode fine for you?"); the screen never shows a question the AI wrote. A ghost-flagged posting asks nothing until it is un-flagged.
- **Actions:** answer with one of three buttons: Fine with me, Rules it out, or Skip. Fine with me and Rules it out are saved as a rule, and the screen shows the rule it created so the user knows it will not be asked again.
- **States:** an empty queue says no questions are waiting.

### Tracker

- **Shows:** a sortable table of every shortlisted job, with a filter tab per status, showing its status (shortlisted, ready, applied, interviewing, rejected, offer, no response), posting URL, apply URL and the saved posting snapshot.
- **Actions:** open the apply link in the browser, change status, accept or dismiss the app's no-response suggestion, and open the copy panel beside the job.
- **States:** a no-response suggestion appears after 21 days with nothing logged (the user can set 14 to 30 days). A ghost-flagged job (`ghostFlagged`) stays in the tracker with a ghost flag and its score.

### Ghost and evergreen lists

- **Shows:** `GhostService.GetGhostLists`: ghost-flagged postings, highest score first, each with its score and the signals that flagged it (kind, points, the backend's plain-words detail, and a link to the earlier posting when there is one); and evergreen postings in their own list, each with the phrases that matched as evidence. The current age threshold (`ageDays`) is named above the ghost list. Both lists hold the postings the postings list would show (open, passing the user's rules, not duplicates) plus every tracked job.
  - Each list shows up to 500 postings. `ghostTotal` and `evergreenTotal` count them all; when a list has more, the screen says "Showing 500 of N" under it.
  - Signal kinds: **age** (open past the threshold, 40 points), **repost** (the same company, title and location closed and came back, 30 each, up to 60), **no_response_comeback** (a role the user logged no response on came back, 40) and **year_round** (the same role open across 270+ days and back at least once, 30). A posting is flagged at 60, so age alone never flags it.
- **Actions:** un-flag a ghost posting (`Unflag`), which returns it to the postings list and keeps it un-flagged.
- **States:** empty lists say nothing has been flagged or found evergreen.

### Rules

- **Shows:** title, seniority (title words and years required), location, work mode, keywords and the skills the user is applying with, plus every rule saved from a review queue answer.
  - A summary at the top: how many postings the rules show and how many they hide, and why (company lists, title words, seniority, work mode and location, keywords).
  - **Title words:** "must include one of" and "must not include". Each "must not" word shows how many postings it hides.
  - **Seniority:** a checkbox for each level (intern, entry, mid, senior, lead, director). None or all ticked means every level passes, and a title that names no level always passes. "Most years of experience" is saved now and applied once AI reads postings (phase 3); say so beside it.
  - **Where:** checkboxes for remote, hybrid and onsite, then places the user can work onsite or hybrid, then where remote jobs may be based (empty means anywhere).
  - **Keywords:** "must mention one of" and "must not mention", checked against the title and the full text.
  - **Skills:** the skills the user is applying with, compared with each posting's stack once AI reads postings.
  - **Saved answers:** rules saved from review queue answers. These arrive in phase 5, so until then the empty state says so.
- **Actions:**
  - Add a word or place by typing it and pressing Enter.
  - Edit a value in place.
  - Remove one with the confirm dialog.
  - Ticking a checkbox saves at once.
  - Every change re-runs the rules, and the summary updates from the response.
- **States:**
  - Loading skeleton, and error with retry.
  - Each empty list says in one sentence what that means (for example, "No title words: every title passes").
  - A control is disabled while it saves.
  - A backend error (a duplicate, or a value that is too long) shows under its input.

### Companies

- **Shows:** the Tier 1 list, the size switches (big companies, large nonprofits, mid-size and small), and the blocklist.
  - The big-companies switch names the size of Zelverra's built-in list of large employers; the large-nonprofits switch names the size of its list of large nonprofit employers, such as health systems and charities.
  - The same summary as Rules: how many postings show and how many are hidden by company choices.
- **Actions:**
  - Add or remove Tier 1 and blocked companies, and flip any switch.
  - When adding, suggest company names already seen in postings as the user types. Each suggestion shows how many postings it has and its current tier. Free text is allowed.
  - Adding a company that is on the other list moves it there, and the toast says so.
  - Removing a company uses the confirm dialog.
- **States:**
  - Loading skeleton, and error with retry.
  - Empty lists explain themselves (for example, "No Tier 1 companies yet: add the employers you most want to work for").
  - Tier 1 companies always pass the switches; blocked companies never show.

### Sources

- **Shows:** the sources the user added, grouped as company boards, aggregators and feeds. Each has an on or off switch, its health (working, failing with its last error, not checked yet, or off), when it was last checked and how many postings it returned, and key fields where the source needs a key. A saved key is never shown: only that one is saved.
- **Actions:** add a source (pick a type, then fill the fields that type asks for, such as company name and board name for a company board), edit or remove it, enable or disable it, save or clear its key, retry one source, and check all sources now.
- **States:** a failing source shows its name and error here and in the shared failure banner.
- **Private feed addresses:** the part of a feed's address after "?" (often a private token) is kept in the system's credential store and never shown. When `Source.privateParts` names a field, the screen shows that address without its private part, plus a short note under the field: the private part is saved, editing the address as shown keeps it, and pasting a full address replaces it.

### AI providers and router

- **Shows:**
  - The ranked list of slots. Each slot shows its provider name (`Slot.provider`, e.g. "Gemini (Google)"; for any other address, its adapter), model name, base URL, and local or cloud.
  - Its result on the check set (the labelled sample postings shipped with the app): not checked yet, checking, or passed or failed with its score against the pass mark.
  - Its status: available, cooling down with a countdown, key refused, or not checked. Its last error, if any.
  - Above the list, which slot is in use now and how many postings are waiting to be read.
  - The local model's slot (`Slot.managed`), when local models are on. It is created first in the list, since the local model is the default when the computer meets the minimum, and shows a "Local model" badge. It can't be edited or removed here: in place of Edit and Remove it links to the Local model screen, where it is turned off. (The backend refuses `UpdateSlot` and `RemoveSlot` on it with "This slot belongs to the local model. Turn it off on the Local model screen.") It can be reordered and its check set run again like any other slot.
- **Actions:**
  - Reorder slots by dragging, with up and down buttons for the keyboard.
  - Add a slot (phase 8): first pick a provider from `RouterService.ListProviderPresets()`, shown as a list with each one's name and, where `freeTier` is true, a quiet "Free tier" label.
    - Picking one fills in the adapter and base URL, and shows a "Get an API key" external link to `keyUrl` when `needsKey` is true. "Other (OpenAI-compatible)" (`custom`) leaves the base URL for the user to type; Ollama needs no key.
    - Once a key is entered (or none is needed), the model field lists the provider's own models from `ListProviderModels`, with a filter box. If that fails (`ErrModelList`), the field becomes a plain text box and the error shows under it.
    - The user can still change the base URL and model by hand; the preset only fills them in.
  - Edit a slot: the same provider list as Add, with the slot's provider picked (matched by adapter and base URL; "Other (OpenAI-compatible)" when none matches). Picking another provider fills in the adapter and base URL, as in Add. A blank key keeps the saved one, unless the edit changes the adapter or the base URL's scheme, host or port. Then the saved key is removed rather than sent to the new address, and the form says so under the key field.
  - Run the check set again, and remove a slot (not the local model's slot).
  - Key fields are masked and never shown again after saving.
  - The base URL must be https, except http to localhost for a model on this computer; the backend's error says so.
- **States:** a new or edited slot runs the check set in the background. The slot updates when `router:slot` fires, and so does the line above the list (which slot is in use now, how many postings are waiting). Only slots that passed are used.

### Local model

- **Shows:** `GetLocalModel` returns one view, and `localmodel:changed` sends it again on every change of state or download progress.
  - The hardware check: memory, GPU memory (each GPU found, or none), processor and cores, and free disk space, with when it ran. `RecheckHardware` runs it again.
  - The tier the computer falls in (below the minimum, small, or standard) and the model matched to it: its label, download size, and whether it runs on the GPU or the processor.
  - Where Ollama comes from: none yet, the user's own (Zelverra only adds and removes its own model there), or Zelverra's private copy.
- **Actions:**
  - Turn local models on (`TurnOn`). With the user's own Ollama running, the model download starts at once.
  - Approve installing Ollama. When Ollama is missing, `TurnOn(false)` comes back in `needs_approval`, and the screen asks before anything downloads. The approval names Ollama's download size and says that it installs only inside Zelverra's folder, needs no admin rights, and runs only while Zelverra runs. Approving calls `TurnOn(true)`.
  - Watch the progress bar, first for Ollama (`downloading_ollama`), then for the model (`downloading_model`), each with bytes done of the total. Cancel (`CancelInstall`) stops either download and returns to off.
  - Remove the model (`Remove`) with the confirm dialog. It names the model and, when Ollama is Zelverra's private copy, says the copy goes too.
- **States:**
  - `off`, `needs_approval`, `downloading_ollama`, `downloading_model`, `ready` (the model fills an AI slot, shown first in AI providers and router with a "Local model" badge), `failed` (the error in plain words, and a button to try again), and `removing`.
  - `failed` also covers app start: if the model lives in the user's own Ollama and it isn't running, the error says "Your Ollama isn't running. Start it, or remove the local model and turn it on again to use Zelverra's own copy." `CancelInstall` from `failed` returns to off and deletes what the try left (the private copy included).
  - Below the minimum, local models are switched off and the screen lists each part that fell short, in the backend's words (for example, "This computer has 6 GB of memory; local models need 8 GB."). Zelverra uses free cloud models instead.

### Tracking and data settings

- **Shows:** the ghost age threshold (`GetGhostAgeDays`): 30, 60 or 90 days, or "Let Zelverra choose", which shows the tuned value (`tunedDays`; 60 until 30 postings have closed, then tuned from how long they stayed open). The no-response window (default 21 days, 14 to 30), and a "Remove all my data" button.
- **Actions:** change either setting; a chosen threshold always overrides the tuned one (`SetGhostAgeDays` with 30, 60 or 90, or 0 for "Let Zelverra choose"). "Remove all my data" deletes the database and every stored key and account secret, after a confirm dialog that names what goes.

### Personal-data screens

These five screens show the user's own details. OpenCode builds them against fake data from stub services.

#### First-run resume import

- **Shows:** a file picker for the resume and cover letters (PDF, .docx, .txt or .md), then the fields pulled from them for the user to review and correct.
- **Actions:** import files, correct fields, and confirm.
- **States:** with a local model, fields fill automatically. Without one, the screen offers the cloud opt-in. With neither, it shows the resume's plain text and explains that the copy panel will use it.

#### Cloud opt-in warning

- **Shows:** a clear warning that personal data will leave the computer and go to the named cloud model.
- **Actions:** opt in or decline. Declining is the default.

#### Fact bank editor

- **Shows:** experience, projects, skills and contact details.
- **Actions:** add, edit and delete entries.

#### Copy panel

- **Shows:** fact bank fields beside a posting on posting detail (phase 4) and beside a job in the tracker (phase 5), or the resume's plain text when there is no fact bank.
- **Actions:** copy any field with one click. The panel never fills a form.

#### Alerts settings

- **Shows:** `AlertService.GetAlerts()`, and `alerts:changed` sends the view again on every change.
  - `status`: no email account yet, off, on, or failing (on, but the last send failed, with `lastError`).
  - The saved account (`email`): provider, server, the address it sends from (`username`) and the address alerts go to (`to`). The app password is never shown; `hasPassword` says one is saved.
  - Which matches send an instant alert: a Tier 1 company that passes every rule, with nothing waiting in the review queue, not ghost-flagged, and at most one of the posting's skills missing. At most 5 instant alerts go out an hour; matches over that go in the next digest. Every other match goes in the daily digest.
  - The digest time (`digestTime`, default 08:00), when the next digest is due (`nextDigestAt`), and how many postings are waiting for it (`waitingForDigest`). A note says Zelverra sends only while it is open, and a missed digest goes out on the next start.
  - When the last alert or test went out (`lastSentAt`).
- **Actions:**
  - Pick an email provider from `ListEmailPresets()` (Gmail, Yahoo Mail, iCloud Mail, Other). Each shows its `note` and a "How to make an app password" external link to `helpUrl`. Other asks for the server, port and security (TLS or STARTTLS; never unencrypted).
  - Enter the email address and the app password, and optionally a different address to send alerts to. `SaveEmail` saves without sending; a blank password on a later save keeps the saved one. Errors show under the field they are about.
  - Send a test email (`SendTestEmail`); the result shows as the last sent time or the error.
  - Turn alerts on or off (`SetAlertsOn`). Turning them on asks for confirmation first and needs a saved account.
  - Set the digest time (`SetDigestTime`, 24-hour "HH:MM").
  - Remove the email account (`RemoveEmail`), with a confirm dialog; this turns alerts off.
- **States:** loading, no account yet (the form, with alerts off), failing (the error, with Send test email to try again).

## Shared components

Built once and reused on every screen, so the same thing always looks the same.

| Component | What it shows | Used on |
| --- | --- | --- |
| Status chip | One of the 10 statuses, coloured as in Look and feel | Postings list, detail, tracker, home |
| Ghost and evergreen labels | A ghost flag with its score, or an evergreen label; visually distinct from status chips | Postings list, detail, ghost and evergreen lists |
| Source failure banner | Source name and error, with a link to the Sources screen. Stays until the source recovers or is turned off | Top of every screen |
| Slot status badge | Available, cooling down with a countdown, key refused, or not checked | Home, AI providers and router |
| External link | Opens in the user's default browser through `SystemService.OpenURL`, never inside the app window. Right-click opens a small menu: Open in browser, Copy link. Copying shows "Link copied" and closes the menu. If no browser opens, a toast says so and offers Copy link | Anywhere a posting or apply URL appears |
| Loading state | A skeleton of the screen's layout | Every screen |
| Empty state | One sentence saying why it is empty and the one action that fills it | Every list |
| Error state | What failed in plain words and a retry button | Every screen |
| Confirm dialog | Names what will be removed before it goes | Removing a rule, a slot, a source key, the local model, the email account, or all of the user's data |
