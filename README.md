<h1 align="center">ruleseal</h1>

<p align="center"><b>Your agents can work 24/7. They can't rewrite their own orders.</b></p>

<p align="center">
  <a href="https://github.com/saiarung27/ruleseal/actions/workflows/ci.yml"><img alt="ci" src="https://github.com/saiarung27/ruleseal/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/saiarung27/ruleseal/actions/workflows/security.yml"><img alt="security" src="https://github.com/saiarung27/ruleseal/actions/workflows/security.yml/badge.svg?branch=main"></a>
  <a href="LICENSE"><img alt="License: Apache 2.0" src="https://img.shields.io/badge/license-Apache--2.0-blue"></a>
</p>

<p align="center">
  <a href="#quick-start">Quick start</a> ·
  <a href="#check-pull-requests">Pull requests</a> ·
  <a href="docs/faq.md">FAQ</a> ·
  <a href="docs/how-it-works.md">How it works</a> ·
  <a href="docs/limits.md">Limits</a> ·
  <a href="CONTRIBUTING.md">Contributing</a>
</p>

> **Status: early software.** ruleseal is tested on Linux, macOS and Windows, but no independent person has reviewed its security yet. Read [what it does not do](docs/limits.md) and the [full status](#status) before you rely on it.

![ruleseal at work: the commit lands, the rule change waits](docs/demo/demo.gif)

Coding agents follow `AGENTS.md` and `CLAUDE.md`. They can also edit them, and the next session obeys the edit, often before anyone has read it. ruleseal lets the agent's work through, puts your approved rules back, and keeps the suggested change until you decide.

- **Work never waits.** A commit goes through without the rule change. The change goes into a queue.
- **Only a person can approve.** Each approval is signed with a key that needs your passphrase. An agent can suggest, not sign.
- **No text gets lost.** An edit is saved before the approved version is put back, also when many agents work at once.
- **Free and local.** One program. No account, no server, no AI, no network calls.
- **Easy to check, easy to leave.** Signatures are standard OpenSSH, so `ssh-keygen` can verify them. `ruleseal uninstall` puts your hooks back.

## Quick start

> [!NOTE]
> There is no release yet, so there is nothing to download. Until the first release is out, build ruleseal with Go 1.26.12 or newer:
> `go install github.com/saiarung27/ruleseal/cmd/ruleseal@main`

**Once the first release is out**, install on macOS or Linux. This needs no sudo, and checks the download against its checksum:

```sh
curl -fsSL https://raw.githubusercontent.com/saiarung27/ruleseal/main/install.sh | sh
```

On Windows, once the first release is out, download the program from the [release page](https://github.com/saiarung27/ruleseal/releases).

**Look around** first. Neither command needs any setup or changes your files:

```sh
ruleseal demo       # see it work, in a throwaway folder
ruleseal history    # who changed your rules so far, you or an agent?
```

**Protect your rules.** In your repository:

```sh
ruleseal init       # approve today's rules and add the commit check
git add -A && git commit -m "Protect agent rules"
```

From now on, this happens when an agent changes a rule:

```text
agent $ git commit -m 'add app, tidy up docs'
        PARKED: a rule change was left out of this commit and is waiting for a person.
          - AGENTS.md: changed since it was approved; removes MUST
        Everything else is in this commit.

  you $ ruleseal queue
        1 rule change is waiting for you.
          - Agents MUST ask before deleting data.
          + Agents may ask before deleting data.
```

`ruleseal approve` accepts it with your passphrase. `ruleseal queue drop ID` throws it away.

**Running agents in a loop?** Start each round with `ruleseal park`. Then every session begins with the rules you approved, even if the last one never committed.

<details>
<summary><b>All commands</b></summary>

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

</details>

## Check pull requests

An agent can skip the check on your computer, so the check on GitHub is the real gate. It takes four steps.

**1. Add the workflow.** Save this as `.github/workflows/ruleseal.yml`:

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
      - uses: saiarung27/ruleseal@<full commit id you have reviewed>
        with:
          approver: ${{ vars.RULESEAL_APPROVER }}
```

**2. Say whose key counts.** Run `ruleseal key` and save the fingerprint as a repository variable called `RULESEAL_APPROVER`. Do this before you open the pull request that sets ruleseal up. Otherwise anyone, or any agent, could set it up with their own key.

**3. In a public repository, allow it to run.** Since December 2026, GitHub [blocks this kind of trigger](https://docs.github.com/en/actions/reference/security/securely-using-pull_request_target) in public repositories until you allow it. It is dangerous in workflows that run code from a pull request. This one only reads the files.

1. Open **Settings → Actions → Policies** and click **New policy**.
2. Name it `ruleseal` and set **Enforcement** to **Active**. It starts as Disabled.
3. Under **Target workflows**, choose **Add target → Include by pattern** and enter `.github/workflows/ruleseal.yml`.
4. Tick **Restrict events**. This selects every event, so click **Deselect all**, and then add only `pull_request_target`.
5. Click **Create**.

**4. Make it required.** Protect your main branch and require the check called **rules approved by a person**.

It fails if the merged result would contain rules nobody approved.

On other systems, run `ruleseal check --base <base branch> --head <branch>`, with `--trust SHA256:...` for your fingerprint.

## What it protects

`AGENTS.md`, `CLAUDE.md`, `GEMINI.md`, Copilot instructions, and the rule folders of Cursor, Windsurf, Devin, Cline and Claude, in any subfolder. Also documents in the repository that they pull in with `@path` or a link, and the ruleseal workflow itself.

It tells you about rules it can see but not protect: rules **outside** the repository (such as `@~/my-rules.md`), in **another repository** inside yours, in files that **git ignores**, and work files such as `package.json` that your rules pull in.

## Is this a real problem?

In popular GitHub projects, [about 1 in 4 commits](https://arxiv.org/abs/2610.31715) that touch these files carry an AI agent's signature. Nobody knows how many of those a person asked for.

In our own [small test](docs/study/RESULTS.md) with 20 agents, the rule file sometimes said "keep this file up to date" while a task clashed with a rule. In 4 of those 6 runs the agent edited its rules. All four said so in their report, but the next session would have followed the edit before anyone read it.

One author's agent [wrote six rules in its user's name](https://dev.to/jenatechio/an-ai-agent-wrote-rules-in-my-name-and-every-session-obeyed-them-2k4b), and every session followed them for four days.

## Status

ruleseal is early software, written with AI help. Every change is tested on Linux, macOS and Windows against real git. No independent person has reviewed its security yet. Please read [what it does not do](docs/limits.md) before you rely on it.

Each release will come with signed proof of where it was built. To check a download:

```sh
gh attestation verify ruleseal-linux-amd64 --repo saiarung27/ruleseal
```

## Get involved

- **Something is wrong, or you have an idea?** [Open an issue](https://github.com/saiarung27/ruleseal/issues/new/choose).
- **You found a security problem?** [Report it privately](SECURITY.md).
- **You want to help?** The [contributing guide](CONTRIBUTING.md) gets you from clone to a tested change in a few minutes.

## License

[Apache License 2.0](LICENSE). Copyright 2026 Sai Arun Gunuganti. The built program also contains code from the Go project, see [THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES).
