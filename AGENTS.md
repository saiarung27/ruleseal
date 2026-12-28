# Rules for coding agents

ruleseal is a Go command-line tool. Read `CONTRIBUTING.md` and `docs/how-it-works.md` first.

- Run `scripts/lint.sh` and `go test -short ./...` before you say that something works.
- A bug fix MUST start with a test that fails without it. Test the real program, not a stand-in.
- NEVER weaken, skip or delete a test to make a check pass.
- NEVER add a network call, a server, an account or an AI model to the program.
- NEVER add a dependency without asking a person.
- An ordinary commit must never be stopped by ruleseal, and no text may ever be lost.
- When behavior changes, update `README.md`, `docs/faq.md` and `docs/limits.md` in the same change.
- Write for people who are new to this: short sentences and common words.
