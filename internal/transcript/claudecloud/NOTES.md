# Claude Code on the web (cloud sessions)

Findings from the internal API behind claude.ai/code, inspected October 2026
for `backfill --claude-cloud`. The API is undocumented. These are the shapes
seen from one account, not a published contract, and Anthropic can change them
without notice. Values below are shapes only; no transcript data is recorded
here.

## Access

- Base URL `https://api.anthropic.com/v1`, read-only `GET`s.
- Headers: `Authorization: Bearer <Claude Code OAuth access token>`,
  `anthropic-version: 2023-06-01`, `anthropic-beta: ccr-byoc-2025-07-29`,
  `x-organization-uuid: <org id>`. Without the beta header `/sessions` is a 404.
- The token is `claudeAiOauth.accessToken` (with `claudeAiOauth.expiresAt`,
  Unix milliseconds) of Claude Code's stored login. On macOS that JSON is the
  keychain item `Claude Code-credentials`; on Linux and Windows (and on macOS
  when the keychain has no item) it is the file
  `CLAUDE_CONFIG_DIR/.credentials.json`, default `~/.claude/.credentials.json`.
  The organization id is `oauthAccount.organizationUuid` in
  `CLAUDE_CONFIG_DIR/.claude.json`, else `~/.claude.json`. All are read, never
  written. `refreshToken` is never read: an expired token (with a minute of
  skew) fails with "run `claude` once", which refreshes it.
- The older `/session_ingress/session/<id>` endpoint, which community tools
  used, now answers 404.

## Endpoints

| Request | Reply |
| --- | --- |
| `GET /sessions` | `{data: [...], first_id, last_id, has_more}`. 29 sessions came back in one page with `has_more: false`. `?limit=1` was a 400, so the client sends no limit and follows `after_id` when `has_more` is true. |
| `GET /sessions/{id}` | One session object, same shape as a list item. Used for the sessions of Claude projects. |
| `GET /sessions/{id}/events?limit=N&after_id=<uuid>` | `{data: [event...], first_id, last_id, has_more}`. Oldest first. `limit` up to 1000 works (default 50). `after_id` continues after that event's `uuid`; `before_id` pages backward. A 1,545-event session paged completely with unique uuids. |

## Session object (fields used)

`id` (`session_01...`, not a UUID), `title`, `session_status`, `created_at`,
`updated_at`, `session_context.{cwd, model}` (cwd is empty in practice),
`session_context.sources[].url` (a `git_repository` with a GitHub URL, two
path segments: the repository),
`session_context.outcomes[].git_info.{repo, branches[]}` (repository as
`owner/name`, and branches), `external_metadata.current_branches` (a map with
an empty-string key to the branch),
`external_metadata.last_served_model`, `post_turn_summary.title`,
`configured_model`. Others seen and unused: `external_metadata.usage`
(tokens and cost), `session_url`, `tags`, `environment_id`, `origin`.
Some sessions lack `external_metadata`.

## Events

Each event is a flat object with `type`, `uuid`, `created_at`, `session_id`,
plus type-specific fields. Types seen, by frequency: `assistant`, `system`,
`user`, `control_request`, `control_response`, `env_manager_log`,
`rate_limit_event`, `result`, `active_goal`, `autocompact_state`,
`prompt_suggestion`, `control_cancel_request`.

- `user` and `assistant` carry `message` in the Anthropic messages shape
  (`role`, `content` string or blocks, and for assistant `id`, `model`, `usage`)
  plus `parent_tool_use_id` (null, or the tool call that spawned a sub-agent).
  They are the conversation, and what the importer keeps.
- Tool results are `user` events with `tool_result` blocks and a
  `tool_use_result` projection.
- The user's own prompts arrive as `user` events with string content and no
  `timestamp` (they carry `server_received_wall_ms`); the importer fills
  `timestamp` from `created_at`.
- Everything else is session plumbing and is dropped.
- There is no `cwd`, `gitBranch` or `sessionId` on events; those come from the
  list call.

## Mapping

Kept events are written as JSONL lines, one per event with the event's own
fields (`timestamp` filled, `isSidechain: true` when `parent_tool_use_id` is
set), to `~/.firekeeper/cloud/claude/<id>.jsonl`, with metadata in
`<id>.json`. `internal/transcript/claude` parses them (`claude.ReadAs`, since
the file name is not a UUID). `seq` is the line index, so a transcript is only
ever rewritten with its earlier lines unchanged, which keeps saved offsets
valid.

## Claude projects

Inspected December 2026 with a Claude Code login and the same headers as
above. Only field names and types were recorded.

A project is a "channel": a chat session (the coordinator) and a session per
thread. None of them is in `GET /sessions`, but `GET /sessions/{id}` and
`/events` answer for them in the shapes above.

| Request | Reply |
| --- | --- |
| `GET /code/channels?scope=joined&include_archived=true&limit=200` | `{data: [...], offered_runtimes}`. Used: `id` (`chan_...`) and `channel_session_id` (the chat's session, as `cse_...`). |
| `GET /code/channels/{id}/timeline?thread_roots_only=true&omit_reactions_and_attachments=true&limit=200` | `{data: [...], linked_sessions}`. One item per thread. Used: `bound_sessions[].id` (`cse_...`). |

- `cse_X` and `session_X` name the same session.
- A prompt is a `user` event whose string content is XML (`<wake ...>`), with
  the same data in `wake_envelope.messages[]` (`from`, `trigger`, `body`).
  Text the project adds for Claude has `isSynthetic: true`.
- Replies are `mcp__hearthbot__post_message` tool calls, with the text in
  `input.text`.
- The cache keeps events as received; `readable` changes role and text when
  they are read. Raw, tokens and `seq` are untouched.
- Not known: how either list continues past its limit, and what
  `linked_sessions` holds (it was empty). A full page gives a warning.
- `/code/sessions/{id}` and its `/events` also answer, in other shapes
  (events nest under `payload`). Not used.

## Known gaps

- The credentials file layout on Linux and Windows was not inspected on a
  real machine for this work. The field names are the ones the macOS keychain
  item uses and `internal/claudelimits` already reads from the same file; a
  file that does not match fails with "could not be parsed", never a guess.
- No token refresh. A machine that does not run `claude` for a while (the
  access token lasts hours) stops syncing until `claude` is run again; the
  daemon logs it once and shows it on the Overview tab.

## Daemon poller

`[claude_cloud] enabled = true` (off by default, `claude` must be in
`providers`) makes the daemon run a cloud pass every `interval` (default 15m,
minimum 10m), after its normal cycle. A pass is one `GET /sessions` (all
pages), the Claude projects (below), event downloads for at most 25 sessions whose `updated_at` moved
since the cache, then the normal reporter pass over the cache, which uploads
only lines past the saved offset. The first window is `scan_lookback`. A pass
that hits the 25 cap runs again after a minute, but only when no session
failed. Any whole-pass failure backs off: the interval, doubled per failure,
capped at 6 hours, lengthened (never shortened) by a `Retry-After`; the same
error is logged once. Whole-pass failures are no login, expired, a changed
shape, and any of 401, 403, 408, 429, 5xx or no reply, whether on the list or
on one session's `/events` (`AccountWide`): those say the login or the API is
unusable, so the pass stops instead of asking for the next session, and what
it cached before the stop is still uploaded. A 404 or a malformed reply for
one session is that session's problem: it is a warning, the pass goes on,
and the session costs one request per pass until it works or leaves the
list. The
last outcome is in `~/.firekeeper/claude-cloud-status.json` (no secrets) for
the TUI.

Projects cost one request for the list, one per project and one per session
asked about, because the timeline items used here carry no session update
time. A pass asks about at most 50 sessions that are new or changed within 24
hours and 25 others, longest unchecked first, and stops asking once the 25
downloads are used up. What was checked is kept in memory only, so a restart
goes through all of them again, 50 a minute. No access to projects (403 or
404 on the list) is logged but not shown on the Overview tab.

- `session_context.cwd` is an empty string on every session seen (29 of 29).
  The importer uses `/claude-cloud/<owner>/<repo>` in its absence. An API cwd
  is displayed if provided, but neither path is resolved on this machine.
- Local exclusions and Git metadata do not apply to cloud sessions.
- Sub-agent messages are kept as meta events, not as a separate transcript.
