# ruleseal

**Hands off my rules.** Agents can suggest changes to their rules. Only you can approve them.

Coding agents follow `CLAUDE.md` and `AGENTS.md`. They can also edit those files. One small edit, from "MUST ask" to "may ask", and the rule is gone.

ruleseal seals the rules you approved with your signature. If a rule file changes, the commit is blocked until you read the change and approve it with your passphrase.

```text
$ git commit -am 'tidy up docs'
BLOCKED: rule files changed without a person's approval.
  - AGENTS.md: changed since it was approved
```

It is one program. It needs no account and no server, makes no network calls, and uses no AI.

## Use it

Not released yet. Build it with Go 1.26.12 or newer: `go build -o ruleseal .` and put it on your `PATH`.

```text
ruleseal init       protect the rule files in this repository
ruleseal check      is every rule file the version you approved?
ruleseal diff       show what changed
ruleseal approve    read the change, then sign it with your passphrase
ruleseal log        every approval, its reason, and what it replaced
ruleseal key        make your key, or show the line to share
ruleseal add-approver NAME KEY   let someone else approve too
ruleseal uninstall  remove the commit check and restore your own hooks
```

On a pull request, run `ruleseal check --base <base branch> --head <branch>`. It fails if the merged result would contain rules nobody approved.

The pull request that first adds ruleseal is blocked until you say whose key it should be. Otherwise anyone, or any agent, could set it up with their own key. Run `ruleseal key` to see your fingerprint and pass it with `--trust SHA256:...`. In GitHub Actions, save it as a repository variable called `RULESEAL_APPROVER`.

## What it protects

`AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, Copilot instructions, and Cursor, Windsurf, Devin, Cline and Claude rule folders, in any subfolder. Files and folders inside the repository that they pull in with `@path` or a symlink are protected too.

Two things it can see but not protect: rules that live **outside** the repository (such as `@~/my-rules.md` or `@../shared.md`), and rules inside **another repository** nested in yours, such as a submodule. `check`, `init` and `approve` tell you when they find one.

## How it works

`.ruleseal/` holds one small file per approval, its signature, and the approved text. You can read them all. Signatures use OpenSSH's format, so `ssh-keygen -Y verify` can check them without this program. Your key stays outside the repository and always needs its passphrase.

## Why not just use GPG-signed commits?

Use both. A signed commit shows whose key made the commit. It doesn't show that anyone approved a rule change inside it, and GPG usually remembers your passphrase for a few minutes, so an agent on your computer could sign a commit in that time.

ruleseal signs the exact text of each rule file, shows you the change first, and asks for your passphrase every time. The signing itself is standard OpenSSH, not new cryptography.

More answers are in the [FAQ](FAQ.md). Read [LIMITS.md](LIMITS.md) before you rely on it.

## Test it

`go test ./...` runs the built program against real git and a real terminal. `python3 demo/demo.py ./ruleseal` runs the demo.
