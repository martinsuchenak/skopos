package cmd

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/paularlott/cli"
	logslog "github.com/paularlott/logger/slog"

	"github.com/martinsuchenak/skopos/internal/cleanup"
	"github.com/martinsuchenak/skopos/internal/datadir"
	"github.com/martinsuchenak/skopos/internal/db"
)

func init() {
	Register(cleanupCmd())
}

func cleanupCmd() *cli.Command {
	return &cli.Command{
		Name:  "cleanup",
		Usage: "Run a one-time cleanup of old data",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:       "database-path",
				Usage:      "SQLite database path (default: skopos.db in the current directory when there is one, else ~/.local/share/skopos/skopos.db)",
				ConfigPath: []string{"database.path"},
				EnvVars:    []string{"DATABASE_PATH"},
			},
			&cli.IntFlag{
				Name:         "retention-days",
				DefaultValue: 30,
				Usage:        "Delete data older than this many days",
				ConfigPath:   []string{"cleanup.retention_days"},
				EnvVars:      []string{"CLEANUP_RETENTION_DAYS"},
			},
			&cli.IntFlag{
				Name:         "items-days",
				DefaultValue: cleanup.DefaultItemsDays,
				Usage:        "Days a done or discarded item, with its plan, is kept after it closed (0 keeps them)",
				ConfigPath:   []string{"cleanup.items_days"},
				EnvVars:      []string{"CLEANUP_ITEMS_DAYS"},
			},
			&cli.IntFlag{
				Name:         "run-logs-days",
				DefaultValue: cleanup.DefaultRunLogsDays,
				Usage:        "Days the logs of an item's runs are kept after the item closed (0 keeps them)",
				ConfigPath:   []string{"cleanup.run_logs_days"},
				EnvVars:      []string{"CLEANUP_RUN_LOGS_DAYS"},
			},
		},
		Run: func(ctx context.Context, cmd *cli.Command) error {
			log := logslog.New(logslog.Config{
				Level:  cmd.GetString("log-level"),
				Format: cmd.GetString("log-format"),
				Writer: os.Stdout,
			})

			dbPath, _, err := datadir.Resolve(cmd.GetString("database-path"), "")
			if err != nil {
				return err
			}
			sqlDB, err := db.Connect(log, dbPath)
			if err != nil {
				return err
			}
			defer func() { _ = sqlDB.Close() }()
			if err := db.RunMigrations(sqlDB); err != nil {
				return err
			}

			retention := time.Duration(cmd.GetInt("retention-days")) * 24 * time.Hour
			// One-shot CLI run: no SSE clients to notify.
			cleaner := cleanup.NewCleaner(sqlDB, retention, log, nil).
				SetRecordAges(days(cmd.GetInt("items-days")), days(cmd.GetInt("run-logs-days")))
			fmt.Printf("Cleaning up data older than %d days (closed items after %d days, their run logs after %d)...\n",
				cmd.GetInt("retention-days"), cmd.GetInt("items-days"), cmd.GetInt("run-logs-days"))
			if err := cleaner.RunOnce(ctx); err != nil {
				return err
			}
			fmt.Println("Cleanup complete.")
			return nil
		},
	}
}

// days: a number of days from a flag as a duration (0 stays 0).
func days(n int) time.Duration {
	return time.Duration(n) * 24 * time.Hour
}
