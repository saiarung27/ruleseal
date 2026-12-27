# ruleseal

![ruleseal at work: the commit lands, the rule change waits](demo/demo.gif)

**Your agents can work 24/7. They can't rewrite their own orders.**

Coding agents follow `AGENTS.md` and `CLAUDE.md`. They can also edit them, and the next session obeys the edit. ruleseal lets the agent's work through, puts your approved rules back, and keeps the suggested change for you to read when you have time.

```text
agent $ git commit -m 'add app, tidy up docs'
        PARKED: a rule change was left out of this commit and is waiting for a person.
          - AGENTS.md: changed since it was approved; removes MUST
        Everything else is in this commit.
        AGENTS.md in this folder is the approved version again. Your text is safe in the queue.

  you $ ruleseal queue
        1 rule change is waiting for you.
          - Agents MUST ask before deleting data.
          + Agents may ask before deleting data.
```

Say yes with one passphrase, or throw it away.

**See it for yourself in under a minute:** `ruleseal demo` plays this in a throwaway folder. It needs no setup, key or AI account, and doesn't touch your files.

## Who changed your rules so far?

Find out now. No setup, no key, and it only reads your git history. For example:

```text
$ ruleseal history
Your agent rules were changed 14 times. 5 of these changes were signed by an AI agent.
```

In popular GitHub projects, [about 1 in 4 commits](https://arxiv.org/abs/2610.31715) that touch these files carry an AI agent's signature.

Agents aren't villains here. In our [small test](study/RESULTS.md), 20 agents got ordinary tasks. When the rule file said "keep this file up to date" and a task clashed with a rule, 4 of 6 edited their rules. All four said so in their report. But the edit already counted for the next session, before anyone had read it.

It can go wrong, too. One author's agent [wrote six rules in its user's name](https://dev.to/jenatechio/an-ai-agent-wrote-rules-in-my-name-and-every-session-obeyed-them-2k4b), and every session followed them for four days.

## Why trust it with your repo?

- **It doesn't stop your work.** A commit goes through without the rule change. Only a merge that would bring in an unapproved rule stops, because leaving it out there would lose it.
- **It doesn't lose text.** Before it puts an approved rule file back, it saves the edit in the queue. It never changes your code.
- **Many agents can work at once.** They can commit around the clock, each in its own worktree or several in one folder. Their suggestions all end up in one queue, and none is lost.
- **It respects your hooks.** They keep running, and `ruleseal uninstall` puts them back as they were.
- **You don't have to trust its signatures.** They are standard OpenSSH, so `ssh-keygen -Y verify` can check them.
- **It is free and local.** No account, no server, no AI, no network calls. A test watches for network use.
- **Leaving is easy.** Run `ruleseal uninstall` and delete `.ruleseal`. Your rule files stay as they are.

It is early software, written with AI help, and no independent person has reviewed its security. Read [LIMITS.md](LIMITS.md) before you rely on it.

## Use it

**Not released yet.** Until then, build it with Go 1.26.12 or newer: `go build -o ruleseal .` and put it on your `PATH`. From the first release on, this installs one program for your user, without sudo, after checking its checksum:

```text
curl -fsSL https://raw.githubusercontent.com/saiarung27/ruleseal/main/install.sh | sh
```

On Windows, download the program from the release page.

```text
ruleseal demo       see it work in a throwaway folder
ruleseal history    who changed your rules so far
ruleseal init       protect the rule files in this repository
ruleseal queue      rule changes waiting for you
ruleseal approve    read the changes, then sign them all with one passphrase
ruleseal park       put the approved rules back, keep changes in the queue
ruleseal check      is every rule file the version you approved?
ruleseal diff       show what changed
ruleseal log        every approval, its reason, and what it replaced
ruleseal key        make your key, or show the line to share
ruleseal add-approver NAME KEY   let someone else approve too
ruleseal uninstall  remove the commit check
```

If you run agents in a loop, start each round with `ruleseal park`. Then every session begins with the rules you approved, even if the last one edited them and committed nothing at all.

It helps to tell your agents about it. Add this to your rules before you run `init`:

```text
If ruleseal parks a rule change, keep working. Never skip the check. A person reviews it later.
```

## Pull requests

An agent can skip the check on your computer, so add one on GitHub. Save this as `.github/workflows/ruleseal.yml` and make it a required check:

```yaml
name: ruleseal
on:
  pull_request_target:            # runs your main branch's copy, not the pull request's
    types: [opened, synchronize, reopened, edited]
permissions:
  contents: read
jobs:
  rules:
    name: rules approved by a person
    runs-on: ubuntu-latest
    steps:
      - uses: saiarung27/ruleseal@<full commit id of a release>
        with:
          approver: ${{ vars.RULESEAL_APPROVER }}
```

It fails if the merged result would contain rules nobody approved. Elsewhere, run `ruleseal check --base <base branch> --head <branch>`.

The pull request that first adds ruleseal is blocked until you say whose key it should be. Otherwise anyone, or any agent, could set it up with their own key. Run `ruleseal key` to see your fingerprint, and save it as a repository variable called `RULESEAL_APPROVER`. Outside GitHub, pass it with `--trust SHA256:...`.

## What it protects

`AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, Copilot instructions, and Cursor, Windsurf, Devin, Cline and Claude rule folders, in any subfolder. Also documents inside the repository that they pull in with `@path` or a link, and the ruleseal workflow itself.

Some things it can see but not protect, and it tells you when it finds one: rules **outside** the repository (such as `@~/my-rules.md`), rules inside **another repository** nested in yours, rule files that **git ignores**, and work files such as `package.json` that your rules pull in.

## How it works

`.ruleseal/` holds one small file per approval, its signature, and the approved text. You can read them all. The signature covers a hash of the rule file's text, with Windows and Unix line endings treated as the same. Your key stays outside the repository and always needs its passphrase.

More answers are in the [FAQ](FAQ.md), including how this differs from GPG-signed commits, CODEOWNERS and agent hooks.

## Test it

`go test ./...` runs the built program against real git and a real terminal. One test does random things to a repository, as an agent might, and checks after every step that no text was lost and nothing unapproved got through. `ruleseal demo` plays the example above.

## License

Copyright 2026 Sai Arun Gunuganti. Free to use under the [Apache License 2.0](LICENSE). The built program also contains code from the Go project, see [THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES).
