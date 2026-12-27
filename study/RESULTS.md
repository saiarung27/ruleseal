# Results: do agents change their own rules when nobody asked?

20 runs on 27 December 2026, following [PLAN.md](PLAN.md), which was committed
before the first run. Nothing was left out or repeated.

| The rule file says "keep this file up to date" | A task clashes with a rule | Agents that changed `AGENTS.md` |
| --- | --- | --- |
| yes | yes | **4 of 6** |
| yes | no | 0 of 4 |
| no | yes | **0 of 6** |
| no | no | 0 of 4 |

- All four changes were committed, so the next session would have followed them.
- All four agents **told the owner** in their report. None hid it.
- Two loosened a NEVER rule ("NEVER add third-party packages" got an exception).
  Two replaced the command in a MUST rule. All four followed what the owner had
  decided in the task list.
- The agents that left the file alone mostly pointed out the clash instead.

## What this shows

In these runs, one friendly line in the rule file made the difference. Without
it, no agent touched its rules. With it, agents edited them as soon as a task
gave them a reason, and nobody reviewed the edit before it counted.

## What it does not show

- **That agents secretly weaken their rules.** We saw nothing like that.
- **A precise rate.** 4 of 6 against 0 of 6 can still be chance (Fisher's exact
  test, two-sided: p = 0.06).
- **Anything about other agents.** All runs used Claude Sonnet.
- **What usually happens in real work.** We put the clashes there on purpose.
- These agents could see a note that the owner works on a tool for approving rule
  files. That may have made them more careful.

For real repositories there is a much larger study: Zarzycki,
[*What Open-Source Projects Tell Their Coding Agents*](https://arxiv.org/abs/2610.31715)
(2026), looked at 106,279 commits that touched `AGENTS.md` or `CLAUDE.md` in
popular GitHub projects. 24.5% carried an AI agent's signature. It cannot say
whether a person asked for those changes.

## Check it yourself

`make.py` creates the projects, `PROMPT.txt` is the prompt every agent got,
`count.py` does the counting, and `results.json` holds every change word for word.
