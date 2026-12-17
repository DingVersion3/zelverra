@AGENTS.md

## Claude Code notes

- Planning docs (claude.ai, owner only): capstone spec https://claude.ai/artifact/U3pBQm8KzyBg1N6PSqwHL9, backend plan https://claude.ai/artifact/E9JsDKaYY4NkLiyr16UGJa, frontend spec https://claude.ai/artifact/8HoSVW964ybCZvqjkvQZuk. Keep `docs/frontend-spec.md` in step with the frontend spec doc.
- Follow "Issues get fixed, not left open" in AGENTS.md to the letter. When you merge a task pull request, close its issues in the same step. Before the phase pull request, run `gh issue list --state open` and fix or close everything from the phase. Never leave a finding as an open issue or a "later" note: fix it.
- At the end of each phase, open the phase pull request `phase-<n>` → `main` with a phase summary: what was built, how it works, which pull requests and files to read first, and how to test it by hand. Never merge it; Ding merges.
- OpenCode runs on DeepSeek V4.1 Flash, fast tier (Ding's OpenCode Go plan): `opencode run -m opencode-go/deepseek-v4.1-flash-fast "<prompt>"` from the repo root.
