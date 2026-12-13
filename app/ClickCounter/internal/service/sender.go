package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"go.services.communication.dzen/app/ClickCounter/internal/domain"
)

var ErrFlushInProgress = errors.New("flush already in progress")

type StorageGatewayClient interface {
	SendStats(ctx context.Context, date time.Time, stats []domain.AuthorStat) error
}

type Sender struct {
	tracker *Tracker
	client  StorageGatewayClient
	logger  *slog.Logger
	flushMu sync.Mutex
}

func NewSender(tracker *Tracker, client StorageGatewayClient, logger *slog.Logger) *Sender {
	return &Sender{
		tracker: tracker,
		client:  client,
		logger:  logger,
	}
}

// SendNow делает одну попытку отправки. Повторов нет: решение о ретраях
// принимает вызывающий код.
func (s *Sender) SendNow(ctx context.Context, date time.Time) error {
	if !s.flushMu.TryLock() {
		return ErrFlushInProgress
	}
	defer s.flushMu.Unlock()

	day := date.UTC().Truncate(24 * time.Hour)

	stats := s.tracker.GetByDate(day)
	if len(stats) == 0 {
		s.logger.Info("no data to send", "date", day.Format("2006-01-02"))
		return nil
	}

	if err := s.client.SendStats(ctx, day, stats); err != nil {
		return fmt.Errorf("send stats: %w", err)
	}

	s.logger.Info("stats sent",
		"date", day.Format("2006-01-02"),
		"authors", len(stats))
	return nil
}

// SendWithRetry повторяет SendNow с паузами delays между попытками.
// Блокировка берётся внутри SendNow только на время попытки, поэтому
// в паузах между ретраями ручной flush проходит без ожидания.
func (s *Sender) SendWithRetry(ctx context.Context, date time.Time, delays []time.Duration) error {
	day := date.UTC().Truncate(24 * time.Hour)
	attempts := len(delays) + 1

	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		if attempt > 1 {
			s.logger.Info("flush retry scheduled",
				"date", day.Format("2006-01-02"),
				"attempt", attempt,
				"in", delays[attempt-2])
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delays[attempt-2]):
			}
		}

		err := s.SendNow(ctx, date)
		if err == nil {
			return nil
		}
		if errors.Is(err, ErrFlushInProgress) {
			s.logger.Warn("flush attempt skipped: another flush is in progress",
				"date", day.Format("2006-01-02"),
				"attempt", attempt)
			lastErr = err
			continue
		}

		s.logger.Warn("flush attempt failed",
			"date", day.Format("2006-01-02"),
			"attempt", attempt,
			"err", err)
		lastErr = err

		if ctx.Err() != nil {
			return ctx.Err()
		}
	}

	return fmt.Errorf("send stats: %w", lastErr)
}
