# Security

## Report a problem

Please **don't open a public issue.** [Report it privately on GitHub](https://github.com/saiarung27/ruleseal/security/advisories/new) instead. Say which version and system you use, and how to see the problem.

One person maintains ruleseal. You should get a first answer within a week. We will agree with you on when to publish it, and credit you if you like.

## What counts

- Getting a rule change approved without the person's key and passphrase
- A pull request check that passes when it should not
- A change that the person is not shown, or that looks different from what they sign
- ruleseal leaking the key or passphrase, writing outside the repository, or running something it was given as data
- Losing someone's text

[The limits page](docs/limits.md) lists what ruleseal cannot do. Something on that list is not a new problem, but a better idea for it is welcome as an ordinary issue.

## Supported versions

There is no release yet, so fixes land on the main branch. Once releases start, only the newest release gets fixes.

## How we protect the project

- Every action our workflows use is pinned to one exact version, and workflows have read-only access unless a step needs more.
- CodeQL and govulncheck run on every change and every day.
- Random input is thrown at everything that reads files we don't trust.
- Releases will be built by GitHub from a tag, with signed proof of where they came from.
- No independent person has reviewed the code yet. If you do that for a living, we would love to hear from you.
