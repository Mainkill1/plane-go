package store

import (
	"strings"
	"testing"
)

func TestBuildListPlanUsesKeysetPagination(t *testing.T) {
	archived := false
	plan, sort, err := buildListPlan(ListQuery{
		WorkspaceID: "00000000-0000-0000-0000-000000000001",
		ProjectID:   "00000000-0000-0000-0000-000000000002",
		StateGroup:  "started",
		AssigneeID:  "00000000-0000-0000-0000-000000000003",
		Archived:    &archived,
		Sort:        "updated_at",
		Limit:       50,
		Cursor: &PageCursor{
			Sort:  "updated_at",
			Value: "2026-07-07T18:00:00Z",
			ID:    "00000000-0000-0000-0000-000000000004",
		},
	})
	if err != nil {
		t.Fatalf("buildListPlan() error = %v", err)
	}
	if sort != "updated_at" {
		t.Fatalf("sort = %q, want updated_at", sort)
	}

	sql := strings.ToLower(plan.sql)
	if strings.Contains(sql, " offset ") {
		t.Fatalf("list query must not use offset pagination: %s", plan.sql)
	}
	if strings.Contains(sql, "count(") {
		t.Fatalf("list query must not run count queries: %s", plan.sql)
	}
	if !strings.Contains(sql, "(updated_at, id) <") {
		t.Fatalf("list query did not include keyset cursor predicate: %s", plan.sql)
	}
	if !strings.Contains(sql, "limit $") {
		t.Fatalf("list query did not include bounded limit: %s", plan.sql)
	}
	if len(plan.args) != 7 {
		t.Fatalf("len(args) = %d, want 7", len(plan.args))
	}
}

func TestBuildListPlanRejectsCursorSortMismatch(t *testing.T) {
	_, _, err := buildListPlan(ListQuery{
		WorkspaceID: "00000000-0000-0000-0000-000000000001",
		ProjectID:   "00000000-0000-0000-0000-000000000002",
		Sort:        "created_at",
		Limit:       50,
		Cursor: &PageCursor{
			Sort:  "updated_at",
			Value: "2026-07-07T18:00:00Z",
			ID:    "00000000-0000-0000-0000-000000000004",
		},
	})
	if err == nil {
		t.Fatal("buildListPlan() error = nil, want cursor sort mismatch")
	}
}

func TestBuildBoardPlanUsesWindowedGroups(t *testing.T) {
	plan, err := buildBoardPlan(BoardQuery{
		ListQuery: ListQuery{
			WorkspaceID: "00000000-0000-0000-0000-000000000001",
			ProjectID:   "00000000-0000-0000-0000-000000000002",
			Sort:        "sort_order",
		},
		GroupBy:       "assignee",
		SubgroupBy:    "priority",
		LimitPerGroup: 25,
	})
	if err != nil {
		t.Fatalf("buildBoardPlan() error = %v", err)
	}

	sql := strings.ToLower(plan.sql)
	if strings.Contains(sql, " offset ") {
		t.Fatalf("board query must not use offset pagination: %s", plan.sql)
	}
	if !strings.Contains(sql, "row_number() over") {
		t.Fatalf("board query did not use partitioned row_number: %s", plan.sql)
	}
	if !strings.Contains(sql, "count(*) over") {
		t.Fatalf("board query did not expose group counts from the same windowed scan: %s", plan.sql)
	}
	if !strings.Contains(sql, "left join lateral unnest") {
		t.Fatalf("board assignee grouping did not expand assignee arrays: %s", plan.sql)
	}
	if len(plan.args) != 3 {
		t.Fatalf("len(args) = %d, want 3", len(plan.args))
	}
}

func TestBuildBoardPlanRejectsDuplicateGroupAndSubgroup(t *testing.T) {
	_, err := buildBoardPlan(BoardQuery{
		ListQuery: ListQuery{
			WorkspaceID: "00000000-0000-0000-0000-000000000001",
			ProjectID:   "00000000-0000-0000-0000-000000000002",
		},
		SubgroupBy:    "state",
		LimitPerGroup: 25,
	})
	if err == nil {
		t.Fatal("buildBoardPlan() error = nil, want duplicate group/subgroup rejection")
	}
}

func TestBoardDimensionRejectsUnknownDimension(t *testing.T) {
	_, err := boardDimension("description_json")
	if err == nil {
		t.Fatal("boardDimension() error = nil, want unsupported dimension error")
	}
}
