# Questions people ask

## The idea

### Why would I need this?

Coding agents read `CLAUDE.md` and `AGENTS.md` as their rules. They can also edit those files. A small change, such as "MUST ask" becoming "may ask", is easy to miss in a large commit, and every agent follows the new version from then on.

### Does it make agents obey my rules?

No. It only makes sure the rules in your repo are the ones you approved. An agent can still ignore a rule.

### Why not just use GPG-signed commits?

Use both. A signed commit shows whose key made the commit. It doesn't show that anyone approved a rule change inside it. GPG also usually remembers your passphrase for a few minutes, so an agent on your computer could sign a commit in that time.

ruleseal ties your signature to the text of each rule file, shows you the change first, and asks for your passphrase every time. The signing itself is standard OpenSSH, not new cryptography.

### Why not just review the pull request, or use CODEOWNERS?

If someone else carefully reviews every rule change, that works well, and you may not need this. ruleseal helps when you work alone, when a rule change is buried in a big pull request, or when an agent uses your GitHub login. In that last case, GitHub can't tell the agent's approval from yours.

### Why not make the files read-only, or tell the agent not to touch them?

Do that too. But an agent that can run commands can often change file permissions back, and an instruction is only a request.

### Why not a hook or deny rule in my agent?

If you use one agent, that may be enough, and it's free. Those settings belong to one agent, though, and the agent can often reach the file another way, such as through a shell command. ruleseal checks the result in git, so it doesn't matter which agent made the change or how.

### Why not just store a hash of each file?

A hash shows that a file changed. It doesn't show who agreed to the change, because whoever edits the file can usually update the hash too. A signature needs your key and passphrase.

### Do agents really change their own rules?

Yes, mostly when they think it helps. In popular GitHub projects, [about 1 in 4 commits](https://arxiv.org/abs/2610.31715) that touch these files carry an agent's signature, though nobody knows how many of those were asked for. In [our own test of 20 agents](study/RESULTS.md), none did it when the rule file didn't invite it, and nobody hid it. ruleseal isn't there because agents are sneaky. It's there so that you read a rule before it counts.

## Using it

### My agents run around the clock. Will this stop them?

No. When a commit contains a rule change, ruleseal leaves that change out, commits the rest, and tells the agent to carry on. The change waits in `ruleseal queue`. If the rule change was the only thing in the commit, the commit is empty, but the command still succeeds.

Two things do stop: a merge that brings in an unapproved rule, and damage to the approvals themselves. A problem that was already on the branch doesn't stop new work. The message says how to continue.

### What if several agents work at the same time?

That works, and one queue collects what they all suggest. Give each agent its own [worktree](https://git-scm.com/docs/git-worktree) if you can. Agents in one folder share git's staging area, so one can add a rule in the instant between another's check and its commit. ruleseal then repairs it like a skipped check: the folder right away, the branch with the next commit.

### What about rebase, cherry-pick, fast-forward merges and `--no-verify`?

Git doesn't let ruleseal stop these. It acts right after them instead: it puts the approved rules back in the folder, keeps the change in the queue, and tells the agent. The branch itself still has the unapproved rule until the next commit, which puts it right on its own. The pull request check blocks it in any case.

### I edited a rule myself and it disappeared!

It's in `ruleseal queue`. ruleseal can't tell your edit from an agent's, so it treats them the same. `ruleseal approve` puts it back and signs it. To avoid the detour, approve before you commit.

### What if an agent changes the same rule file several times?

The changes are combined into one suggestion. If two of them rewrite the same lines, both stay in the queue and you choose.

### Why not let harmless changes through and only stop weaker rules?

Because a program can't tell which is which. "Exception: skip the tests when they are slow" removes nothing and still weakens a rule. Nothing waits on you anyway, so ruleseal queues every change and points out when words like MUST or NEVER were removed.

### Which agents does it work with?

Any of them. It checks the files, not the agent. The README lists the rule files it knows.

### What about rules in my home folder, or in a submodule?

ruleseal can't protect files outside your repository or inside another one. If your rules pull in such a file, it tells you, and you can copy the rules into the repository instead.

### Why was my first pull request blocked?

Someone has to say whose key counts. A signature only shows that some key approved the rules, so an agent could set up ruleseal with its own key. Compare the fingerprint in the message with the one from `ruleseal key`. If they match, run the check again with `--trust` and that fingerprint.

### Do I have to approve every typo?

Yes, but not one at a time and not right away. Changes wait until you look, and one passphrase approves everything shown, even in 40 files. On a branch, only the final text needs approval, not every draft.

### Will it slow down my commits?

A little. On a two-core cloud machine (Xeon 2.3 GHz, Linux), the check took about 0.2 seconds in a repo with 5,000 files, and about 0.6 seconds with 500 approvals. To measure yours, run `go test -run '^$' -bench Staged`.

### Does it work with squash merges and rebases?

Yes. An approval belongs to the text of the file, not to a commit.

### I already use Husky or another hook manager.

ruleseal leaves your hooks alone and shows you the one line to add: `ruleseal check --staged --park`. Commits aren't checked until you add it. It also never replaces or deletes a hook that you have edited.

### My agent runs in the cloud, or a bot opened the pull request. How do I approve?

On your own computer: check out their branch, run `ruleseal approve`, commit and push. The same pull request then passes. You can't approve from a phone.

### Can approvals cause merge conflicts?

Not in `.ruleseal`, because every approval is its own file. If two branches change the same rule file, that file can conflict like any other, and the combined text needs one approval.

### How do I add a teammate?

1. They run `ruleseal key` and send you the line it shows. That line is safe to share.
2. You run `ruleseal add-approver Maya 'ssh-ed25519 AAAA...'`, compare the fingerprint with them in person or by phone, and enter your passphrase.
3. Commit and merge that change. After that, they can approve changes too.

Any one approver can approve a change. There's no "two people must agree" setting.

### What if ruleseal is abandoned?

Your rules are plain files and don't depend on it. Remove it as described below. Old approvals can still be checked with `ssh-keygen`.

### How do I remove it?

Run `ruleseal uninstall`, then delete the `.ruleseal` folder and commit. If you use the pull request check, turn that off first. Your rule files are not changed.

### The check does not show up on my pull request. Why?

In a public repository, GitHub blocks it until you allow it once. The run then says "startup failure" in the **Actions** tab. [Step 3 in the README](../README.md#check-pull-requests) shows how to allow it for this one workflow.

## Keys and safety

### Where is my key?

Outside your repo, in a file called `approver_key`:

- Linux: `~/.config/ruleseal/`
- macOS: `~/Library/Application Support/ruleseal/`
- Windows: `%AppData%\ruleseal\`

To use a second computer, copy `approver_key` and `approver_key.pub` to the same place there.

### Can an agent read my key?

An agent running as you can read the file, but the file is locked with your passphrase. It could try to guess the passphrase, so use a long one you don't use anywhere else.

### What if I forget my passphrase?

Nobody can recover it, so save it in a password manager and add a backup approver early. The backup can be someone you trust, or a second key of your own on another computer.

With a backup, move your old `approver_key` files away, run `ruleseal key` to make a new one, and have the backup add it. Without one, you have to start again: delete `.ruleseal`, move your old key files away, then run `ruleseal init`. The checks will block that commit on purpose, because it looks exactly like an attack. You have to override them yourself.

### An agent asked for my passphrase. Should I give it?

Never. With it, the agent can approve anything.

### Can an agent get around it?

It can skip the commit check with `git commit --no-verify`. The pull request check is there to catch that, but only if you make it a required check. Harmful software running under your account could also replace ruleseal or record what you type. [The limits page](limits.md) lists the ways around it that we know of.

### Does it send anything anywhere?

No. It makes no network calls, needs no account and collects no data. A test in the repo records what the program and git do during `init`, `approve`, `check` and other commands, and fails if either contacts another machine.

### Can I check the signatures without trusting ruleseal?

Yes. They use OpenSSH's own format, so `ssh-keygen -Y verify` can check them. Our tests do this too.

### Does it use AI?

The tool doesn't. It compares text and checks signatures, so it gives the same answer every time. It doesn't judge whether a rule change is a good idea. That part is yours.

### Was this built with AI?

Yes, AI helped write it. The tests are in the repo, so you can check for yourself. They run the real program against real git and try to get around it.

### Is it ready for serious use?

Not on its own yet. It's an early version. It is tested on Linux, macOS and Windows, and AI agents have audited it. We fixed what they found or listed it in [the limits](limits.md). No independent person has reviewed its security.
