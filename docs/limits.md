# What ruleseal does not do

- **It does not make agents follow rules.** It only makes sure the rules are the ones you approved.
- **An edited rule works until the next commit or `ruleseal park`.** Nothing watches the folder. When an agent commits anything, its rule edits are put aside, but an agent that never commits keeps reading its own version. Start every run with `ruleseal park`.
- **It guesses who is committing.** If there is no terminal, it assumes an agent and also puts aside rule edits that are not in the commit. Some apps for people, such as the commit button in an editor, look the same. Your text is then in the queue.
- **Switching to a branch that already has an unapproved rule** puts that rule in your folder. ruleseal says so when you switch, and `ruleseal park` puts the approved version back.
- **Work can move ahead of the rules.** If an agent moves the project to another test tool, the approved rules still name the old one until you approve the change.
- **The commit check can be skipped** with `git commit --no-verify`, or by deleting the hook. The pull request check is the real gate. It must be a required check. Changes to `.github/workflows/ruleseal.yml` need approval too, and a second workflow with a job of the same name does not help: we tried it in December 2026, and GitHub kept blocking the merge while the real check was red. That is up to GitHub, so look twice when a pull request adds a workflow.
- **After a skipped check, a local `ruleseal check` can miss some rollbacks.** If someone removes the newest approval and commits that with `--no-verify`, only the pull request check, which compares with the base branch, will notice.
- **Rebase, cherry-pick, fast-forward merges and `--no-verify` cannot be stopped,** because git doesn't offer a way. ruleseal repairs the folder right after them, but the branch keeps the unapproved rule until the next commit puts it right. Someone who switches off all hooks avoids that too.
- **It does not work with GitHub merge queues.** There, GitHub runs the workflow as the pull request changed it, so the check could be switched off. A required check will simply never finish.
- **It cannot stop a hostile program running as you.** Such a program could replace ruleseal, or record your passphrase as you type. The passphrase stops an agent that takes shortcuts, not malware.
- **A very slow writer can lose its text.** `agent ... > AGENTS.md` empties the file at once and fills it later. If ruleseal puts the approved rules back in between, it still collects the late text, but only for an hour, and not when `.git` is on another disk.
- **On Windows, approve in a console window** such as PowerShell or Windows Terminal. In a terminal that is not a real console, such as some setups of Git Bash, ruleseal thinks an agent is asking and refuses.
- **Never type the passphrase into a chat.** An agent that has it can approve anything.
- **It does not judge a change.** The "look closely" hint only counts words like MUST and NEVER and spots mixed alphabets. Read the change.
- **It cannot protect rules outside the repository.** You approve the line that pulls them in, but the file itself can change later. ruleseal tells you when this happens. The same goes for rule files inside submodules and other nested repositories.
- **A new clone has to be confirmed once.** Until you run `ruleseal init` in it, `check` says so, because it can't tell your approver list from someone else's. The same happens if `RULESEAL_HOME` points to another folder.
- **Rule files over 1 MB are refused.** Nobody can review that much text.
- **On GitHub, whoever can change repository variables can change `RULESEAL_APPROVER`.** An agent using your GitHub login may be able to.
- **It covers rule text in the repository.** It does not cover your personal `~/.claude/CLAUDE.md`, an agent's own memory, settings and hook files, or skills. Rule files that git ignores, such as `CLAUDE.local.md`, are only announced.
- **When two branches both change a rule file,** the combined text needs one more approval. The same goes for a cherry-picked approval that lands on a different version.
- **Removing an approver takes effect on pull requests,** and approvals they already gave stay valid.

## Tested

- **Linux:** real git, a real terminal, and next to the real pre-commit and Husky. A random run did 3,600 steps the way an agent might, over 24 repositories, and checked the result after each one.
- **Windows:** the Windows program and Git for Windows go through setup, a parked change, approval and repair on GitHub's Windows machines, with six agents at once as well. `cmd/wincheck` does this.
- **macOS:** the full tests run on an Intel Mac at GitHub. They have not been run on Apple silicon.
- **GitHub Actions:** every step of the action has been run on a computer, but not yet by GitHub.
- **Many agents at once:** six working in their own worktrees and four committing in one folder, as scripts and on Linux.
- **AI agents:** one kind of live agent has worked with it, for minutes at a time, not for days. AI agents audited it three times on 27 December 2026.
- No independent person has reviewed its security.
