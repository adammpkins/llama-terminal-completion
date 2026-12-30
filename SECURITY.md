# Security

## Report a problem

Use [Report a vulnerability](https://github.com/adammpkins/llama-terminal-completion/security/advisories/new). Only the maintainer can read it. Please don't open a public issue for it.

Say what an attacker can do, how to reproduce it, and which version you used (`lt --version`). Fixes go into the newest release.

## Check a download

Every release has a `checksums.txt`. Releases after 2.4.0 also carry a signed statement from GitHub that says which commit and which workflow built the files. With the [GitHub CLI](https://cli.github.com):

```bash
gh attestation verify <downloaded file> --repo adammpkins/llama-terminal-completion
```
