# Adding providers

Providers are described in `<user config>/providers.json` (`muster setup` writes a
built-in catalog there: the known agent CLIs plus free API providers generated from
awesome-free-ai; `muster paths` shows the location) or in the host
`<host config>/providers.json`. Both are optional. User entries replace host entries
with the same `id` completely; `{"id": "x", "remove": true}` in the user file removes
the host entry.

A provider file has this shape:

```json
{
  "schema": 1,
  "providers": [ ... ],
  "secrets": { ... }
}
```

Unknown JSON fields are reported as warnings. Run `muster list` and `muster check` after
editing. `muster setup` already writes these agent templates as part of its built-in catalog;
the templates below match it and can be copied or adapted.

## Agent CLI providers

Agent providers run an argv array (no shell) in the job workspace. `command` is
required. Placeholders available in `command` elements and `env` values: `{model}`,
`{prompt}`, `{prompt_file}`, `{workdir}`. Set `"stdin": "prompt"` to send the brief on
standard input. `requires` defaults to `[command[0]]`. `env` values of the form
`secret:<name>` are resolved from the secret store; anything else is literal.

### OpenCode

```json
{
  "id": "opencode-iceman",
  "kind": "agent",
  "description": "OpenCode with the Iceman free model",
  "capabilities": ["code", "review", "docs", "text"],
  "strength": 4,
  "order": 10,
  "cost": "free",
  "data_policy": "unknown",
  "command": ["opencode", "run", "--standalone", "--auto", "-m", "{model}", "-"],
  "stdin": "prompt",
  "model": "opencode/iceman-free"
}
```

Log in with `opencode auth login` or pass an API key via `env`, for example
`"env": {"OPENROUTER_API_KEY": "secret:openrouter"}` after
`muster secret set openrouter`.

### Codex CLI

```json
{
  "id": "codex",
  "kind": "agent",
  "description": "OpenAI Codex CLI",
  "capabilities": ["code", "review", "docs", "text"],
  "strength": 5,
  "order": 20,
  "cost": "paid",
  "data_policy": "unknown",
  "command": ["codex", "exec", "--skip-git-repo-check", "-s", "workspace-write", "-m", "{model}", "-"],
  "stdin": "prompt",
  "model": "gpt-6-luna"
}
```

Codex login is `codex login`. Because `cost` is `paid`, automatic selection needs the
user's approval (`--allow-paid`).

### Gemini CLI

```json
{
  "id": "gemini-cli",
  "kind": "agent",
  "description": "Google Gemini CLI",
  "capabilities": ["code", "review", "docs", "text"],
  "strength": 3,
  "order": 40,
  "cost": "free",
  "data_policy": "trains",
  "command": ["gemini", "--yolo", "--skip-trust", "-m", "{model}", "-p", "{prompt}"],
  "model": "gemini-3.8-flash",
  "env": {"GEMINI_API_KEY": "secret:gemini"}
}
```

Store the key with `muster secret set gemini` if you use `GEMINI_API_KEY`; otherwise
use Gemini CLI's interactive login. The free tier may use content to improve Google
products, so `data_policy` is `trains` and automatic selection needs `--allow-training`
and the user's approval.

### GitHub Copilot CLI

```json
{
  "id": "copilot",
  "kind": "agent",
  "description": "GitHub Copilot CLI",
  "capabilities": ["code", "review", "docs", "text"],
  "strength": 4,
  "order": 30,
  "cost": "paid",
  "data_policy": "unknown",
  "command": ["copilot", "--allow-all-tools", "-p", "{prompt}"]
}
```

Log in by running `copilot` and then `/login`. It requires an active GitHub Copilot
subscription and is `paid`, so automatic selection needs the user's approval. It does
not run on Intel Macs: its darwin-x64 binary, shipped by both npm and Homebrew, crashes at
start (seen with 1.0.129), so `muster setup` does not offer to install it there.

### Google Antigravity CLI

```json
{
  "id": "agy",
  "kind": "agent",
  "description": "Google Antigravity CLI",
  "capabilities": ["code", "review", "docs", "text"],
  "strength": 3,
  "order": 50,
  "cost": "free",
  "data_policy": "trains",
  "command": ["agy", "--dangerously-skip-permissions", "-p", "{prompt}"]
}
```

Homebrew's suggested replacement for its disabled `gemini-cli` formula; a different CLI
from Gemini CLI. Install it on macOS with `brew install --cask antigravity-cli`; on Linux
and Windows use the official installer from the
[Antigravity CLI docs](https://www.antigravity.google/docs/cli-overview). Log in with
`agy login`. For individual accounts, free and paid, Google uses prompts, code context
and responses to improve its products and models while Enable Telemetry is on (the
default; see the [Antigravity terms](https://antigravity.google/terms)), so
`data_policy` is `trains` and automatic selection needs `--allow-training` and the
user's approval. Without `--model` it uses the CLI's default model; add
`"--model", "{model}"` and a `model` to pick one (`agy models` lists them).

## API providers

API providers speak the OpenAI-compatible `/chat/completions` protocol (with SSE
streaming and `/models` for checks). Required fields are `api.base_url` and
`api.model`; `api.secret` is optional and, when absent, no `Authorization` header is
sent. Other fields: `api.max_output_tokens` (default 8192), `api.temperature`, and
`api.system` (system prompt). Default timeout is 15m.

Store the secret by name, for example `muster secret set openrouter`, then reference
that name in `api.secret`. `muster secret where openrouter` shows where it is stored
without revealing the value. Secrets are never put in `providers.json`. A provider
whose secret cannot be found shows `missing secret <name>` in `muster list` and is
skipped by `muster run`, so unused entries never stop a job.

`api.model` may be `"auto"` when you do not know a model id: muster lists the
provider's models, picks a chat model (a router id such as `openrouter/free` first,
then ids marked free, never embedding, audio, image or similar models) and remembers
the pick for 24 hours. The pick is a heuristic; `muster check <id>` shows it, and you
can replace `"auto"` with any id from the provider's model list.

### Letting an API provider change files

API providers do text jobs. They can also do agent jobs, in which muster itself acts as
the agent: it sends the model the brief and the files it asks for, makes its edits in the
job's copy of the repository and returns its report. Name the provider to try it:

```sh
muster run --provider groq --repo . --brief task.md
```

To let `--auto` choose it for such jobs, add `code` to its capabilities:

```json
"capabilities": ["text", "review", "code"]
```

`muster setup` never does that for you, because the provider then receives files of your
repository: check its `data_policy` and terms first. Also:

- Choose a capable model by its id. `auto` takes the first free model by name, whatever it
  is good at, and a router such as `openrouter/free` may answer every request of a job
  with another model.
- A small job takes 1 to 5 requests, and none takes more than 20. muster waits up to 2
  minutes for a per-minute quota; at a longer limit the next API provider goes on with the
  job. A quota of a few thousand tokens per minute only carries small jobs.
- Providers from the built-in catalog have `order` 200 and above, so agent CLIs come first.
  Lower the number to prefer an API provider.
- Reasoning counts as output. If answers are cut off, raise `api.max_output_tokens`, to
  24000 for example, and lower it if the provider refuses the default of 8192.
- The model cannot run commands, so run the project's checks before `muster take`.

### OpenRouter (OpenAI-compatible)

```json
{
  "id": "openrouter-flint",
  "kind": "api",
  "description": "OpenRouter free model",
  "capabilities": ["text", "review"],
  "strength": 3,
  "order": 30,
  "cost": "free",
  "data_policy": "may-log",
  "api": {
    "base_url": "https://openrouter.ai/api/v1",
    "model": "recursive/flint-v1.1:free",
    "secret": "openrouter",
    "max_output_tokens": 8192,
    "temperature": 0.2
  },
  "timeout": "15m"
}
```

```sh
muster secret set openrouter
```

### Google Gemini (OpenAI-compatible endpoint)

```json
{
  "id": "gemini-api",
  "kind": "api",
  "description": "Google Gemini via OpenAI-compatible API",
  "capabilities": ["text", "long-context"],
  "strength": 3,
  "order": 50,
  "cost": "paid",
  "data_policy": "trains",
  "api": {
    "base_url": "https://generativelanguage.googleapis.com/v1beta/openai",
    "model": "gemini-3.8-flash",
    "secret": "gemini"
  },
  "timeout": "15m"
}
```

```sh
muster secret set gemini
```

Replace the model id with one available to your key. Set `data_policy` accurately
(`trains` requires `--allow-training` with the user's approval) and `cost` to match
your billing.

### Local llama.cpp / LM Studio

```json
{
  "id": "local-llama",
  "kind": "api",
  "description": "Local OpenAI-compatible server (llama.cpp or LM Studio)",
  "capabilities": ["text"],
  "strength": 2,
  "order": 90,
  "cost": "free",
  "data_policy": "no-training",
  "api": {
    "base_url": "http://localhost:8080/v1",
    "model": "local-model"
  },
  "timeout": "15m"
}
```

Omit `api.secret`: no `Authorization` header is sent when it is absent, which is
usually what local servers expect. Adjust `base_url` (for example to the port your
server listens on) and set `model` to the model id the server exposes; `muster check
local-llama` verifies that `GET /models` lists it.

## Common provider fields and secret overrides

- `id`: `^[a-z0-9][a-z0-9._-]{0,63}$`, unique.
- `capabilities`: free-form lowercase tags; well-known: `code`, `review`, `docs`,
  `text`, `long-context`.
- `strength`: 1..5 (default 3); `order`: lower is preferred (default 100).
- `cost`: `free` or `paid` (default `paid`).
- `data_policy`: `no-training`, `may-log`, `trains`, `unknown` (default `unknown`).
- `timeout`: Go duration (default 45m agents, 15m APIs).
- `limit_patterns`, `login_patterns`: extra case-insensitive Go regexps used to detect
  rate limits or login failures in provider output / errors.
- `max_prompt_bytes`: agent prompt limit before failing unless `{prompt_file}` or
  `stdin` is used (default 100000).

Secret overrides in the top-level `secrets` map control where a named secret is read:

```json
"secrets": {
  "openrouter": {"env": "OPENROUTER_API_KEY"},
  "zai": {"keychain_service": "opencode-zai"}
}
```

Available keys are `env` (read an existing environment variable first),
`keychain_service` (macOS Keychain), `service` (Linux/BSD `secret-tool`), and `target`
(Windows Credential Manager). `MUSTER_SECRET_<NAME>` (upper-cased, `.`/`-` to `_`) is
always checked before the OS store.

### Exporting and importing secrets

`muster secret export` and `muster secret import` move stored values in an encrypted
versioned bundle (`muster-secret-bundle` v1, PBKDF2-HMAC-SHA256 + AES-256-GCM; no
plaintext mode). The passphrase is read without echo (anything but empty is accepted) or from
a 0600 file with `--passphrase-file PATH`, never from argv or the environment.
`export --all` covers every referenced secret (`api.secret`, top-level `secrets` keys
and agent `env` `secret:<name>` values), including environment overrides, and reports
each source via `Where` without values. `import --file PATH` decrypts and validates
the whole bundle before writing; it skips existing names unless `--overwrite` is
given, writes through the same store chain (`Set`, including these overrides, never
environment variables), and reports names shadowed by the environment. (Import also
keeps its existing `--from-env` and `--dotenv PATH` sources.) Export files remain
sensitive encrypted data. `providers.json`, agent CLI logins/OAuth and state are not
included.
