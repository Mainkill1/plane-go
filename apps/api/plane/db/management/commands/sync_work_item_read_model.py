# Copyright (c) 2023-present Plane Software, Inc. and contributors
# SPDX-License-Identifier: AGPL-3.0-only
# See the LICENSE file for details.

from django.core.management.base import BaseCommand
from django.db import connection


class Command(BaseCommand):
    help = "Backfill or resync the work_item_read_models projection used by the Go work item query service."

    def add_arguments(self, parser):
        parser.add_argument("--workspace-id", dest="workspace_id", help="Only sync issues in this workspace UUID.")
        parser.add_argument("--project-id", dest="project_id", help="Only sync issues in this project UUID.")
        parser.add_argument("--batch-size", dest="batch_size", type=int, default=1000)

    def handle(self, *args, **options):
        workspace_id = options.get("workspace_id")
        project_id = options.get("project_id")
        batch_size = options["batch_size"]

        if batch_size < 1:
            self.stderr.write(self.style.ERROR("--batch-size must be positive"))
            return

        total = 0
        last_id = None

        with connection.cursor() as cursor:
            while True:
                cursor.execute(
                    """
                    SELECT id::text
                    FROM issues
                    WHERE (%s IS NULL OR workspace_id = %s::uuid)
                      AND (%s IS NULL OR project_id = %s::uuid)
                      AND (%s IS NULL OR id > %s::uuid)
                    ORDER BY id
                    LIMIT %s
                    """,
                    [workspace_id, workspace_id, project_id, project_id, last_id, last_id, batch_size],
                )
                rows = cursor.fetchall()
                if not rows:
                    break

                for (issue_id,) in rows:
                    cursor.execute("SELECT plane_refresh_work_item_read_model(%s::uuid)", [issue_id])

                total += len(rows)
                last_id = rows[-1][0]
                self.stdout.write(f"synced {total} work items")

        self.stdout.write(self.style.SUCCESS(f"synced {total} work item read-model rows"))
