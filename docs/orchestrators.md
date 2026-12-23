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
- `kind` — `agent` (an agent CLI) or `api` (a chat model). Agent CLIs do agent jobs; an
  API provider does them too when it lists `code` or when you name it (see
  [Run jobs](#3-run-jobs)).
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
- `--kind agent|api` — the kind of job: `agent` changes files, `api` is text only.
- `--cap code,review` — require all listed capabilities.
- `--allow-paid` — allow `cost: "paid"` providers (only with the user's approval).
- `--allow-training` — allow `data_policy: "trains"` providers (only with the user's
  approval).
- `--job NAME` — optional job name (job ids are UTC timestamp plus name or random hex).
- `--timeout D` — override the provider timeout.
- `--json` — global flag, accepted before or after the command.

An API provider can do an agent job as well. muster is the agent then: it sends the
model your brief and the files the model asks for, makes the model's edits in the job's
copy, and returns the model's report. `--auto` considers API providers that list `code`;
with `--provider` you can name any of them. For these jobs:

- **Name the files the worker needs by their path in the brief.** Their content goes along
  with the first request. Free quotas count requests, so this matters.
- **Run the checks yourself.** The model cannot run commands. Its report says which
  checks are left; run them in the job workspace before you take the job.
- **Keep the task small and precise.** Free models are weaker than agent CLIs, and a job
  ends after 20 requests.
- The files the model reads are sent to that provider.
- The job may also be a question about the repository, such as a review: status
  `no_change`, with the answer in `response`.

API jobs need no repo; the answer is written to `<job>/response.md` and printed:

```sh
muster run --auto --kind api --cap text --brief brief.md --json
```

`muster run --json` reports the job id and the outcome. Capture the job id — it is the
argument to `show`, `diff` and `take`. Other fields:

- `status` — `ok`, `no_change`, `partial`, `limited`, `failed` or `no-provider`; `reason`
  explains all but `ok`.
- `changes` — the files an agent job changed.
- `response` — the answer of an API job, or the model's report when an API provider did an
  agent job.
- `provider`, `model`, and `skipped` with the providers passed over and why.

The job directory is
`<state>/jobs/<job-id>/` (resolve `<state>` with `muster paths --json`); its
`job.json` records provider, brief path, source, status, times and outcome, while
`output.log` and, for API providers, `response.md` hold the provider output.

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
reviewed. For API jobs, read `response.md` (or the printed answer). A worker's report is
only its claim: compare it with `changes` and the diff.

Status `no_change` means the agent exited 0 but left the workspace untouched. For a
coding brief that usually means the brief did not reach the agent or the agent gave
up, so read `output.log`.

Status `partial` (exit 5) means there is something, but not all of it: an agent job
stopped with changes in its workspace, for example at a limit, or a text answer was cut
off at the provider's output limit. Review what is there, and take it, or send a new job
for the rest.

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
| 4 | All candidates limited (rate limit, quota or login, or the request was too large) |
| 5 | Provider failed (non-limit failure), or the job is only partly done (`partial`) |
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
