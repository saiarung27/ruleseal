# How it works

An agent's rules are whatever text it reads next. So an unapproved rule must leave two places: the commit, and the folder. Before that happens, the text is saved.

```mermaid
flowchart LR
    A[Agent edits a rule<br>and commits] --> B{Approved?}
    B -- yes --> C[Commit goes through]
    B -- no --> D[Text is saved<br>in the queue]
    D --> E[Commit goes through<br>without the rule change]
    E --> F[Folder gets the<br>approved rule back]
    D --> G[You read it later]
    G -- approve with passphrase --> H[Signed and in effect]
    G -- drop --> I[Gone]
```

## What it writes

| Where | What | In git? |
| --- | --- | --- |
| `.ruleseal/config.json` | Who may approve | yes |
| `.ruleseal/approvals/` | One small file per approval, and its signature | yes |
| `.ruleseal/text/` | The approved text, named by its SHA-256 hash | yes |
| `.git/ruleseal/queue/` | Suggested changes that wait for you | no |
| `.git/hooks/` | The commit check. Your own hooks keep running | no |
| Your settings folder, or `RULESEAL_HOME` | Your key, locked with your passphrase, and which clones you trust | no |

An approval says: this person approved this exact text for this file at this time, and it replaces those earlier approvals. The hash treats Windows and Unix line endings as the same. The list of approvers needs approval too, so nobody can add themselves.

## Check a signature without ruleseal

Signatures use OpenSSH's own format. `ssh-keygen` can check them:

```sh
cd .ruleseal/approvals
ssh-keygen -Y verify -f <file with "NAME KEY" lines> -I NAME -n ruleseal-approval -s <file>.sig < <file>.json
```

## The pull request check

It compares the result of the merge with the base branch, using only what the base branch trusts. A pull request can't approve its own approver. The check itself comes from the base branch, and the pull request's files are read but never run.

## The code

Everything is in `cmd/ruleseal`, as one program without internal libraries.

| File | What it does |
| --- | --- |
| `main.go` | The commands |
| `git.go` | Finds the rule files, and reads a commit, the staging area or the folder |
| `store.go` | Reads approvals strictly, and decides what is approved |
| `sign.go`, `pins.go` | Keys, signatures, and which clones you trust |
| `queue.go`, `merge.go` | Saves suggestions, combines them, and puts approved rules back |
| `replace.go`, `late.go` | Swap files so that an edit made at the same moment is not lost, and collect text that arrives late |
| `show.go` | Shows a change so that nothing in it is hidden |
| `console.go`, `tty_*.go` | Talks to the person's terminal, never to a pipe |
| `hooks.go` | Installs the git hooks and keeps yours |
| `history.go`, `demo.go` | The two commands that need no setup |

The tests next to it build the program and use it the way people and agents do. `soak_test.go` does random things to a repository and checks after each step that no text was lost and nothing unapproved got through. `fuzz_test.go` tries random input on everything that reads files we don't trust.
