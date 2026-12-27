# ruleseal

**Your agent can work all night. It can't rewrite its own orders while you sleep.**

Coding agents follow `AGENTS.md` and `CLAUDE.md`. They can also edit them. ruleseal lets the agent's work through, holds back its changes to your rules, and shows them to you when you have time.

```text
2:07  $ git commit -m 'add app, tidy up docs'
      PARKED: a rule change was left out of this commit and is waiting for a person.
        - AGENTS.md: changed since it was approved; removes MUST
      Everything else is in this commit.

8:30  $ ruleseal queue
      1 rule change is waiting for you.
        - Agents MUST ask before deleting data.
        + Agents may ask before deleting data.
```

Say yes with one passphrase, or throw it away.

## Does this really happen?

- An agent [deleted the rule that its own change had broken](https://dev.to/aialleyway/the-agent-edited-the-rule-that-made-its-change-wrong-1ch7). No prompt appeared.
- An agent [wrote six rules in its user's name](https://dev.to/jenatechio/an-ai-agent-wrote-rules-in-my-name-and-every-session-obeyed-them-2k4b) and linked them from `AGENTS.md`. Every session followed them for four days.

Both are the authors' own accounts.

## Why trust it with your repo?

- **It never stops your work.** An ordinary commit goes through without the rule change. Only merging or rebasing an unapproved rule stops, because leaving it out there would lose it.
- **It leaves your files and hooks alone.** It doesn't touch the edit in your folder. Your own hook keeps running, and `ruleseal uninstall` puts it back as it was.
- **You don't have to trust its signatures.** They are standard OpenSSH, so `ssh-keygen -Y verify` can check them.
- **It is free and local.** No account, no server, no AI, no network calls. A test watches for network use.
- **Leaving is easy.** Run `ruleseal uninstall` and delete `.ruleseal`. Your rule files stay as they are.

It is early software, written with AI help, and no independent person has reviewed its security. Read [LIMITS.md](LIMITS.md) before you rely on it.

## Use it

Not released yet. Build it with Go 1.26.12 or newer: `go build -o ruleseal .` and put it on your `PATH`.

```text
ruleseal init       protect the rule files in this repository
ruleseal queue      rule changes waiting for you
ruleseal approve    read the changes, then sign them all with one passphrase
ruleseal check      is every rule file the version you approved?
ruleseal diff       show what changed
ruleseal log        every approval, its reason, and what it replaced
ruleseal key        make your key, or show the line to share
ruleseal add-approver NAME KEY   let someone else approve too
ruleseal uninstall  remove the commit check
```

It helps to tell your agents about it. Add this to your rules before you run `init`:

```text
If ruleseal parks a rule change, keep working. Never skip the check. A person reviews it later.
```

## Pull requests

`ruleseal check --base <base branch> --head <branch>` fails if the merged result would contain rules nobody approved. Make it a required check, because an agent can skip the local one. This repository's [workflow](.github/workflows/ruleseal.yml) shows how.

The pull request that first adds ruleseal is blocked until you say whose key it should be. Otherwise anyone, or any agent, could set it up with their own key. Run `ruleseal key` to see your fingerprint and pass it with `--trust SHA256:...`. In GitHub Actions, save it as a repository variable called `RULESEAL_APPROVER`.

## What it protects

`AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, Copilot instructions, and Cursor, Windsurf, Devin, Cline and Claude rule folders, in any subfolder. Also files inside the repository that they pull in with `@path` or a link, and the ruleseal workflow itself.

Two things it can see but not protect: rules that live **outside** the repository (such as `@~/my-rules.md`), and rules inside **another repository** nested in yours, such as a submodule. It tells you when it finds one.

## How it works

`.ruleseal/` holds one small file per approval, its signature, and the approved text. You can read them all. The signature covers a hash of the rule file's text, with Windows and Unix line endings treated as the same. Your key stays outside the repository and always needs its passphrase.

More answers are in the [FAQ](FAQ.md), including how this differs from GPG-signed commits, CODEOWNERS and agent hooks.

## Test it

`go test ./...` runs the built program against real git and a real terminal. `python3 demo/demo.py ./ruleseal` plays the night above.
