# Contributing to LlamaTerm

Thanks for looking. You don't have to write code to help. Small pull requests are welcome, and so are first ones.

## The best way to help

The most useful thing you can bring is something we don't have: your computer, your work, your experience. None of this needs code or a go-ahead.

- **Share a command you use.** Make it with `lt conjure`, use it for a while, then run `lt conjure share <name>` and add the recipe to [lt-commands](https://github.com/adammpkins/lt-commands). A recipe is one small file with examples and no code.
- **[Try LlamaTerm on your setup](https://github.com/adammpkins/llama-terminal-completion/issues/39)** and tell us what happened. Some parts have never run on a Mac, in Ghostty or with a screen reader.
- **[Measure your model on your graphics card](https://github.com/adammpkins/llama-terminal-completion/issues/40)**. It is one command.
- **[Write a role for your job](https://github.com/adammpkins/llama-terminal-completion/issues/24)**. Ours are all for programmers.

## If you'd like to write code

- [Good first issues](https://github.com/adammpkins/llama-terminal-completion/labels/good%20first%20issue) name the files to change and say when the work is done. They are things we'd be glad to have and don't plan to do ourselves soon. What `lt` needs now, we do ourselves, so nobody has to wait for you and you don't have to hurry.
- [Help wanted](https://github.com/adammpkins/llama-terminal-completion/labels/help%20wanted) issues are bigger.
- Leave a comment on the issue and wait for a go-ahead before you start. It keeps two people from doing the same work.
- A go-ahead holds the issue for you for 14 days. After that it is open to others again. If you need longer, just say so. If we suddenly need the change sooner, we'll tell you before we take it over.
- For a larger idea of your own, open an issue first. It saves you from building something that doesn't fit.

## AI and agents

If you build with AI, you're in the right place. Most of this project is written with it. We don't care how much of the code you typed yourself.

We care that there is a person with every contribution: someone who chose this issue, looked at the result and will still be here when we have a question. `lt` runs commands on other people's computers. A change that nobody stands behind is a risk to them, even when it works and means well.

**Welcome**

- Code, tests and text written with an assistant or a coding agent that you direct, up to and including all of it.
- Using AI to write in English, or to understand this code base.
- First contributions and new accounts.

**Not accepted**

- Agents that pick issues, comment or open pull requests without a person deciding on each one.
- Pull requests that you haven't read and tried yourself.
- Review answers passed on from a model without checking them.

**How it works**

1. **For code, comment on the issue and wait for a go-ahead**, so you don't spend time on something we can't merge. Say what you plan to do. Small fixes to text need no go-ahead.
2. **Say how you used AI**, in a sentence or two. It never counts against you.
3. **Try your change by hand** and show us what you ran and what you saw. A screenshot is great.
4. **One open pull request at a time**, until your first one is merged.
5. **Stay for the review.** "I don't know, let me find out" is a fine answer.

**What we do**

- Before a go-ahead and before a merge, we look at your public activity on GitHub, for signs that someone is there and for anything that could harm the people who use `lt`. We don't hold a short history against you.
- Every line gets the same review, whoever wrote it. Merged work earns our thanks. It doesn't earn a lighter review or access to the repository.
- Working fast is no problem. With an agent, a person can go from an idea to a good pull request in minutes, and we do that too. Speed alone tells us nothing.
- If we can't tell whether a person is involved, we ask, and we say why. We don't leave your pull request waiting without telling you. If nobody answers within 14 days, we close the pull request. You can always come back to it.
- We can get this wrong. If we do, tell us and we'll look again.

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
- Coding agents are welcome, and you answer for the result. See [AI and agents](#ai-and-agents).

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
