package store

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"ops-platform/internal/task"
)

//go:embed schema.sql
var schemaSQL string

const taskColumns = "id, name, type, command, args, status, exit_code, log, error, created_at, started_at, finished_at"

// Postgres is a Store backed by PostgreSQL.
type Postgres struct {
	pool *pgxpool.Pool
}

// Open connects to PostgreSQL and ensures the tasks table exists.
func Open(ctx context.Context, dsn string) (*Postgres, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("database DSN is empty")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("create postgres pool: %w", err)
	}
	p := &Postgres{pool: pool}
	if err := p.ensureSchema(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return p, nil
}

// Close releases the connection pool.
func (p *Postgres) Close() {
	p.pool.Close()
}

// Ping verifies the database connection.
func (p *Postgres) Ping(ctx context.Context) error {
	return p.pool.Ping(ctx)
}

func (p *Postgres) ensureSchema(ctx context.Context) error {
	for _, stmt := range splitStatements(schemaSQL) {
		if _, err := p.pool.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("apply schema: %w", err)
		}
	}
	return nil
}

// Create inserts a new pending task.
func (p *Postgres) Create(ctx context.Context, t *task.Task) error {
	args, err := json.Marshal(t.Args)
	if err != nil {
		return fmt.Errorf("marshal args: %w", err)
	}
	const q = `INSERT INTO tasks (id, name, type, command, args, status, created_at)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6, $7)`
	if _, err := p.pool.Exec(ctx, q, t.ID, t.Name, t.Type, t.Command, string(args), string(t.Status), t.CreatedAt); err != nil {
		return fmt.Errorf("insert task: %w", err)
	}
	return nil
}

// Get returns one task or ErrNotFound.
func (p *Postgres) Get(ctx context.Context, id string) (*task.Task, error) {
	t, err := scanTask(p.pool.QueryRow(ctx, `SELECT `+taskColumns+` FROM tasks WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get task: %w", err)
	}
	return t, nil
}

// List returns tasks ordered by newest first.
func (p *Postgres) List(ctx context.Context, f Filter) ([]*task.Task, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}

	q := `SELECT ` + taskColumns + ` FROM tasks`
	args := make([]any, 0, 2)
	if f.Status != "" {
		args = append(args, string(f.Status))
		q += fmt.Sprintf(" WHERE status = $%d", len(args))
	}
	args = append(args, limit)
	q += fmt.Sprintf(" ORDER BY created_at DESC LIMIT $%d", len(args))

	rows, err := p.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	defer rows.Close()

	out := make([]*task.Task, 0, limit)
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, fmt.Errorf("scan task: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	return out, nil
}

// Claim moves a pending task to running. The conditional UPDATE makes the claim
// atomic, so a task can never be executed by two workers.
func (p *Postgres) Claim(ctx context.Context, id string, startedAt time.Time) (*task.Task, bool, error) {
	const q = `UPDATE tasks SET status = 'running', started_at = $2
		WHERE id = $1 AND status = 'pending'
		RETURNING ` + taskColumns
	t, err := scanTask(p.pool.QueryRow(ctx, q, id, startedAt))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("claim task: %w", err)
	}
	return t, true, nil
}

// Finish writes the terminal state of a running task.
func (p *Postgres) Finish(ctx context.Context, f Finish) error {
	const q = `UPDATE tasks SET status = $2, exit_code = $3, log = $4, error = $5, finished_at = $6
		WHERE id = $1 AND status = 'running'`
	tag, err := p.pool.Exec(ctx, q, f.ID, string(f.Status), f.ExitCode, f.Log, f.Error, f.FinishedAt)
	if err != nil {
		return fmt.Errorf("finish task: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotClaimed
	}
	return nil
}

// Fail marks a pending task as failed without executing it.
func (p *Postgres) Fail(ctx context.Context, id, msg string, at time.Time) error {
	const q = `UPDATE tasks SET status = 'failed', error = $2, finished_at = $3
		WHERE id = $1 AND status = 'pending'`
	tag, err := p.pool.Exec(ctx, q, id, msg, at)
	if err != nil {
		return fmt.Errorf("fail task: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotClaimed
	}
	return nil
}

// rowScanner is satisfied by both pgx.Row and pgx.Rows.
type rowScanner interface {
	Scan(dest ...any) error
}

func scanTask(row rowScanner) (*task.Task, error) {
	var (
		t      task.Task
		args   []byte
		status string
	)
	if err := row.Scan(&t.ID, &t.Name, &t.Type, &t.Command, &args, &status, &t.ExitCode,
		&t.Log, &t.Error, &t.CreatedAt, &t.StartedAt, &t.FinishedAt); err != nil {
		return nil, err
	}
	t.Status = task.Status(status)
	t.Args = []string{}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &t.Args); err != nil {
			return nil, fmt.Errorf("unmarshal args: %w", err)
		}
	}
	return &t, nil
}

// splitStatements splits a script into single statements, dropping comment lines.
// The schema file contains no functions or literals with semicolons.
func splitStatements(sql string) []string {
	var b strings.Builder
	for _, line := range strings.Split(sql, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "--") {
			continue
		}
		b.WriteString(line)
		b.WriteString("\n")
	}

	var out []string
	for _, part := range strings.Split(b.String(), ";") {
		if stmt := strings.TrimSpace(part); stmt != "" {
			out = append(out, stmt)
		}
	}
	return out
}
