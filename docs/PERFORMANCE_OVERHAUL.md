# Plane Performance Overhaul

This branch implements the first concrete slice of the high-performance architecture:

- A Go work item service under `apps/work-item-query`.
- A PostgreSQL read model for work item list/detail/board views.
- Proxy routing for `/api/v2/work-items*`.
- Split Celery queues for activity, notification, webhook, asset, maintenance, and default work.
- API-token logging changed to metadata-only by default.

## New Data Flow

1. Django still owns low-volume control-plane APIs and unmigrated side effects.
2. The Go work item service owns compact v2 list, detail, board, create, update, soft-delete, comment, link, and reaction paths.
3. PostgreSQL triggers refresh `work_item_read_models` when issues or related tables change.
4. Caddy routes `/api/v2/work-items*` to the Go service.
5. The web issue service uses `/api/v2/work-items/{id}/attachments` for normal work item attachment create/list/confirm/delete calls, `/api/v2/work-items/{id}/links` for normal work item links, `/api/v2/work-items/{id}/reactions` for normal issue-level reactions, and `/api/v2/work-items/{id}/comments/{commentId}/reactions` for normal comment reactions when the work item id is available. Epic flows deliberately stay on legacy routes because the Go work-item service does not own epics.
6. The Go service authenticates the request, checks project access, writes source tables, and reads list/detail/board data from `work_item_read_models`.
7. Responses are paginated with keyset cursors. Offset pagination and per-page total counts are avoided.

## Why This Helps

The old work item path builds large DRF payloads and computes labels, assignees, cycles, modules, child counts, link counts, and attachment counts during the request. That is flexible, but it makes list and board views increasingly expensive as projects grow.

The new path makes the expensive shape explicit:

- counts are precomputed in the projection;
- array filters use GIN indexes;
- list order uses composite indexes;
- pages use keyset cursors;
- boards use partitioned window functions over the projection instead of Django grouped offset pagination;
- compact work item writes run in Go with explicit SQL and transaction boundaries;
- rich work item description writes run in Go while keeping stripped text and `issue_description_versions` synchronized;
- compact comment writes run in Go while keeping `issue_comments` and linked `descriptions` rows synchronized;
- compact link writes run in Go and refresh projected `link_count` through PostgreSQL triggers;
- compact reaction writes run in Go and emit activity-compatible reaction values and identifiers;
- compact attachment metadata writes run in Go against `file_assets`, return SigV4 S3/MinIO upload/download URLs, and refresh projected `attachment_count`;
- the web issue service now routes normal work item attachment, link, issue-level reaction, and comment-reaction calls to compact Go endpoints while preserving legacy epic behavior and falling back when a comment has no known work item id;
- every Go mutation writes a durable `work_item_mutation_events` outbox row;
- the Go dispatcher claims outbox rows with `FOR UPDATE SKIP LOCKED`, writes compact `issue_activities`, preserves `issue_comment_id` for comment/comment-reaction events, dispatches compact notifications and webhooks for Go-owned activity events, and marks rows processed;
- the payload is compact and stable.

## Worker Topology

`docker-compose.yml` now starts queue-specific workers:

- `worker`: default queue fallback
- `activity-worker`: issue activity, recent visits, version sync
- `notification-worker`: notifications and email tasks
- `webhook-worker`: outbound webhook work
- `asset-worker`: file/object/link metadata work
- `maintenance-worker`: cleanup, exports, telemetry, archive jobs

This prevents slow webhooks, object storage, or cleanup jobs from delaying user-facing activity and notification work.

## Mutation Outbox

`work_item_mutation_events` is the bridge between the fast Go mutation path and downstream side effects. It is written transactionally with work item, comment, link, reaction, and attachment create/update/delete so side effects are not lost if a dispatcher is down. The dispatcher now writes compact issue activity rows, retryable bounded link title/favicon metadata through `link.metadata_requested` events, compact subscriber notification/email-log rows through `notification.delivery_requested` events, and compact webhook deliveries through `webhook.delivery_requested` events for Go-owned activity events. Legacy Django link create/update endpoints also emit metadata-only `link.metadata_requested` rows so link metadata no longer depends on the Python/Celery crawler. Failed dispatcher attempts roll back side effects, record `last_error`, increment `attempt_count`, and move `available_at` forward with capped backoff. The remaining dispatcher work is mention-diff/full legacy notification parity plus legacy/full-serializer webhook parity.

## Backfill

Run migrations, then backfill the projection:

```bash
python manage.py migrate
python manage.py sync_work_item_read_model --batch-size 1000
```

The command can be scoped with `--workspace-id` or `--project-id`.

## Deliberately Not Finished

This does not pretend the full rewrite is done. Compact work item, rich description, comment, link, reaction, and attachment writes now run in Go and dispatch compact issue activity, link-metadata, notification/email-log, and compact webhook rows with retry/backoff. The frontend attachment, link, issue-level reaction, and known-issue comment-reaction services have moved to compact endpoints for normal work items, but broader frontend/service-layer v2 adoption for list/detail/create/update/delete/comment CRUD flows, mention-diff/full legacy notification parity, and legacy/full-serializer webhook parity still need migration before the old Django issue write surfaces can be removed.
