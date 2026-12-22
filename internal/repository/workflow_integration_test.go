package repository

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"opsflow/internal/database"
	"opsflow/internal/model"
)

func TestWorkflowRepositoryCRUD(t *testing.T) {
	dsn := os.Getenv("OPSFLOW_TEST_DATABASE_DSN")
	if dsn == "" {
		t.Skip("set OPSFLOW_TEST_DATABASE_DSN to run repository integration test")
	}

	ctx := context.Background()
	db, err := database.Open(database.Config{
		DSN:             dsn,
		MaxOpenConns:    5,
		MaxIdleConns:    2,
		ConnMaxLifetime: 5 * time.Minute,
		PingTimeout:     5 * time.Second,
	})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer func() {
		if err := database.Close(db); err != nil {
			t.Errorf("close database: %v", err)
		}
	}()

	if err := database.ApplyMigrations(ctx, db, "../../migrations"); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}

	repo, err := NewWorkflowRepository(db)
	if err != nil {
		t.Fatalf("new repository: %v", err)
	}

	id := fmt.Sprintf("wf-test-%d", time.Now().UnixNano())
	created := time.Now().UTC().Truncate(time.Second)
	workflow := &model.Workflow{
		ID:          id,
		Name:        "integration-test",
		Description: "created by repository test",
		Version:     1,
		Enabled:     true,
		Steps: []model.Step{
			{
				ID:      "check",
				Name:    "Check",
				Type:    "mock.tool",
				Config:  model.JSONObject{"key": "value"},
				Retry:   1,
				Timeout: model.Duration(10 * time.Second),
			},
		},
		CreatedAt: created,
		UpdatedAt: created,
	}
	t.Cleanup(func() {
		if err := repo.Delete(context.Background(), id); err != nil && !errors.Is(err, ErrNotFound) {
			t.Errorf("cleanup workflow: %v", err)
		}
	})

	if err := repo.Create(ctx, workflow); err != nil {
		t.Fatalf("Create: %v", err)
	}

	got, err := repo.GetByID(ctx, id)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.Name != workflow.Name || got.Version != 1 || !got.Enabled {
		t.Fatalf("unexpected stored workflow: %#v", got)
	}
	if len(got.Steps) != 1 || got.Steps[0].ID != "check" {
		t.Fatalf("unexpected stored steps: %#v", got.Steps)
	}
	if time.Duration(got.Steps[0].Timeout) != 10*time.Second {
		t.Errorf("stored timeout = %v, want 10s", time.Duration(got.Steps[0].Timeout))
	}

	got.Name = "integration-test-updated"
	got.Description = "updated by repository test"
	got.Version = 2
	got.Enabled = false
	if err := repo.Update(ctx, got); err != nil {
		t.Fatalf("Update: %v", err)
	}

	updated, err := repo.GetByID(ctx, id)
	if err != nil {
		t.Fatalf("GetByID after update: %v", err)
	}
	if updated.Name != "integration-test-updated" || updated.Version != 2 || updated.Enabled {
		t.Fatalf("update did not persist: %#v", updated)
	}
	if updated.UpdatedAt.Equal(created) {
		t.Error("UpdatedAt was not changed")
	}

	workflows, err := repo.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	found := false
	for _, item := range workflows {
		if item.ID == id {
			found = true
			break
		}
	}
	if !found {
		t.Error("List did not return the created workflow")
	}

	if err := repo.Delete(ctx, id); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := repo.GetByID(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetByID after delete error = %v, want ErrNotFound", err)
	}
}
