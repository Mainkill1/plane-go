# Prod Reconciliation 2026-07-08

## Scope

Compare three states before migrating more code:

- Default/imported Plane repo: Forgejo `main/Plane-DeepDive`, cloned to `/tmp/plane-default-ref`.
- Running prod Plane source: `/home/main/Plane`, Docker Compose project `plane`, UI on `127.0.0.1:3002`.
- Go fork: Forgejo `main/Plane-DeepDive-Go`, current workspace `/home/main/src/Plane-DeepDive`, Go trial UI on `127.0.0.1:3010`.

## Current Findings

Prod is not plain upstream/imported Plane. It is on local branch `local/eng-2026-015-plane-integration` with substantial unpushed local work:

- 59 tracked files modified from prod `HEAD`.
- 21 untracked files.
- Main scope: page knowledge-base APIs, page comments/links/attachments/files, Docmost wiki embed, Forgejo/local integration API, file browser editor extension, package/proxy/Docker changes, and page/sidebar UI changes.

The Go fork is also not prod-derived history. It is a snapshot-style Forgejo fork with its own `integration/go-conversion` branch and lane branches. Direct Git merge from prod fails with:

```text
fatal: refusing to merge unrelated histories
```

The tracked prod patch also does not apply cleanly onto `origin/integration/go-conversion`. Early failures include:

- `apps/api/plane/api/serializers/page.py`: absent in Go fork.
- `apps/api/plane/api/urls/page.py`: absent in Go fork.
- `apps/api/plane/api/views/page.py`: absent in Go fork.
- `apps/web/ce/hooks/pages/use-extended-editor-extensions.ts`: absent in Go fork.
- `apps/web/ce/hooks/pages/use-pages-pane-extensions.ts`: absent in Go fork.
- `packages/i18n/src/locales/en/translations.ts`: absent in Go fork because the Go fork uses JSON locale layout.
- conflicts in API serializers/views, proxy Caddyfile, page routes, nginx config, package manifests, lockfile, and workspace file.

## Prod Runtime Check

Existing prod Plane remains:

- `plane-proxy` on `127.0.0.1:3002`
- source/compose labels point to `/home/main/Plane/docker-compose.yml`
- root request returns `200 OK`
- no `X-Plane-Version` Go marker

Go trial remains separate:

- `plane-proxy-go` on `127.0.0.1:3010`
- `plane-work-item-query-go` on `127.0.0.1:8091`
- root request returns `200 OK`
- response includes `X-Plane-Version: 1.3.1-go`

## Reconciliation Decision

Do not bulk-copy prod over the Go fork. The trees have structural drift and unrelated Git history.

Recommended lane order:

1. Prod provenance lane: commit or snapshot `/home/main/Plane` ENG-2026-015 state into Forgejo so prod has a durable baseline.
2. API compatibility lane: port Forgejo/local integration and page API files into the Go fork, resolving moved/deleted API modules explicitly.
3. Pages/files UI lane: port page attachments/files browser/docmost embed and sidebar/page route changes into the Go fork.
4. Editor/i18n lane: port file-browser extension and translate old `translations.ts` changes into the Go fork JSON locale system.
5. Runtime/proxy lane: reconcile Docker, Caddy, nginx headers, and port behavior with the Go trial requirements.
6. Validation lane: run cheap route/API smoke checks first, then full build/tests after conflicts are resolved.

## Immediate Risk

The Go fork currently lacks prod's ENG-2026-015 feature surface. Continuing Go conversion without reconciliation risks validating against a feature-incomplete app rather than the Plane instance users are actually running.
