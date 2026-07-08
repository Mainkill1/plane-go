package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrNotFound = errors.New("not found")

type Store struct {
	pool *pgxpool.Pool
}

type WorkItem struct {
	ID              string     `json:"id"`
	WorkspaceID     string     `json:"workspace_id"`
	ProjectID       string     `json:"project_id"`
	ParentID        *string    `json:"parent_id,omitempty"`
	StateID         *string    `json:"state_id,omitempty"`
	SequenceID      int        `json:"sequence_id"`
	Name            string     `json:"name"`
	Priority        string     `json:"priority"`
	StateGroup      *string    `json:"state_group,omitempty"`
	AssigneeIDs     []string   `json:"assignee_ids"`
	LabelIDs        []string   `json:"label_ids"`
	CycleID         *string    `json:"cycle_id,omitempty"`
	ModuleIDs       []string   `json:"module_ids"`
	AttachmentCount int        `json:"attachment_count"`
	LinkCount       int        `json:"link_count"`
	SubIssueCount   int        `json:"sub_issue_count"`
	SortOrder       float64    `json:"sort_order"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
	ArchivedAt      *string    `json:"archived_at,omitempty"`
	IsDraft         bool       `json:"is_draft"`
	DeletedAt       *string    `json:"deleted_at,omitempty"`
	Version         int64      `json:"version"`
	Cursor          PageCursor `json:"-"`
}

type PageCursor struct {
	Sort  string `json:"s"`
	Value string `json:"v"`
	ID    string `json:"id"`
}

type ListQuery struct {
	WorkspaceID    string
	ProjectID      string
	StateID        string
	StateGroup     string
	Priority       string
	AssigneeID     string
	LabelID        string
	CycleID        string
	ModuleID       string
	Archived       *bool
	IncludeDrafts  bool
	IncludeDeleted bool
	Sort           string
	Limit          int
	Cursor         *PageCursor
}

type ListResult struct {
	Items      []WorkItem  `json:"items"`
	NextCursor *PageCursor `json:"next_cursor,omitempty"`
}

type BoardQuery struct {
	ListQuery
	GroupBy       string
	SubgroupBy    string
	LimitPerGroup int
}

type BoardGroup struct {
	Key    string     `json:"key"`
	SubKey *string    `json:"sub_key,omitempty"`
	Count  int        `json:"count"`
	Items  []WorkItem `json:"items"`
}

type BoardResult struct {
	Groups []BoardGroup `json:"groups"`
}

func New(ctx context.Context, databaseURL string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, err
	}
	cfg.MaxConns = 16
	cfg.MinConns = 1
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnIdleTime = 5 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Close() {
	s.pool.Close()
}

func (s *Store) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

func (s *Store) APIUserID(ctx context.Context, token, workspaceID string) (string, error) {
	var userID string
	err := s.pool.QueryRow(ctx, `
		SELECT t.user_id::text
		FROM api_tokens t
		JOIN users u ON u.id = t.user_id
		WHERE t.token = $1
			AND t.is_active = true
			AND u.is_active = true
			AND (t.expired_at IS NULL OR t.expired_at > now())
			AND (t.workspace_id IS NULL OR t.workspace_id = $2::uuid)
	`, token, workspaceID).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}

	_, _ = s.pool.Exec(ctx, `UPDATE api_tokens SET last_used = now() WHERE token = $1`, token)
	return userID, nil
}

func (s *Store) CanAccessProject(ctx context.Context, userID, workspaceID, projectID string) (bool, error) {
	var allowed bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM project_members pm
			WHERE pm.member_id = $1::uuid
				AND pm.workspace_id = $2::uuid
				AND pm.project_id = $3::uuid
				AND pm.is_active = true
				AND pm.deleted_at IS NULL
		)
		OR EXISTS (
			SELECT 1
			FROM workspace_members wm
			WHERE wm.member_id = $1::uuid
				AND wm.workspace_id = $2::uuid
				AND wm.is_active = true
				AND wm.deleted_at IS NULL
				AND wm.role >= 20
		)
	`, userID, workspaceID, projectID).Scan(&allowed)
	return allowed, err
}

func (s *Store) CanWriteProject(ctx context.Context, userID, workspaceID, projectID string) (bool, error) {
	var allowed bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM project_members pm
			WHERE pm.member_id = $1::uuid
				AND pm.workspace_id = $2::uuid
				AND pm.project_id = $3::uuid
				AND pm.is_active = true
				AND pm.deleted_at IS NULL
				AND pm.role >= 15
		)
		OR (
			EXISTS (
				SELECT 1
				FROM project_members pm
				WHERE pm.member_id = $1::uuid
					AND pm.workspace_id = $2::uuid
					AND pm.project_id = $3::uuid
					AND pm.is_active = true
					AND pm.deleted_at IS NULL
			)
			AND EXISTS (
				SELECT 1
				FROM workspace_members wm
				WHERE wm.member_id = $1::uuid
					AND wm.workspace_id = $2::uuid
					AND wm.is_active = true
					AND wm.deleted_at IS NULL
					AND wm.role >= 20
			)
		)
	`, userID, workspaceID, projectID).Scan(&allowed)
	return allowed, err
}

func (s *Store) WorkItemScope(ctx context.Context, id string) (workspaceID string, projectID string, err error) {
	err = s.pool.QueryRow(ctx, `
		SELECT workspace_id::text, project_id::text
		FROM work_item_read_models
		WHERE id = $1::uuid
	`, id).Scan(&workspaceID, &projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrNotFound
	}
	return workspaceID, projectID, err
}

func (s *Store) GetWorkItem(ctx context.Context, id string) (*WorkItem, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT `+workItemColumns+`
		FROM work_item_read_models
		WHERE id = $1::uuid
	`, id)
	item, err := scanWorkItem(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (s *Store) ListWorkItems(ctx context.Context, q ListQuery) (ListResult, error) {
	plan, sort, err := buildListPlan(q)
	if err != nil {
		return ListResult{}, err
	}

	rows, err := s.pool.Query(ctx, plan.sql, plan.args...)
	if err != nil {
		return ListResult{}, err
	}
	defer rows.Close()

	items := make([]WorkItem, 0, q.Limit)
	for rows.Next() {
		item, err := scanWorkItem(rows)
		if err != nil {
			return ListResult{}, err
		}
		item.Cursor = cursorFor(sort, item)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return ListResult{}, err
	}

	var next *PageCursor
	if len(items) > q.Limit {
		next = &items[q.Limit-1].Cursor
		items = items[:q.Limit]
	}

	return ListResult{Items: items, NextCursor: next}, nil
}

func (s *Store) BoardWorkItems(ctx context.Context, q BoardQuery) (BoardResult, error) {
	plan, err := buildBoardPlan(q)
	if err != nil {
		return BoardResult{}, err
	}

	rows, err := s.pool.Query(ctx, plan.sql, plan.args...)
	if err != nil {
		return BoardResult{}, err
	}
	defer rows.Close()

	groupsByKey := make(map[string]int)
	groups := make([]BoardGroup, 0)

	for rows.Next() {
		var key, subKey string
		var count int
		item, err := scanBoardWorkItem(rows, &key, &subKey, &count)
		if err != nil {
			return BoardResult{}, err
		}

		mapKey := key + "\x00" + subKey
		index, exists := groupsByKey[mapKey]
		if !exists {
			group := BoardGroup{Key: key, Count: count, Items: make([]WorkItem, 0, q.LimitPerGroup)}
			if q.SubgroupBy != "" {
				group.SubKey = &subKey
			}
			groups = append(groups, group)
			index = len(groups) - 1
			groupsByKey[mapKey] = index
		}

		groups[index].Items = append(groups[index].Items, item)
	}
	if err := rows.Err(); err != nil {
		return BoardResult{}, err
	}

	return BoardResult{Groups: groups}, nil
}

const workItemColumns = `
	id::text,
	workspace_id::text,
	project_id::text,
	parent_id::text,
	state_id::text,
	sequence_id,
	name,
	priority,
	state_group,
	COALESCE(array_to_json(assignee_ids)::text, '[]'),
	COALESCE(array_to_json(label_ids)::text, '[]'),
	cycle_id::text,
	COALESCE(array_to_json(module_ids)::text, '[]'),
	attachment_count,
	link_count,
	sub_issue_count,
	sort_order,
	created_at,
	updated_at,
	archived_at::text,
	is_draft,
	deleted_at::text,
	version
`

type queryPlan struct {
	sql  string
	args []any
}

type scanner interface {
	Scan(dest ...any) error
}

func buildListPlan(q ListQuery) (queryPlan, string, error) {
	sort, err := normalizeSort(q.Sort)
	if err != nil {
		return queryPlan{}, "", err
	}

	args, conditions := baseConditions(q)
	if q.Cursor != nil {
		cursorCondition, cursorArgs, err := cursorSQL(sort, *q.Cursor)
		if err != nil {
			return queryPlan{}, "", err
		}
		start := len(args) + 1
		args = append(args, cursorArgs...)
		conditions = append(conditions, fmt.Sprintf(cursorCondition, start, start+1))
	}

	args = append(args, q.Limit+1)
	limitPlaceholder := len(args)

	return queryPlan{
		sql: fmt.Sprintf(`
		SELECT %s
		FROM work_item_read_models
		WHERE %s
		ORDER BY %s
		LIMIT $%d
	`, workItemColumns, strings.Join(conditions, " AND "), orderBy(sort), limitPlaceholder),
		args: args,
	}, sort, nil
}

func buildBoardPlan(q BoardQuery) (queryPlan, error) {
	sort, err := normalizeSort(q.Sort)
	if err != nil {
		return queryPlan{}, err
	}

	groupName := normalizeBoardDimension(q.GroupBy)
	group, err := boardDimension(groupName)
	if err != nil {
		return queryPlan{}, err
	}

	subgroup := boardDimensionSpec{expr: "''"}
	if q.SubgroupBy != "" {
		subgroupName := normalizeBoardDimension(q.SubgroupBy)
		subgroup, err = boardDimension(subgroupName)
		if err != nil {
			return queryPlan{}, err
		}
		if subgroupName == groupName {
			return queryPlan{}, errors.New("subgroup_by must be different from group_by")
		}
	}

	args, conditions := baseConditions(q.ListQuery)
	args = append(args, q.LimitPerGroup)
	limitPlaceholder := len(args)

	joins := append([]string{}, group.joins...)
	joins = append(joins, subgroup.joins...)

	return queryPlan{
		sql: fmt.Sprintf(`
		WITH filtered AS (
			SELECT
				rm.*,
				%s AS board_group_key,
				%s AS board_subgroup_key
			FROM work_item_read_models rm
			%s
			WHERE %s
		),
		ranked AS (
			SELECT
				filtered.*,
				(count(*) OVER (PARTITION BY board_group_key, board_subgroup_key))::integer AS board_group_count,
				row_number() OVER (PARTITION BY board_group_key, board_subgroup_key ORDER BY %s) AS board_group_rank
			FROM filtered
		)
		SELECT
			board_group_key,
			board_subgroup_key,
			board_group_count,
			%s
		FROM ranked
		WHERE board_group_rank <= $%d
		ORDER BY board_group_key, board_subgroup_key, %s
	`, group.expr, subgroup.expr, strings.Join(joins, "\n"), strings.Join(conditions, " AND "), orderBy(sort), workItemColumns, limitPlaceholder, orderBy(sort)),
		args: args,
	}, nil
}

func baseConditions(q ListQuery) ([]any, []string) {
	args := []any{q.WorkspaceID, q.ProjectID}
	conditions := []string{
		"workspace_id = $1::uuid",
		"project_id = $2::uuid",
	}

	addFilter := func(condition string, value any) {
		args = append(args, value)
		conditions = append(conditions, fmt.Sprintf(condition, len(args)))
	}

	if !q.IncludeDeleted {
		conditions = append(conditions, "deleted_at IS NULL")
	}
	if !q.IncludeDrafts {
		conditions = append(conditions, "is_draft = false")
	}
	if q.Archived != nil {
		if *q.Archived {
			conditions = append(conditions, "archived_at IS NOT NULL")
		} else {
			conditions = append(conditions, "archived_at IS NULL")
		}
	}
	if q.StateID != "" {
		addFilter("state_id = $%d::uuid", q.StateID)
	}
	if q.StateGroup != "" {
		addFilter("state_group = $%d", q.StateGroup)
	}
	if q.Priority != "" {
		addFilter("priority = $%d", q.Priority)
	}
	if q.AssigneeID != "" {
		addFilter("$%d::uuid = ANY(assignee_ids)", q.AssigneeID)
	}
	if q.LabelID != "" {
		addFilter("$%d::uuid = ANY(label_ids)", q.LabelID)
	}
	if q.CycleID != "" {
		addFilter("cycle_id = $%d::uuid", q.CycleID)
	}
	if q.ModuleID != "" {
		addFilter("$%d::uuid = ANY(module_ids)", q.ModuleID)
	}

	return args, conditions
}

func scanWorkItem(row scanner) (WorkItem, error) {
	var item WorkItem
	var parentID, stateID, stateGroup, cycleID, archivedAt, deletedAt sql.NullString
	var assigneeIDs, labelIDs, moduleIDs string

	err := row.Scan(
		&item.ID,
		&item.WorkspaceID,
		&item.ProjectID,
		&parentID,
		&stateID,
		&item.SequenceID,
		&item.Name,
		&item.Priority,
		&stateGroup,
		&assigneeIDs,
		&labelIDs,
		&cycleID,
		&moduleIDs,
		&item.AttachmentCount,
		&item.LinkCount,
		&item.SubIssueCount,
		&item.SortOrder,
		&item.CreatedAt,
		&item.UpdatedAt,
		&archivedAt,
		&item.IsDraft,
		&deletedAt,
		&item.Version,
	)
	if err != nil {
		return WorkItem{}, err
	}

	item.ParentID = nullString(parentID)
	item.StateID = nullString(stateID)
	item.StateGroup = nullString(stateGroup)
	item.CycleID = nullString(cycleID)
	item.ArchivedAt = nullString(archivedAt)
	item.DeletedAt = nullString(deletedAt)

	if err := json.Unmarshal([]byte(assigneeIDs), &item.AssigneeIDs); err != nil {
		return WorkItem{}, err
	}
	if err := json.Unmarshal([]byte(labelIDs), &item.LabelIDs); err != nil {
		return WorkItem{}, err
	}
	if err := json.Unmarshal([]byte(moduleIDs), &item.ModuleIDs); err != nil {
		return WorkItem{}, err
	}

	return item, nil
}

func scanBoardWorkItem(row scanner, key *string, subKey *string, count *int) (WorkItem, error) {
	var item WorkItem
	var parentID, stateID, stateGroup, cycleID, archivedAt, deletedAt sql.NullString
	var assigneeIDs, labelIDs, moduleIDs string

	err := row.Scan(
		key,
		subKey,
		count,
		&item.ID,
		&item.WorkspaceID,
		&item.ProjectID,
		&parentID,
		&stateID,
		&item.SequenceID,
		&item.Name,
		&item.Priority,
		&stateGroup,
		&assigneeIDs,
		&labelIDs,
		&cycleID,
		&moduleIDs,
		&item.AttachmentCount,
		&item.LinkCount,
		&item.SubIssueCount,
		&item.SortOrder,
		&item.CreatedAt,
		&item.UpdatedAt,
		&archivedAt,
		&item.IsDraft,
		&deletedAt,
		&item.Version,
	)
	if err != nil {
		return WorkItem{}, err
	}

	item.ParentID = nullString(parentID)
	item.StateID = nullString(stateID)
	item.StateGroup = nullString(stateGroup)
	item.CycleID = nullString(cycleID)
	item.ArchivedAt = nullString(archivedAt)
	item.DeletedAt = nullString(deletedAt)

	if err := json.Unmarshal([]byte(assigneeIDs), &item.AssigneeIDs); err != nil {
		return WorkItem{}, err
	}
	if err := json.Unmarshal([]byte(labelIDs), &item.LabelIDs); err != nil {
		return WorkItem{}, err
	}
	if err := json.Unmarshal([]byte(moduleIDs), &item.ModuleIDs); err != nil {
		return WorkItem{}, err
	}

	return item, nil
}

func nullString(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	return &value.String
}

func normalizeSort(sort string) (string, error) {
	switch sort {
	case "", "updated_at":
		return "updated_at", nil
	case "created_at":
		return "created_at", nil
	case "sort_order":
		return "sort_order", nil
	default:
		return "", fmt.Errorf("unsupported sort %q", sort)
	}
}

func orderBy(sort string) string {
	switch sort {
	case "created_at":
		return "created_at DESC, id DESC"
	case "sort_order":
		return "sort_order ASC, id ASC"
	default:
		return "updated_at DESC, id DESC"
	}
}

type boardDimensionSpec struct {
	expr  string
	joins []string
}

func boardDimension(dimension string) (boardDimensionSpec, error) {
	switch dimension {
	case "state":
		return boardDimensionSpec{expr: "COALESCE(rm.state_id::text, 'none')"}, nil
	case "state_group":
		return boardDimensionSpec{expr: "COALESCE(rm.state_group, 'none')"}, nil
	case "priority":
		return boardDimensionSpec{expr: "COALESCE(NULLIF(rm.priority, ''), 'none')"}, nil
	case "cycle":
		return boardDimensionSpec{expr: "COALESCE(rm.cycle_id::text, 'none')"}, nil
	case "assignee":
		return boardDimensionSpec{
			expr: "COALESCE(board_assignee_id::text, 'none')",
			joins: []string{
				"LEFT JOIN LATERAL unnest(CASE WHEN cardinality(rm.assignee_ids) = 0 THEN ARRAY[NULL::uuid] ELSE rm.assignee_ids END) AS board_assignee_id ON true",
			},
		}, nil
	case "label":
		return boardDimensionSpec{
			expr: "COALESCE(board_label_id::text, 'none')",
			joins: []string{
				"LEFT JOIN LATERAL unnest(CASE WHEN cardinality(rm.label_ids) = 0 THEN ARRAY[NULL::uuid] ELSE rm.label_ids END) AS board_label_id ON true",
			},
		}, nil
	case "module":
		return boardDimensionSpec{
			expr: "COALESCE(board_module_id::text, 'none')",
			joins: []string{
				"LEFT JOIN LATERAL unnest(CASE WHEN cardinality(rm.module_ids) = 0 THEN ARRAY[NULL::uuid] ELSE rm.module_ids END) AS board_module_id ON true",
			},
		}, nil
	default:
		return boardDimensionSpec{}, fmt.Errorf("unsupported board dimension %q", dimension)
	}
}

func normalizeBoardDimension(dimension string) string {
	if dimension == "" {
		return "state"
	}
	return dimension
}

func cursorSQL(sort string, cursor PageCursor) (string, []any, error) {
	if cursor.Sort != sort {
		return "", nil, fmt.Errorf("cursor sort %q does not match request sort %q", cursor.Sort, sort)
	}
	if cursor.ID == "" || cursor.Value == "" {
		return "", nil, errors.New("cursor is missing value or id")
	}

	switch sort {
	case "created_at":
		if _, err := time.Parse(time.RFC3339Nano, cursor.Value); err != nil {
			return "", nil, fmt.Errorf("cursor value must be RFC3339 time: %w", err)
		}
		return "(created_at, id) < ($%d::timestamptz, $%d::uuid)", []any{cursor.Value, cursor.ID}, nil
	case "sort_order":
		value, err := strconv.ParseFloat(cursor.Value, 64)
		if err != nil {
			return "", nil, fmt.Errorf("cursor value must be numeric: %w", err)
		}
		return "(sort_order, id) > ($%d::double precision, $%d::uuid)", []any{value, cursor.ID}, nil
	default:
		if _, err := time.Parse(time.RFC3339Nano, cursor.Value); err != nil {
			return "", nil, fmt.Errorf("cursor value must be RFC3339 time: %w", err)
		}
		return "(updated_at, id) < ($%d::timestamptz, $%d::uuid)", []any{cursor.Value, cursor.ID}, nil
	}
}

func cursorFor(sort string, item WorkItem) PageCursor {
	switch sort {
	case "created_at":
		return PageCursor{Sort: sort, Value: item.CreatedAt.Format(time.RFC3339Nano), ID: item.ID}
	case "sort_order":
		return PageCursor{Sort: sort, Value: strconv.FormatFloat(item.SortOrder, 'f', -1, 64), ID: item.ID}
	default:
		return PageCursor{Sort: "updated_at", Value: item.UpdatedAt.Format(time.RFC3339Nano), ID: item.ID}
	}
}
