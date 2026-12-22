# Orchestrator protocol

This page is for an AI agent that delegates subtasks to other AI providers through
muster. Follow the protocol below; it works for both agent jobs (which edit files in
an isolated copy of a repository) and API jobs (text in, text out).
[examples/thrifty-mode.md](../examples/thrifty-mode.md) turns this protocol into
standing instructions an agent follows whenever the user asks it to be thrifty.

## 1. See who is available

```sh
muster list --json
```

This prints a JSON array. Each element has:

- `id` — pass to `muster run --provider` or `muster check`.
- `kind` — `agent` or `api`.
- `capabilities` — tags such as `code`, `review`, `docs`, `text`, `long-context`.
- `cost` — `free` or `paid`.
- `data_policy` — `no-training`, `may-log`, `trains` or `unknown`.
- `availability` — `available`, `disabled until <time>: <reason>`, or `missing <exe>`.
- `description` — optional human-readable description.

Choose only providers whose `availability` is `available`. Use `muster check [ids...]`
if you need to verify a provider before a batch (API checks confirm the secret exists
and `GET /models` lists the model; `--deep` sends a one-line chat request). Note that
starting a disabled provider through `--provider` is still governed by its state; check
availability first. Warnings (for example unknown config fields) go to stderr and are
not part of the JSON on stdout.

## 2. Write a self-contained brief per subtask

Write a Markdown file for each subtask. It must contain everything the worker needs:
its role, context, the files it is allowed to touch, the checks it must run, and "do
not commit". See the [brief template](#brief-template).

Never put secret values, tokens, API keys or credentials in a brief — not even for
providers you trust. Providers get secrets from muster's secret store via configuration
references (`secret:<name>`), never from prompt text.

## 3. Run jobs

Agent jobs (the provider CLI edits files in an isolated copy of the repo):

```sh
muster run --auto --kind agent --cap code --repo . --brief b.md --json
```

or select specific providers in order:

```sh
muster run --provider opencode-iceman --brief b.md --repo . --json
```

Useful options:

- `--repo DIR` — required for agent jobs; the source directory copied into the job.
- `--kind agent|api` — restrict candidates.
- `--cap code,review` — require all listed capabilities.
- `--allow-paid` — allow `cost: "paid"` providers (only with the user's approval).
- `--allow-training` — allow `data_policy: "trains"` providers (only with the user's
  approval).
- `--job NAME` — optional job name (job ids are UTC timestamp plus name or random hex).
- `--timeout D` — override the provider timeout.
- `--json` — global flag, accepted before or after the command.

API jobs need no repo; the answer is written to `<job>/response.md` and printed:

```sh
muster run --auto --kind api --cap text --brief brief.md --json
```

`muster run --json` reports the job id and the outcome. Capture the job id — it is the
argument to `show`, `diff` and `take`. The job directory is
`<state>/jobs/<job-id>/` (resolve `<state>` with `muster paths --json`); its
`job.json` records provider, brief path, source, status, times and outcome, while
`output.log` and, for API jobs, `response.md` hold the provider output.

You may run jobs in parallel only on **disjoint files**: each worker must be allowed to
edit a different set of files, because `muster take` applies whole-file changes and
overlapping jobs would conflict.

## 4. Review the result before taking it

```sh
muster diff JOB
muster show JOB
```

Read the unified diff, then run the project's checks in the job workspace
(`<state>/jobs/JOB/work`) where appropriate. Do not take a change you have not
reviewed. For API jobs, read `response.md` (or the printed answer).

Status `no_change` means the agent exited 0 but left the workspace untouched. For a
coding brief that usually means the brief did not reach the agent or the agent gave
up, so read `output.log`.

## 5. Take the changes

```sh
muster take JOB
```

`muster take` applies the job's changes to the source directory. It refuses with exit
code 6 (`*ConflictError`) if any affected file in the source no longer matches its
base hash or an added file already exists. If the changes are rejected by review or
conflict, do not force blindly: send a correction brief as a new job that describes
the problem and the files concerned. Use `muster take JOB --force` only when the user
explicitly asks for it.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | OK |
| 1 | Other error (bad config, I/O, etc.) |
| 2 | Usage error |
| 3 | No provider available |
| 4 | All candidates limited (disabled by rate limit/login state) |
| 5 | Provider failed (non-limit failure) |
| 6 | Conflict on `muster take` |

On exit code 3 or 4, report that no usable provider is available; do not retry in a
tight loop. On 5, inspect the output and decide whether a different provider or a
corrected brief is appropriate. On 6, review the conflicting paths and create a new
correction job instead of forcing.

## Rules

1. **Disjoint files for parallel jobs.** Never run two agent jobs in parallel if their
   allowed file sets overlap.
2. **Review before take.** Run `muster diff JOB` and the relevant checks before
   `muster take JOB`.
3. **Paid and training providers need the user's approval.** Do not pass
   `--allow-paid` for providers with `cost: "paid"` or `--allow-training` for
   providers with `data_policy: "trains"` unless the user explicitly approved it for
   this task.
4. **Never send secrets in briefs.** Reference secrets only through muster's config
   and secret store; keep tokens out of prompts, briefs, logs and diffs.
5. **Do not commit.** Briefs tell workers not to commit, and the orchestrator must not
   commit or push unless the user asks.
6. **Self-contained briefs.** The worker sees only the brief, the job workspace and
   what its provider already knows; include the role, context, constraints, files,
   checks and expected format.

## Brief template

```markdown
# Task: <short title>

## Role
You are <role, e.g. a careful Go engineer implementing one subtask>.

## Goal and context
<What needs to change and why. Include relevant interfaces, file names and
constraints the worker cannot infer from the workspace alone.>

## Files you may change
- `path/to/file1.go`
- `path/to/file2_test.go`

Do not edit any other file. Do not commit, push, stash or reset.

## Requirements
- <Specific behaviour, API signatures, edge cases.>
- <Follow the repository's AGENTS.md / conventions.>

## Checks to run
- `gofmt -l .`
- `go vet ./...`
- `go test ./...`

Report what you changed and the exact check results. If a check fails for reasons
outside your files, report it instead of editing unrelated code.

## Out of scope
- <Things the worker must not touch or decide.>

Never include secrets or API keys in this brief or in any file.
```
