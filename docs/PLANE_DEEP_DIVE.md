# Plane Deep Dive

Imported from upstream `https://github.com/makeplane/plane.git` on 2026-07-07.

- Upstream branch at import: `preview`
- Imported commit: `4fc79a2d7e93e769f2e6251cb4e0436b8ae4d2e7`
- Imported commit subject: `fix(security): block bot user logins (#9368)`
- Local Forgejo repository: `http://127.0.0.1:3001/main/Plane-DeepDive`
- Engineering ID: `ENG-2026-018`

## What This Repository Is

Plane is an AGPL-3.0 project management application. This folder is a monorepo containing:

- A Python/Django API and background worker system in `apps/api`.
- Three browser-facing React Router apps in `apps/web`, `apps/admin`, and `apps/space`.
- A Node/Express realtime collaboration service in `apps/live`.
- A Caddy reverse proxy in `apps/proxy`.
- Shared TypeScript packages under `packages`.
- Docker Compose, all-in-one, CLI, Swarm, and Kubernetes deployment assets under `deployments`.

The root JavaScript workspace is managed by pnpm 11 and Turborepo. The backend is intentionally excluded from the pnpm workspace because it is a Python project.

## Top-Level Folder Map

| Path | Purpose |
| --- | --- |
| `apps/api` | Django backend, Django REST Framework API, authentication, data models, migrations, Celery tasks, API templates, API Dockerfiles, and backend entrypoints. |
| `apps/web` | Main authenticated product UI. It handles workspace/project workflows, issues, modules, cycles, pages, analytics, inbox, notifications, settings, and command palette UX. |
| `apps/admin` | Instance administration UI mounted at `/god-mode`. It manages instance-level general, auth, email, workspace, image, and AI configuration screens. |
| `apps/space` | Public/published project and intake-facing app mounted at `/spaces`. It renders public issue/intake surfaces outside the main authenticated app. |
| `apps/live` | Realtime document collaboration and export service. It runs Express, WebSocket handling, Hocuspocus, Yjs document sync, Redis coordination, and PDF export endpoints. |
| `apps/proxy` | Caddy proxy image and routing rules for web, admin, space, live, API, auth, static assets, and MinIO-backed uploads. |
| `packages` | Shared internal TypeScript libraries for UI, editor, service clients, constants, types, utilities, state, hooks, i18n, logging, decorators, Tailwind, and TypeScript config. |
| `deployments` | Self-hosting deployment variants: CLI/Compose release assets, all-in-one image assets, Swarm script, and Kubernetes notes. |
| `docs` | Repository documentation. Upstream currently includes linting notes; this file adds a local architecture deep dive. |
| `.github` | Upstream GitHub workflows and issue/PR automation. |
| `.husky` | Git hook integration for local development. |
| `.forgejo` | Local Forgejo project metadata added for this import. |

## Runtime Services

The production `docker-compose.yml` defines these containers:

| Service | Runtime | Responsibility | Depends on |
| --- | --- | --- | --- |
| `proxy` | Caddy | Single public entrypoint. Routes URL paths to the right internal service and proxies uploads to MinIO. | `web`, `api`, `space`, `admin` |
| `web` | nginx serving React Router build | Main Plane application UI at `/`. | `api` |
| `admin` | nginx serving React Router build | Admin console at `/god-mode`. | `api`, `web` |
| `space` | Node `react-router-serve` | Public/published space and intake UI at `/spaces`. | `api`, `web` |
| `api` | Django ASGI through Gunicorn/Uvicorn | REST API, auth, static files, instance config, persistence boundary. | `plane-db`, `plane-redis` |
| `worker` | Celery worker | Executes asynchronous backend jobs. | `api`, `plane-db`, `plane-redis` |
| `beat-worker` | Celery beat | Schedules recurring tasks. | `api`, `plane-db`, `plane-redis` |
| `migrator` | Django management command | Runs database migrations before normal app startup. | `plane-db`, `plane-redis` |
| `live` | Node/Express/Hocuspocus | WebSocket collaboration, document sync, PDF export, document-related live commands. | Redis and API by env |
| `plane-db` | PostgreSQL 15.7 | Primary relational database for Django models, sessions, instance data, issues, pages, members, notifications, and task schedules. | none |
| `plane-redis` | Valkey 7.2 | Django cache and realtime coordination for live collaboration. | none |
| `plane-mq` | RabbitMQ 3.13 | Celery broker for background tasks. | none |
| `plane-minio` | MinIO | S3-compatible object storage for uploads/assets in local/self-hosted mode. | none |

The local development `docker-compose-local.yml` runs infrastructure plus the API, worker, beat, and migrator. The React apps and live app can run directly with pnpm scripts against those local services.

## Request Flow

Production path routing is controlled by `apps/proxy/Caddyfile.ce`:

```text
Browser
  -> Caddy proxy
     /spaces/*   -> space:3000
     /god-mode/* -> admin:3000
     /live/*     -> live:3000
     /api/*      -> api:8000
     /auth/*     -> api:8000
     /static/*   -> api:8000
     /uploads/*  -> plane-minio:9000, where bucket name comes from BUCKET_NAME/AWS_S3_BUCKET_NAME
     /*          -> web:3000
```

The browser apps call the API through `VITE_API_BASE_URL` and use `VITE_LIVE_BASE_URL` plus `VITE_LIVE_BASE_PATH` for collaborative editor connections. The backend advertises matching base URLs through `APP_BASE_URL`, `ADMIN_BASE_URL`, `SPACE_BASE_URL`, and `LIVE_BASE_URL`.

## Backend: `apps/api`

The backend is a Django 4.2 application with Django REST Framework. Its primary settings are in `apps/api/plane/settings/common.py`, with local, production, test, Redis, storage, and OpenAPI splits under `apps/api/plane/settings`.

Important backend modules:

- `plane/urls.py` registers the main URL groups:
  - `/api/` -> `plane.app.urls`
  - `/api/public/` -> `plane.space.urls`
  - `/api/instances/` -> `plane.license.urls`
  - `/api/v1/` -> `plane.api.urls`
  - `/auth/` -> `plane.authentication.urls`
  - `/` -> `plane.web.urls`
- `plane/db/models` contains the core data model: users, workspaces, projects, issues, cycles, modules, states, labels, estimates, pages, assets, notifications, favorites, webhooks, API tokens, sessions, and related entities.
- `plane/db/migrations` contains the schema history.
- `plane/api` contains the authenticated v1 API surface for assets, cycles, intake, labels, members, modules, projects, states, users, work items, invites, and stickies.
- `plane/app` contains the broader application API surface for analytics, exports, external integrations, issues, notifications, pages, search, webhooks, workspace settings, and related app functions.
- `plane/space` contains public/project-space APIs used by the Space app.
- `plane/authentication` contains auth views, providers, middleware, and adapters.
- `plane/bgtasks` contains Celery task modules for email, notifications, exports, file cleanup, webhooks, issue automation, description version sync, deletion, seed data, and analytics/export work.
- `plane/license` contains instance/license-facing APIs and telemetry metrics tasks.

Backend dependencies include Django, DRF, PostgreSQL drivers, Redis/django-redis, Celery, django-celery-beat, Whitenoise, django-storages/boto3, OpenAI, Slack SDK, PostHog, Scout APM, OpenTelemetry, drf-spectacular, and request/HTML parsing utilities.

## Backend Startup

The backend entrypoint sequence is split by role:

- `docker-entrypoint-migrator.sh`: waits for the database, then runs `python manage.py migrate`.
- `docker-entrypoint-api.sh`: waits for DB and migrations, computes a machine signature, registers/configures the instance, creates the default object-storage bucket, clears cache, collects static files, then starts Gunicorn with `uvicorn.workers.UvicornWorker` against `plane.asgi:application`.
- `docker-entrypoint-worker.sh`: waits for DB and migrations, then runs `celery -A plane worker`.
- `docker-entrypoint-beat.sh`: waits for DB and migrations, then runs `celery -A plane beat`.

Celery beat is configured in `apps/api/plane/celery.py`. Scheduled jobs include stacked email notifications every five minutes, instance metrics pushes, hard-delete cleanup, old issue automation, expired export links, unuploaded file cleanup, API log cleanup, email log cleanup, page version cleanup, issue description version cleanup, and webhook log cleanup.

## Frontend Apps

All three browser apps use React 18, React Router 7, Vite, TypeScript, Tailwind, SWR, MobX, `react-hook-form`, Lucide icons, and internal `@plane/*` packages.

### `apps/web`

`apps/web` is the main product UI. Its route tree lives under `apps/web/app`, and most feature implementation lives under `apps/web/core`.

Key areas:

- `app/(home)` and `app/(all)` define route groups for public/home flows and authenticated app flows.
- `app/(all)/[workspaceSlug]` anchors workspace-specific routes.
- `core/components` contains feature UI for issues, modules, cycles, pages, analytics, inbox, views, stickies, estimates, project states, workspace settings, power-k command palette, notifications, integrations, labels, comments, and shared dropdowns.
- `core/store` contains MobX stores for user, workspace, project, issue, pages, inbox, notifications, estimates, timeline, sticky notes, members, and editor state.
- `core/services` contains app-specific service wrappers that call the Django API.
- `core/hooks` contains React hooks around stores, editor behavior, pages, filters, OAuth, and context.

### `apps/admin`

`apps/admin` is an instance management UI mounted at `/god-mode`. Its route tree is simpler than `web` and focuses on operational configuration:

- Home/sign-in views under `app/(all)/(home)`.
- Dashboard layout and sidebar under `app/(all)/(dashboard)`.
- Configuration pages for general settings, authentication, email, workspace, image storage, and AI.

### `apps/space`

`apps/space` is the public-facing space/intake app mounted at `/spaces`. It uses React Router server rendering in production.

Key routes:

- `app/[workspaceSlug]/[projectId]/page.tsx` for published project-space views.
- `app/issues/[anchor]` for public issue/intake anchor flows.
- `app/page.tsx`, `app/error.tsx`, and `app/not-found.tsx` for root, error, and not-found states.

It consumes the public API routes under `/api/public/`.

## Live Collaboration: `apps/live`

`apps/live` is a TypeScript Node service. It uses Express, `express-ws`, Hocuspocus, Yjs, Redis, Axios, Zod, Helmet, CORS, compression, and React PDF libraries.

Startup flow:

1. `src/start.ts` creates a `Server`, initializes dependencies, and listens.
2. `src/server.ts` configures security/compression/logging/body/CORS middleware.
3. It initializes Redis through `src/redis.ts`.
4. It initializes a singleton Hocuspocus server in `src/hocuspocus.ts`.
5. It registers controllers from `src/controllers/index.ts`.

Controllers:

- `CollaborationController` exposes WebSocket collaboration at `/collaboration/` under `LIVE_BASE_PATH`.
- `DocumentController` provides document-related HTTP operations.
- `PdfExportController` provides PDF export support.
- `HealthController` exposes health endpoints.

Hocuspocus extensions:

- `Database` fetches and stores document binary/HTML/JSON formats through API-backed page services.
- `Redis` coordinates collaboration state across live server instances and listens on the `hocuspocus:admin` channel for admin commands.
- `TitleSyncExtension` syncs document title changes.
- `ForceCloseHandler` force-closes document sessions across instances when needed.
- `Logger` records live service events.

Authentication for live collaboration validates a token/cookie combination by calling the API current-user endpoint and checking the user ID match.

## Shared Packages

| Package | Role |
| --- | --- |
| `@plane/constants` | Shared constants consumed by apps and packages. |
| `@plane/decorators` | Controller and route decorators used by the Express live service. |
| `@plane/editor` | TipTap/ProseMirror/Yjs-powered editor code used by Web, Space, and Live. |
| `@plane/hooks` | Shared React hooks. |
| `@plane/i18n` | Shared i18n setup and locale resources. |
| `@plane/logger` | Shared logging for Node services. |
| `@plane/propel` | Component primitives/stories used by UI surfaces. |
| `@plane/services` | Shared API service clients and service abstractions. |
| `@plane/shared-state` | Shared client-side state/filter logic. |
| `@plane/tailwind-config` | Shared Tailwind configuration. |
| `@plane/types` | Shared TypeScript domain types. |
| `@plane/typescript-config` | Shared TypeScript config presets. |
| `@plane/ui` | Shared UI components. |
| `@plane/utils` | Shared helpers for permissions, dates, filters, editor parsing, themes, files, URLs, and work items. |
| `@plane/codemods` | Code modification utilities. |

## Data And Storage Connections

- PostgreSQL is the source of truth for Django models and migration-managed relational data.
- Valkey/Redis is used by Django cache settings and by `apps/live` for Hocuspocus pub/sub and admin coordination.
- RabbitMQ is the Celery broker. Celery workers execute async tasks, while Celery beat schedules recurring work.
- MinIO provides S3-compatible upload storage for self-hosted/local deployments. Django storage is configured through `plane.settings.storage.S3Storage`, and Caddy proxies bucket paths back to MinIO.
- Static files are collected by Django and served through the API/static path; frontend builds are served by nginx containers or by Node for Space.

## Build And Development Workflow

Root scripts:

- `pnpm dev` -> `turbo run dev --concurrency=18`
- `pnpm build` -> `turbo run build`
- `pnpm start` -> `turbo run start`
- `pnpm check` -> format, lint, and type checks through Turborepo
- `pnpm fix` -> format/lint auto-fixes

Frontend app ports from package scripts:

- `apps/web`: dev `3000`
- `apps/admin`: dev `3001`
- `apps/space`: dev `3002`
- `apps/live`: env default `3100` in `.env.example`
- `apps/api`: local Docker/API port `8000`

Initial local setup:

1. `./setup.sh` copies root and app `.env.example` files to `.env`.
2. It appends a generated Django `SECRET_KEY` to `apps/api/.env`.
3. It enables pnpm through Corepack.
4. It runs `pnpm install`.
5. It suggests `docker compose -f docker-compose-local.yml up -d` for local backend infrastructure and API roles.

## Deployment Variants

- Root `docker-compose.yml`: source-build multi-container production-style stack.
- Root `docker-compose-local.yml`: local developer infrastructure plus API/worker/beat/migrator.
- Root `docker-compose-test.yml`: test-oriented Compose stack.
- `deployments/cli/community`: release/self-hosting scripts, release Compose file, environment variables, backup/restore scripts, and migration helpers.
- `deployments/aio/community`: all-in-one Docker image build/start assets and Supervisor config.
- `deployments/swarm/community`: Docker Swarm deployment script.
- `deployments/kubernetes/community`: Kubernetes community deployment notes.

## Frameworks And Major Libraries

Backend:

- Python 3.12
- Django 4.2
- Django REST Framework
- Celery and django-celery-beat
- PostgreSQL through psycopg
- Redis through redis-py and django-redis
- S3 through django-storages and boto3
- Uvicorn/Gunicorn ASGI runtime
- Whitenoise for static assets
- drf-spectacular for OpenAPI when enabled

Frontend and Node:

- Node 22
- pnpm 11
- Turborepo 2
- React 18
- React Router 7
- Vite
- TypeScript 5
- Tailwind CSS 4
- MobX
- SWR
- TipTap/ProseMirror/Yjs editor stack
- Hocuspocus collaboration server
- Express and express-ws
- Zod
- Axios
- nginx for static frontend containers
- Caddy for edge routing

Infrastructure:

- PostgreSQL 15.7
- Valkey 7.2
- RabbitMQ 3.13
- MinIO
- Docker Compose

## End-To-End User Action Example

Creating or editing a work item typically moves through these layers:

1. User interacts with `apps/web`.
2. A feature component calls a service wrapper from `apps/web/core/services` or shared `@plane/services`.
3. The request goes through Caddy `/api/*` to Django.
4. Django authenticates through session middleware, validates DRF permissions, updates PostgreSQL models, and may enqueue Celery tasks through RabbitMQ.
5. Celery workers handle side effects such as notifications, exports, webhooks, email, cleanup, or version sync.
6. File uploads go through Django storage to S3/MinIO and are exposed through the Caddy bucket route.
7. Collaborative document editing uses `apps/live` over `/live/*`; Live authenticates against Django, loads/saves document state through API services, and coordinates concurrent sessions through Redis and Yjs.

## What To Inspect First When Changing Behavior

- API behavior: start in `apps/api/plane/urls.py`, then the relevant `plane/app`, `plane/api`, or `plane/space` URL module, serializer, view, model, and Celery task.
- Main app UI behavior: start in `apps/web/app/routes.ts` or the route group under `apps/web/app/(all)`, then follow into `apps/web/core/components`, `core/store`, and `core/services`.
- Admin behavior: start in `apps/admin/app/routes.ts` and the relevant dashboard page.
- Public space behavior: start in `apps/space/app/routes.ts` and `apps/api/plane/space`.
- Editor/collaboration behavior: inspect `packages/editor`, `apps/live/src/hocuspocus.ts`, `apps/live/src/extensions`, and the page/document service in `apps/live/src/services/page`.
- Deployment/routing behavior: inspect `docker-compose.yml`, `.env.example`, app `.env.example` files, and `apps/proxy/Caddyfile.ce`.
