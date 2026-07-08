package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type IssueReaction struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	ProjectID   string    `json:"project_id"`
	IssueID     string    `json:"issue_id"`
	ActorID     string    `json:"actor_id"`
	Reaction    string    `json:"reaction"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	DeletedAt   *string   `json:"deleted_at,omitempty"`
}

type CommentReaction struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	ProjectID   string    `json:"project_id"`
	IssueID     string    `json:"issue_id"`
	CommentID   string    `json:"comment_id"`
	ActorID     string    `json:"actor_id"`
	Reaction    string    `json:"reaction"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	DeletedAt   *string   `json:"deleted_at,omitempty"`
}

type CreateIssueReactionInput struct {
	IssueID  string
	ActorID  string
	Reaction string
}

type CreateCommentReactionInput struct {
	IssueID   string
	CommentID string
	ActorID   string
	Reaction  string
}

type commentScopeResult struct {
	WorkspaceID string
	ProjectID   string
	IssueID     string
}

func (s *Store) ListIssueReactions(ctx context.Context, issueID string) ([]IssueReaction, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+issueReactionColumns+`
		FROM issue_reactions r
		JOIN issues i ON i.id = r.issue_id
		WHERE r.issue_id = $1::uuid
			AND r.deleted_at IS NULL
			AND i.deleted_at IS NULL
		ORDER BY r.created_at DESC, r.id DESC
	`, issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	reactions := []IssueReaction{}
	for rows.Next() {
		reaction, err := scanIssueReaction(rows)
		if err != nil {
			return nil, err
		}
		reactions = append(reactions, reaction)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return reactions, nil
}

func (s *Store) CreateIssueReaction(ctx context.Context, input CreateIssueReactionInput) (*IssueReaction, error) {
	reaction, err := normalizeReaction(input.Reaction)
	if err != nil {
		return nil, err
	}
	if input.IssueID == "" || input.ActorID == "" {
		return nil, fmt.Errorf("%w: issue_id and actor_id are required", errInvalidMutation)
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
	if err := requireUniqueIssueReaction(ctx, tx, input.IssueID, input.ActorID, reaction); err != nil {
		return nil, err
	}

	reactionID, err := newUUID()
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO issue_reactions (
			id,
			created_at,
			updated_at,
			created_by_id,
			workspace_id,
			project_id,
			issue_id,
			actor_id,
			reaction
		)
		VALUES ($1::uuid, now(), now(), $2::uuid, $3::uuid, $4::uuid, $5::uuid, $2::uuid, $6)
	`, reactionID, input.ActorID, workspaceID, projectID, input.IssueID, reaction); err != nil {
		return nil, err
	}

	if err := insertMutationEvent(ctx, tx, mutationEvent{
		WorkspaceID: workspaceID,
		ProjectID:   projectID,
		IssueID:     input.IssueID,
		ActorID:     input.ActorID,
		EventType:   "issue_reaction.created",
		Payload: map[string]any{
			"reaction_id": reactionID,
			"reaction":    reaction,
		},
	}); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetIssueReaction(ctx, reactionID)
}

func (s *Store) DeleteIssueReaction(ctx context.Context, issueID, actorID, reaction string) error {
	reaction, err := normalizeReaction(reaction)
	if err != nil {
		return err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollback(ctx, tx)

	var reactionID, workspaceID, projectID string
	err = tx.QueryRow(ctx, `
		UPDATE issue_reactions r
		SET deleted_at = now(), updated_at = now(), updated_by_id = $2::uuid
		FROM issues i
		WHERE r.issue_id = i.id
			AND r.issue_id = $1::uuid
			AND r.actor_id = $2::uuid
			AND r.reaction = $3
			AND r.deleted_at IS NULL
			AND i.deleted_at IS NULL
		RETURNING r.id::text, r.workspace_id::text, r.project_id::text
	`, issueID, actorID, reaction).Scan(&reactionID, &workspaceID, &projectID)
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
		EventType:   "issue_reaction.deleted",
		Payload: map[string]any{
			"reaction_id": reactionID,
			"reaction":    reaction,
		},
	}); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

func (s *Store) ListCommentReactions(ctx context.Context, issueID, commentID string) ([]CommentReaction, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+commentReactionColumns+`
		FROM comment_reactions r
		JOIN issue_comments c ON c.id = r.comment_id
		JOIN issues i ON i.id = c.issue_id
		WHERE r.comment_id = $1::uuid
			AND c.issue_id = $2::uuid
			AND r.deleted_at IS NULL
			AND c.deleted_at IS NULL
			AND i.deleted_at IS NULL
		ORDER BY r.created_at DESC, r.id DESC
	`, commentID, issueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	reactions := []CommentReaction{}
	for rows.Next() {
		reaction, err := scanCommentReaction(rows)
		if err != nil {
			return nil, err
		}
		reactions = append(reactions, reaction)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return reactions, nil
}

func (s *Store) CreateCommentReaction(ctx context.Context, input CreateCommentReactionInput) (*CommentReaction, error) {
	reaction, err := normalizeReaction(input.Reaction)
	if err != nil {
		return nil, err
	}
	if input.IssueID == "" || input.CommentID == "" || input.ActorID == "" {
		return nil, fmt.Errorf("%w: issue_id, comment_id, and actor_id are required", errInvalidMutation)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer rollback(ctx, tx)

	scope, err := commentScope(ctx, tx, input.IssueID, input.CommentID)
	if err != nil {
		return nil, err
	}
	if err := requireUniqueCommentReaction(ctx, tx, input.CommentID, input.ActorID, reaction); err != nil {
		return nil, err
	}

	reactionID, err := newUUID()
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO comment_reactions (
			id,
			created_at,
			updated_at,
			created_by_id,
			workspace_id,
			project_id,
			comment_id,
			actor_id,
			reaction
		)
		VALUES ($1::uuid, now(), now(), $2::uuid, $3::uuid, $4::uuid, $5::uuid, $2::uuid, $6)
	`, reactionID, input.ActorID, scope.WorkspaceID, scope.ProjectID, input.CommentID, reaction); err != nil {
		return nil, err
	}

	if err := insertMutationEvent(ctx, tx, mutationEvent{
		WorkspaceID: scope.WorkspaceID,
		ProjectID:   scope.ProjectID,
		IssueID:     scope.IssueID,
		ActorID:     input.ActorID,
		EventType:   "comment_reaction.created",
		Payload: map[string]any{
			"reaction_id": reactionID,
			"comment_id":  input.CommentID,
			"reaction":    reaction,
		},
	}); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.GetCommentReaction(ctx, reactionID)
}

func (s *Store) DeleteCommentReaction(ctx context.Context, issueID, commentID, actorID, reaction string) error {
	reaction, err := normalizeReaction(reaction)
	if err != nil {
		return err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer rollback(ctx, tx)

	var reactionID, workspaceID, projectID string
	err = tx.QueryRow(ctx, `
		UPDATE comment_reactions r
		SET deleted_at = now(), updated_at = now(), updated_by_id = $3::uuid
		FROM issue_comments c
		JOIN issues i ON i.id = c.issue_id
		WHERE r.comment_id = c.id
			AND r.comment_id = $2::uuid
			AND c.issue_id = $1::uuid
			AND r.actor_id = $3::uuid
			AND r.reaction = $4
			AND r.deleted_at IS NULL
			AND c.deleted_at IS NULL
			AND i.deleted_at IS NULL
		RETURNING r.id::text, r.workspace_id::text, r.project_id::text
	`, issueID, commentID, actorID, reaction).Scan(&reactionID, &workspaceID, &projectID)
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
		EventType:   "comment_reaction.deleted",
		Payload: map[string]any{
			"reaction_id": reactionID,
			"comment_id":  commentID,
			"reaction":    reaction,
		},
	}); err != nil {
		return err
	}

	return tx.Commit(ctx)
}

func (s *Store) GetIssueReaction(ctx context.Context, reactionID string) (*IssueReaction, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+issueReactionColumns+`
		FROM issue_reactions r
		WHERE r.id = $1::uuid
	`, reactionID)
	reaction, err := scanIssueReaction(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &reaction, nil
}

func (s *Store) GetCommentReaction(ctx context.Context, reactionID string) (*CommentReaction, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+commentReactionColumns+`
		FROM comment_reactions r
		JOIN issue_comments c ON c.id = r.comment_id
		WHERE r.id = $1::uuid
	`, reactionID)
	reaction, err := scanCommentReaction(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &reaction, nil
}

const issueReactionColumns = `
	r.id::text,
	r.workspace_id::text,
	r.project_id::text,
	r.issue_id::text,
	r.actor_id::text,
	r.reaction,
	r.created_at,
	r.updated_at,
	r.deleted_at::text
`

const commentReactionColumns = `
	r.id::text,
	r.workspace_id::text,
	r.project_id::text,
	c.issue_id::text,
	r.comment_id::text,
	r.actor_id::text,
	r.reaction,
	r.created_at,
	r.updated_at,
	r.deleted_at::text
`

func scanIssueReaction(row scanner) (IssueReaction, error) {
	var reaction IssueReaction
	var deletedAt sql.NullString
	err := row.Scan(
		&reaction.ID,
		&reaction.WorkspaceID,
		&reaction.ProjectID,
		&reaction.IssueID,
		&reaction.ActorID,
		&reaction.Reaction,
		&reaction.CreatedAt,
		&reaction.UpdatedAt,
		&deletedAt,
	)
	if err != nil {
		return IssueReaction{}, err
	}
	reaction.DeletedAt = nullString(deletedAt)
	return reaction, nil
}

func scanCommentReaction(row scanner) (CommentReaction, error) {
	var reaction CommentReaction
	var deletedAt sql.NullString
	err := row.Scan(
		&reaction.ID,
		&reaction.WorkspaceID,
		&reaction.ProjectID,
		&reaction.IssueID,
		&reaction.CommentID,
		&reaction.ActorID,
		&reaction.Reaction,
		&reaction.CreatedAt,
		&reaction.UpdatedAt,
		&deletedAt,
	)
	if err != nil {
		return CommentReaction{}, err
	}
	reaction.DeletedAt = nullString(deletedAt)
	return reaction, nil
}

func commentScope(ctx context.Context, tx pgx.Tx, issueID, commentID string) (commentScopeResult, error) {
	var scope commentScopeResult
	err := tx.QueryRow(ctx, `
		SELECT c.workspace_id::text, c.project_id::text, c.issue_id::text
		FROM issue_comments c
		JOIN issues i ON i.id = c.issue_id
		WHERE c.id = $1::uuid
			AND c.issue_id = $2::uuid
			AND c.deleted_at IS NULL
			AND i.deleted_at IS NULL
	`, commentID, issueID).Scan(&scope.WorkspaceID, &scope.ProjectID, &scope.IssueID)
	if errors.Is(err, pgx.ErrNoRows) {
		return commentScopeResult{}, ErrNotFound
	}
	if err != nil {
		return commentScopeResult{}, err
	}
	return scope, nil
}

func normalizeReaction(reaction string) (string, error) {
	value := strings.TrimSpace(reaction)
	if value == "" {
		return "", fmt.Errorf("%w: reaction is required", errInvalidMutation)
	}
	if len(value) > 255 {
		return "", fmt.Errorf("%w: reaction cannot exceed 255 characters", errInvalidMutation)
	}
	return value, nil
}

func requireUniqueIssueReaction(ctx context.Context, tx pgx.Tx, issueID, actorID, reaction string) error {
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM issue_reactions
			WHERE issue_id = $1::uuid
				AND actor_id = $2::uuid
				AND reaction = $3
				AND deleted_at IS NULL
		)
	`, issueID, actorID, reaction).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("%w: reaction already exists for the user", errInvalidMutation)
	}
	return nil
}

func requireUniqueCommentReaction(ctx context.Context, tx pgx.Tx, commentID, actorID, reaction string) error {
	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM comment_reactions
			WHERE comment_id = $1::uuid
				AND actor_id = $2::uuid
				AND reaction = $3
				AND deleted_at IS NULL
		)
	`, commentID, actorID, reaction).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("%w: reaction already exists for the user", errInvalidMutation)
	}
	return nil
}
