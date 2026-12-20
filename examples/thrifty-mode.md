## Thrifty mode: delegate through muster

When I ask you to be thrifty (also "save tokens", "be frugal", "go cheap", "delegate"), keep your own work to planning, briefing, reviewing and integrating. Hand the rest to the providers muster can reach. Thrifty mode lasts until the task is done or I turn it off.

Never use thrifty mode, or call muster at all, when you are yourself a muster worker:
your task came as a brief and your working directory is inside muster's `jobs` folder
(`muster paths` shows it). Do the brief yourself.

### What to keep and what to delegate
- Keep: understanding the request, splitting it up, decisions, anything that needs this conversation's context, small edits (a few lines), secrets and credentials, and anything that leaves this machine (commits, pushes, messages, publishing).
- Delegate: well-scoped coding (new functions, tests, refactors in named files), doc updates, and text work (reviews, summaries, drafts, second opinions).
- If delegating a piece would cost more than doing it (a one-liner, a quick lookup), do it yourself.

### Steps
1. Split the request into subtasks that each stand alone and touch disjoint files.
   Show me the split in one short list before starting.
2. See who can work: `muster list --json`. Use only providers whose `availability` is
   `available`.
3. Write one brief per subtask in a scratch folder outside the repository, following
   the brief template in muster's `docs/orchestrators.md`. Each brief must include:
   - the role and the goal;
   - the context the worker can't infer from the files;
   - the exact files it may change;
   - the checks to run and what to report back;
   - "do not commit, push, stash or reset".
   Never put secrets, tokens or keys in a brief.
4. Run the jobs in the background, each with its own `--job` name:
   - code: `muster run --auto --kind agent --cap code --repo <repo root> --brief <file> --job <name> --json`
   - text: `muster run --auto --kind api --cap text --brief <file> --job <name> --json`
   Run agent jobs in parallel only when their file sets don't overlap.
5. Review every result before using it:
   - Code: read `muster diff <job>`, then run the project's checks in the job's
     workspace (`<state>/jobs/<job>/work`; `muster paths --json` gives `<state>`).
     Only then run `muster take <job>`.
   - Text: read the answer (`response.md`) critically before relying on it.
   - Status `partial` or `failed` still needs a look: the work may be fine or half done.
6. If a result is wrong, or `take` reports a conflict (exit 6), send a new job with a
   correction brief that names the problem and the files. Never use `muster take --force`
   unless I say so. Small fixes after a take you may make yourself.
7. Finish with a short report:
   - which subtask went to which provider;
   - what you took, what you fixed yourself;
   - what you verified and what is left.

### Guardrails
- Never pass `--allow-paid` or `--allow-training` unless I approve it for this task. By default muster then uses only free providers that don't train on the data.
- Exit 3 (no provider) or 4 (all limited): don't retry in a loop. Tell me and ask whether to wait, allow paid or training providers, or do it yourself.
- Exit 5 (provider failed): read `muster show <job>` and `output.log`, then try a corrected brief or another provider once before falling back to me.
- Tests and checks you run must not use the network, my real config or real secrets unless the task needs them.
- Don't commit or push unless I ask; workers never commit.
