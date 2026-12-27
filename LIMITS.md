# What ruleseal does not do

- **It does not make agents follow rules.** It only makes sure the rules are the ones you approved.
- **A changed rule works locally before it is committed.** Agents reading the same folder see the edit straight away, even while it waits in the queue. ruleseal keeps it out of your commits and pull requests, so other branches, computers and teammates never get it.
- **The commit check can be skipped** with `git commit --no-verify`, or by deleting the hook. The pull request check is the real gate. It must be a required check. Changes to `.github/workflows/ruleseal.yml` need approval too, but someone could still add another workflow whose job has the same name, and GitHub may accept that one instead.
- **After a skipped check, a local `ruleseal check` can miss some rollbacks.** If someone removes the newest approval and commits that with `--no-verify`, only the pull request check, which compares with the base branch, will notice.
- **A fast-forward merge runs no commit check,** because git makes no new commit. If you merge branches on your own computer, run `ruleseal check` afterwards.
- **It does not work with GitHub merge queues.** There, GitHub runs the workflow as the pull request changed it, so the check could be switched off. A required check will simply never finish.
- **It cannot stop a hostile program running as you.** Such a program could replace ruleseal, or record your passphrase as you type. The passphrase stops an agent that takes shortcuts, not malware.
- **Never type the passphrase into a chat.** An agent that has it can approve anything.
- **It does not judge a change.** The "look closely" hint only counts words like MUST and NEVER and spots mixed alphabets. Read the change.
- **It cannot protect rules outside the repository.** You approve the line that pulls them in, but the file itself can change later. ruleseal tells you when this happens. The same goes for rule files inside submodules and other nested repositories.
- **A new clone has to be confirmed once.** Until you run `ruleseal init` in it, `check` says so, because it can't tell your approver list from someone else's. The same happens if `RULESEAL_HOME` points to another folder.
- **Rule files over 1 MB are refused.** Nobody can review that much text.
- **On GitHub, whoever can change repository variables can change `RULESEAL_APPROVER`.** An agent using your GitHub login may be able to.
- **It covers rule text in the repository.** It does not cover your personal `~/.claude/CLAUDE.md`, an agent's own memory, settings and hook files, skills, or files ignored by git.
- **When two branches both change a rule file,** the combined text needs one more approval.
- **Removing an approver takes effect on pull requests,** and approvals they already gave stay valid.

## Tested

Linux only, with real git and a real terminal, and next to the real pre-commit and Husky. It compiles for macOS and Windows but has not been run there. The pull request check has been tried step by step on a computer, but not yet inside GitHub Actions. It has not been tried with a live AI agent. AI agents audited it twice on 27 December 2026, and no independent person has reviewed its security.
