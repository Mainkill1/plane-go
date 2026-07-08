# Generated for the Plane-DeepDive performance overhaul.

from django.db import migrations


FORWARD_SQL = """
CREATE TABLE IF NOT EXISTS work_item_mutation_events (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    issue_id uuid NOT NULL REFERENCES issues(id) ON DELETE CASCADE,
    actor_id uuid NULL REFERENCES users(id) ON DELETE SET NULL,
    event_type varchar(80) NOT NULL,
    source varchar(80) NOT NULL DEFAULT 'work-item-query',
    payload jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    available_at timestamptz NOT NULL DEFAULT now(),
    processed_at timestamptz NULL,
    attempt_count integer NOT NULL DEFAULT 0,
    last_error text NULL
);

CREATE INDEX IF NOT EXISTS work_item_mutation_events_pending_idx
    ON work_item_mutation_events (available_at, created_at, id)
    WHERE processed_at IS NULL;

CREATE INDEX IF NOT EXISTS work_item_mutation_events_issue_idx
    ON work_item_mutation_events (workspace_id, project_id, issue_id, created_at DESC);

CREATE INDEX IF NOT EXISTS work_item_mutation_events_type_idx
    ON work_item_mutation_events (event_type, created_at DESC);
"""


REVERSE_SQL = """
DROP TABLE IF EXISTS work_item_mutation_events;
"""


class Migration(migrations.Migration):
    atomic = False

    dependencies = [
        ("db", "0122_work_item_read_model"),
    ]

    operations = [
        migrations.RunSQL(FORWARD_SQL, REVERSE_SQL),
    ]
