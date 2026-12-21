# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [2.0.0] - 2026-12-20

First Go-era release: the project was rewritten from Python to Go in Dec 2025
and gained agent mode (tools, MCP, RAG, roles, sessions) in May 2026.

### Added

- Agent mode: `lt agent` / `lt do` multi-step tool-use loop with confirmation-gated writes, JSONL audit log, named sessions (`--session`).
- Built-in tools (read/write/edit/list files, run command, web fetch) plus MCP client (stdio + streamable HTTP).
- RAG indexes (`lt rag`), role presets (`lt role`), vision input, structured output, Ctrl-G shell widget (`lt complete` / `lt widget`).

### Fixed

- CI Go-version matrix aligned with go.mod (1.25/1.26).
- Windows test failures in shellrun and tools packages resolved via platform-aware skips.
- GoReleaser version ldflags pointed at the correct module path so releases report real versions.
- `install.sh` clone-directory fix: the script now `cd`s into the actual clone directory (`llama-terminal-completion`) instead of the stale `llamaterm` name.
- `lt config init` now writes all documented config keys.
- Dependency updates: MCP Go SDK v1.9.1, Cobra v1.10.2, Viper v1.21.0.

## [1.0.0] - 2023-12-29

- Initial release (Python era, llama.cpp terminal completion).
