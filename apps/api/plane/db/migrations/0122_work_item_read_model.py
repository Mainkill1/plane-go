# Generated for the Plane-DeepDive performance overhaul.

from django.db import migrations


FORWARD_SQL = """
CREATE TABLE IF NOT EXISTS work_item_read_models (
    id uuid PRIMARY KEY REFERENCES issues(id) ON DELETE CASCADE,
    workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    project_id uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    parent_id uuid NULL REFERENCES issues(id) ON DELETE SET NULL,
    state_id uuid NULL REFERENCES states(id) ON DELETE SET NULL,
    sequence_id integer NOT NULL,
    name varchar(255) NOT NULL,
    priority varchar(30) NOT NULL,
    state_group varchar(20) NULL,
    assignee_ids uuid[] NOT NULL DEFAULT ARRAY[]::uuid[],
    label_ids uuid[] NOT NULL DEFAULT ARRAY[]::uuid[],
    cycle_id uuid NULL,
    module_ids uuid[] NOT NULL DEFAULT ARRAY[]::uuid[],
    attachment_count integer NOT NULL DEFAULT 0,
    link_count integer NOT NULL DEFAULT 0,
    sub_issue_count integer NOT NULL DEFAULT 0,
    sort_order double precision NOT NULL DEFAULT 65535,
    created_at timestamptz NOT NULL,
    updated_at timestamptz NOT NULL,
    archived_at date NULL,
    is_draft boolean NOT NULL DEFAULT false,
    deleted_at timestamptz NULL,
    version bigint NOT NULL DEFAULT 1
);

CREATE INDEX IF NOT EXISTS work_item_rm_project_updated_idx
    ON work_item_read_models (workspace_id, project_id, updated_at DESC, id DESC)
    WHERE deleted_at IS NULL AND is_draft = false;

CREATE INDEX IF NOT EXISTS work_item_rm_project_created_idx
    ON work_item_read_models (workspace_id, project_id, created_at DESC, id DESC)
    WHERE deleted_at IS NULL AND is_draft = false;

CREATE INDEX IF NOT EXISTS work_item_rm_project_state_sort_idx
    ON work_item_read_models (workspace_id, project_id, state_id, sort_order, id)
    WHERE deleted_at IS NULL AND is_draft = false;

CREATE INDEX IF NOT EXISTS work_item_rm_project_group_idx
    ON work_item_read_models (workspace_id, project_id, state_group, sort_order, id)
    WHERE deleted_at IS NULL AND is_draft = false;

CREATE INDEX IF NOT EXISTS work_item_rm_project_priority_idx
    ON work_item_read_models (workspace_id, project_id, priority, updated_at DESC, id DESC)
    WHERE deleted_at IS NULL AND is_draft = false;

CREATE INDEX IF NOT EXISTS work_item_rm_project_cycle_idx
    ON work_item_read_models (workspace_id, project_id, cycle_id, sort_order, id)
    WHERE deleted_at IS NULL AND is_draft = false AND cycle_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS work_item_rm_assignees_gin_idx
    ON work_item_read_models USING gin (assignee_ids);

CREATE INDEX IF NOT EXISTS work_item_rm_labels_gin_idx
    ON work_item_read_models USING gin (label_ids);

CREATE INDEX IF NOT EXISTS work_item_rm_modules_gin_idx
    ON work_item_read_models USING gin (module_ids);

CREATE INDEX IF NOT EXISTS issues_active_project_updated_idx
    ON issues (workspace_id, project_id, updated_at DESC, id DESC)
    WHERE deleted_at IS NULL AND is_draft = false;

CREATE INDEX IF NOT EXISTS issues_active_project_state_sort_idx
    ON issues (workspace_id, project_id, state_id, sort_order, id)
    WHERE deleted_at IS NULL AND is_draft = false;

CREATE INDEX IF NOT EXISTS issues_parent_active_idx
    ON issues (parent_id)
    WHERE deleted_at IS NULL AND parent_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS issue_assignees_issue_active_idx
    ON issue_assignees (issue_id, assignee_id)
    WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS issue_labels_issue_active_idx
    ON issue_labels (issue_id, label_id)
    WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS cycle_issues_issue_active_idx
    ON cycle_issues (issue_id, cycle_id, created_at DESC)
    WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS module_issues_issue_active_idx
    ON module_issues (issue_id, module_id)
    WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS issue_links_issue_active_idx
    ON issue_links (issue_id)
    WHERE deleted_at IS NULL;

CREATE INDEX IF NOT EXISTS file_assets_issue_attachment_active_idx
    ON file_assets (issue_id)
    WHERE deleted_at IS NULL
      AND is_deleted = false
      AND is_uploaded = true
      AND entity_type = 'ISSUE_ATTACHMENT';

CREATE OR REPLACE FUNCTION plane_refresh_work_item_read_model(p_issue_id uuid)
RETURNS void
LANGUAGE plpgsql
AS $$
BEGIN
    IF p_issue_id IS NULL THEN
        RETURN;
    END IF;

    INSERT INTO work_item_read_models (
        id,
        workspace_id,
        project_id,
        parent_id,
        state_id,
        sequence_id,
        name,
        priority,
        state_group,
        assignee_ids,
        label_ids,
        cycle_id,
        module_ids,
        attachment_count,
        link_count,
        sub_issue_count,
        sort_order,
        created_at,
        updated_at,
        archived_at,
        is_draft,
        deleted_at,
        version
    )
    SELECT
        i.id,
        i.workspace_id,
        i.project_id,
        i.parent_id,
        i.state_id,
        i.sequence_id,
        i.name,
        i.priority,
        s."group",
        COALESCE(
            (
                SELECT array_agg(DISTINCT ia.assignee_id ORDER BY ia.assignee_id)
                FROM issue_assignees ia
                WHERE ia.issue_id = i.id AND ia.deleted_at IS NULL
            ),
            ARRAY[]::uuid[]
        ),
        COALESCE(
            (
                SELECT array_agg(DISTINCT il.label_id ORDER BY il.label_id)
                FROM issue_labels il
                WHERE il.issue_id = i.id AND il.deleted_at IS NULL
            ),
            ARRAY[]::uuid[]
        ),
        (
            SELECT ci.cycle_id
            FROM cycle_issues ci
            WHERE ci.issue_id = i.id AND ci.deleted_at IS NULL
            ORDER BY ci.created_at DESC
            LIMIT 1
        ),
        COALESCE(
            (
                SELECT array_agg(DISTINCT mi.module_id ORDER BY mi.module_id)
                FROM module_issues mi
                WHERE mi.issue_id = i.id AND mi.deleted_at IS NULL
            ),
            ARRAY[]::uuid[]
        ),
        (
            SELECT count(*)::integer
            FROM file_assets att
            WHERE att.issue_id = i.id
              AND att.entity_type = 'ISSUE_ATTACHMENT'
              AND att.is_uploaded = true
              AND att.is_deleted = false
              AND att.deleted_at IS NULL
        ),
        (
            SELECT count(*)::integer
            FROM issue_links link
            WHERE link.issue_id = i.id AND link.deleted_at IS NULL
        ),
        (
            SELECT count(*)::integer
            FROM issues child
            WHERE child.parent_id = i.id AND child.deleted_at IS NULL
        ),
        i.sort_order,
        i.created_at,
        i.updated_at,
        i.archived_at,
        i.is_draft,
        i.deleted_at,
        (EXTRACT(EPOCH FROM clock_timestamp()) * 1000000)::bigint
    FROM issues i
    LEFT JOIN states s ON s.id = i.state_id
    WHERE i.id = p_issue_id
    ON CONFLICT (id) DO UPDATE SET
        workspace_id = EXCLUDED.workspace_id,
        project_id = EXCLUDED.project_id,
        parent_id = EXCLUDED.parent_id,
        state_id = EXCLUDED.state_id,
        sequence_id = EXCLUDED.sequence_id,
        name = EXCLUDED.name,
        priority = EXCLUDED.priority,
        state_group = EXCLUDED.state_group,
        assignee_ids = EXCLUDED.assignee_ids,
        label_ids = EXCLUDED.label_ids,
        cycle_id = EXCLUDED.cycle_id,
        module_ids = EXCLUDED.module_ids,
        attachment_count = EXCLUDED.attachment_count,
        link_count = EXCLUDED.link_count,
        sub_issue_count = EXCLUDED.sub_issue_count,
        sort_order = EXCLUDED.sort_order,
        created_at = EXCLUDED.created_at,
        updated_at = EXCLUDED.updated_at,
        archived_at = EXCLUDED.archived_at,
        is_draft = EXCLUDED.is_draft,
        deleted_at = EXCLUDED.deleted_at,
        version = EXCLUDED.version;

    DELETE FROM work_item_read_models rm
    WHERE rm.id = p_issue_id
      AND NOT EXISTS (SELECT 1 FROM issues i WHERE i.id = p_issue_id);
END;
$$;

CREATE OR REPLACE FUNCTION plane_refresh_work_item_from_issue_trigger()
RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        PERFORM plane_refresh_work_item_read_model(OLD.id);
        PERFORM plane_refresh_work_item_read_model(OLD.parent_id);
        RETURN OLD;
    END IF;

    PERFORM plane_refresh_work_item_read_model(NEW.id);
    PERFORM plane_refresh_work_item_read_model(NEW.parent_id);

    IF TG_OP = 'UPDATE' AND OLD.parent_id IS DISTINCT FROM NEW.parent_id THEN
        PERFORM plane_refresh_work_item_read_model(OLD.parent_id);
    END IF;

    RETURN NEW;
END;
$$;

CREATE OR REPLACE FUNCTION plane_refresh_work_item_from_relation_trigger()
RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    affected_issue_id uuid;
BEGIN
    IF TG_OP = 'DELETE' THEN
        affected_issue_id := OLD.issue_id;
        PERFORM plane_refresh_work_item_read_model(affected_issue_id);
        RETURN OLD;
    END IF;

    affected_issue_id := NEW.issue_id;
    PERFORM plane_refresh_work_item_read_model(affected_issue_id);
    RETURN NEW;
END;
$$;

DROP TRIGGER IF EXISTS work_item_rm_issue_refresh ON issues;
CREATE TRIGGER work_item_rm_issue_refresh
    AFTER INSERT OR UPDATE OR DELETE ON issues
    FOR EACH ROW EXECUTE FUNCTION plane_refresh_work_item_from_issue_trigger();

DROP TRIGGER IF EXISTS work_item_rm_assignee_refresh ON issue_assignees;
CREATE TRIGGER work_item_rm_assignee_refresh
    AFTER INSERT OR UPDATE OR DELETE ON issue_assignees
    FOR EACH ROW EXECUTE FUNCTION plane_refresh_work_item_from_relation_trigger();

DROP TRIGGER IF EXISTS work_item_rm_label_refresh ON issue_labels;
CREATE TRIGGER work_item_rm_label_refresh
    AFTER INSERT OR UPDATE OR DELETE ON issue_labels
    FOR EACH ROW EXECUTE FUNCTION plane_refresh_work_item_from_relation_trigger();

DROP TRIGGER IF EXISTS work_item_rm_cycle_refresh ON cycle_issues;
CREATE TRIGGER work_item_rm_cycle_refresh
    AFTER INSERT OR UPDATE OR DELETE ON cycle_issues
    FOR EACH ROW EXECUTE FUNCTION plane_refresh_work_item_from_relation_trigger();

DROP TRIGGER IF EXISTS work_item_rm_module_refresh ON module_issues;
CREATE TRIGGER work_item_rm_module_refresh
    AFTER INSERT OR UPDATE OR DELETE ON module_issues
    FOR EACH ROW EXECUTE FUNCTION plane_refresh_work_item_from_relation_trigger();

DROP TRIGGER IF EXISTS work_item_rm_link_refresh ON issue_links;
CREATE TRIGGER work_item_rm_link_refresh
    AFTER INSERT OR UPDATE OR DELETE ON issue_links
    FOR EACH ROW EXECUTE FUNCTION plane_refresh_work_item_from_relation_trigger();

DROP TRIGGER IF EXISTS work_item_rm_attachment_refresh ON file_assets;
CREATE TRIGGER work_item_rm_attachment_refresh
    AFTER INSERT OR UPDATE OR DELETE ON file_assets
    FOR EACH ROW EXECUTE FUNCTION plane_refresh_work_item_from_relation_trigger();
"""


REVERSE_SQL = """
DROP TRIGGER IF EXISTS work_item_rm_attachment_refresh ON file_assets;
DROP TRIGGER IF EXISTS work_item_rm_link_refresh ON issue_links;
DROP TRIGGER IF EXISTS work_item_rm_module_refresh ON module_issues;
DROP TRIGGER IF EXISTS work_item_rm_cycle_refresh ON cycle_issues;
DROP TRIGGER IF EXISTS work_item_rm_label_refresh ON issue_labels;
DROP TRIGGER IF EXISTS work_item_rm_assignee_refresh ON issue_assignees;
DROP TRIGGER IF EXISTS work_item_rm_issue_refresh ON issues;

DROP FUNCTION IF EXISTS plane_refresh_work_item_from_relation_trigger();
DROP FUNCTION IF EXISTS plane_refresh_work_item_from_issue_trigger();
DROP FUNCTION IF EXISTS plane_refresh_work_item_read_model(uuid);

DROP TABLE IF EXISTS work_item_read_models;

DROP INDEX IF EXISTS file_assets_issue_attachment_active_idx;
DROP INDEX IF EXISTS issue_links_issue_active_idx;
DROP INDEX IF EXISTS module_issues_issue_active_idx;
DROP INDEX IF EXISTS cycle_issues_issue_active_idx;
DROP INDEX IF EXISTS issue_labels_issue_active_idx;
DROP INDEX IF EXISTS issue_assignees_issue_active_idx;
DROP INDEX IF EXISTS issues_parent_active_idx;
DROP INDEX IF EXISTS issues_active_project_state_sort_idx;
DROP INDEX IF EXISTS issues_active_project_updated_idx;
"""


class Migration(migrations.Migration):
    atomic = False

    dependencies = [
        ("db", "0121_alter_estimate_type"),
    ]

    operations = [
        migrations.RunSQL(FORWARD_SQL, REVERSE_SQL),
    ]
