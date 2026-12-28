# Changelog

What a user would notice. Versions follow [Semantic Versioning](https://semver.org). Before 1.0, a minor version may change how things work, and will say so here.

## 0.1.0 (2026-12-28)

The first release.

- Protect agent rule files with signed approvals: `init`, `check`, `diff`, `approve`, `log`
- Leave an unapproved rule change out of a commit and keep it in a queue: `queue`, `park`
- See who changed your rules so far, without any setup: `history`
- See it work in a throwaway folder: `demo`
- A GitHub Action that checks pull requests. Public repositories have to allow it once, see the README
- Programs for Linux, macOS and Windows
