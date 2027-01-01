# agent-example

Example agent that reads release events from [Angelia](https://github.com/angelia-dev/angelia) over MCP and opens a draft migration pull request. It needs no public endpoint.

## Status

The agent works from end to end: consumer, ack rules, release notes, model, path guard, and the pull request with `git` and `gh`. The model client is tested with hand-written answers, and **has not run against the real API yet**. Workflows, the sample target and the full guide come with sub-story 82-D of [angelia#82](https://github.com/angelia-dev/angelia/issues/82).

## What works today

```sh
make build
export ANGELIA_SERVER=https://angelia.example.com ANGELIA_TOKEN=ang_...   # write scope
bin/angelia-agent init --watch widget     # create or update the consumer; the cursor does not move
export GH_TOKEN=... ANTHROPIC_API_KEY=...
bin/angelia-agent run --once              # calls the Claude API and costs money
```

`run --once` starts `angelia mcp` from `PATH` (Angelia v0.4.0), or uses `/mcp` with `--mcp-url`. It handles up to `--max-events` events (default 5) in order, edits only `--target-dir` (default `sample`) and targets `--base` (default: the current branch) of the clone in `--repo-dir`.

It needs `git` and `gh` with `GH_TOKEN`; git gets the token from `gh`. Pull requests are opened in the repository of `origin`, with the label `angelia-agent` if the repository has it. `init`, and `run` without `--mcp-url`, need `ANGELIA_SERVER` or `--server`.

| Exit code | Meaning |
| --- | --- |
| 0 | done |
| 1 | failure; events that were not handled stay unacknowledged |
| 2 | the token needs the write scope |
| 3 | the consumer fell behind retention; the message names `oldest_seq` |

`run` stops before it reads an event when `ANTHROPIC_API_KEY` is not set.

An event is skipped, and acknowledged, when the model refuses or proposes nothing, when the path guard refuses an edit, or when git sees no change. The log says which. A release that already has a pull request of the agent is skipped too.

The branch is `angelia/<watch>/<version>`. A version with characters such as `/` or `@` is encoded and ends in a short hash.

## The model

The default model is `claude-opus-5-5`. Set `ANGELIA_AGENT_MODEL` to select another one, for example `claude-sonnet-5-5` for a lower cost. Check its data retention terms first: `claude-opus-5-6` needs 30-day retention. `ANTHROPIC_API_KEY` is the only credential it uses, and the key only goes to `api.anthropic.com`: `ANTHROPIC_BASE_URL` and the other variables of the SDK are ignored.

What the model gets:

- the event, the release notes and the files of the target directory. Event and notes are marked as untrusted data;
- two read-only tools of Angelia, `list_watches` and `latest_version`;
- `list_files`, `read_file`, `propose_edit` and `finish`. It has no shell, no network and no secret. The program checks the edits and writes them.

The release notes come from the event. When it has none and the source is `github-release`, the program reads them from `api.github.com` with `GH_TOKEN`. A release that is not found has no notes, and the run goes on. A rate limit or a server error stops the run.

| Limit | Value | When it is reached |
| --- | --- | --- |
| Turns for one event | 20 | the edits so far go in the pull request, which says that it can be incomplete; without edits the event is skipped |
| Output of one turn | 16,000 tokens | the same |
| Tokens of one run | 1,000,000 | the event stays for the next run; if it used all of them alone, the same as above |
| Data from the tools, per event | 48 KiB for one result, 256 KiB in all | the model gets an error |
| Edits for one event | 20 files, 200 KiB | the model gets an error |
| Release notes | 16 KiB | cut, and the model is told |

The log shows the model, the turns and the tokens of each event. Input tokens include those read from the cache, which cost less.

When the API fails with 429 or 5xx after two retries, or cannot be reached, the run stops and the next one starts again at the same event. With another 4xx, such as a wrong key or an unknown model, every run stops there until you fix it. No event is acknowledged in either case.

## Security

Release notes are written by strangers and can try to steer the model. Its edits stay in the target directory and in a draft pull request, so review every line before you merge.

The model can also be made to copy what it can read into that pull request. `list_watches` returns **every watch of the Angelia instance**, with its package name and labels, not only the watches of this consumer. If these names are confidential, use a dedicated Angelia instance for the agent, or a private target repository.

## Development

`make help` lists the targets. `make e2e` takes about six minutes. The tests need no key: see [the transcripts](internal/claude/testdata/README.md).

## License

[Apache-2.0](LICENSE).
