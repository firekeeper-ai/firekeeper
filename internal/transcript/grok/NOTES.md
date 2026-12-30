# Grok Build transcript source

Grok Build (`grok`) keeps sessions in one of two layouts. Neither is a
published API, and both can change between releases.

- **1.x** was checked in December 2026 by running version 1.0.122
  (`@xai-official/grok` on npm) against a local stand-in for its model. The
  fixture under `testdata` is that run's output, trimmed, with invented prompts
  and replaced ids and paths.
- **2.x** is the release Cursor merged into. Its layout comes from xAI's
  documentation and from the MIT-licensed `kenn-io/agentsview` 0.53.0
  (`internal/parser/grok_agent_host.go`), which reads the same files. It was
  not checked against a running 2.x. Its fixtures are written by
  `internal/testenv/grokstore`.

Cursor CLI's own `~/.cursor` sessions are the `cursor` provider's. Cloud agents
run on xAI's servers and are not in these files; `../grokcloud` imports them.

## Layout

```text
$GROK_HOME                                (default ~/.grok)
  active_sessions.json                    open windows: session_id, pid, opened_at
  sessions/<url-encoded directory>/<id>/  1.x
    summary.json                          directory, title, times, branch, kind
    updates.jsonl                         the transcript
    usage.json                            tokens per prompt and model
    events.jsonl                          what the session is doing
  agent-host/sessions/<id>/               2.x
    meta.json                             directory, title, times
    session.sqlite                        the transcript
    usage.json                            as in 1.x
```

Ids are UUIDs; anything else is rejected. A 1.x session continued in 2.x is in
both layouts under one id. Only the 2.x copy is read, with the 1.x usage added,
because 2.x starts a new `usage.json`.

A subagent has a session of its own (`session_kind` is `subagent`). It is left
out, because the parent's usage includes it. A fork starts with a copy of its
parent's log and usage, so both sessions count those, as with Codex.

## 1.x: updates.jsonl

Each line is an Agent Client Protocol notification. Seq is the line index and
offsets are bytes. `params.update.sessionUpdate` says what it is:

| Update | Event |
| --- | --- |
| `user_message_chunk` | `user`; `system` when marked synthetic or hidden; an image is `meta` |
| `agent_message_chunk` | `assistant` |
| `agent_thought_chunk` | `meta`, with the thinking as text |
| `tool_call` | `tool_call` |
| `tool_call_update` | `tool_result` once `status` is `completed` or `failed`, else `meta` |
| `turn_completed` | `meta`, with the prompt's tokens |
| anything else | `meta` |

- Replies don't name their model. It is the one the last prompt names.
- `inputTokens` includes cached and cache creation tokens, and `outputTokens`
  includes reasoning. The counts cover the whole prompt and its subagents. When
  they span several models the event names none.
- Times are `_meta.agentTimestampMs`, which a fork keeps from its parent.

## 2.x: session.sqlite

`ItemTable` holds the manifest (`agentHost:sessionManifest`), whose
`latestRootBlobIdHex` names the root. `cursorDiskKV` holds blobs under
`agentKv:blob:<sha256>`. Messages are JSON; the rest is protobuf:

| Record | Fields read |
| --- | --- |
| root | 1 message ids, 8 turn ids, 13 archive ids |
| archive, one per compaction | 1 ids of the messages it replaced, 4 id of their summary |
| turn | 1 → { 1 prompt id, 2 step ids, 3 request id } |
| prompt | 25 started, 26 completed (Unix ms) |
| step | 1 reply { 1 text, 2 started }, 2 tool { 57 call id, 59 started, 60 done } |

Messages have no times, so they are matched to steps by request, text and call
id; one without a match takes the time of the message before it. The prompt is
in `<user_query>` tags, and other user text is context Grok Build added. After a
compaction the live list repeats messages of the archive under the same ids;
each is read once.

Grok Build replaces the root as the session grows and keeps usage in another
file, so there is no stored position to use as seq. It is
`section << 20 | index`. Every prompt starts a section, and so does a
compaction's summary. Usage takes the upper half of the indexes of the last
section its prompt's work reached. The offset is one past the last seq.

## Known gaps

- Rewinding a 2.x session to an earlier prompt gives later messages seqs that
  were used before. The reporter then reports an offset error or skips them.
- 2.x records no approval prompts, so `NEEDS INPUT` is never shown for it.
- The names of 2.x's background processes are assumed.
