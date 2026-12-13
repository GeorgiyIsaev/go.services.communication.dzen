//go:build integration

package integration

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"go.services.communication.dzen/app/StorageGateway/internal/domain"
	"go.services.communication.dzen/app/StorageGateway/internal/repository"
	"go.services.communication.dzen/app/StorageGateway/internal/service"
	"go.services.communication.dzen/app/StorageGateway/pkg/config"
	"go.services.communication.dzen/app/StorageGateway/pkg/db"
)

const (
	testDBUser = "test"
	testDBPass = "test"
	testDBName = "click_analytics"
)

// startPostgres поднимает контейнер с PostgreSQL, применяет миграции и возвращает пул соединений.
func startPostgres(t *testing.T) *sql.DB {
	t.Helper()
	testcontainers.SkipIfProviderIsNotHealthy(t)

	ctx := t.Context()

	ctr, err := tcpostgres.Run(ctx, "postgres:15-alpine",
		tcpostgres.WithDatabase(testDBName),
		tcpostgres.WithUsername(testDBUser),
		tcpostgres.WithPassword(testDBPass),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		t.Fatalf("start postgres container: %v", err)
	}
	testcontainers.CleanupContainer(t, ctr)

	host, err := ctr.Host(ctx)
	if err != nil {
		t.Fatalf("get container host: %v", err)
	}
	port, err := ctr.MappedPort(ctx, "5432/tcp")
	if err != nil {
		t.Fatalf("get container port: %v", err)
	}

	// Путь к миграциям относителен каталога пакета: app/StorageGateway/pkg/integration.
	database, err := db.Connect(ctx, config.DB{
		Host:            host,
		Port:            port.Port(),
		User:            testDBUser,
		Password:        testDBPass,
		Name:            testDBName,
		MaxOpenConns:    5,
		MaxIdleConns:    5,
		ConnMaxLifetime: time.Minute,
		ConnMaxIdleTime: time.Minute,
		MigrationsPath:  "file://../../migrations",
	})
	if err != nil {
		t.Fatalf("connect to postgres and apply migrations: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	return database
}

func TestStorageIntegration(t *testing.T) {
	database := startPostgres(t)
	repo := repository.NewPostgresRepository(database)
	svc := service.NewStorageService(repo)

	date1 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	t.Run("migrations seed authors", func(t *testing.T) {
		authors, err := repo.GetAuthors(t.Context())
		if err != nil {
			t.Fatalf("GetAuthors: %v", err)
		}
		if len(authors) != 100 {
			t.Fatalf("want 100 seeded authors, got %d", len(authors))
		}
		if authors[0].ID != 1 || authors[0].Email == "" || authors[0].FirstName == "" {
			t.Fatalf("unexpected first author: %+v", authors[0])
		}
	})

	t.Run("UpsertStats inserts rows and GetStatsByDate returns author_id order", func(t *testing.T) {
		ctx := t.Context()
		stats := []domain.AuthorStats{{AuthorID: 5, Count: 3}, {AuthorID: 2, Count: 7}}
		if err := repo.UpsertStats(ctx, date1, stats); err != nil {
			t.Fatalf("UpsertStats: %v", err)
		}

		got, err := repo.GetStatsByDate(ctx, date1)
		if err != nil {
			t.Fatalf("GetStatsByDate: %v", err)
		}
		want := []domain.AuthorStats{{AuthorID: 2, Count: 7}, {AuthorID: 5, Count: 3}}
		if len(got) != len(want) {
			t.Fatalf("want %d rows, got %d: %+v", len(want), len(got), got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("row %d: want %+v, got %+v", i, want[i], got[i])
			}
		}
	})

	t.Run("UpsertStats keeps a bigger count and ignores a smaller one", func(t *testing.T) {
		ctx := t.Context()

		// Меньшее и равное значения не должны затирать уже сохранённое.
		if err := repo.UpsertStats(ctx, date1, []domain.AuthorStats{{AuthorID: 5, Count: 1}, {AuthorID: 2, Count: 7}}); err != nil {
			t.Fatalf("UpsertStats (smaller): %v", err)
		}
		got, err := repo.GetStatsByDate(ctx, date1)
		if err != nil {
			t.Fatalf("GetStatsByDate after smaller upsert: %v", err)
		}
		if len(got) != 2 || got[0].Count != 7 || got[1].Count != 3 {
			t.Fatalf("smaller upsert changed data: %+v", got)
		}

		// Большее значение должно обновиться.
		if err := repo.UpsertStats(ctx, date1, []domain.AuthorStats{{AuthorID: 5, Count: 9}}); err != nil {
			t.Fatalf("UpsertStats (bigger): %v", err)
		}
		got, err = repo.GetStatsByDate(ctx, date1)
		if err != nil {
			t.Fatalf("GetStatsByDate after bigger upsert: %v", err)
		}
		if len(got) != 2 || got[1].AuthorID != 5 || got[1].Count != 9 {
			t.Fatalf("bigger upsert not applied: %+v", got)
		}
	})

	t.Run("GetStatsRange groups stats by date", func(t *testing.T) {
		ctx := t.Context()
		date2 := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
		if err := repo.UpsertStats(ctx, date2, []domain.AuthorStats{{AuthorID: 2, Count: 4}}); err != nil {
			t.Fatalf("UpsertStats (second day): %v", err)
		}

		got, err := repo.GetStatsRange(ctx, date1, date2)
		if err != nil {
			t.Fatalf("GetStatsRange: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("want 2 days, got %d: %+v", len(got), got)
		}
		day1 := got["2026-12-01"]
		day2 := got["2026-12-02"]
		if len(day1) != 2 || len(day2) != 1 {
			t.Fatalf("unexpected grouping: day1=%+v day2=%+v", day1, day2)
		}
		if day2[0].AuthorID != 2 || day2[0].Count != 4 {
			t.Fatalf("unexpected day2 stats: %+v", day2)
		}
	})

	t.Run("SaveStats truncates date to UTC day", func(t *testing.T) {
		ctx := t.Context()
		at := time.Date(2026, 12, 3, 15, 42, 13, 0, time.UTC)
		if err := svc.SaveStats(ctx, []domain.AuthorStats{{AuthorID: 3, Count: 5}}, at); err != nil {
			t.Fatalf("SaveStats: %v", err)
		}

		day := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
		got, err := repo.GetStatsByDate(ctx, day)
		if err != nil {
			t.Fatalf("GetStatsByDate: %v", err)
		}
		if len(got) != 1 || got[0].AuthorID != 3 || got[0].Count != 5 {
			t.Fatalf("unexpected stats for %s: %+v", day.Format("2006-01-02"), got)
		}
	})

	t.Run("SaveStats rejects empty stats", func(t *testing.T) {
		err := svc.SaveStats(t.Context(), nil, date1)
		if !errors.Is(err, service.ErrInvalidStats) {
			t.Fatalf("want ErrInvalidStats, got %v", err)
		}
	})

	t.Run("SaveStats rejects a future date", func(t *testing.T) {
		future := time.Now().UTC().AddDate(0, 0, 2)
		err := svc.SaveStats(t.Context(), []domain.AuthorStats{{AuthorID: 1, Count: 1}}, future)
		if !errors.Is(err, service.ErrDateInFuture) {
			t.Fatalf("want ErrDateInFuture, got %v", err)
		}
	})
}
