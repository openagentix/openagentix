package replay

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/openagentix/openagentix/examples/use-cases/records/internal/bank"
	"github.com/openagentix/openagentix/examples/use-cases/records/internal/core"
	"github.com/openagentix/openagentix/examples/use-cases/records/internal/equipment"
	"github.com/openagentix/openagentix/examples/use-cases/records/internal/testseed"
)

func TestMain(m *testing.M) { os.Exit(testseed.Run(m)) }

// seededBankDB and seededEquipmentDB give a test an open store with the seed data, in a file of its own.
// The seed is run once per test binary, because it takes seconds under -race (see testseed).
func seededBankDB(t *testing.T) *sql.DB {
	t.Helper()
	return testseed.Open(t, "bank "+fixedNow.String(), func(db *sql.DB) error {
		d, err := bank.New(db, slog.New(slog.NewJSONHandler(io.Discard, nil)), func() time.Time { return fixedNow }, &core.Approvers{})
		if err != nil {
			return err
		}
		return d.Seed(context.Background())
	})
}

func seededEquipmentDB(t *testing.T) *sql.DB {
	t.Helper()
	return testseed.Open(t, "equipment "+fixedNow.String(), func(db *sql.DB) error {
		d, err := equipment.New(db, slog.New(slog.NewJSONHandler(io.Discard, nil)), func() time.Time { return fixedNow }, &core.Approvers{})
		if err != nil {
			return err
		}
		return d.Seed(context.Background())
	})
}
