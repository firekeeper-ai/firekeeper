# Grok Build cloud agents

Findings for `backfill --grok-cloud` and `[grok_cloud]`, December 2026, from
xAI's documentation of the
[Cloud Agents API](https://docs.grok.com/build/agents-window/cloud-agent/api/endpoints)
and the type declarations of its SDK (`@cursor/sdk` 1.7.0 on npm). **No request
has been made to the real API**: the fixtures are written from those sources.

## Access

- `https://api.cursor.com`, `Authorization: Bearer <key>`. Keys are made at
  grok.com/dashboard/api-keys. The API is still on Cursor's domain.
- The key's type must be **Grok Build** (`grok_`, or `crsr_` for older ones) with
  the permission to run agents. The dialog's default type, Grok API (`xai-`), is
  for the model API. A key that is wrong, expired or revoked gets 401, one
  without the permission 403. A team key acts as the team, not as its maker.
- Only GETs are sent:

| Request | Used for |
| --- | --- |
| `/v1/agents` | the key owner's agents, archived ones included, newest first by creation |
| `/v1/agents/{id}` | the repository, which the list leaves out |
| `/v1/agents/{id}/runs` | the runs, newest first |
| `/v1/agents/{id}/runs/{run}/stream` | the events of one run (server-sent events) |
| `/v1/agents/{id}/runs/{run}` | the final reply, when the stream has none |
| `/v1/agents/{id}/usage` | tokens per run |

- Lists give `items` and `nextCursor`, at most 100 a page.
- A caller may open 60 streams a minute and 600 an hour. A client waits before
  the 51st in a minute. Beyond the hourly limit the API answers 429.

## Runs

An agent is one session. A run is one prompt and the work on it. It is imported
once its status is `FINISHED`, `ERROR`, `CANCELLED` or `EXPIRED`; the runs after
an unfinished one wait, so the transcript stays in order.

There is no endpoint for an agent's messages. The stream of a run is replayed
instead, and the API keeps it for a limited time
(`X-Cursor-Stream-Retention-Seconds`, length not documented). After that it
answers 410, and only the final reply, the times and the tokens are left. Once
one run's stream is gone, those of runs that ended earlier are not asked for.

| Event | Cached as |
| --- | --- |
| `assistant`, `thinking` | text pieces, joined until another kind follows |
| `tool_call` | the call when first seen, its result when `completed` |
| `interaction_update`, type `user-message-appended` | the prompt |
| the same, type `step-completed` | counts a turn |
| the same, type `turn-ended` | tokens, if the usage endpoint has none for the run |
| other types of it | skipped; they repeat the events above |
| `result`, `done` | the end; a stream without either is incomplete and is retried |

Tokens: the usage endpoint counts no token twice, so its `inputTokens` leave out
the cache. In `turn-ended` and in Grok's own files, input includes it. The cache
file uses the latter.

The usage endpoint reports zeros, and omits `usageUuid`, until a run's tokens
are recorded. A finished run whose cache line is not marked as coming from that
endpoint is asked about again on later syncs, even when the agent's update time
has not moved, for up to seven days after the run ended. When the counts
arrive, a `turn_completed` correction is appended with only the missing tokens,
so a reporter that already uploaded the original line adds the rest and a full
re-read sums to the recorded total. A usage reply that is not 2xx or not the
documented shape is recorded as a warning; the run is still imported, with
stream tokens if the stream had any. A correction does not change the agent's
update time. The daemon still uploads it after its lookback, including after a
restart, while the cache file is longer than the reporter's saved offset. That
also covers a correction written by an older build. Usage retries have their
own per-pass cap, start with the agents checked longest ago, and wait for the
normal poll interval.

An event id looks like `<Unix ms>-<n>`. The API calls ids opaque, so one is used
as a time only when it falls inside its run.

## Cache

Lines have the shape of a 1.x `updates.jsonl` (see `../grok/NOTES.md`), so the
Grok parser reads them. Each run ends in a `turn_completed` line whose
`cloud_run_done` is the run id. A later usage correction is another
`turn_completed` line whose `cloud_run_usage` is that run id. A settle marker
is the same kind of line with no usage, written when the recorded counts
cannot raise the cached total. Files are append-only. Each agent is locked
while its cache files are read and replaced, so a backfill and the daemon
cannot overwrite each other's append.

## Known gaps

- The prompt is in the optional detailed events only. A run without them, or
  whose stream has expired, has no prompt.
- The API names no model for an agent or run, so sessions show none.
- It names no directory either. `/grok-cloud/<owner>/<name>` stands in.
- Arguments and results the API found too large are left out by it.
- Whether agents of Projects are in the list is not documented.
