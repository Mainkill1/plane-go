# Plane Work Item Query Service

This service is the first implementation slice of the Plane performance overhaul. It moves the read-heavy work item list/detail path out of Django/DRF and into a small Go service backed by a PostgreSQL projection table.

## Runtime

- HTTP service: `work-item-query`
- Dispatcher service: `work-item-dispatcher`
- Default port: `8090`
- Public route through Caddy: `/api/v2/work-items*`
- Source of truth: PostgreSQL
- Projection table: `work_item_read_models`
- Auth:
  - `X-Api-Key` is validated directly against `api_tokens`.
  - Browser sessions are validated by calling Django at `PLANE_API_INTERNAL_URL/api/users/me/`.
  - Project access is checked against `project_members` and workspace-admin membership before data is returned.

## API

### `GET /api/v2/work-items`

Required query params:

- `workspace_id`
- `project_id`

Optional filters:

- `state_id`
- `state_group`
- `priority`
- `assignee_id`
- `label_id`
- `cycle_id`
- `module_id`
- `archived=true|false`
- `include_drafts=true`
- `include_deleted=true`
- `sort=updated_at|created_at|sort_order`
- `limit`
- `cursor`

Pagination is keyset-only. The response returns `next_cursor` when another page is available.

### `GET /api/v2/work-items/{id}`

Returns one projected work item after scope and permission checks.

### `GET /api/v2/work-items/board`

Required query params:

- `workspace_id`
- `project_id`

Optional board params:

- `group_by=state|state_group|priority|cycle|assignee|label|module`
- `subgroup_by=state|state_group|priority|cycle|assignee|label|module`
- `limit_per_group`
- all list filters supported by `GET /api/v2/work-items`

The board endpoint uses a single windowed query over the read model. It returns compact groups with `count` plus up to `limit_per_group` items for each group/subgroup pair. It does not use offset pagination or one count query per group.

### Writes

`POST /api/v2/work-items` creates a work item through the Go service. The write path preserves the critical Django behaviors used by large work item flows:

- per-project advisory locking for sequence allocation;
- default state lookup;
- sort-order allocation inside the selected state;
- completed timestamp sync for completed states;
- `issue_sequences` row creation;
- assignee, label, cycle, and module relation writes;
- trigger-backed read-model refresh.
- durable `work_item_mutation_events` outbox rows for downstream activity, notification, and webhook dispatch.

`PATCH /api/v2/work-items/{id}` updates compact work item fields and relationships. `DELETE /api/v2/work-items/{id}` performs a soft delete and clears active work item relations.

Create and update accept rich editor fields on the same work item payload:

- `description_html`
- `description_json`
- `description_binary`

The Go write path stores these on `issues`, keeps `description_stripped` synchronized, validates base64 binary payloads with the same 10MB ceiling used by Django, and updates `issue_description_versions` in the same transaction. Immediate same-user edits update the latest version row; otherwise a new version row is inserted.

### Comments

The service also owns the compact comment path for work items:

- `GET /api/v2/work-items/{id}/comments`
- `POST /api/v2/work-items/{id}/comments`
- `PATCH /api/v2/work-items/{id}/comments/{comment_id}`
- `DELETE /api/v2/work-items/{id}/comments/{comment_id}`

Comment writes update both current Plane storage locations: `issue_comments` and the linked `descriptions` row. Deletes are soft deletes. Create, update, and delete each write a `work_item_mutation_events` row with the comment id so the dispatcher can preserve `issue_comment_id` in `issue_activities`.

### Links

The service owns compact work item link CRUD:

- `GET /api/v2/work-items/{id}/links`
- `POST /api/v2/work-items/{id}/links`
- `PATCH /api/v2/work-items/{id}/links/{link_id}`
- `DELETE /api/v2/work-items/{id}/links/{link_id}`

Link writes target `issue_links`, normalize missing schemes to `http://`, reject duplicate active URLs on the same issue, and rely on the read-model trigger to update `link_count`. Link create/update writes also enqueue `link.metadata_requested` so the dispatcher can crawl bounded HTML title and favicon metadata, merge the crawled payload into `metadata`, and fill the display `title` only when the user did not supply one.

The web issue service now calls this compact endpoint for normal work item links. Epic links stay on the legacy route because this service does not own the epic domain.

Legacy Django link create/update endpoints emit `link.metadata_requested` rows into the same outbox instead of dispatching the old Python/Celery crawler. That event is metadata-only and intentionally does not create an issue activity row, because the legacy endpoint still owns its existing activity task. Compact Go notification fanout applies only to Go-owned activity events.

### Reactions

The service owns compact issue and comment reaction CRUD:

- `GET /api/v2/work-items/{id}/reactions`
- `POST /api/v2/work-items/{id}/reactions`
- `DELETE /api/v2/work-items/{id}/reactions/{reaction}`
- `GET /api/v2/work-items/{id}/comments/{comment_id}/reactions`
- `POST /api/v2/work-items/{id}/comments/{comment_id}/reactions`
- `DELETE /api/v2/work-items/{id}/comments/{comment_id}/reactions/{reaction}`

Reaction writes target `issue_reactions` and `comment_reactions`, enforce one active reaction per actor/reaction target, and soft-delete the actor's own reaction by code. Comment reaction events carry the comment id so the dispatcher can preserve `issue_comment_id`.

The web issue reaction service now calls the compact endpoint for normal issue-level reactions. Comment reactions also use the compact endpoint when the comment store can derive the work item id from the comment or current peeked issue; otherwise they fall back to the legacy route. Epic reactions stay on the legacy route.

### Attachments

The service owns compact work item attachment metadata and upload-confirmation flow:

- `GET /api/v2/work-items/{id}/attachments`
- `POST /api/v2/work-items/{id}/attachments`
- `GET /api/v2/work-items/{id}/attachments/{attachment_id}`
- `PATCH /api/v2/work-items/{id}/attachments/{attachment_id}`
- `DELETE /api/v2/work-items/{id}/attachments/{attachment_id}`

Attachment writes target `file_assets` with `entity_type=ISSUE_ATTACHMENT`. Create allocates the asset key, validates MIME type and size, stores the pending row, and returns a SigV4 presigned S3/MinIO POST using the same storage environment variables as Django. Upload confirmation marks the row uploaded and emits `attachment.created`; delete soft-deletes the row and emits `attachment.deleted`. The read-model trigger counts active uploaded `file_assets`, so list/board payloads avoid attachment-count subqueries.

The web issue attachment service now calls this compact endpoint for normal work item attachments. Epic attachments stay on the legacy asset route because this service does not own the epic domain.

Mention-diff/full legacy notification parity, legacy/full-serializer webhook parity, and broader frontend v2 adoption for list/detail/write/comment CRUD flows are still outside this service slice.

## Mutation Outbox

Every Go write inserts a row into `work_item_mutation_events` in the same transaction as the source-table write. Events use these types:

- `issue.created`
- `issue.updated`
- `issue.deleted`
- `attachment.created`
- `attachment.deleted`
- `comment.created`
- `comment.updated`
- `comment.deleted`
- `link.created`
- `link.updated`
- `link.deleted`
- `link.metadata_requested`
- `notification.delivery_requested`
- `webhook.delivery_requested`
- `issue_reaction.created`
- `issue_reaction.deleted`
- `comment_reaction.created`
- `comment_reaction.deleted`

The outbox is intentionally durable and pull-based. A dispatcher can claim rows where `processed_at IS NULL`, execute side effects, and then set `processed_at`. Failed attempts roll back side effects with a savepoint, increment `attempt_count`, set `last_error`, and move `available_at` forward with capped backoff before retry.

`WORK_ITEM_QUERY_MODE=dispatcher` runs the outbox dispatcher instead of the HTTP server. The dispatcher claims rows with `FOR UPDATE SKIP LOCKED`, writes compact `issue_activities` records, preserves `issue_comment_id` for comment/comment-reaction events, writes reaction and attachment old/new values and identifiers, updates active link title/favicon metadata from bounded HTML crawls, writes compact subscriber notifications and email-log rows for Go-owned activity events, sends compact issue/issue-comment webhooks for Go-owned activity events, and marks rows processed. `link.metadata_requested`, `notification.delivery_requested`, and `webhook.delivery_requested` events are metadata/fanout-only and skip activity insertion. This replaces the slow Python activity/link-metadata/attachment path for Go-owned compact work item, comment, link, reaction, and attachment mutations, and starts isolating notification/webhook fanout from the activity path.

## Projection Maintenance

Migration `0122_work_item_read_model` creates the projection table, hot-path indexes, and PostgreSQL triggers. New Django writes refresh the relevant projection row automatically.

Existing installations must backfill once after running migrations:

```bash
python manage.py sync_work_item_read_model --batch-size 1000
```

For a staged rollout:

```bash
python manage.py sync_work_item_read_model --workspace-id <uuid> --batch-size 1000
python manage.py sync_work_item_read_model --project-id <uuid> --batch-size 1000
```

## Deployment

The root `docker-compose.yml` builds this service from `apps/work-item-query/Dockerfile`. It reuses `apps/api/.env` for `DATABASE_URL` and has these optional controls:

- `WORK_ITEM_QUERY_PORT`
- `WORK_ITEM_QUERY_QUERY_TIMEOUT`
- `WORK_ITEM_QUERY_AUTH_TIMEOUT`
- `WORK_ITEM_QUERY_DEFAULT_PAGE_SIZE`
- `WORK_ITEM_QUERY_MAX_PAGE_SIZE`
- `WORK_ITEM_DISPATCHER_BATCH_SIZE`
- `WORK_ITEM_DISPATCHER_INTERVAL`
- `PLANE_API_INTERNAL_URL`
- `AWS_ACCESS_KEY_ID`
- `AWS_SECRET_ACCESS_KEY`
- `AWS_S3_BUCKET_NAME`
- `AWS_REGION`
- `AWS_S3_ENDPOINT_URL`
- `MINIO_ENDPOINT_URL`
- `USE_MINIO`
- `MINIO_ENDPOINT_SSL`
- `SIGNED_URL_EXPIRATION`
- `FILE_SIZE_LIMIT`

## Next Migration Step

The next hard cut is moving the rest of the frontend/service layer to this v2 payload shape, especially list/detail/write/comment CRUD flows, and migrating the remaining side-effect parity: mention-diff/full legacy notification behavior and legacy/full-serializer webhook behavior.
