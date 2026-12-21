# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Fixed

- CI Go-version matrix aligned with go.mod (1.25/1.26).
- Windows test failures in shellrun and tools packages resolved via platform-aware skips.
- GoReleaser version ldflags pointed at the correct module path so releases report real versions.
- `install.sh` clone-directory fix: the script now `cd`s into the actual clone directory (`llama-terminal-completion`) instead of the stale `llamaterm` name.
- `lt config init` now writes all documented config keys.
- Dependency updates: MCP Go SDK, Cobra, and Viper.

## [1.0.0] - 2023-12-29

- Initial release (Python era, llama.cpp terminal completion).
