# Questions people ask

## The idea

### Why would I need this?

Coding agents read `CLAUDE.md` and `AGENTS.md` as their rules. They can also edit those files. A small change, such as "MUST ask" becoming "may ask", is easy to miss in a large commit, and every agent follows the new version from then on.

### Does it make agents obey my rules?

No. It only makes sure the rules in your repo are the ones you approved. An agent can still ignore a rule.

### Why not just use GPG-signed commits?

Use both. A signed commit shows whose key made the commit. It doesn't show that anyone approved a rule change inside it. GPG also usually remembers your passphrase for a few minutes, so an agent on your computer could sign a commit in that time.

ruleseal signs the exact text of each rule file, shows you the change first, and asks for your passphrase every time. The signing itself is standard OpenSSH, not new cryptography.

### Why not just review the pull request, or use CODEOWNERS?

If someone else carefully reviews every rule change, that works well, and you may not need this. ruleseal helps when you work alone, when a rule change is buried in a big pull request, or when an agent uses your GitHub login. In that last case, GitHub can't tell the agent's approval from yours.

### Why not make the files read-only, or tell the agent not to touch them?

Do that too. But an agent that can run commands can often change file permissions back, and an instruction is only a request.

### Why not just store a hash of each file?

A hash shows that a file changed. It doesn't show who agreed to the change, because whoever edits the file can usually update the hash too. A signature needs your key and passphrase.

## Using it

### Which agents does it work with?

Any of them. It checks the files, not the agent. The README lists the rule files it knows.

### What about rules in my home folder, or in a submodule?

ruleseal can't protect files outside your repository or inside another one. If your rules pull in such a file, it tells you, and you can copy the rules into the repository instead.

### Why was my first pull request blocked?

Someone has to say whose key counts. A signature only shows that some key approved the rules, so an agent could set up ruleseal with its own key. Compare the fingerprint in the message with the one from `ruleseal key`. If they match, run the check again with `--trust` and that fingerprint.

### Do I have to approve every typo?

Yes, any change to a rule file needs approval. One passphrase approves all the changes shown, so you can review several at once.

### Will it slow down my commits?

You shouldn't notice it. In our test on a repo with 5,000 files, the check took about 0.05 seconds.

### Does it work with squash merges and rebases?

Yes. An approval belongs to the text of the file, not to a commit.

### I already use Husky or another hook manager.

ruleseal leaves your hooks alone and shows you the one line to add: `ruleseal check --staged`. Commits aren't checked until you add it. It also never replaces or deletes a hook that you have edited.

### Can I approve from my phone, or let a cloud agent do it?

No. Approving needs a terminal on a computer that has your key. A cloud agent can suggest a change, and you approve it when you're back at your computer.

### How do I add a teammate?

1. They run `ruleseal key` and send you the line it shows. That line is safe to share.
2. You run `ruleseal add-approver Maya 'ssh-ed25519 AAAA...'`, compare the fingerprint with them in person or by phone, and enter your passphrase.
3. Commit and merge that change. After that, they can approve changes too.

Any one approver can approve a change. There's no "two people must agree" setting.

### How do I remove it?

Run `ruleseal uninstall`, then delete the `.ruleseal` folder and commit. If you use the pull request check, turn that off first. Your rule files are not changed.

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

It can skip the commit check with `git commit --no-verify`. The pull request check is there to catch that, but only if you make it a required check. Harmful software running under your account could also replace ruleseal or record what you type. [LIMITS.md](LIMITS.md) has the full list.

### Does it send anything anywhere?

No. It makes no network calls, needs no account and collects no data. We confirmed this by recording its network activity during `init`, `approve` and `check`.

### Can I check the signatures without trusting ruleseal?

Yes. They use OpenSSH's own format, so `ssh-keygen -Y verify` can check them. Our tests do this too.

### Does it use AI?

The tool doesn't. It compares text and checks signatures, so it gives the same answer every time. It doesn't judge whether a rule change is a good idea. That part is yours.

### Was this built with AI?

Yes, AI helped write it. The tests are in the repo, so you can check for yourself. They run the real program against real git and try to get around it.

### Is it ready for serious use?

Not yet. It's an early version that has only been run on Linux. AI agents have audited it once and we acted on every problem they reported, but no independent person has reviewed its security.
