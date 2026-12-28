# Contributing

Thank you for helping. Small, focused changes are the easiest to review. For anything big, please [open an issue](https://github.com/saiarung27/ruleseal/issues/new/choose) first, so you don't spend time on something that doesn't fit.

## Set up

You need git and Go 1.26.12 or newer. Nothing else.

```sh
git clone https://github.com/saiarung27/ruleseal && cd ruleseal
go build ./cmd/ruleseal && ./ruleseal demo
go test -short ./...      # about 2 minutes, for while you work
go test ./...             # everything
scripts/lint.sh           # formatting, vet and staticcheck for every system
```

To run one test: `go test -run TestInstaller ./cmd/ruleseal`.

The tests need Linux or macOS. On Windows, use WSL. `cmd/wincheck` tries the real program on Windows, and GitHub runs it on every pull request.

## Find your way

[How it works](docs/how-it-works.md) explains the idea, the files it writes and which source file does what. Issues marked [good first issue](https://github.com/saiarung27/ruleseal/labels/good%20first%20issue) are a good place to start.

## What makes a good change

1. **Start with a test that fails.** The tests run the real program against real git and a real terminal. If you can take the fix out again and the tests still pass, the test is not checking it yet.
2. **Fix the cause.** Please don't add a special case around it.
3. **Keep these promises.** A change that breaks one will not be merged:
   - Work never waits. An ordinary commit goes through.
   - No text is lost.
   - Only a person can approve.
   - No network, no account, no server, no AI inside.
4. **Say what is true.** If you change what ruleseal does, update the README, the FAQ and [the limits](docs/limits.md). A known limit that is written down is fine. A hidden one is a bug.
5. **Think twice about dependencies.** We have three, all small. A new one needs a very good reason.

## Send it

Fork the repository, make a branch and open a pull request. GitHub then runs every check on Linux, macOS and Windows. If it is your first pull request here, a maintainer has to start them.

Add a line to [CHANGELOG.md](CHANGELOG.md) if a user would notice the change.

## Using AI

AI tools are welcome, and ruleseal itself was written with their help. You are responsible for what you send: read it, understand it, run the tests, and say in the pull request that you used one. Please answer review questions yourself.

## License

Your contribution is under the [Apache License 2.0](LICENSE), like the rest of the project. By taking part, you agree to the [code of conduct](CODE_OF_CONDUCT.md).
