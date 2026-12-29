# Codex cloud threads

Findings for `backfill --codex-cloud` and `[codex_cloud]`, December 2026. The
service is undocumented. Field numbers come from the open-source Codex CLI
(`codex-rs/cloud-client`, Apache-2.0, which declares only part of the schema)
and from one read-only run against one account that recorded field numbers,
types and sizes only. OpenAI can change any of it without notice.

## Access

- Native gRPC over HTTP/2: `POST https://codex-cloud-backend.chatgpt.com` +
  `/oaiproto.codex_app_server_backend.ThreadService/<Method>`. The status is
  the `Grpc-Status` trailer, or a header when there is no body.
- Headers: `Authorization: Bearer <access token>`, `ChatGPT-Account-ID`.
- Login: `tokens.access_token` and `tokens.account_id` in
  `CODEX_HOME/auth.json`, with `auth_mode` `chatgpt`. The token is a JWT; `exp`
  is checked before use. Codex can keep the login in the system keyring
  instead (`cli_auth_credentials_store`); that is not read.
- `net/http` speaks enough gRPC for unary calls, so there is no gRPC
  dependency.

## Methods

Every reply is a page: field 1 is a message whose repeated field 1 holds the
rows, field 2 the next cursor. **Pages can be short and still have a cursor**
(4 rows for a limit of 20 were seen), so only a missing cursor ends a list.

| Method | Request fields |
| --- | --- |
| `ListThreads` | 1 cursor, 2 limit, 3 sort key (2 = updated), 4 direction (2 = descending), 5 archived, 6 originators {1 names}; empty = all |
| `ListItems` | 1 thread id, 3 cursor, 4 limit, 5 order (1 = ascending) |

Thread: 5 created and 32 updated (Unix seconds), 6 cwd, 9 ephemeral, 12 git
info {1 branch}, 14 id, 15 model, 17 name, 18 originator, 19 parent thread, 29 status (field 4
inside it = active). No thread seen had git info.

Only originators `codex_cloud` and `codex_work_cca` are imported, the allowlist
the Codex CLI uses for its own cloud list. One account also had a
`codex_work_desktop` thread, which the CLI hides too.

Item entry: 1 turn id, 2 item, 3 started and 4 completed (Unix ms). Inside the
item, one field from 1 to 19 is the kind and holds its body; fields 20 and 21
also appear and are ignored.

| Kind | Body fields | Cached as |
| --- | --- | --- |
| 1 user message | 2 content {1 parts {1 text {1}}}, 3 id | `message`, role user |
| 3 agent message | 2 id, 6 text | `message`, role assistant |
| 6 reasoning | 2 id, 3 summary (always empty so far) | `reasoning` |
| 7 command | 1 output, 2 command, 7 id, 12 status | call and output of `shell` |
| 8 file change | 1 changes {1 {1 diff, 2 kind, 3 path}}, 2 id, 3 status | call and output of `apply_patch` |
| 9 MCP call | 2 arguments, 5 id, 10 result {2 content}, 11 server, 12 status, 13 tool | call and output of `server.tool` |
| others | not mapped | an empty marker, read as meta |

Status: 1 in progress, 2 completed, 3 failed, 4 declined.

The MCP row is inferred: the CLI does not decode it, but the sizes and types
seen match its app-server fields in alphabetical order, with arguments and
content as `google.protobuf.Value`. In a real import all 78 MCP calls decoded
to arguments and result text.

## Cache

Lines have the shape of local rollout records, so `internal/transcript/codex`
parses them; `cloud_item` holds the item id. Files are append-only: a download
adds the items whose id is not there yet. In an active thread the first
unfinished item and everything after it wait. A thread that was active is
read again even if its update time, which has only seconds, did not move.

## Known gaps

- No token counts. The service sends none with threads or items.
- The largest command output seen was exactly 64 KiB, so the service probably
  cuts it there.
- An item edited after it completed keeps its first version.
- Kind 4 (function call output) appeared once and is not mapped.
- Whether tasks started in the older Codex web app are listed is not known.
