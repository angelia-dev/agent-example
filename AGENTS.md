# AGENTS.md: how to work in `agent-example`

This repository is part of [Angelia](https://github.com/angelia-dev/angelia), built mostly by **AI coding agents** working with a human maintainer. It holds an example agent that reads release events over MCP and opens a draft migration pull request.

The rules of the core repository apply here: read [angelia/AGENTS.md](https://github.com/angelia-dev/angelia/blob/main/AGENTS.md) (picking issues, when to stop and ask a human, commits, definition of done) and [docs/ESTIMATION.md](https://github.com/angelia-dev/angelia/blob/main/docs/ESTIMATION.md) (executor, complexity and model).

## Specific to this repository

- Commands: `make build lint cover e2e vuln`.
- The harness owns the cursor, the acks, git and the pull request. The model only reads data and proposes file contents. A change to what the model can see or do is a security decision: ask a human.
- An event is acknowledged only after its pull request exists or it is deliberately skipped. Every ack rule has a test.
- Event data and model output are untrusted text.
- Direct dependencies: the MCP Go SDK, and the Anthropic Go SDK for the model client. Nothing else without a human decision.
- Tests use synthetic data and loopback only. The one exception is the cached download of the angelia release in `e2e/`.
