# Zelverra

Zelverra is a desktop app for job hunting. It checks the job boards you choose, keeps the postings that match your rules, asks you about anything it can't decide, and gets everything ready for you to apply. You always submit applications yourself.

It runs only on your computer. There's no account and no server: your data stays on your machine.

Zelverra is complete. It was built as a [Boot.dev](https://www.boot.dev) capstone project.

## What it does

- **Finds postings** from the public job-board APIs of the companies you add (Greenhouse, Lever, Ashby and SmartRecruiters), plus USAJOBS and plain job feeds. It checks them on a schedule at a polite rate. It doesn't scrape, and it doesn't use LinkedIn or Indeed.
- **Applies your rules:** title words, seniority, work mode and location, keywords, and company lists (Tier 1 companies, big companies, nonprofits, blocked companies). A hidden posting says which rule hid it.
- **Reads each posting with an AI model** to pull out salary, skills, years of experience and more. When something is unclear, such as an unusual shift or a vague requirement, it asks you in the review queue and remembers your answer as a rule.
- **Flags ghost jobs and evergreen postings.** Ghost jobs are postings that stay up with no real opening behind them, and move to their own list. Evergreen postings are "always hiring" listings, kept but ranked lower.
- **Tracks your applications** from shortlisted to applied, interviewing, offer, rejected or no response.
- **Prepares applications:**
  - Import your resume (PDF, Word or text) into a fact bank you can review and edit.
  - A copy panel lays out your details ready to paste into application forms.
- **Sends email alerts:**
  - an instant alert for a near-perfect match at a Tier 1 company (at most 5 an hour);
  - a daily digest of everything else, at a time you choose.
- **Runs quietly in the system tray** and walks you through a five-step setup on first start.

## AI models

Zelverra reads postings with a local model by default and can use cloud providers too.

- **Local model:**
  - Zelverra checks your hardware and runs Qwen 3.5 4B through [Ollama](https://ollama.com), on your GPU when you have one.
  - It can use an Ollama you already run, or download its own private copy after asking you first. That copy runs only while Zelverra runs, and removing the model deletes it.
- **Cloud providers:**
  - ChatGPT, Claude, Gemini, Grok, Mistral, DeepSeek, Meta, Groq, OpenRouter, or any OpenAI-compatible address.
  - Pick a provider, paste a key, and choose from its live model list.
  - Each model must pass a built-in check set of sample postings before Zelverra uses it.
  - You rank your providers. When one hits a limit or fails, it rests and the next one takes over.

## Privacy and security

- **On your computer only:** all data is stored locally in SQLite.
  - Linux: `~/.config/Zelverra`
  - Windows: `%APPDATA%\Zelverra`
- **Personal data is encrypted.** That covers your resume, fact bank and imported files, encrypted with a key kept in the OS credential store.
- **Secrets stay in the credential store.** API keys and the email app password live there too, never in plain text, and are never shown again after saving.
- **Cloud models are opt-in for personal data.** Your personal details go to a cloud model only if you agree to it. Job postings are public data.
- **Alerts carry only public job information:** title, company, place, salary and link. Email is always sent over TLS.
- **Remove all my data** deletes everything Zelverra stored, including its keys.

## Platforms

Windows and Linux. There are no prebuilt downloads: build it from source as below.

## Building from source

You need:

- Go 1.26
- Node.js 26
- The [Wails v3](https://v3.wails.io) CLI, `wails3`, matching the version in `go.mod` (v3.1.0)
- On Linux: `pkg-config libgtk-4-dev libwebkitgtk-6.0-dev`

Then build it:

```bash
npm --prefix frontend install
wails3 build          # production build into bin/
```

Or run it with hot reload:

```bash
wails3 dev
```

## Development

```bash
scripts/check.sh                       # every CI check
go test ./internal/...                 # backend tests
npm --prefix frontend run build        # type-check and build the frontend
sqlc generate                          # after changing internal/db/queries or migrations
wails3 task common:generate:bindings   # after changing a service in internal/services
```

**Project layout:**

- `internal/`: the Go backend. Services the frontend calls are in `internal/services/`.
- `internal/db/`: SQLite through the pure-Go `modernc.org/sqlite`, with goose migrations and sqlc queries.
- `frontend/`: React, TypeScript and Vite, styled with Tailwind CSS and shadcn/ui.
- `docs/frontend-spec.md`: the spec for every screen.

## How it was built

Zelverra was built in nine phases, each merged as one pull request after review:

0. Setup
1. Postings
2. Rules
3. AI
4. Personal data
5. Review queue and tracker
6. Ghost jobs and the tray
7. Local models
8. Alerts, first-run setup and named providers

The work was split between two AI coding agents and a human reviewer:

- **Claude Code** (Claude Opus) built the Go backend, wrote the frontend tickets and reviewed every pull request.
- **OpenCode,** running DeepSeek V4.1 Flash, built the frontend.
- **DingVersion3** reviewed and approved every phase.

Every phase after setup ended with a security pass: OWASP reviews of the backend and frontend, fuzz tests, and dependency vulnerability scans. `AGENTS.md` holds the rules both agents followed.

## License

[MIT](LICENSE)
