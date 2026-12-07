package processedcommand

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Kirill0230/template-go-avito/internal/infra/postgres"
	"github.com/Kirill0230/template-go-avito/internal/infra/postgres/transaction"
)

type Repository struct {
	pool    *pgxpool.Pool
	timeout time.Duration
}

func New(pool *pgxpool.Pool, timeout time.Duration) *Repository {
	return &Repository{pool: pool, timeout: timeout}
}

// AlreadyProcessed locks the command ID until the surrounding transaction ends.
// The lookup must run in a separate statement so it sees a previous holder's commit.
func (r *Repository) AlreadyProcessed(ctx context.Context, commandID uuid.UUID) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	ctx = postgres.WithDBCollection(ctx, "processed_commands")
	db := transaction.Executor(ctx, r.pool)
	if _, err := db.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", commandID.String()); err != nil {
		return false, fmt.Errorf("lock command: %w", err)
	}

	var exists bool
	err := db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM processed_commands WHERE command_id = $1)", commandID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check processed command: %w", err)
	}
	return exists, nil
}

func (r *Repository) Save(ctx context.Context, commandID, tripID uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	ctx = postgres.WithDBCollection(ctx, "processed_commands")
	_, err := transaction.Executor(ctx, r.pool).Exec(ctx,
		"INSERT INTO processed_commands (command_id, trip_id) VALUES ($1, $2)", commandID, tripID)
	if err != nil {
		return fmt.Errorf("save processed command: %w", err)
	}
	return nil
}
