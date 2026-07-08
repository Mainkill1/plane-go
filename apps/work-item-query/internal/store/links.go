package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type IssueLink struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspace_id"`
	ProjectID   string          `json:"project_id"`
	IssueID     string          `json:"issue_id"`
	Title       *string         `json:"title,omitempty"`
	URL         string          `json:"url"`
	Metadata    json.RawMessage `json:"metadata"`
	CreatedByID *string         `json:"created_by_id,omitempty"`
	UpdatedByID *string         `json:"updated_by_id,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
	DeletedAt   *string         `json:"deleted_at,omitempty"`
}

type CreateLinkInput struct {
	IssueID  string
	ActorID  string
	Title    *string
	URL      string
	Metadata []byte
}

type UpdateLinkInput struct {
	ID       string
	IssueID  string
	ActorID  string
	Title    OptionalString
	URL      OptionalString
	Metadata OptionalJSON
}

func (s *Store) ListLinks(ctx context.Context, issueID string) ([]IssueLink, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+linkColumns+`
		FROM issue_links l
		JOIN issues i ON i.id = l.issue_id
		WHERE l.issue_id = $1::uuid
			AND l.deleted_at IS NULL
			AND i.deleted_at IS NULL
		ORDER BY l.created_at DESC, l.id DESC
	`, issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	links := []IssueLink{}
	for rows.Next() {
		link, err := scanLink(rows)
		if err != nil {
			return nil, err
		}
		links = append(links, link)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return links, nil
}

func (s *Store) CreateLink(ctx context.Context, input CreateLinkInput) (*IssueLink, error) {
	if input.IssueID == "" || input.ActorID == "" {
		return nil, fmt.Errorf("%w: issue_id and actor_id are required", errInvalidMutation)
	}
	normalizedURL, err := normalizeLinkURL(input.URL)
	if err != nil {
		return nil, err
	}
	metadata, err := normalizeJSON(input.Metadata)
	if err != nil {
		return nil, err
	}
	title, err := normalizeLinkTitle(input.Title)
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
	if err := requireUniqueIssueLink(ctx, tx, input.IssueID, "", normalizedURL); err != nil {
		return nil, err
	}

	linkID, err := newUUID()
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO issue_links (
			id,
			created_at,
			updated_at,
			created_by_id,
			workspace_id,
			project_id,
			issue_id,
			title,
			url,
			metadata
		)
		VALUES ($1::uuid, now(), now(), $2::uuid, $3::uuid, $4::uuid, $5::uuid, $6, $7, $8::jsonb)
	`, linkID, input.ActorID, workspaceID, projectID, input.IssueID, title, normalizedURL, string(metadata)); err != nil {
		return nil, err
	}

	if err := insertMutationEvent(ctx, tx, mutationEvent{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		IssueID:     input.IssueID,
		ActorID:     input.ActorID,
		EventType:   "link.created",
		Payload: map[string]any{
			"link_id": linkID,
			"url":     normalizedURL,
			"title":   title,
		},
	}); err != nil {
		return nil, err
	}
	if err := insertMutationEvent(ctx, tx, mutationEvent{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		IssueID:     input.IssueID,
		ActorID:     input.ActorID,
		EventType:   "link.metadata_requested",
		Payload: map[string]any{
			"link_id": linkID,
			"url":     normalizedURL,
			"title":   title,
		},
	}); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetLink(ctx, linkID)
}

func (s *Store) UpdateLink(ctx context.Context, input UpdateLinkInput) (*IssueLink, error) {
	if input.ID == "" || input.IssueID == "" || input.ActorID == "" {
		return nil, fmt.Errorf("%w: id, issue_id, and actor_id are required", errInvalidMutation)
	}

	normalizedURL := ""
	var err error
	if input.URL.Set {
		if input.URL.Value == nil {
			return nil, fmt.Errorf("%w: url cannot be null", errInvalidMutation)
		}
		normalizedURL, err = normalizeLinkURL(*input.URL.Value)
		if err != nil {
			return nil, err
		}
	}
	metadata := []byte("{}")
	if input.Metadata.Set {
		metadata = input.Metadata.Value
	}
	title, err := normalizeLinkTitle(input.Title.Value)
	if err != nil {
		return nil, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)

	var workspaceID, projectID string
	err = tx.QueryRow(ctx, `
		SELECT l.workspace_id::text, l.project_id::text
		FROM issue_links l
		JOIN issues i ON i.id = l.issue_id
		WHERE l.id = $1::uuid
			AND l.issue_id = $2::uuid
			AND l.deleted_at IS NULL
			AND i.deleted_at IS NULL
	`, input.ID, input.IssueID).Scan(&workspaceID, &projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	changedFields := make([]string, 0, 3)
	if input.Title.Set {
		changedFields = append(changedFields, "title")
	}
	if input.URL.Set {
		changedFields = append(changedFields, "url")
		if err := requireUniqueIssueLink(ctx, tx, input.IssueID, input.ID, normalizedURL); err != nil {
			return nil, err
		}
	}
	if input.Metadata.Set {
		changedFields = append(changedFields, "metadata")
	}
	if len(changedFields) == 0 {
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		return s.GetLink(ctx, input.ID)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE issue_links
		SET
			title = CASE WHEN $4 THEN $5 ELSE title END,
			url = CASE WHEN $6 THEN $7 ELSE url END,
			metadata = CASE WHEN $8 THEN $9::jsonb ELSE metadata END,
			updated_at = now(),
			updated_by_id = $3::uuid
		WHERE id = $1::uuid
			AND issue_id = $2::uuid
			AND deleted_at IS NULL
	`, input.ID, input.IssueID, input.ActorID, input.Title.Set, title, input.URL.Set, normalizedURL, input.Metadata.Set, string(metadata)); err != nil {
		return nil, err
	}

	if err := insertMutationEvent(ctx, tx, mutationEvent{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		IssueID:     input.IssueID,
		ActorID:     input.ActorID,
		EventType:   "link.updated",
		Payload: map[string]any{
			"link_id":        input.ID,
			"changed_fields": changedFields,
		},
	}); err != nil {
		return nil, err
	}
	metadataPayload := map[string]any{"link_id": input.ID}
	if input.URL.Set {
		metadataPayload["url"] = normalizedURL
	}
	if input.Title.Set {
		metadataPayload["title"] = title
	}
	if err := insertMutationEvent(ctx, tx, mutationEvent{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		IssueID:     input.IssueID,
		ActorID:     input.ActorID,
		EventType:   "link.metadata_requested",
		Payload:     metadataPayload,
	}); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetLink(ctx, input.ID)
}

func (s *Store) DeleteLink(ctx context.Context, issueID, linkID, actorID string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollback(ctx, tx)

	var workspaceID, projectID string
	err = tx.QueryRow(ctx, `
		UPDATE issue_links l
		SET deleted_at = now(), updated_at = now(), updated_by_id = $3::uuid
		FROM issues i
		WHERE l.id = $1::uuid
			AND l.issue_id = $2::uuid
			AND l.issue_id = i.id
			AND l.deleted_at IS NULL
			AND i.deleted_at IS NULL
		RETURNING l.workspace_id::text, l.project_id::text
	`, linkID, issueID, actorID).Scan(&workspaceID, &projectID)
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
		EventType:   "link.deleted",
		Payload: map[string]any{
			"link_id": linkID,
		},
	}); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

func (s *Store) GetLink(ctx context.Context, linkID string) (*IssueLink, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+linkColumns+`
		FROM issue_links l
		WHERE l.id = $1::uuid
	`, linkID)
	link, err := scanLink(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &link, nil
}

const linkColumns = `
	l.id::text,
	l.workspace_id::text,
	l.project_id::text,
	l.issue_id::text,
	l.title,
	l.url,
	l.metadata::text,
	l.created_by_id::text,
	l.updated_by_id::text,
	l.created_at,
	l.updated_at,
	l.deleted_at::text
`

func scanLink(row scanner) (IssueLink, error) {
	var link IssueLink
	var title, createdByID, updatedByID, deletedAt sql.NullString
	var metadata string
	err := row.Scan(
		&link.ID,
		&link.WorkspaceID,
		&link.ProjectID,
		&link.IssueID,
		&title,
		&link.URL,
		&metadata,
		&createdByID,
		&updatedByID,
		&link.CreatedAt,
		&link.UpdatedAt,
		&deletedAt,
	)
	if err != nil {
		return IssueLink{}, err
	}
	link.Title = nullString(title)
	link.CreatedByID = nullString(createdByID)
	link.UpdatedByID = nullString(updatedByID)
	link.DeletedAt = nullString(deletedAt)
	link.Metadata = json.RawMessage(metadata)
	if len(link.Metadata) == 0 {
		link.Metadata = json.RawMessage("{}")
	}
	return link, nil
}

func normalizeLinkURL(raw string) (string, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return "", fmt.Errorf("%w: url is required", errInvalidMutation)
	}
	if !strings.HasPrefix(value, "http://") && !strings.HasPrefix(value, "https://") {
		value = "http://" + value
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("%w: invalid URL format", errInvalidMutation)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("%w: url must use http or https", errInvalidMutation)
	}
	return value, nil
}

func normalizeLinkTitle(title *string) (*string, error) {
	if title == nil {
		return nil, nil
	}
	value := strings.TrimSpace(*title)
	if value == "" {
		return nil, nil
	}
	if len(value) > 255 {
		return nil, fmt.Errorf("%w: title cannot exceed 255 characters", errInvalidMutation)
	}
	return &value, nil
}

func requireUniqueIssueLink(ctx context.Context, tx pgx.Tx, issueID, excludeID, linkURL string) error {
	query := `
		SELECT EXISTS (
			SELECT 1 FROM issue_links
			WHERE issue_id = $1::uuid AND url = $2 AND deleted_at IS NULL
		)
	`
	args := []any{issueID, linkURL}
	if excludeID != "" {
		query = `
			SELECT EXISTS (
				SELECT 1 FROM issue_links
				WHERE issue_id = $1::uuid AND url = $2 AND id <> $3::uuid AND deleted_at IS NULL
			)
		`
		args = append(args, excludeID)
	}
	var exists bool
	if err := tx.QueryRow(ctx, query, args...).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("%w: url already exists for this issue", errInvalidMutation)
	}
	return nil
}
