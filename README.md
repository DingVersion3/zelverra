# Zelverra

A local-only desktop app for job hunting. It watches the job boards you pick, filters postings by your rules, flags ghost jobs, and prepares everything you need to apply. You still submit every application yourself.

Runs on Windows and Linux. There's no account and no server: your data never leaves your computer.

## Motivation

Job hunting means checking the same boards every day, reading postings that turn out to be wrong for you, and retyping the same details into every form. Many listings are ghost jobs that were never going to hire. Most tools that help also upload your resume and search history to someone else's server.

Zelverra does the repetitive part on your own machine:

- It checks the boards for you.
- It drops what doesn't fit, and asks you when it can't tell.
- It keeps your details ready to paste into forms.

It never applies for you. You stay in control of what gets sent.

Built as a [Boot.dev](https://www.boot.dev) capstone project.

## Quick Start

You need Go 1.26, Node.js 26 and the [Wails v3](https://v3.wails.io) CLI (`wails3`, v3.1.0). Linux also needs `pkg-config libgtk-4-dev libwebkitgtk-6.0-dev`.

```bash
git clone https://github.com/DingVersion3/zelverra.git
cd zelverra
npm --prefix frontend install
wails3 build
```

The app is built into `bin/`. Start it, and a five-step setup walks you through the rest.

## Usage

**First start:** setup takes a few minutes.

1. **Rules:** the titles, seniority, locations and keywords you want. This step is required.
2. **Sources:** the company job boards to watch (Greenhouse, Lever, Ashby, SmartRecruiters), plus USAJOBS and job feeds.
3. **AI:** a local model that Zelverra installs and runs on your GPU, or a cloud provider. Cloud options: ChatGPT, Claude, Gemini, Grok, Mistral, DeepSeek, Meta, Groq, OpenRouter, or any OpenAI-compatible address.
4. **Resume import:** PDF, Word or text, read into a fact bank you can edit.
5. **Alerts:** email for strong matches, sent from your own account with an app password.

You can skip every step but Rules and change any of them later in Settings.

**Day to day:**

- **Home:** new matches, questions waiting, and your application counts.
- **Postings:** everything that passed your rules. A hidden posting says which rule hid it.
- **Review queue:** questions about anything unclear, such as an odd shift pattern. Your answer becomes a rule.
- **Tracker:** move applications from shortlisted to applied, interviewing, offer, rejected or no response.
- **Copy panel** on a posting: your details, laid out ready to paste into the application form.
- **Ghost and evergreen:** postings that look fake or permanently open, kept out of your way.

Zelverra keeps running in the system tray, and alerts go out even when the window is closed.

**Your data:**

- **Where it's stored:** `~/.config/Zelverra` on Linux and `%APPDATA%\Zelverra` on Windows.
- **Encryption:** personal data is encrypted. Keys and passwords live in the OS credential store.
- **Cloud models:** your personal details go to a cloud model only if you opt in.
- **Removing it:** Settings → Tracking and data → **Remove all my data** deletes everything.

## Contributing

Issues and pull requests are welcome. Read [AGENTS.md](AGENTS.md) first: it holds the project rules.

```bash
wails3 dev                             # run with hot reload
scripts/check.sh                       # every CI check: run before each push
go test ./internal/...                 # backend tests
sqlc generate                          # after changing internal/db/queries or migrations
wails3 task common:generate:bindings   # after changing a service in internal/services
```

- **Where things live:**
  - The backend is Go in `internal/`, and the services the frontend calls are in `internal/services/`.
  - The frontend is React, TypeScript and Vite in `frontend/`. It reaches the backend only through the generated bindings, and follows [docs/frontend-spec.md](docs/frontend-spec.md).
- **Tests:** every service method needs a test, and tests use made-up people only.
- **What never gets committed:** API keys, `.env` files, databases, resumes or real personal data. The repo is public, and CI runs a secret scan.

## License

[MIT](LICENSE)
