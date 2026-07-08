# Copyright (c) 2023-present Plane Software, Inc. and contributors
# SPDX-License-Identifier: AGPL-3.0-only
# See the LICENSE file for details.

import json
import uuid

from django.db import connection


def emit_work_item_mutation_event(
    *,
    workspace_id,
    project_id,
    issue_id,
    actor_id,
    event_type,
    payload,
    source="django-api",
):
    with connection.cursor() as cursor:
        cursor.execute(
            """
            INSERT INTO work_item_mutation_events (
                id,
                workspace_id,
                project_id,
                issue_id,
                actor_id,
                event_type,
                source,
                payload
            )
            VALUES (%s, %s, %s, %s, %s, %s, %s, %s::jsonb)
            """,
            [
                str(uuid.uuid4()),
                str(workspace_id),
                str(project_id),
                str(issue_id),
                str(actor_id) if actor_id else None,
                event_type,
                source,
                json.dumps(payload or {}),
            ],
        )


def emit_link_metadata_requested(*, issue_link, actor_id):
    emit_work_item_mutation_event(
        workspace_id=issue_link.workspace_id,
        project_id=issue_link.project_id,
        issue_id=issue_link.issue_id,
        actor_id=actor_id,
        event_type="link.metadata_requested",
        payload={
            "link_id": str(issue_link.id),
            "url": issue_link.url,
            "title": issue_link.title,
        },
    )
