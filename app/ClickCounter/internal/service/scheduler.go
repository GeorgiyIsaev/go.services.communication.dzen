package service

import (
	"context"
	"log/slog"
	"time"

	"go.services.communication.dzen/app/ClickCounter/pkg/config"
)

func RunScheduler(ctx context.Context, sender *Sender, logger *slog.Logger, cfg config.Scheduler) {
	logger.Info("scheduler started",
		"hours", cfg.Hours, "minute", cfg.Minute)

	for {
		wait := untilNext(cfg.Hours, cfg.Minute)
		nextAt := time.Now().UTC().Add(wait)

		logger.Info("scheduler: next run scheduled",
			"in", wait, "at", nextAt.Format(time.RFC3339))

		select {
		case <-ctx.Done():
			logger.Info("scheduler stopped")
			return
		case <-time.After(wait):
			date := time.Now().UTC().AddDate(0, 0, -1)
			logger.Info("scheduler: firing", "date", date.Format("2006-01-02"))

			sendCtx, cancel := context.WithTimeout(ctx, sendTimeout(cfg.RetryDelays))
			err := sender.SendWithRetry(sendCtx, date, cfg.RetryDelays)
			cancel()
			if err != nil {
				logger.Error("scheduler: flush failed",
					"date", date.Format("2006-01-02"), "err", err)
			}
		}
	}
}

// sendTimeout покрывает все паузы между попытками плюс минуту на каждую попытку.
func sendTimeout(delays []time.Duration) time.Duration {
	total := time.Duration(0)
	for _, d := range delays {
		total += d
	}
	return total + time.Duration(len(delays)+1)*time.Minute
}

// RunCleanup раз в сутки в 00:06 UTC чистит Tracker от устаревших дней.
func RunCleanup(ctx context.Context, tracker *Tracker, logger *slog.Logger) {
	logger.Info("cleanup started")

	for {
		now := time.Now().UTC()
		next := time.Date(now.Year(), now.Month(), now.Day(), 0, 6, 0, 0, time.UTC).AddDate(0, 0, 1)
		wait := next.Sub(now)

		logger.Info("cleanup: next run scheduled",
			"in", wait, "at", next.Format(time.RFC3339))

		select {
		case <-ctx.Done():
			logger.Info("cleanup stopped")
			return
		case <-time.After(wait):
			tracker.Cleanup(time.Now().UTC())
			logger.Info("cleanup: old days removed")
		}
	}
}

// untilNext возвращает минимальное время до одного из cfg.Hours:cfg.Minute UTC.
func untilNext(hours []int, minute int) time.Duration {
	return untilNextFrom(time.Now().UTC(), hours, minute)
}

// untilNextFrom — чистая функция, тестируемая.
func untilNextFrom(now time.Time, hours []int, minute int) time.Duration {
	var best time.Duration
	for _, h := range hours {
		candidate := time.Date(now.Year(), now.Month(), now.Day(), h, minute, 0, 0, time.UTC)
		if !candidate.After(now) {
			candidate = candidate.AddDate(0, 0, 1)
		}
		if d := candidate.Sub(now); best == 0 || d < best {
			best = d
		}
	}
	return best
}
