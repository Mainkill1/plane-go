package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	errInvalidMutation        = errors.New("invalid mutation")
	priorityValues            = []string{"urgent", "high", "medium", "low", "none"}
	datePattern               = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	maxDescriptionBinaryBytes = 10 * 1024 * 1024
)

type OptionalString struct {
	Set   bool
	Value *string
}

func (o *OptionalString) UnmarshalJSON(data []byte) error {
	o.Set = true
	if string(data) == "null" {
		o.Value = nil
		return nil
	}
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	o.Value = &value
	return nil
}

type OptionalStringList struct {
	Set    bool
	Values []string
}

func (o *OptionalStringList) UnmarshalJSON(data []byte) error {
	o.Set = true
	if string(data) == "null" {
		o.Values = nil
		return nil
	}
	return json.Unmarshal(data, &o.Values)
}

type OptionalBool struct {
	Set   bool
	Value bool
}

func (o *OptionalBool) UnmarshalJSON(data []byte) error {
	o.Set = true
	return json.Unmarshal(data, &o.Value)
}

type CreateWorkItemInput struct {
	WorkspaceID       string
	ProjectID         string
	ActorID           string
	Name              string
	DescriptionHTML   string
	DescriptionJSON   []byte
	DescriptionBinary *string
	Priority          string
	StateID           *string
	ParentID          *string
	StartDate         *string
	TargetDate        *string
	IsDraft           bool
	AssigneeIDs       []string
	LabelIDs          []string
	CycleID           *string
	ModuleIDs         []string
}

type UpdateWorkItemInput struct {
	ID                string
	ActorID           string
	Name              OptionalString
	DescriptionHTML   OptionalString
	DescriptionJSON   OptionalJSON
	DescriptionBinary OptionalString
	Priority          OptionalString
	StateID           OptionalString
	ParentID          OptionalString
	StartDate         OptionalString
	TargetDate        OptionalString
	Archived          OptionalBool
	IsDraft           OptionalBool
	AssigneeIDs       OptionalStringList
	LabelIDs          OptionalStringList
	CycleID           OptionalString
	ModuleIDs         OptionalStringList
}

func (s *Store) CreateWorkItem(ctx context.Context, input CreateWorkItemInput) (*WorkItem, error) {
	if err := validateCreateInput(input); err != nil {
		return nil, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)

	scope, err := projectScope(ctx, tx, input.ProjectID, input.WorkspaceID)
	if err != nil {
		return nil, err
	}

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, projectLockKey(input.ProjectID)); err != nil {
		return nil, err
	}

	stateID := input.StateID
	if stateID == nil {
		stateID, err = defaultStateID(ctx, tx, input.ProjectID)
		if err != nil {
			return nil, err
		}
	}
	if stateID != nil {
		if err := requireProjectState(ctx, tx, input.ProjectID, *stateID); err != nil {
			return nil, err
		}
	}
	if input.ParentID != nil {
		if err := requireProjectIssue(ctx, tx, input.ProjectID, *input.ParentID); err != nil {
			return nil, err
		}
	}
	if err := requireProjectUsers(ctx, tx, input.ProjectID, input.AssigneeIDs); err != nil {
		return nil, err
	}
	if err := requireProjectLabels(ctx, tx, input.ProjectID, input.LabelIDs); err != nil {
		return nil, err
	}
	if input.CycleID != nil {
		if err := requireProjectCycle(ctx, tx, input.ProjectID, *input.CycleID); err != nil {
			return nil, err
		}
	}
	if err := requireProjectModules(ctx, tx, input.ProjectID, input.ModuleIDs); err != nil {
		return nil, err
	}

	sequenceID, err := nextSequenceID(ctx, tx, input.ProjectID)
	if err != nil {
		return nil, err
	}
	sortOrder, err := nextSortOrder(ctx, tx, input.ProjectID, stateID)
	if err != nil {
		return nil, err
	}
	completedAt, err := completedAtForState(ctx, tx, stateID)
	if err != nil {
		return nil, err
	}
	descriptionHTML := normalizedDescriptionHTML(input.DescriptionHTML)
	descriptionJSON, err := normalizeJSON(input.DescriptionJSON)
	if err != nil {
		return nil, err
	}
	descriptionBinary, err := decodeDescriptionBinary(input.DescriptionBinary)
	if err != nil {
		return nil, err
	}
	descriptionStripped := stripCommentHTML(descriptionHTML)

	issueID, err := newUUID()
	if err != nil {
		return nil, err
	}
	sequenceRowID, err := newUUID()
	if err != nil {
		return nil, err
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO issues (
			id,
			created_at,
			updated_at,
			created_by_id,
			workspace_id,
			project_id,
			parent_id,
			state_id,
			name,
			description_json,
			description_html,
			description_stripped,
			description_binary,
			priority,
			start_date,
			target_date,
			sequence_id,
			sort_order,
			completed_at,
			archived_at,
			is_draft
		)
		VALUES (
			$1::uuid,
			now(),
			now(),
			$2::uuid,
			$3::uuid,
			$4::uuid,
			$5::uuid,
			$6::uuid,
			$7,
			$8::jsonb,
			$9,
			$10,
			$11::bytea,
			$12,
			$13::date,
			$14::date,
			$15,
			$16,
			$17::timestamptz,
			NULL,
			$18
		)
	`, issueID, input.ActorID, scope.WorkspaceID, input.ProjectID, input.ParentID, stateID, input.Name, string(descriptionJSON), descriptionHTML, descriptionStripped, descriptionBinary, input.priority(), input.StartDate, input.TargetDate, sequenceID, sortOrder, completedAt, input.IsDraft)
	if err != nil {
		return nil, err
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO issue_sequences (
			id,
			created_at,
			updated_at,
			created_by_id,
			workspace_id,
			project_id,
			issue_id,
			sequence,
			deleted
		)
		VALUES ($1::uuid, now(), now(), $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6, false)
	`, sequenceRowID, input.ActorID, scope.WorkspaceID, input.ProjectID, issueID, sequenceID)
	if err != nil {
		return nil, err
	}

	if len(input.AssigneeIDs) == 0 && scope.DefaultAssigneeID != nil {
		input.AssigneeIDs = []string{*scope.DefaultAssigneeID}
		if err := requireProjectUsers(ctx, tx, input.ProjectID, input.AssigneeIDs); err != nil {
			input.AssigneeIDs = nil
		}
	}
	if err := replaceIssueUsers(ctx, tx, input.WorkspaceID, input.ProjectID, issueID, input.ActorID, input.AssigneeIDs); err != nil {
		return nil, err
	}
	if err := replaceIssueLabels(ctx, tx, input.WorkspaceID, input.ProjectID, issueID, input.ActorID, input.LabelIDs); err != nil {
		return nil, err
	}
	if err := replaceIssueCycle(ctx, tx, input.WorkspaceID, input.ProjectID, issueID, input.ActorID, input.CycleID); err != nil {
		return nil, err
	}
	if err := replaceIssueModules(ctx, tx, input.WorkspaceID, input.ProjectID, issueID, input.ActorID, input.ModuleIDs); err != nil {
		return nil, err
	}
	if err := upsertIssueDescriptionVersion(ctx, tx, issueID, input.ActorID); err != nil {
		return nil, err
	}
	if err := insertMutationEvent(ctx, tx, mutationEvent{
		WorkspaceID: scope.WorkspaceID,
		ProjectID:   input.ProjectID,
		IssueID:     issueID,
		ActorID:     input.ActorID,
		EventType:   "issue.created",
		Payload: map[string]any{
			"name":         input.Name,
			"priority":     input.priority(),
			"state_id":     stateID,
			"parent_id":    input.ParentID,
			"assignee_ids": input.AssigneeIDs,
			"label_ids":    input.LabelIDs,
			"cycle_id":     input.CycleID,
			"module_ids":   input.ModuleIDs,
			"sequence_id":  sequenceID,
			"description":  descriptionHTML != "<p></p>" || string(descriptionJSON) != "{}" || len(descriptionBinary) > 0,
		},
	}); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	return s.GetWorkItem(ctx, issueID)
}

func (s *Store) UpdateWorkItem(ctx context.Context, input UpdateWorkItemInput) (*WorkItem, error) {
	if input.ID == "" || input.ActorID == "" {
		return nil, fmt.Errorf("%w: id and actor_id are required", errInvalidMutation)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)

	var workspaceID, projectID string
	err = tx.QueryRow(ctx, `
		SELECT workspace_id::text, project_id::text
		FROM issues
		WHERE id = $1::uuid AND deleted_at IS NULL
	`, input.ID).Scan(&workspaceID, &projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	changedFields := make([]string, 0, 8)

	if input.Name.Set {
		changedFields = append(changedFields, "name")
		value := strings.TrimSpace(valueOrEmpty(input.Name.Value))
		if value == "" || len(value) > 255 {
			return nil, fmt.Errorf("%w: name must be between 1 and 255 characters", errInvalidMutation)
		}
		if _, err := tx.Exec(ctx, `UPDATE issues SET name = $1, updated_at = now(), updated_by_id = $2::uuid WHERE id = $3::uuid`, value, input.ActorID, input.ID); err != nil {
			return nil, err
		}
	}
	if input.DescriptionHTML.Set || input.DescriptionJSON.Set || input.DescriptionBinary.Set {
		changedDescriptionFields := []string{}
		var currentHTML string
		var currentJSON string
		var currentBinary []byte
		if err := tx.QueryRow(ctx, `
			SELECT description_html, description_json::text, COALESCE(description_binary, ''::bytea)
			FROM issues
			WHERE id = $1::uuid AND deleted_at IS NULL
		`, input.ID).Scan(&currentHTML, &currentJSON, &currentBinary); err != nil {
			return nil, err
		}

		nextHTML := currentHTML
		if input.DescriptionHTML.Set {
			nextHTML = normalizedDescriptionHTML(valueOrEmpty(input.DescriptionHTML.Value))
			changedDescriptionFields = append(changedDescriptionFields, "description_html")
		}
		nextJSON := []byte(currentJSON)
		if input.DescriptionJSON.Set {
			nextJSON = input.DescriptionJSON.Value
			changedDescriptionFields = append(changedDescriptionFields, "description_json")
		}
		nextBinary := currentBinary
		if input.DescriptionBinary.Set {
			nextBinary, err = decodeDescriptionBinary(input.DescriptionBinary.Value)
			if err != nil {
				return nil, err
			}
			changedDescriptionFields = append(changedDescriptionFields, "description_binary")
		}
		stripped := stripCommentHTML(nextHTML)
		if _, err := tx.Exec(ctx, `
			UPDATE issues
			SET
				description_html = $1,
				description_stripped = $2,
				description_json = $3::jsonb,
				description_binary = $4::bytea,
				updated_at = now(),
				updated_by_id = $5::uuid
			WHERE id = $6::uuid
		`, nextHTML, stripped, string(nextJSON), nextBinary, input.ActorID, input.ID); err != nil {
			return nil, err
		}
		if err := upsertIssueDescriptionVersion(ctx, tx, input.ID, input.ActorID); err != nil {
			return nil, err
		}
		changedFields = append(changedFields, changedDescriptionFields...)
	}
	if input.Priority.Set {
		changedFields = append(changedFields, "priority")
		priority := valueOrEmpty(input.Priority.Value)
		if !validPriority(priority) {
			return nil, fmt.Errorf("%w: invalid priority", errInvalidMutation)
		}
		if _, err := tx.Exec(ctx, `UPDATE issues SET priority = $1, updated_at = now(), updated_by_id = $2::uuid WHERE id = $3::uuid`, priority, input.ActorID, input.ID); err != nil {
			return nil, err
		}
	}
	if input.StateID.Set {
		changedFields = append(changedFields, "state_id")
		if input.StateID.Value != nil {
			if err := requireProjectState(ctx, tx, projectID, *input.StateID.Value); err != nil {
				return nil, err
			}
		}
		completedAt, err := completedAtForState(ctx, tx, input.StateID.Value)
		if err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE issues SET state_id = $1::uuid, completed_at = $2::timestamptz, updated_at = now(), updated_by_id = $3::uuid WHERE id = $4::uuid`, input.StateID.Value, completedAt, input.ActorID, input.ID); err != nil {
			return nil, err
		}
	}
	if input.ParentID.Set {
		changedFields = append(changedFields, "parent_id")
		if input.ParentID.Value != nil {
			if *input.ParentID.Value == input.ID {
				return nil, fmt.Errorf("%w: parent_id cannot be the work item id", errInvalidMutation)
			}
			if err := requireProjectIssue(ctx, tx, projectID, *input.ParentID.Value); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE issues SET parent_id = $1::uuid, updated_at = now(), updated_by_id = $2::uuid WHERE id = $3::uuid`, input.ParentID.Value, input.ActorID, input.ID); err != nil {
			return nil, err
		}
	}
	if input.StartDate.Set {
		changedFields = append(changedFields, "start_date")
		if err := validateDate(input.StartDate.Value); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE issues SET start_date = $1::date, updated_at = now(), updated_by_id = $2::uuid WHERE id = $3::uuid`, input.StartDate.Value, input.ActorID, input.ID); err != nil {
			return nil, err
		}
	}
	if input.TargetDate.Set {
		changedFields = append(changedFields, "target_date")
		if err := validateDate(input.TargetDate.Value); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(ctx, `UPDATE issues SET target_date = $1::date, updated_at = now(), updated_by_id = $2::uuid WHERE id = $3::uuid`, input.TargetDate.Value, input.ActorID, input.ID); err != nil {
			return nil, err
		}
	}
	if input.Archived.Set {
		changedFields = append(changedFields, "archived")
		if input.Archived.Value {
			if _, err := tx.Exec(ctx, `UPDATE issues SET archived_at = current_date, updated_at = now(), updated_by_id = $1::uuid WHERE id = $2::uuid`, input.ActorID, input.ID); err != nil {
				return nil, err
			}
		} else {
			if _, err := tx.Exec(ctx, `UPDATE issues SET archived_at = NULL, updated_at = now(), updated_by_id = $1::uuid WHERE id = $2::uuid`, input.ActorID, input.ID); err != nil {
				return nil, err
			}
		}
	}
	if input.IsDraft.Set {
		changedFields = append(changedFields, "is_draft")
		if _, err := tx.Exec(ctx, `UPDATE issues SET is_draft = $1, updated_at = now(), updated_by_id = $2::uuid WHERE id = $3::uuid`, input.IsDraft.Value, input.ActorID, input.ID); err != nil {
			return nil, err
		}
	}
	if input.AssigneeIDs.Set {
		changedFields = append(changedFields, "assignee_ids")
		if err := requireProjectUsers(ctx, tx, projectID, input.AssigneeIDs.Values); err != nil {
			return nil, err
		}
		if err := replaceIssueUsers(ctx, tx, workspaceID, projectID, input.ID, input.ActorID, input.AssigneeIDs.Values); err != nil {
			return nil, err
		}
	}
	if input.LabelIDs.Set {
		changedFields = append(changedFields, "label_ids")
		if err := requireProjectLabels(ctx, tx, projectID, input.LabelIDs.Values); err != nil {
			return nil, err
		}
		if err := replaceIssueLabels(ctx, tx, workspaceID, projectID, input.ID, input.ActorID, input.LabelIDs.Values); err != nil {
			return nil, err
		}
	}
	if input.CycleID.Set {
		changedFields = append(changedFields, "cycle_id")
		if input.CycleID.Value != nil {
			if err := requireProjectCycle(ctx, tx, projectID, *input.CycleID.Value); err != nil {
				return nil, err
			}
		}
		if err := replaceIssueCycle(ctx, tx, workspaceID, projectID, input.ID, input.ActorID, input.CycleID.Value); err != nil {
			return nil, err
		}
	}
	if input.ModuleIDs.Set {
		changedFields = append(changedFields, "module_ids")
		if err := requireProjectModules(ctx, tx, projectID, input.ModuleIDs.Values); err != nil {
			return nil, err
		}
		if err := replaceIssueModules(ctx, tx, workspaceID, projectID, input.ID, input.ActorID, input.ModuleIDs.Values); err != nil {
			return nil, err
		}
	}

	if err := ensureDateRange(ctx, tx, input.ID); err != nil {
		return nil, err
	}
	if len(changedFields) > 0 {
		if err := insertMutationEvent(ctx, tx, mutationEvent{
			WorkspaceID: workspaceID,
			ProjectID:   projectID,
			IssueID:     input.ID,
			ActorID:     input.ActorID,
			EventType:   "issue.updated",
			Payload: map[string]any{
				"changed_fields": changedFields,
			},
		}); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}

	return s.GetWorkItem(ctx, input.ID)
}

func (s *Store) DeleteWorkItem(ctx context.Context, id, actorID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollback(ctx, tx)

	var workspaceID, projectID string
	err = tx.QueryRow(ctx, `
		SELECT workspace_id::text, project_id::text
		FROM issues
		WHERE id = $1::uuid AND deleted_at IS NULL
	`, id).Scan(&workspaceID, &projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}

	tag, err := tx.Exec(ctx, `
		UPDATE issues
		SET deleted_at = now(), updated_at = now(), updated_by_id = $1::uuid
		WHERE id = $2::uuid AND deleted_at IS NULL
	`, actorID, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}

	for _, table := range []string{"issue_assignees", "issue_labels", "cycle_issues", "module_issues"} {
		if _, err := tx.Exec(ctx, fmt.Sprintf(`UPDATE %s SET deleted_at = now(), updated_at = now(), updated_by_id = $1::uuid WHERE issue_id = $2::uuid AND deleted_at IS NULL`, table), actorID, id); err != nil {
			return err
		}
	}
	if err := insertMutationEvent(ctx, tx, mutationEvent{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		IssueID:     id,
		ActorID:     actorID,
		EventType:   "issue.deleted",
		Payload: map[string]any{
			"issue_id": id,
		},
	}); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

type projectScopeResult struct {
	WorkspaceID       string
	DefaultAssigneeID *string
}

type mutationEvent struct {
	WorkspaceID string
	ProjectID   string
	IssueID     string
	ActorID     string
	EventType   string
	Payload     map[string]any
}

func insertMutationEvent(ctx context.Context, tx pgx.Tx, event mutationEvent) error {
	id, err := newUUID()
	if err != nil {
		return err
	}
	payload, err := json.Marshal(event.Payload)
	if err != nil {
		return err
	}
	if event.Payload == nil {
		payload = []byte("{}")
	}
	var actorID any
	if event.ActorID != "" {
		actorID = event.ActorID
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO work_item_mutation_events (
			id,
			workspace_id,
			project_id,
			issue_id,
			actor_id,
			event_type,
			source,
			payload,
			created_at,
			available_at
		)
		VALUES (
			$1::uuid,
			$2::uuid,
			$3::uuid,
			$4::uuid,
			$5::uuid,
			$6,
			'work-item-query',
			$7::jsonb,
			now(),
			now()
		)
	`, id, event.WorkspaceID, event.ProjectID, event.IssueID, actorID, event.EventType, string(payload))
	return err
}

func projectScope(ctx context.Context, tx pgx.Tx, projectID, workspaceID string) (projectScopeResult, error) {
	var scope projectScopeResult
	var defaultAssignee sql.NullString
	err := tx.QueryRow(ctx, `
		SELECT workspace_id::text, default_assignee_id::text
		FROM projects
		WHERE id = $1::uuid
			AND workspace_id = $2::uuid
			AND deleted_at IS NULL
			AND archived_at IS NULL
	`, projectID, workspaceID).Scan(&scope.WorkspaceID, &defaultAssignee)
	if errors.Is(err, pgx.ErrNoRows) {
		return projectScopeResult{}, ErrNotFound
	}
	if err != nil {
		return projectScopeResult{}, err
	}
	scope.DefaultAssigneeID = nullString(defaultAssignee)
	return scope, nil
}

func defaultStateID(ctx context.Context, tx pgx.Tx, projectID string) (*string, error) {
	var id string
	err := tx.QueryRow(ctx, `
		SELECT id::text
		FROM states
		WHERE project_id = $1::uuid
			AND deleted_at IS NULL
			AND is_triage = false
		ORDER BY "default" DESC, sequence ASC, created_at ASC
		LIMIT 1
	`, projectID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func requireProjectState(ctx context.Context, tx pgx.Tx, projectID, stateID string) error {
	return requireExists(ctx, tx, `
		SELECT EXISTS (
			SELECT 1 FROM states
			WHERE id = $1::uuid AND project_id = $2::uuid AND deleted_at IS NULL AND is_triage = false
		)
	`, stateID, projectID, "state_id is not valid")
}

func requireProjectIssue(ctx context.Context, tx pgx.Tx, projectID, issueID string) error {
	return requireExists(ctx, tx, `
		SELECT EXISTS (
			SELECT 1 FROM issues
			WHERE id = $1::uuid AND project_id = $2::uuid AND deleted_at IS NULL
		)
	`, issueID, projectID, "parent_id is not valid")
}

func requireProjectUsers(ctx context.Context, tx pgx.Tx, projectID string, userIDs []string) error {
	return requireAll(ctx, tx, `
		SELECT member_id::text
		FROM project_members
		WHERE project_id = $1::uuid
			AND member_id = ANY($2::uuid[])
			AND role >= 15
			AND is_active = true
			AND deleted_at IS NULL
	`, projectID, userIDs, "assignee_ids contain users that are not active project members")
}

func requireProjectLabels(ctx context.Context, tx pgx.Tx, projectID string, labelIDs []string) error {
	return requireAll(ctx, tx, `
		SELECT id::text
		FROM labels
		WHERE project_id = $1::uuid
			AND id = ANY($2::uuid[])
			AND deleted_at IS NULL
	`, projectID, labelIDs, "label_ids contain labels outside the project")
}

func requireProjectCycle(ctx context.Context, tx pgx.Tx, projectID, cycleID string) error {
	return requireExists(ctx, tx, `
		SELECT EXISTS (
			SELECT 1 FROM cycles
			WHERE id = $1::uuid AND project_id = $2::uuid AND deleted_at IS NULL AND archived_at IS NULL
		)
	`, cycleID, projectID, "cycle_id is not valid")
}

func requireProjectModules(ctx context.Context, tx pgx.Tx, projectID string, moduleIDs []string) error {
	return requireAll(ctx, tx, `
		SELECT id::text
		FROM modules
		WHERE project_id = $1::uuid
			AND id = ANY($2::uuid[])
			AND deleted_at IS NULL
			AND archived_at IS NULL
	`, projectID, moduleIDs, "module_ids contain modules outside the project")
}

func requireExists(ctx context.Context, tx pgx.Tx, sql string, first any, second any, message string) error {
	var exists bool
	if err := tx.QueryRow(ctx, sql, first, second).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("%w: %s", errInvalidMutation, message)
	}
	return nil
}

func requireAll(ctx context.Context, tx pgx.Tx, sql string, projectID string, ids []string, message string) error {
	ids = compactStrings(ids)
	if len(ids) == 0 {
		return nil
	}

	rows, err := tx.Query(ctx, sql, projectID, ids)
	if err != nil {
		return err
	}
	defer rows.Close()

	found := make(map[string]struct{}, len(ids))
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		found[id] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(found) != len(compactStrings(ids)) {
		return fmt.Errorf("%w: %s", errInvalidMutation, message)
	}
	return nil
}

func nextSequenceID(ctx context.Context, tx pgx.Tx, projectID string) (int, error) {
	var sequenceID int
	err := tx.QueryRow(ctx, `
		SELECT COALESCE(max(sequence), 0)::integer + 1
		FROM issue_sequences
		WHERE project_id = $1::uuid
	`, projectID).Scan(&sequenceID)
	return sequenceID, err
}

func nextSortOrder(ctx context.Context, tx pgx.Tx, projectID string, stateID *string) (float64, error) {
	var sortOrder float64
	err := tx.QueryRow(ctx, `
		SELECT COALESCE(max(sort_order), 55535) + 10000
		FROM issues
		WHERE project_id = $1::uuid
			AND state_id IS NOT DISTINCT FROM $2::uuid
			AND deleted_at IS NULL
	`, projectID, stateID).Scan(&sortOrder)
	return sortOrder, err
}

func completedAtForState(ctx context.Context, tx pgx.Tx, stateID *string) (*time.Time, error) {
	if stateID == nil {
		return nil, nil
	}

	var group string
	err := tx.QueryRow(ctx, `SELECT "group" FROM states WHERE id = $1::uuid`, *stateID).Scan(&group)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if group != "completed" {
		return nil, nil
	}
	now := time.Now().UTC()
	return &now, nil
}

func replaceIssueUsers(ctx context.Context, tx pgx.Tx, workspaceID, projectID, issueID, actorID string, assigneeIDs []string) error {
	if _, err := tx.Exec(ctx, `UPDATE issue_assignees SET deleted_at = now(), updated_at = now(), updated_by_id = $1::uuid WHERE issue_id = $2::uuid AND deleted_at IS NULL`, actorID, issueID); err != nil {
		return err
	}
	for _, assigneeID := range compactStrings(assigneeIDs) {
		id, err := newUUID()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO issue_assignees (id, created_at, updated_at, created_by_id, workspace_id, project_id, issue_id, assignee_id)
			VALUES ($1::uuid, now(), now(), $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6::uuid)
			ON CONFLICT DO NOTHING
		`, id, actorID, workspaceID, projectID, issueID, assigneeID); err != nil {
			return err
		}
	}
	return nil
}

func replaceIssueLabels(ctx context.Context, tx pgx.Tx, workspaceID, projectID, issueID, actorID string, labelIDs []string) error {
	if _, err := tx.Exec(ctx, `UPDATE issue_labels SET deleted_at = now(), updated_at = now(), updated_by_id = $1::uuid WHERE issue_id = $2::uuid AND deleted_at IS NULL`, actorID, issueID); err != nil {
		return err
	}
	for _, labelID := range compactStrings(labelIDs) {
		id, err := newUUID()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO issue_labels (id, created_at, updated_at, created_by_id, workspace_id, project_id, issue_id, label_id)
			VALUES ($1::uuid, now(), now(), $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6::uuid)
			ON CONFLICT DO NOTHING
		`, id, actorID, workspaceID, projectID, issueID, labelID); err != nil {
			return err
		}
	}
	return nil
}

func replaceIssueCycle(ctx context.Context, tx pgx.Tx, workspaceID, projectID, issueID, actorID string, cycleID *string) error {
	if _, err := tx.Exec(ctx, `UPDATE cycle_issues SET deleted_at = now(), updated_at = now(), updated_by_id = $1::uuid WHERE issue_id = $2::uuid AND deleted_at IS NULL`, actorID, issueID); err != nil {
		return err
	}
	if cycleID == nil {
		return nil
	}
	id, err := newUUID()
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO cycle_issues (id, created_at, updated_at, created_by_id, workspace_id, project_id, issue_id, cycle_id)
		VALUES ($1::uuid, now(), now(), $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6::uuid)
		ON CONFLICT DO NOTHING
	`, id, actorID, workspaceID, projectID, issueID, *cycleID)
	return err
}

func replaceIssueModules(ctx context.Context, tx pgx.Tx, workspaceID, projectID, issueID, actorID string, moduleIDs []string) error {
	if _, err := tx.Exec(ctx, `UPDATE module_issues SET deleted_at = now(), updated_at = now(), updated_by_id = $1::uuid WHERE issue_id = $2::uuid AND deleted_at IS NULL`, actorID, issueID); err != nil {
		return err
	}
	for _, moduleID := range compactStrings(moduleIDs) {
		id, err := newUUID()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO module_issues (id, created_at, updated_at, created_by_id, workspace_id, project_id, issue_id, module_id)
			VALUES ($1::uuid, now(), now(), $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6::uuid)
			ON CONFLICT DO NOTHING
		`, id, actorID, workspaceID, projectID, issueID, moduleID); err != nil {
			return err
		}
	}
	return nil
}

func ensureDateRange(ctx context.Context, tx pgx.Tx, issueID string) error {
	var invalid bool
	if err := tx.QueryRow(ctx, `SELECT start_date IS NOT NULL AND target_date IS NOT NULL AND start_date > target_date FROM issues WHERE id = $1::uuid`, issueID).Scan(&invalid); err != nil {
		return err
	}
	if invalid {
		return fmt.Errorf("%w: start_date cannot exceed target_date", errInvalidMutation)
	}
	return nil
}

func validateCreateInput(input CreateWorkItemInput) error {
	if input.WorkspaceID == "" || input.ProjectID == "" || input.ActorID == "" {
		return fmt.Errorf("%w: workspace_id, project_id, and actor_id are required", errInvalidMutation)
	}
	if strings.TrimSpace(input.Name) == "" || len(input.Name) > 255 {
		return fmt.Errorf("%w: name must be between 1 and 255 characters", errInvalidMutation)
	}
	if !validPriority(input.priority()) {
		return fmt.Errorf("%w: invalid priority", errInvalidMutation)
	}
	if err := validateDate(input.StartDate); err != nil {
		return err
	}
	if err := validateDate(input.TargetDate); err != nil {
		return err
	}
	if input.StartDate != nil && input.TargetDate != nil && *input.StartDate > *input.TargetDate {
		return fmt.Errorf("%w: start_date cannot exceed target_date", errInvalidMutation)
	}
	return nil
}

func (input CreateWorkItemInput) priority() string {
	if input.Priority == "" {
		return "none"
	}
	return input.Priority
}

func validateDate(value *string) error {
	if value == nil {
		return nil
	}
	if !datePattern.MatchString(*value) {
		return fmt.Errorf("%w: date values must use YYYY-MM-DD", errInvalidMutation)
	}
	if _, err := time.Parse(time.DateOnly, *value); err != nil {
		return fmt.Errorf("%w: date values must use YYYY-MM-DD", errInvalidMutation)
	}
	return nil
}

func normalizedDescriptionHTML(value string) string {
	if value == "" {
		return "<p></p>"
	}
	return value
}

func decodeDescriptionBinary(value *string) ([]byte, error) {
	if value == nil || *value == "" {
		return nil, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(*value)
	if err != nil {
		return nil, fmt.Errorf("%w: description_binary must be valid base64", errInvalidMutation)
	}
	if len(decoded) > maxDescriptionBinaryBytes {
		return nil, fmt.Errorf("%w: description_binary exceeds 10MB", errInvalidMutation)
	}
	if len(decoded) > 0 && len(decoded) < 4 {
		return nil, fmt.Errorf("%w: description_binary is too short", errInvalidMutation)
	}
	preview := strings.ToLower(string(decoded[:min(len(decoded), 200)]))
	for _, pattern := range []string{"<html", "<!doctype", "<script", "javascript:", "data:", "<iframe"} {
		if strings.Contains(preview, pattern) {
			return nil, fmt.Errorf("%w: description_binary contains suspicious content", errInvalidMutation)
		}
	}
	return decoded, nil
}

func upsertIssueDescriptionVersion(ctx context.Context, tx pgx.Tx, issueID, actorID string) error {
	var versionID sql.NullString
	err := tx.QueryRow(ctx, `
		SELECT id::text
		FROM issue_description_versions
		WHERE issue_id = $1::uuid
			AND owned_by_id = $2::uuid
			AND last_saved_at >= now() - interval '10 minutes'
			AND deleted_at IS NULL
		ORDER BY last_saved_at DESC
		LIMIT 1
	`, issueID, actorID).Scan(&versionID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}

	if versionID.Valid {
		_, err = tx.Exec(ctx, `
			UPDATE issue_description_versions v
			SET
				description_json = i.description_json,
				description_html = i.description_html,
				description_binary = i.description_binary,
				description_stripped = i.description_stripped,
				last_saved_at = now(),
				updated_at = now(),
				updated_by_id = $2::uuid
			FROM issues i
			WHERE v.id = $1::uuid
				AND i.id = v.issue_id
		`, versionID.String, actorID)
		return err
	}

	newVersionID, err := newUUID()
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO issue_description_versions (
			id,
			created_at,
			updated_at,
			created_by_id,
			updated_by_id,
			workspace_id,
			project_id,
			issue_id,
			owned_by_id,
			description_json,
			description_html,
			description_binary,
			description_stripped,
			last_saved_at
		)
		SELECT
			$1::uuid,
			now(),
			now(),
			i.created_by_id,
			i.updated_by_id,
			i.workspace_id,
			i.project_id,
			i.id,
			$2::uuid,
			i.description_json,
			i.description_html,
			i.description_binary,
			i.description_stripped,
			now()
		FROM issues i
		WHERE i.id = $3::uuid
	`, newVersionID, actorID, issueID)
	return err
}

func validPriority(priority string) bool {
	return slices.Contains(priorityValues, priority)
}

func compactStrings(values []string) []string {
	seen := map[string]struct{}{}
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func valueOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func rollback(ctx context.Context, tx pgx.Tx) {
	_ = tx.Rollback(ctx)
}

func projectLockKey(projectID string) int64 {
	sum := sha256.Sum256([]byte(projectID))
	return int64(binary.BigEndian.Uint64(sum[:8]))
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
