# Contributing to LlamaTerm

Thanks for looking. Small pull requests are welcome, and so are first ones.

## Find something to do

- [Good first issues](https://github.com/adammpkins/llama-terminal-completion/labels/good%20first%20issue) name the files to change and say when the work is done.
- [Help wanted](https://github.com/adammpkins/llama-terminal-completion/labels/help%20wanted) issues are bigger.
- Leave a comment on the issue before you start, so two people don't do the same work.
- For a larger idea of your own, open an issue first. It saves you from building something that doesn't fit.

## Build and test

You need Go 1.25 or newer. You don't need a model: the tests use fake servers.

```bash
git clone https://github.com/adammpkins/llama-terminal-completion.git
cd llama-terminal-completion
go build -o bin/lt ./cmd/lt     # on Windows: -o bin/lt.exe
go test ./...
```

To try your change with a real model, start [Ollama](https://ollama.com) or another server with an OpenAI-compatible API, then run `lt setup`.

[AGENTS.md](AGENTS.md) explains how the code is laid out. It is written for coding agents, but it is the best map for people too.

## Before you open a pull request

```bash
gofmt -l .        # prints nothing when all is well
go vet ./...
go test ./...
```

On Windows with Git's automatic line endings, `gofmt -l` can list every file. That is only the line endings.

CI runs the tests on Linux, macOS and Windows, and golangci-lint.

- Keep a pull request to one thing.
- Add a test that fails without your change.
- Tests don't touch the user's real config folder and don't need a network. Use `t.TempDir()`, `httptest` and the replaceable `...Func` variables that are already there.
- Update the README when a command, option or setting changes.
- Coding agents are fine. You answer for the result: read it, run it, and be ready to explain it.

## Things to be careful with

`lt` runs commands and changes files on people's computers. Say so in the pull request if you touch one of these:

- the questions before a command runs or a file is written
- the warning for dangerous commands (`internal/shellrun`)
- the rule that file tools stay inside the project (`internal/tools`)
- undo (`internal/checkpoint`) and calls to git (`internal/gitsafe`)

If you find a security problem, don't put the details in a public issue. Report it privately, as [SECURITY.md](SECURITY.md) describes.

## How pull requests are reviewed

People run `lt` on their own machines, so every line from outside is read before it is merged, tests included, and the change is tried for real. That can take a few days.

Some files are only changed by the maintainer: the workflows in `.github`, `.goreleaser.yml`, the `Makefile`, `install.sh`, `go.mod` and `go.sum`, and binary files. If your change needs one of them, such as a new dependency, open an issue and we'll make that part.

## License

Your contribution is published under the project's [MIT License](LICENSE).
