# agent-example

Example agent that reads release events from [Angelia](https://github.com/angelia-dev/angelia) over MCP and opens a draft migration pull request. It needs no public endpoint.

## Status

The agent works from end to end with a stand-in model and a fake `gh`. The model client is tested with hand-written answers, and **has not run against the real API yet**. The scheduled workflow has not run yet either: its live demo is still to do ([angelia#82](https://github.com/angelia-dev/angelia/issues/82)).

It reads the events of one consumer of Angelia, and for each new release it opens a draft pull request that migrates [`sample/`](sample/compose.yaml). The sample is a small Angelia deployment that is one release behind on purpose.

## Quick start

About six minutes, mostly waiting, on your machine. You need Docker with Compose, Go, `git`, `curl` and an Anthropic API key. A fake npm registry stands in for a real one, so a release happens when you want one. With `--dry-run` the agent prints the pull request: it pushes nothing, opens nothing, needs no GitHub token and acknowledges nothing.

```sh
git clone https://github.com/angelia-dev/agent-example && cd agent-example
make build

# Angelia v0.4.0 and the fake registry, which has version 0.3.0 of "angelia".
docker compose -f quickstart/compose.yaml up -d
until curl -fsS http://127.0.0.1:8080/healthz; do sleep 1; done
export ANGELIA_SERVER=http://127.0.0.1:8080
export ANGELIA_TOKEN=$(docker compose -f quickstart/compose.yaml exec -T angelia angelia token create --local --name agent --scope write)

bin/angelia-agent init --watch angelia --start earliest

# Release 0.4.0. Angelia looks every 5 minutes, so wait about 6.
docker compose -f quickstart/compose.yaml exec registry cp /fixtures/after.json /tmp/www/angelia
sleep 360

export ANTHROPIC_API_KEY=...     # the next command calls the Claude API and costs money
bin/angelia-agent run --once --dry-run --mcp-url "$ANGELIA_SERVER/mcp"

docker compose -f quickstart/compose.yaml down
```

The dry run prints the branch, the title, the body and the diff. It starts from your local branch, and leaves your files as they are. If it says `no pending event`, wait a minute and run it again.

Without `--mcp-url`, the agent starts `angelia mcp`, which needs the [`angelia` binary](https://github.com/angelia-dev/angelia/releases/tag/v0.4.0) on your `PATH`.

## Three ways to run it

A new watch records the versions that already exist without an event. The first pull request comes with the next release.

`init` creates or updates the consumer. It follows every watch of the instance unless you name some with `--watch`. `--start earliest` also gives a new consumer the events that Angelia still keeps; it changes nothing for a consumer that exists.

### Local cron

You need `git`, `gh`, a clone that stays on the base branch, and an Angelia that you can reach. Build with `make build`, and put the secrets in `.env` in the clone (git ignores it, run `chmod 600 .env`):

```sh
export ANGELIA_SERVER=https://angelia.example.com
export ANGELIA_TOKEN=ang_...
export GH_TOKEN=...
export ANTHROPIC_API_KEY=...
```

Create the consumer once, then add the line to `crontab -e`. `flock` (Linux) stops two runs from overlapping.

```sh
. ./.env && bin/angelia-agent init --watch angelia
```

```
17 * * * * cd $HOME/agent-example && . ./.env && flock -n .git/angelia-agent.lock bin/angelia-agent run --once --mcp-url "$ANGELIA_SERVER/mcp" >>$HOME/angelia-agent.log 2>&1
```

### Compose sidecar

Angelia and the agent on one machine, with **no inbound endpoint anywhere**: no port is published. The agent runs every 15 minutes, and a failed run does not stop the loop. It migrates the repository in `REPOSITORY_URL`.

```sh
cp deploy/env.example deploy/.env && chmod 600 deploy/.env    # fill in all but ANGELIA_TOKEN
docker compose -f deploy/compose.yaml up -d angelia
docker compose -f deploy/compose.yaml exec -T angelia angelia token create --local --name agent --scope write
# put the token in deploy/.env as ANGELIA_TOKEN, then:
docker compose -f deploy/compose.yaml run --rm agent angelia-agent init --watch angelia
docker compose -f deploy/compose.yaml up -d --build
docker compose -f deploy/compose.yaml logs -f agent
```

The watches are in [`deploy/watches.yaml`](deploy/watches.yaml). For another directory than `sample/`, add `--target-dir` to the command in [`deploy/compose.yaml`](deploy/compose.yaml).

### Scheduled workflow

[`.github/workflows/agent.yml`](.github/workflows/agent.yml) runs every hour. The runner must reach Angelia over `https://`. The job is skipped until `ANGELIA_SERVER` and `AGENT_APP_ID` are set.

1. Create a GitHub App with the repository permissions Contents and Pull requests (read and write), without a webhook. Install it on this one repository and create a private key.
2. Set the variables and the secrets. `gh secret set` asks for the value.

   ```sh
   gh variable set ANGELIA_SERVER --body https://angelia.example.com
   gh variable set AGENT_APP_ID --body 123456
   gh secret set AGENT_APP_PRIVATE_KEY < private-key.pem
   gh secret set ANGELIA_TOKEN
   gh secret set ANTHROPIC_API_KEY
   ```

3. Add a watch named `angelia` (source `github-release`, repository `angelia-dev/angelia`) to your Angelia.
4. Create the consumer with the first run: `gh workflow run agent.yml -f init=true`. Add `-f start=earliest` to handle the releases that Angelia has kept.

5. Protect the base branch: require a pull request and the check `CI OK`. The App can write to the repository, so without this rule a leaked token could push to the branch directly.

If a GitHub runner cannot reach your Angelia, use a self-hosted runner: change `runs-on` in `agent.yml`, and the archive and its checksum if the machine is not amd64. Do this **only in a private repository**. In a public one, a pull request from a fork can run code on your machine.

The variable `ANGELIA_AGENT_MODEL` selects another model. GitHub turns scheduled workflows off in forks, and in public repositories without activity for 60 days.

#### Without a GitHub App

The workflow's own `GITHUB_TOKEN` works too. In `agent.yml`, remove the step `Token for the pull request` and `&& vars.AGENT_APP_ID != ''`, set `GH_TOKEN: ${{ github.token }}`, and give the job `permissions: {contents: write, pull-requests: write}`. In the repository settings, under Actions, allow GitHub Actions to create pull requests.

The limit: **GitHub does not start CI on these pull requests**, so nothing checks the migration. Close and reopen the pull request to start it.

## Token scopes

| Secret | Needs | Used for |
| --- | --- | --- |
| `ANGELIA_TOKEN` | scope `write` | `init` and the acknowledgements. Not `admin`. |
| `GH_TOKEN` | Contents and Pull requests, read and write, on one repository | push, pull request, release notes |
| `ANTHROPIC_API_KEY` | a key of its own, with a spend limit | the model |

## Costs and caps

A run without a pending event calls no model. Otherwise one run handles at most 5 events (`--max-events`), each with at most 20 turns, and uses at most 1,000,000 tokens in all. A run that fails after the model answered, for example on a push, pays for the same event again next time. So set a spend limit on the key. The log shows the tokens of each event.

## Fork it for another target

Use this repository as a template, then:

1. Replace `sample/` with your deployment, or point `--target-dir` at it. Keep a `go.mod` in the directory if the model can write Go files there, so your tests never run them.
2. Change [`scripts/check-sample.sh`](scripts/check-sample.sh) and the `sample` job to check your files. **Do not run what the model wrote**: the script reads the Compose file, runs only the official Angelia image, and gives it no network.
3. Check your other workflows. The agent's branch is in your repository, so a `pull_request` workflow can read secrets there: none may run files of the target with them.
4. Watch your dependencies in Angelia, and name the watches in `init --watch` and in the `watch` input of `agent.yml`.
5. Set the variables and secrets of your way to run it. Change or remove the `sample/**` rule in `renovate.json`.

A long-running agent could read `/v1/events/stream?consumer=` instead. This example does not: one run per hour is enough for a pull request.

## The command

`bin/angelia-agent init` creates or updates the consumer; the cursor does not move. `bin/angelia-agent run --once` handles the pending events. `bin/angelia-agent run --help` lists the flags.

`run --once` starts `angelia mcp` from `PATH` (Angelia v0.4.0), or uses `/mcp` with `--mcp-url`. It handles up to `--max-events` events (default 5) in order, edits only `--target-dir` (default `sample`) and targets `--base` (default: the current branch) of the clone in `--repo-dir`.

Except with `--dry-run`, it needs `git` and `gh` with `GH_TOKEN`; git gets the token from `gh`. Pull requests are opened in the repository of `origin`, with the label `angelia-agent` if the repository has it. `--dry-run` prints each pull request instead: it runs no `gh` command, starts from the local branch, looks at the first page of events only and acknowledges nothing, not even a skipped event. It still calls the model. `GH_TOKEN` is only needed for release notes that GitHub does not give without one.

`init`, and `run` without `--mcp-url`, need `ANGELIA_SERVER` or `--server`.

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

In the workflow, the key of the App is only in the step that creates the GitHub token, and the other secrets are only in the step that runs the agent. The GitHub token is for this repository only, without the permission to change workflows. The CI of the agent's pull request reads `sample/compose.yaml` but never runs it.

## Development

`make help` lists the targets. `make check-sample` checks the sample (Docker and `jq`). `make e2e` takes about six minutes. The tests need no key: see [the transcripts](internal/claude/testdata/README.md).

## License

[Apache-2.0](LICENSE).
