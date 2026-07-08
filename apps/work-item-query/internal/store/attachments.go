package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const issueAttachmentEntityType = "ISSUE_ATTACHMENT"

type IssueAttachment struct {
	ID              string          `json:"id"`
	WorkspaceID     string          `json:"workspace_id"`
	ProjectID       string          `json:"project_id"`
	IssueID         string          `json:"issue_id"`
	Asset           string          `json:"asset"`
	Attributes      json.RawMessage `json:"attributes"`
	Size            float64         `json:"size"`
	EntityType      string          `json:"entity_type"`
	IsUploaded      bool            `json:"is_uploaded"`
	IsDeleted       bool            `json:"is_deleted"`
	StorageMetadata json.RawMessage `json:"storage_metadata"`
	ExternalID      *string         `json:"external_id,omitempty"`
	ExternalSource  *string         `json:"external_source,omitempty"`
	CreatedByID     *string         `json:"created_by_id,omitempty"`
	UpdatedByID     *string         `json:"updated_by_id,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
	DeletedAt       *string         `json:"deleted_at,omitempty"`
	AssetURL        string          `json:"asset_url"`
}

type CreateAttachmentInput struct {
	IssueID        string
	ActorID        string
	Name           string
	ContentType    string
	Size           int64
	AssetKey       string
	ExternalID     *string
	ExternalSource *string
}

func (s *Store) ListAttachments(ctx context.Context, issueID string) ([]IssueAttachment, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+attachmentColumns+`
		FROM file_assets a
		JOIN issues i ON i.id = a.issue_id
		JOIN workspaces w ON w.id = a.workspace_id
		WHERE a.issue_id = $1::uuid
			AND a.entity_type = $2
			AND a.is_uploaded = true
			AND a.is_deleted = false
			AND a.deleted_at IS NULL
			AND i.deleted_at IS NULL
		ORDER BY a.created_at DESC, a.id DESC
	`, issueID, issueAttachmentEntityType)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	attachments := []IssueAttachment{}
	for rows.Next() {
		attachment, err := scanAttachment(rows)
		if err != nil {
			return nil, err
		}
		attachments = append(attachments, attachment)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return attachments, nil
}

func (s *Store) CreateAttachment(ctx context.Context, input CreateAttachmentInput) (*IssueAttachment, error) {
	if input.IssueID == "" || input.ActorID == "" || input.Name == "" || input.ContentType == "" || input.AssetKey == "" || input.Size < 1 {
		return nil, fmt.Errorf("%w: issue_id, actor_id, name, content_type, positive size, and asset_key are required", errInvalidMutation)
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
	if input.ExternalID != nil && input.ExternalSource != nil && *input.ExternalID != "" && *input.ExternalSource != "" {
		existingID, err := existingAttachmentExternalID(ctx, tx, workspaceID, projectID, input.IssueID, *input.ExternalSource, *input.ExternalID)
		if err != nil {
			return nil, err
		}
		if existingID != "" {
			return nil, fmt.Errorf("%w: duplicate external attachment id %s", errInvalidMutation, existingID)
		}
	}

	attachmentID, err := newUUID()
	if err != nil {
		return nil, err
	}
	attributes, err := json.Marshal(map[string]any{
		"name": input.Name,
		"type": input.ContentType,
		"size": input.Size,
	})
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO file_assets (
			id,
			created_at,
			updated_at,
			created_by_id,
			workspace_id,
			project_id,
			issue_id,
			attributes,
			asset,
			size,
			entity_type,
			is_deleted,
			is_archived,
			is_uploaded,
			storage_metadata,
			external_id,
			external_source
		)
		VALUES (
			$1::uuid,
			now(),
			now(),
			$2::uuid,
			$3::uuid,
			$4::uuid,
			$5::uuid,
			$6::jsonb,
			$7,
			$8,
			$9,
			false,
			false,
			false,
			'{}'::jsonb,
			$10,
			$11
		)
	`, attachmentID, input.ActorID, workspaceID, projectID, input.IssueID, string(attributes), input.AssetKey, float64(input.Size), issueAttachmentEntityType, input.ExternalID, input.ExternalSource); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetAttachment(ctx, input.IssueID, attachmentID)
}

func (s *Store) GetAttachment(ctx context.Context, issueID, attachmentID string) (*IssueAttachment, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+attachmentColumns+`
		FROM file_assets a
		JOIN issues i ON i.id = a.issue_id
		JOIN workspaces w ON w.id = a.workspace_id
		WHERE a.id = $1::uuid
			AND a.issue_id = $2::uuid
			AND a.entity_type = $3
			AND a.is_deleted = false
			AND a.deleted_at IS NULL
			AND i.deleted_at IS NULL
	`, attachmentID, issueID, issueAttachmentEntityType)
	attachment, err := scanAttachment(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &attachment, nil
}

func (s *Store) ConfirmAttachmentUploaded(ctx context.Context, issueID, attachmentID, actorID string) (*IssueAttachment, error) {
	if issueID == "" || attachmentID == "" || actorID == "" {
		return nil, fmt.Errorf("%w: issue_id, attachment_id, and actor_id are required", errInvalidMutation)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)

	var workspaceID, projectID, asset string
	var alreadyUploaded bool
	err = tx.QueryRow(ctx, `
		SELECT a.workspace_id::text, a.project_id::text, a.asset, a.is_uploaded
		FROM file_assets a
		JOIN issues i ON i.id = a.issue_id
		WHERE a.id = $1::uuid
			AND a.issue_id = $2::uuid
			AND a.entity_type = $3
			AND a.is_deleted = false
			AND a.deleted_at IS NULL
			AND i.deleted_at IS NULL
		FOR UPDATE
	`, attachmentID, issueID, issueAttachmentEntityType).Scan(&workspaceID, &projectID, &asset, &alreadyUploaded)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}

	if !alreadyUploaded {
		if _, err := tx.Exec(ctx, `
			UPDATE file_assets
			SET is_uploaded = true,
				updated_at = now(),
				updated_by_id = $3::uuid
			WHERE id = $1::uuid
				AND issue_id = $2::uuid
		`, attachmentID, issueID, actorID); err != nil {
			return nil, err
		}
		if err := insertMutationEvent(ctx, tx, mutationEvent{
			WorkspaceID: workspaceID,
			ProjectID:   projectID,
			IssueID:     issueID,
			ActorID:     actorID,
			EventType:   "attachment.created",
			Payload: map[string]any{
				"attachment_id": attachmentID,
				"asset":         asset,
			},
		}); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetAttachment(ctx, issueID, attachmentID)
}

func (s *Store) DeleteAttachment(ctx context.Context, issueID, attachmentID, actorID string) error {
	if issueID == "" || attachmentID == "" || actorID == "" {
		return fmt.Errorf("%w: issue_id, attachment_id, and actor_id are required", errInvalidMutation)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollback(ctx, tx)

	var workspaceID, projectID string
	err = tx.QueryRow(ctx, `
		SELECT a.workspace_id::text, a.project_id::text
		FROM file_assets a
		JOIN issues i ON i.id = a.issue_id
		WHERE a.id = $1::uuid
			AND a.issue_id = $2::uuid
			AND a.entity_type = $3
			AND a.is_deleted = false
			AND a.deleted_at IS NULL
			AND i.deleted_at IS NULL
		FOR UPDATE
	`, attachmentID, issueID, issueAttachmentEntityType).Scan(&workspaceID, &projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, `
		UPDATE file_assets
		SET is_deleted = true,
			deleted_at = now(),
			updated_at = now(),
			updated_by_id = $3::uuid
		WHERE id = $1::uuid
			AND issue_id = $2::uuid
	`, attachmentID, issueID, actorID); err != nil {
		return err
	}
	if err := insertMutationEvent(ctx, tx, mutationEvent{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		IssueID:     issueID,
		ActorID:     actorID,
		EventType:   "attachment.deleted",
		Payload: map[string]any{
			"attachment_id": attachmentID,
		},
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func existingAttachmentExternalID(ctx context.Context, tx pgx.Tx, workspaceID, projectID, issueID, externalSource, externalID string) (string, error) {
	var id string
	err := tx.QueryRow(ctx, `
		SELECT id::text
		FROM file_assets
		WHERE workspace_id = $1::uuid
			AND project_id = $2::uuid
			AND issue_id = $3::uuid
			AND entity_type = $4
			AND external_source = $5
			AND external_id = $6
			AND deleted_at IS NULL
		LIMIT 1
	`, workspaceID, projectID, issueID, issueAttachmentEntityType, externalSource, externalID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

const attachmentColumns = `
	a.id::text,
	a.workspace_id::text,
	a.project_id::text,
	a.issue_id::text,
	a.asset,
	a.attributes::text,
	a.size,
	a.entity_type,
	a.is_uploaded,
	a.is_deleted,
	COALESCE(a.storage_metadata, '{}'::jsonb)::text,
	a.external_id,
	a.external_source,
	a.created_by_id::text,
	a.updated_by_id::text,
	a.created_at,
	a.updated_at,
	a.deleted_at::text,
	('/api/assets/v2/workspaces/' || w.slug || '/projects/' || a.project_id::text || '/issues/' || a.issue_id::text || '/attachments/' || a.id::text || '/') AS asset_url
`

func scanAttachment(row pgx.Row) (IssueAttachment, error) {
	var attachment IssueAttachment
	var attributes, storageMetadata string
	var externalID, externalSource, createdByID, updatedByID, deletedAt sql.NullString
	err := row.Scan(
		&attachment.ID,
		&attachment.WorkspaceID,
		&attachment.ProjectID,
		&attachment.IssueID,
		&attachment.Asset,
		&attributes,
		&attachment.Size,
		&attachment.EntityType,
		&attachment.IsUploaded,
		&attachment.IsDeleted,
		&storageMetadata,
		&externalID,
		&externalSource,
		&createdByID,
		&updatedByID,
		&attachment.CreatedAt,
		&attachment.UpdatedAt,
		&deletedAt,
		&attachment.AssetURL,
	)
	if err != nil {
		return IssueAttachment{}, err
	}
	attachment.Attributes = json.RawMessage(attributes)
	attachment.StorageMetadata = json.RawMessage(storageMetadata)
	attachment.ExternalID = nullString(externalID)
	attachment.ExternalSource = nullString(externalSource)
	attachment.CreatedByID = nullString(createdByID)
	attachment.UpdatedByID = nullString(updatedByID)
	attachment.DeletedAt = nullString(deletedAt)
	return attachment, nil
}
