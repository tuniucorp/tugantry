# TuGantry Automation API

**English** | [简体中文](zh-CN/automation-api.md)

The TuGantry Automation API lets authenticated users run repeatable API-driven integration workflows and scheduled triggers against their own projects and tasks. It is strictly user-scoped (not an impersonation API or separate scheduler) and shares the same authorization, runtime gates, queue, and journal pipeline as the web UI.

## Issuing & Using Tokens

Create a personal automation token under **Settings -> Personal Automation Tokens** (enabled when `APP_ENV` is `local`, `test`, or `vat`). The raw token (prefixed with `np_vat_`) is displayed once, expires after 14 days, and is stored as a SHA-256 hash on the Backend. Every token stays bound to the creating user's authenticated principal.

The minimum interval for scheduled tasks is controlled by Backend configuration `SCHEDULED_TASK_MIN_INTERVAL` (`15m` default, or `10m`). When a schedule fires while a task already has an active Turn, execution waits safely; multiple missed ticks collapse into the latest pending trigger without backfilling concurrent runs.

```bash
export TUGANTRY_URL=https://tugantry.example.com
export TUGANTRY_TOKEN="replace-with-personal-automation-token"
curl -sS -H "Authorization: Bearer $TUGANTRY_TOKEN" "$TUGANTRY_URL/api/v1/automation/capabilities"
```

Store tokens outside Git repositories with `0600` file permissions (for example `~/.config/tugantry/automation-token`), never commit them, and never paste them into prompts or chat logs. Logging out of the web UI does not revoke personal automation tokens; revoke compromised tokens explicitly in Settings.

## Contract & Capability Discovery

- `GET /api/v1/automation/capabilities`: Returns enabled features, granted scopes, and API version.
- `GET /api/v1/automation/openapi.json`: Returns the OpenAPI 3.1 specification.
- Responses include `X-Request-ID` and `X-TuGantry-Trace-ID`.
- Existing `v1` endpoints preserve backward-compatible field names and semantics.

## Endpoints

| Method | Path | Description |
| --- | --- | --- |
| `GET` | `/api/v1/automation/runtime` | Read current user Runtime status |
| `POST` | `/api/v1/automation/runtime/warm` | Asynchronously start or resume Runtime |
| `GET` | `/api/v1/automation/projects` | List user's projects and tasks |
| `POST` | `/api/v1/automation/projects` | Create a project via standard UI/Runtime validation |
| `PATCH` / `POST` | `/api/v1/automation/projects/{projectID}`, `.../archive` | Rename or archive a project |
| `POST` | `/api/v1/automation/projects/{projectID}/tasks` | Create a task |
| `PATCH` / `POST` | `/api/v1/automation/tasks/{taskID}`, `.../archive` | Rename or archive a task |
| `GET` | `/api/v1/automation/archives` | List archived projects and tasks |
| `POST` / `DELETE` | `/api/v1/automation/archived-{projects,tasks}/...` | Restore or permanently delete archives |
| `GET` | `/api/v1/automation/tasks/{taskID}/history?limit=6` | Paginate task conversation history |
| `POST` | `/api/v1/automation/tasks/{taskID}/turns` | Start a Turn and stream SSE events |
| `GET` | `/api/v1/automation/tasks/{taskID}/active-run` | Query active Run on the task |
| `GET` | `/api/v1/automation/tasks/{taskID}/runs/{runID}/events?after=0` | Resume SSE events from Runtime journal |
| `POST` | `/api/v1/automation/tasks/{taskID}/runs/{runID}/cancel` | Cancel the active Run |
| `GET` | `/api/v1/automation/tasks/{taskID}/queue` | List queued prompts |
| `POST` | `/api/v1/automation/tasks/{taskID}/queue` | Queue a prompt while the task is busy |
| `PUT` / `DELETE` | `/api/v1/automation/tasks/{taskID}/queue/...` | Reorder or cancel a queued prompt |
| `POST` | `/api/v1/automation/tasks/{taskID}/guidance/{queueID}` | Inject a queued item as live guidance into the active Run |
| `POST` / `GET` / `DELETE` | `/api/v1/automation/tasks/{taskID}/attachments/...` | Upload, read, and delete image/document attachments |
| `GET` | `/api/v1/automation/tasks/{taskID}/charts/{chartID}` | Read generated PNG or ECharts artifacts |
| `GET` / `PUT` | `/api/v1/automation/skills/...` | List or toggle approved skills (without exposing plaintext secrets) |
| `GET` / `POST` | `/api/v1/automation/scheduled-tasks/...` | List schedules/runs; prepare (`cron` or one-shot `runAt`), pause, resume, or delete schedules |
| `GET` / `POST` | `/api/v1/automation/confirmations/...` | Inspect and approve/reject unified confirmation items |
| `GET` | `/api/v1/automation/shared-*`, `.../participants`, `.../members` | Read-only shared workspace collaboration views |

For Turn execution, pass a deterministic 32-char lowercase hex `runId`:

```bash
curl -N "$TUGANTRY_URL/api/v1/automation/tasks/$TASK_ID/turns" \
  -H "Authorization: Bearer $TUGANTRY_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"runId":"0123456789abcdef0123456789abcdef","message":"Run non-destructive regression checks"}'
```

If `runId` is omitted, Backend generates one and returns it in `X-TuGantry-Run-ID`. SSE streams emit the same events as the web client (`turn_started`, thinking, tool lifecycle, `user_guidance`, artifacts, content, `done`, `error`).

Endpoints requiring an active Runtime/PVC may return `425 runtime_initializing`; inspect `state` and `progress` and retry safely once ready. Never automatically replay ambiguous HTTP failures or dropped streams on mutating Turn requests.

## Scopes & Idempotency

Tokens carry immutable scopes: `runtime:read`, `runtime:warm`, `workspace:read`, `workspace:write`, `turn:execute`, `artifact:read`, `attachment:write`, `confirmation:read`, `confirmation:decide`, and `collaboration:read`. Scopes gate endpoint families only and never bypass resource ownership checks.

Mutating endpoints (creating projects, creating tasks, queuing prompts, uploading attachments, preparing schedules) require an 8–128 character `Idempotency-Key` header. Backend stores request digests and responses for 24 hours: matching retries return the cached response with `X-TuGantry-Idempotent-Replay: true`, while reusing a key with different input returns `409 idempotency_key_conflict`.

## Security Boundaries

- Available only when `APP_ENV` is `local`, `test`, or `vat` (disabled with `404` otherwise).
- Tokens strictly represent their creator; project, shared-task, attachment, model, and queue authorization rules remain enforced.
- Artifact URLs returned in Automation history and SSE streams stay bound to the Automation auth scope and verify user/task access on every fetch.
- Audit logs record only Token ID, Subject, HTTP method, route template, status code, and timestamp—never bearer secrets, prompts, or tool outputs.
- Integrations that require delegated OIDC user tokens still depend on an active web OIDC session; Automation tokens never persist or replace OIDC refresh tokens.

## Attachment Policy & Compatibility

`GET /api/v1/automation/tasks/{taskID}/attachment-policy` (`attachment:write`) inspects effective limits (`legacy`, `enhanced`, or `unconfirmed`) without starting the Runtime pod.

With enhanced policy enabled, include `X-TuGantry-Attachment-Policy: 2` to upload up to 10 attachments per message, up to 50 MiB per document and 15 MiB per image (51 MiB max HTTP body, bounded globally to 5 concurrent uploads, 2 for automation, and 2 per user). `GET .../attachments/{attachmentID}?metadata=1` returns authorized metadata without re-filtering against write-time limits. When Runtime rejects an invalid attachment before inference, terminal `error` events include structured error codes and optional `inputRejected: true` so clients can safely preserve the user's draft for retry.
