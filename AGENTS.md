# AGENTS.md

Shared rules for every coding agent on Zelverra (OpenCode and Claude Code). Read this file before each task.

## The project

Zelverra is a local-only desktop app that finds jobs matching the user's rules, asks about anything ambiguous, and prepares everything needed to apply. The user always submits applications themselves. No accounts, no server: all data stays on the user's computer.

- **Backend:** Go, in `internal/`. Services the frontend calls live in `internal/services/`.
- **Frontend:** React + TypeScript + Vite, in `frontend/`.
- **Desktop shell:** Wails v3 (`main.go`, `build/`). Builds for Windows and Linux only.
- **Database:** SQLite (pure-Go `modernc.org/sqlite`), migrations with goose in `internal/db/migrations/`, queries with sqlc in `internal/db/queries/` generating `internal/db/store/`.
- **Secrets:** the OS credential store via `internal/secrets`; never in plain text anywhere.

## Who does what

- **Claude Code:** the whole Go backend, service contracts, GitHub issues for frontend work, and review of OpenCode's pull requests.
- **OpenCode:** every frontend screen, following `docs/frontend-spec.md`.
- **Ding (the owner):** reviews and approves everything. A phase is done only when Ding merges its phase pull request.

## How work moves

1. Each phase has a branch `phase-<n>`. Each task gets a branch off it named `<n>-<topic>` (for example `0-app-shell`) and comes back as a pull request **into `phase-<n>`**, never into `main`.
2. Backend contracts land first: Go service methods with stub data, plus generated TypeScript bindings in `frontend/bindings/`.
3. Frontend work starts from a GitHub issue labelled `frontend` that names the service, the spec section, the states to cover and what done means.
4. Pull request descriptions list what was built and any open questions. Frontend work is checked in light and dark screenshots, which are shared with Ding directly. Screenshots never go on GitHub: not in pull requests, comments, issues or any branch.
5. A contract change goes in the pull request description and the affected issue is updated.

## Issues get fixed, not left open

Ding has asked for this more than once. It is not optional.

- **If you find a problem, fix it.** A bug, a review finding, a failing check or anything else you notice gets fixed in the phase where it was found. Do not file an issue and leave it there, and do not leave it as a note for later. The only exception is something Ding has explicitly agreed to move to a later phase.
- **An issue is closed the moment its work merges.** Closing keywords (`closes #N`) only work for pull requests into `main`, so they do nothing in a pull request into `phase-<n>`. Whoever merges a task pull request closes its issues right then, with `gh issue close <N> --comment "Done in #<PR>."`.
- **A phase is not finished while it has open issues.** Before the phase pull request is opened, `gh issue list --state open --label phase-<n>` must be empty, and so must any other issue opened during the phase. Fix or close every one first.

## Commands

```bash
scripts/check.sh                       # every CI check; run it before each push
go test ./internal/...                 # backend tests
go test -tags localmodel_e2e -v -timeout 40m ./internal/localmodel/e2e  # real local model install, extract, remove (downloads ~3 GB)
sqlc generate                          # after changing internal/db/queries or migrations
wails3 task common:generate:bindings   # after changing a service in internal/services
npm --prefix frontend run build        # type-check and build the frontend
wails3 dev                             # run the app with hot reload
wails3 build                           # production build into bin/
```

Linux development needs `pkg-config libgtk-4-dev libwebkitgtk-6.0-dev`.

## Frontend rules (OpenCode)

The full spec is `docs/frontend-spec.md`: look and feel, every screen, shared components.

**Must**

- Call the backend only through the generated bindings in `frontend/bindings/`, and use the generated types for all data.
- Build against the backend's stub data when logic is not ready; never invent data shapes.
- Give every screen loading, empty and error states, and show the source failure banner wherever a source is failing.
- Follow the Look and feel section: shadcn/ui, Tailwind CSS with CSS-variable themes, Lucide icons, Inter bundled locally, zinc neutrals with an indigo accent, light and dark themes.
- Meet WCAG AA contrast in both themes; keep every control reachable by keyboard; give icons a text label.

**Must not**

- Use real personal data, store or cache it in the frontend, or write it to the console.
- Make network calls, call AI models, load fonts or scripts from a CDN, or embed a browser view. External links open in the system browser.
- Decide whether a job fits, filter postings, or compute statuses or ghost scores in the frontend.
- Show a saved API key, or log keys or user data.
- Add a dependency outside the chosen component library, styling method and icon set without asking in the pull request.
- Edit Go code, migrations, `frontend/bindings/` (generated) or CI workflows.

## Backend rules (Claude Code)

- Every service method gets a test. Run `go vet` and `go test ./internal/...` before opening a pull request.
- Wrap errors with context (`fmt.Errorf("...: %w", err)`); never fail silently.
- Personal-data tests use made-up people only.
- Never log secrets or personal data.

## Never commit

API keys, `.env` files, SQLite databases, imported resumes, or any real personal data. The repo is public, and CI runs a secret scan on every push.
