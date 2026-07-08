# Plane-DeepDive-Go Multi-Agent Battle Plan

This fork runs the Plane performance overhaul as parallel lanes coordinated in Forgejo.

## Repository

- Forgejo repo: `main/Plane-DeepDive-Go`
- Parent issue: `#1` `[ENG-2026-018] Track Go conversion and performance overhaul`
- Integration branch: `integration/go-conversion`
- Main branch: `main`

Because this workspace has a read-only mounted `.git`, use the persistent metadata path:

```bash
GIT_DIR=.repo/meta2 GIT_WORK_TREE=/home/main/src/Plane-DeepDive git status --short --branch
```

## Branch Lanes

All feature branches start from `integration/go-conversion` and open PRs back to `integration/go-conversion`.

| Issue | Branch | Owner lane | Primary scope |
| --- | --- | --- | --- |
| `#2` | `feature/eng-2026-018-integration-rules` | coordinator | Integration branch, rules, PR hygiene |
| `#3` | `feature/eng-2026-018-go-work-item-api` | Go API | v2 work-item API completion |
| `#4` | `feature/eng-2026-018-read-models` | data | projections, migrations, indexes, backfill |
| `#5` | `feature/eng-2026-018-worker-outbox` | workers | outbox, queue split, retries, side effects |
| `#6` | `feature/eng-2026-018-auth-compat` | auth bridge | Django/Go session, token, permission boundary |
| `#7` | `feature/eng-2026-018-web-v2-routing` | frontend | service routing to Go v2 endpoints |
| `#8` | `feature/eng-2026-018-diagnostics` | diagnostics | build checks, smoke diagnostics, milestone validation |

## Conflict Rules

- Do not edit another lane's primary subsystem without commenting on both Forgejo issues.
- Keep PRs small enough to merge into `integration/go-conversion` without long-lived drift.
- Commit format: `ENG-2026-018 <Type>: <short description>`.
- PR title format: `[ENG-2026-018-X] <lane>: <summary>`.
- No dependency caches, generated build folders, or local Git metadata should be committed.

## Build-Only PR Gate

Every PR must include:

- Build or typecheck command run, or a clear blocker.
- Diagnostic notes for behavior touched.
- Known skipped tests.
- Files/subsystems owned by the PR.
- Follow-up issue links for deferred validation.

## Milestone Gate

Before merging `integration/go-conversion` to `main`, run:

- Go tests for `apps/work-item-query`.
- Web package build/typecheck.
- Docker compose config validation where env permits.
- Migration/backfill dry-run or documented blocker.
- Query diagnostics for hot list, board, and detail paths.
- Worker queue smoke for dispatch, retry, and failure visibility.
- Manual route audit that epics remain legacy and normal work items use v2.
