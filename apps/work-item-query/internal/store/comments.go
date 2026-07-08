package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var htmlTagPattern = regexp.MustCompile(`<[^>]*>`)

type OptionalJSON struct {
	Set   bool
	Value []byte
}

func (o *OptionalJSON) UnmarshalJSON(data []byte) error {
	o.Set = true
	value, err := normalizeJSON(data)
	if err != nil {
		return err
	}
	o.Value = value
	return nil
}

type Comment struct {
	ID              string          `json:"id"`
	WorkspaceID     string          `json:"workspace_id"`
	ProjectID       string          `json:"project_id"`
	IssueID         string          `json:"issue_id"`
	ActorID         *string         `json:"actor_id,omitempty"`
	DescriptionID   *string         `json:"description_id,omitempty"`
	ParentID        *string         `json:"parent_id,omitempty"`
	CommentStripped string          `json:"comment_stripped"`
	CommentJSON     json.RawMessage `json:"comment_json"`
	CommentHTML     string          `json:"comment_html"`
	Attachments     []string        `json:"attachments"`
	Access          string          `json:"access"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
	EditedAt        *time.Time      `json:"edited_at,omitempty"`
	DeletedAt       *string         `json:"deleted_at,omitempty"`
}

type CreateCommentInput struct {
	IssueID     string
	ActorID     string
	CommentHTML string
	CommentJSON []byte
	Attachments []string
	Access      string
	ParentID    *string
}

type UpdateCommentInput struct {
	ID          string
	IssueID     string
	ActorID     string
	CommentHTML OptionalString
	CommentJSON OptionalJSON
	Attachments OptionalStringList
	Access      OptionalString
}

func (s *Store) ListComments(ctx context.Context, issueID string) ([]Comment, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+commentColumns+`
		FROM issue_comments c
		JOIN issues i ON i.id = c.issue_id
		WHERE c.issue_id = $1::uuid
			AND c.deleted_at IS NULL
			AND i.deleted_at IS NULL
		ORDER BY c.created_at ASC, c.id ASC
	`, issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	comments := []Comment{}
	for rows.Next() {
		comment, err := scanComment(rows)
		if err != nil {
			return nil, err
		}
		comments = append(comments, comment)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return comments, nil
}

func (s *Store) CreateComment(ctx context.Context, input CreateCommentInput) (*Comment, error) {
	if input.IssueID == "" || input.ActorID == "" {
		return nil, fmt.Errorf("%w: issue_id and actor_id are required", errInvalidMutation)
	}

	commentJSON, err := normalizeJSON(input.CommentJSON)
	if err != nil {
		return nil, err
	}
	access, err := normalizeCommentAccess(input.Access)
	if err != nil {
		return nil, err
	}
	attachments, err := normalizeCommentAttachments(input.Attachments)
	if err != nil {
		return nil, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)

	workspaceID, projectID, err := issueScope(ctx, tx, input.IssueID)
	if err != nil {
		return nil, err
	}
	if input.ParentID != nil {
		if err := requireParentComment(ctx, tx, input.IssueID, *input.ParentID); err != nil {
			return nil, err
		}
	}

	commentID, err := newUUID()
	if err != nil {
		return nil, err
	}
	descriptionID, err := newUUID()
	if err != nil {
		return nil, err
	}
	stripped := stripCommentHTML(input.CommentHTML)

	if _, err := tx.Exec(ctx, `
		INSERT INTO descriptions (
			id,
			created_at,
			updated_at,
			created_by_id,
			workspace_id,
			project_id,
			description_stripped,
			description_json,
			description_html
		)
		VALUES ($1::uuid, now(), now(), $2::uuid, $3::uuid, $4::uuid, $5, $6::jsonb, $7)
	`, descriptionID, input.ActorID, workspaceID, projectID, stripped, string(commentJSON), input.CommentHTML); err != nil {
		return nil, err
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO issue_comments (
			id,
			created_at,
			updated_at,
			created_by_id,
			workspace_id,
			project_id,
			issue_id,
			actor_id,
			description_id,
			parent_id,
			comment_stripped,
			comment_json,
			comment_html,
			attachments,
			access
		)
		VALUES (
			$1::uuid,
			now(),
			now(),
			$2::uuid,
			$3::uuid,
			$4::uuid,
			$5::uuid,
			$2::uuid,
			$6::uuid,
			$7::uuid,
			$8,
			$9::jsonb,
			$10,
			$11::varchar[],
			$12
		)
	`, commentID, input.ActorID, workspaceID, projectID, input.IssueID, descriptionID, input.ParentID, stripped, string(commentJSON), input.CommentHTML, attachments, access); err != nil {
		return nil, err
	}

	if err := insertMutationEvent(ctx, tx, mutationEvent{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		IssueID:     input.IssueID,
		ActorID:     input.ActorID,
		EventType:   "comment.created",
		Payload: map[string]any{
			"comment_id": commentID,
			"access":     access,
			"parent_id":  input.ParentID,
		},
	}); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetComment(ctx, commentID)
}

func (s *Store) UpdateComment(ctx context.Context, input UpdateCommentInput) (*Comment, error) {
	if input.ID == "" || input.IssueID == "" || input.ActorID == "" {
		return nil, fmt.Errorf("%w: id, issue_id, and actor_id are required", errInvalidMutation)
	}

	attachments := []string{}
	var err error
	if input.Attachments.Set {
		attachments, err = normalizeCommentAttachments(input.Attachments.Values)
		if err != nil {
			return nil, err
		}
	}
	access := ""
	if input.Access.Set {
		if input.Access.Value == nil {
			return nil, fmt.Errorf("%w: access cannot be null", errInvalidMutation)
		}
		access, err = normalizeCommentAccess(*input.Access.Value)
		if err != nil {
			return nil, err
		}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)

	var workspaceID, projectID, currentHTML, currentJSON string
	var descriptionID sql.NullString
	err = tx.QueryRow(ctx, `
		SELECT
			c.workspace_id::text,
			c.project_id::text,
			c.description_id::text,
			c.comment_html,
			c.comment_json::text
		FROM issue_comments c
		JOIN issues i ON i.id = c.issue_id
		WHERE c.id = $1::uuid
			AND c.issue_id = $2::uuid
			AND c.deleted_at IS NULL
			AND i.deleted_at IS NULL
	`, input.ID, input.IssueID).Scan(&workspaceID, &projectID, &descriptionID, &currentHTML, &currentJSON)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	nextHTML := currentHTML
	stripped := stripCommentHTML(nextHTML)
	htmlChanged := false
	if input.CommentHTML.Set {
		nextHTML = valueOrEmpty(input.CommentHTML.Value)
		stripped = stripCommentHTML(nextHTML)
		htmlChanged = currentHTML != nextHTML
	}

	nextJSON := []byte(currentJSON)
	if input.CommentJSON.Set {
		nextJSON = input.CommentJSON.Value
	}

	changedFields := make([]string, 0, 4)
	if input.CommentHTML.Set {
		changedFields = append(changedFields, "comment_html")
	}
	if input.CommentJSON.Set {
		changedFields = append(changedFields, "comment_json")
	}
	if input.Attachments.Set {
		changedFields = append(changedFields, "attachments")
	}
	if input.Access.Set {
		changedFields = append(changedFields, "access")
	}
	if len(changedFields) == 0 {
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		return s.GetComment(ctx, input.ID)
	}

	if input.CommentHTML.Set || input.CommentJSON.Set {
		if descriptionID.Valid {
			if _, err := tx.Exec(ctx, `
				UPDATE descriptions
				SET
					description_html = $1,
					description_stripped = $2,
					description_json = $3::jsonb,
					updated_at = now(),
					updated_by_id = $4::uuid
				WHERE id = $5::uuid
			`, nextHTML, stripped, string(nextJSON), input.ActorID, descriptionID.String); err != nil {
				return nil, err
			}
		} else {
			newDescriptionID, err := newUUID()
			if err != nil {
				return nil, err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO descriptions (
					id,
					created_at,
					updated_at,
					created_by_id,
					updated_by_id,
					workspace_id,
					project_id,
					description_stripped,
					description_json,
					description_html
				)
				VALUES ($1::uuid, now(), now(), $2::uuid, $2::uuid, $3::uuid, $4::uuid, $5, $6::jsonb, $7)
			`, newDescriptionID, input.ActorID, workspaceID, projectID, stripped, string(nextJSON), nextHTML); err != nil {
				return nil, err
			}
			descriptionID = sql.NullString{String: newDescriptionID, Valid: true}
		}
	}

	_, err = tx.Exec(ctx, `
		UPDATE issue_comments
		SET
			comment_html = CASE WHEN $4 THEN $5 ELSE comment_html END,
			comment_stripped = CASE WHEN $4 THEN $6 ELSE comment_stripped END,
			comment_json = CASE WHEN $7 THEN $8::jsonb ELSE comment_json END,
			attachments = CASE WHEN $9 THEN $10::varchar[] ELSE attachments END,
			access = CASE WHEN $11 THEN $12 ELSE access END,
			description_id = CASE WHEN $13 THEN $14::uuid ELSE description_id END,
			edited_at = CASE WHEN $15 THEN now() ELSE edited_at END,
			updated_at = now(),
			updated_by_id = $3::uuid
		WHERE id = $1::uuid
			AND issue_id = $2::uuid
			AND deleted_at IS NULL
	`, input.ID, input.IssueID, input.ActorID, input.CommentHTML.Set, nextHTML, stripped, input.CommentJSON.Set, string(nextJSON), input.Attachments.Set, attachments, input.Access.Set, access, descriptionID.Valid, nullStringValue(descriptionID), htmlChanged)
	if err != nil {
		return nil, err
	}

	if err := insertMutationEvent(ctx, tx, mutationEvent{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		IssueID:     input.IssueID,
		ActorID:     input.ActorID,
		EventType:   "comment.updated",
		Payload: map[string]any{
			"comment_id":     input.ID,
			"changed_fields": changedFields,
		},
	}); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetComment(ctx, input.ID)
}

func (s *Store) DeleteComment(ctx context.Context, issueID, commentID, actorID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollback(ctx, tx)

	var workspaceID, projectID string
	err = tx.QueryRow(ctx, `
		UPDATE issue_comments c
		SET deleted_at = now(), updated_at = now(), updated_by_id = $3::uuid
		FROM issues i
		WHERE c.id = $1::uuid
			AND c.issue_id = $2::uuid
			AND c.issue_id = i.id
			AND c.deleted_at IS NULL
			AND i.deleted_at IS NULL
		RETURNING c.workspace_id::text, c.project_id::text
	`, commentID, issueID, actorID).Scan(&workspaceID, &projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}

	if err := insertMutationEvent(ctx, tx, mutationEvent{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		IssueID:     issueID,
		ActorID:     actorID,
		EventType:   "comment.deleted",
		Payload: map[string]any{
			"comment_id": commentID,
		},
	}); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

func (s *Store) GetComment(ctx context.Context, commentID string) (*Comment, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+commentColumns+`
		FROM issue_comments c
		WHERE c.id = $1::uuid
	`, commentID)
	comment, err := scanComment(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &comment, nil
}

const commentColumns = `
	c.id::text,
	c.workspace_id::text,
	c.project_id::text,
	c.issue_id::text,
	c.actor_id::text,
	c.description_id::text,
	c.parent_id::text,
	c.comment_stripped,
	c.comment_json::text,
	c.comment_html,
	COALESCE(array_to_json(c.attachments)::text, '[]'),
	c.access,
	c.created_at,
	c.updated_at,
	c.edited_at,
	c.deleted_at::text
`

func scanComment(row scanner) (Comment, error) {
	var comment Comment
	var actorID, descriptionID, parentID, deletedAt sql.NullString
	var editedAt sql.NullTime
	var commentJSON, attachments string

	err := row.Scan(
		&comment.ID,
		&comment.WorkspaceID,
		&comment.ProjectID,
		&comment.IssueID,
		&actorID,
		&descriptionID,
		&parentID,
		&comment.CommentStripped,
		&commentJSON,
		&comment.CommentHTML,
		&attachments,
		&comment.Access,
		&comment.CreatedAt,
		&comment.UpdatedAt,
		&editedAt,
		&deletedAt,
	)
	if err != nil {
		return Comment{}, err
	}

	comment.ActorID = nullString(actorID)
	comment.DescriptionID = nullString(descriptionID)
	comment.ParentID = nullString(parentID)
	comment.DeletedAt = nullString(deletedAt)
	if editedAt.Valid {
		comment.EditedAt = &editedAt.Time
	}
	comment.CommentJSON = json.RawMessage(commentJSON)
	if len(comment.CommentJSON) == 0 {
		comment.CommentJSON = json.RawMessage(`{}`)
	}
	if err := json.Unmarshal([]byte(attachments), &comment.Attachments); err != nil {
		return Comment{}, err
	}

	return comment, nil
}

func issueScope(ctx context.Context, tx pgx.Tx, issueID string) (workspaceID string, projectID string, err error) {
	err = tx.QueryRow(ctx, `
		SELECT workspace_id::text, project_id::text
		FROM issues
		WHERE id = $1::uuid
			AND deleted_at IS NULL
	`, issueID).Scan(&workspaceID, &projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrNotFound
	}
	return workspaceID, projectID, err
}

func requireParentComment(ctx context.Context, tx pgx.Tx, issueID, parentID string) error {
	return requireExists(ctx, tx, `
		SELECT EXISTS (
			SELECT 1 FROM issue_comments
			WHERE id = $1::uuid AND issue_id = $2::uuid AND deleted_at IS NULL
		)
	`, parentID, issueID, "parent_id is not a valid comment")
}

func normalizeJSON(value []byte) ([]byte, error) {
	value = bytes.TrimSpace(value)
	if len(value) == 0 || bytes.Equal(value, []byte("null")) {
		return []byte("{}"), nil
	}
	if !json.Valid(value) {
		return nil, fmt.Errorf("%w: comment_json must be valid JSON", errInvalidMutation)
	}
	return value, nil
}

func normalizeCommentAccess(access string) (string, error) {
	if access == "" {
		return "INTERNAL", nil
	}
	if access != "INTERNAL" && access != "EXTERNAL" {
		return "", fmt.Errorf("%w: access must be INTERNAL or EXTERNAL", errInvalidMutation)
	}
	return access, nil
}

func normalizeCommentAttachments(values []string) ([]string, error) {
	values = compactStrings(values)
	if len(values) > 10 {
		return nil, fmt.Errorf("%w: comments can have at most 10 attachments", errInvalidMutation)
	}
	return values, nil
}

func stripCommentHTML(value string) string {
	return strings.TrimSpace(html.UnescapeString(htmlTagPattern.ReplaceAllString(value, "")))
}

func nullStringValue(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	return &value.String
}
