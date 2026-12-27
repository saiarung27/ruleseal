# What ruleseal does not do

- **It does not make agents follow rules.** It only makes sure the rules are the ones you approved.
- **An edited rule works until the next commit or `ruleseal park`.** Nothing watches the folder, so an agent that edits a rule and never commits keeps reading its own version. Start every run with `ruleseal park`.
- **Switching to a branch that already has an unapproved rule** puts that rule in your folder. `ruleseal queue` and `ruleseal check` report it, and `ruleseal park` puts the approved version back.
- **Work can move ahead of the rules.** If an agent moves the project to another test tool, the approved rules still name the old one until you approve the change.
- **The commit check can be skipped** with `git commit --no-verify`, or by deleting the hook. The pull request check is the real gate. It must be a required check. Changes to `.github/workflows/ruleseal.yml` need approval too, but someone could still add another workflow whose job has the same name, and GitHub may accept that one instead.
- **After a skipped check, a local `ruleseal check` can miss some rollbacks.** If someone removes the newest approval and commits that with `--no-verify`, only the pull request check, which compares with the base branch, will notice.
- **Rebase, cherry-pick, fast-forward merges and `--no-verify` cannot be stopped,** because git doesn't offer a way. ruleseal repairs the folder right after them, but the branch keeps the unapproved rule until the next commit. Someone who switches off all hooks avoids that too.
- **It does not work with GitHub merge queues.** There, GitHub runs the workflow as the pull request changed it, so the check could be switched off. A required check will simply never finish.
- **It cannot stop a hostile program running as you.** Such a program could replace ruleseal, or record your passphrase as you type. The passphrase stops an agent that takes shortcuts, not malware.
- **Never type the passphrase into a chat.** An agent that has it can approve anything.
- **It does not judge a change.** The "look closely" hint only counts words like MUST and NEVER and spots mixed alphabets. Read the change.
- **It cannot protect rules outside the repository.** You approve the line that pulls them in, but the file itself can change later. ruleseal tells you when this happens. The same goes for rule files inside submodules and other nested repositories.
- **A new clone has to be confirmed once.** Until you run `ruleseal init` in it, `check` says so, because it can't tell your approver list from someone else's. The same happens if `RULESEAL_HOME` points to another folder.
- **Rule files over 1 MB are refused.** Nobody can review that much text.
- **On GitHub, whoever can change repository variables can change `RULESEAL_APPROVER`.** An agent using your GitHub login may be able to.
- **It covers rule text in the repository.** It does not cover your personal `~/.claude/CLAUDE.md`, an agent's own memory, settings and hook files, or skills. Rule files that git ignores, such as `CLAUDE.local.md`, are only announced.
- **When two branches both change a rule file,** the combined text needs one more approval.
- **Removing an approver takes effect on pull requests,** and approvals they already gave stay valid.

## Tested

Linux only, with real git and a real terminal, and next to the real pre-commit and Husky. It compiles for macOS and Windows but has not been run there. The pull request check has been tried step by step on a computer, but not yet inside GitHub Actions. One kind of live AI agent has worked with it, for minutes and not a whole night. AI agents audited it three times on 27 December 2026, and no independent person has reviewed its security.
