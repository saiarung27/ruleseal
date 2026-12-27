# What rulelock does not do

- **It does not make agents follow rules.** It only makes sure the rules are the ones you approved.
- **A changed rule works locally before it is committed.** Agents reading the same folder see the edit straight away. rulelock blocks the commit and the pull request, not the edit.
- **The commit check can be skipped** with `git commit --no-verify`, or by deleting the hook. The pull request check is the real gate. It must run from the base branch's own setup and be required, or an agent could edit the check itself.
- **After a skipped check, a local `rulelock check` can miss some rollbacks.** If someone removes the newest approval and commits that with `--no-verify`, only the pull request check, which compares with the base branch, will notice.
- **It cannot stop a hostile program running as you.** Such a program could replace rulelock, or record your passphrase as you type. The passphrase stops an agent that takes shortcuts, not malware.
- **Never type the passphrase into a chat.** An agent that has it can approve anything.
- **It does not judge a change.** The "look closely" hint only counts words like MUST and NEVER. Read the change.
- **It covers rule text in the repository.** It does not cover your personal `~/.claude/CLAUDE.md`, an agent's own memory, settings and hook files, skills, or files ignored by git.
- **When two branches both change a rule file,** the combined text needs one more approval.
- **Removing an approver takes effect on pull requests,** and approvals they already gave stay valid.

## Tested

Linux only, with real git and a real terminal. It compiles for macOS and Windows but has not been run there. It has not been run inside GitHub Actions, and it has not been tried with a live AI agent. It has had no outside security review.
