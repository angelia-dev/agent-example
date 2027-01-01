# agent-example

Example agent that reads release events from [Angelia](https://github.com/angelia-dev/angelia) over MCP and opens a draft migration pull request. It needs no public endpoint.

## Status

The event loop works: consumer, ack rules, path guard, and the pull request with `git` and `gh`.
**There is no model client yet** (sub-story 82-C of [angelia#82](https://github.com/angelia-dev/angelia/issues/82)), so `run` stops with an error and reads no event. Only the tests run the loop, with a fake model. Workflows, the sample target and the full guide come with 82-D.

## What works today

```sh
make build
export ANGELIA_SERVER=https://angelia.example.com ANGELIA_TOKEN=ang_...   # write scope
bin/angelia-agent init --watch widget     # create or update the consumer; the cursor does not move
bin/angelia-agent run --once              # needs a model (82-C)
```

`run --once` starts `angelia mcp` from `PATH` (Angelia v0.4.0), or uses `/mcp` with `--mcp-url`. It handles up to `--max-events` events (default 5) in order, edits only `--target-dir` (default `sample`) and targets `--base` (default: the current branch) of the clone in `--repo-dir`.

It needs `git`, `gh` with `GH_TOKEN`, and the label `angelia-agent` in the repository. Git gets the token from `gh`.

| Exit code | Meaning |
| --- | --- |
| 0 | done |
| 1 | failure; events that were not handled stay unacknowledged |
| 2 | the token needs the write scope |
| 3 | the consumer fell behind retention; the message names `oldest_seq` |

An event is skipped, and acknowledged, when the model refuses or proposes nothing, when the path guard refuses an edit, or when the version or watch name cannot be part of a branch name. The log says which.

## Development

`make help` lists the targets. `make e2e` takes about six minutes.

## License

[Apache-2.0](LICENSE).
