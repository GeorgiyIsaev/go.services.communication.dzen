package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"go.services.communication.dzen/app/ClickCounter/internal/domain"
)

func senderTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type mockStorageClient struct {
	mu    sync.Mutex
	calls int
	dates []time.Time
	stats [][]domain.AuthorStat
	fn    func(ctx context.Context, date time.Time, stats []domain.AuthorStat) error
}

func (m *mockStorageClient) SendStats(ctx context.Context, date time.Time, stats []domain.AuthorStat) error {
	m.mu.Lock()
	m.calls++
	m.dates = append(m.dates, date)
	m.stats = append(m.stats, stats)
	fn := m.fn
	m.mu.Unlock()
	if fn != nil {
		return fn(ctx, date, stats)
	}
	return nil
}

func (m *mockStorageClient) Calls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func (m *mockStorageClient) Dates() []time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]time.Time(nil), m.dates...)
}

func (m *mockStorageClient) Stats() [][]domain.AuthorStat {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([][]domain.AuthorStat(nil), m.stats...)
}

func seedTrackerWithYesterday(t *testing.T) (*Tracker, time.Time) {
	t.Helper()
	yesterday := time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC)
	tomorrow := yesterday.AddDate(0, 0, 1)

	tr := NewTracker()
	tr.SetNowFunc(func() time.Time { return tomorrow })
	tr.AddClickAt(1, 100, yesterday)
	tr.AddClickAt(1, 101, yesterday)
	tr.AddClickAt(2, 200, yesterday)
	return tr, yesterday
}

func TestSendNow_SuccessOnFirstAttempt(t *testing.T) {
	t.Parallel()

	tr, yesterday := seedTrackerWithYesterday(t)
	client := &mockStorageClient{}
	s := NewSender(tr, client, senderTestLogger())

	if err := s.SendNow(context.Background(), yesterday); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if got := client.Calls(); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}
	dates := client.Dates()
	if !dates[0].Equal(yesterday) {
		t.Errorf("date passed to client = %v, want %v", dates[0], yesterday)
	}
	if got := len(client.Stats()[0]); got != 2 {
		t.Errorf("expected 2 authors in stats, got %d", got)
	}
}

func TestSendNow_NormalizesDateToMidnightUTC(t *testing.T) {
	t.Parallel()

	tr, yesterday := seedTrackerWithYesterday(t)
	client := &mockStorageClient{}
	s := NewSender(tr, client, senderTestLogger())

	withTime := yesterday.Add(15*time.Hour + 42*time.Minute)
	if err := s.SendNow(context.Background(), withTime); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC)
	if got := client.Dates()[0]; !got.Equal(want) {
		t.Errorf("client got date %v, want %v", got, want)
	}
}

func TestSendNow_SingleAttemptNoRetries(t *testing.T) {
	t.Parallel()

	tr, yesterday := seedTrackerWithYesterday(t)
	client := &mockStorageClient{
		fn: func(context.Context, time.Time, []domain.AuthorStat) error {
			return errors.New("gateway down")
		},
	}
	s := NewSender(tr, client, senderTestLogger())

	if err := s.SendNow(context.Background(), yesterday); err == nil {
		t.Fatal("expected error, got nil")
	}
	if got := client.Calls(); got != 1 {
		t.Fatalf("calls = %d, want 1 (SendNow делает одну попытку)", got)
	}

	time.Sleep(100 * time.Millisecond)
	if got := client.Calls(); got != 1 {
		t.Errorf("calls after return = %d, want 1 (не должно быть фоновых ретраев)", got)
	}
}

func TestSendWithRetry_SuccessOnThirdAttempt(t *testing.T) {
	t.Parallel()

	tr, yesterday := seedTrackerWithYesterday(t)
	var mu sync.Mutex
	attempts := 0
	client := &mockStorageClient{
		fn: func(context.Context, time.Time, []domain.AuthorStat) error {
			mu.Lock()
			defer mu.Unlock()
			attempts++
			if attempts < 3 {
				return errors.New("transient")
			}
			return nil
		},
	}
	s := NewSender(tr, client, senderTestLogger())

	delays := []time.Duration{time.Millisecond, time.Millisecond}
	if err := s.SendWithRetry(context.Background(), yesterday, delays); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := client.Calls(); got != 3 {
		t.Errorf("calls = %d, want 3", got)
	}
}

func TestSendWithRetry_ExhaustsAllAttempts(t *testing.T) {
	t.Parallel()

	tr, yesterday := seedTrackerWithYesterday(t)
	client := &mockStorageClient{
		fn: func(context.Context, time.Time, []domain.AuthorStat) error {
			return errors.New("gateway down")
		},
	}
	s := NewSender(tr, client, senderTestLogger())

	delays := []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond, time.Millisecond}
	err := s.SendWithRetry(context.Background(), yesterday, delays)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if got, want := client.Calls(), len(delays)+1; got != want {
		t.Errorf("calls = %d, want %d", got, want)
	}
}

func TestSendWithRetry_NoDelaysIsSingleAttempt(t *testing.T) {
	t.Parallel()

	tr, yesterday := seedTrackerWithYesterday(t)
	client := &mockStorageClient{
		fn: func(context.Context, time.Time, []domain.AuthorStat) error {
			return errors.New("gateway down")
		},
	}
	s := NewSender(tr, client, senderTestLogger())

	if err := s.SendWithRetry(context.Background(), yesterday, nil); err == nil {
		t.Fatal("expected error, got nil")
	}
	if got := client.Calls(); got != 1 {
		t.Errorf("calls = %d, want 1", got)
	}
}

func TestSendWithRetry_StopsOnContextCancelDuringDelay(t *testing.T) {
	t.Parallel()

	tr, yesterday := seedTrackerWithYesterday(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	client := &mockStorageClient{
		fn: func(context.Context, time.Time, []domain.AuthorStat) error {
			cancel()
			return errors.New("boom")
		},
	}
	s := NewSender(tr, client, senderTestLogger())

	start := time.Now()
	err := s.SendWithRetry(ctx, yesterday, []time.Duration{time.Hour})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("cancel took %v, want fast stop", elapsed)
	}
	if got := client.Calls(); got != 1 {
		t.Errorf("calls = %d, want 1", got)
	}
}

// В паузе между ретраями блокировка свободна: ручной flush проходит.
func TestSendWithRetry_GapAllowsManualFlush(t *testing.T) {
	tr, yesterday := seedTrackerWithYesterday(t)

	firstAttempt := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	client := &mockStorageClient{
		fn: func(context.Context, time.Time, []domain.AuthorStat) error {
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			if n == 1 {
				close(firstAttempt)
				return errors.New("gateway down")
			}
			return nil
		},
	}
	s := NewSender(tr, client, senderTestLogger())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.SendWithRetry(ctx, yesterday, []time.Duration{time.Hour}) }()

	<-firstAttempt

	if err := s.SendNow(context.Background(), yesterday); err != nil {
		t.Fatalf("manual flush during retry gap failed: %v", err)
	}

	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("SendWithRetry did not stop after cancel")
	}
}

func TestSendNow_NoDataDoesNotCallClient(t *testing.T) {
	t.Parallel()

	tr := NewTracker()
	client := &mockStorageClient{}
	s := NewSender(tr, client, senderTestLogger())

	err := s.SendNow(context.Background(), time.Now().UTC().AddDate(0, 0, -1))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := client.Calls(); got != 0 {
		t.Errorf("expected 0 calls for empty tracker, got %d", got)
	}
}

func TestSendNow_SecondConcurrentReturnsError(t *testing.T) {
	tr, yesterday := seedTrackerWithYesterday(t)

	release := make(chan struct{})
	client := &mockStorageClient{
		fn: func(context.Context, time.Time, []domain.AuthorStat) error {
			<-release
			return nil
		},
	}
	s := NewSender(tr, client, senderTestLogger())

	firstDone := make(chan error, 1)
	go func() {
		firstDone <- s.SendNow(context.Background(), yesterday)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for client.Calls() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if client.Calls() == 0 {
		t.Fatal("first SendNow never reached the client")
	}

	err := s.SendNow(context.Background(), yesterday)
	if !errors.Is(err, ErrFlushInProgress) {
		t.Fatalf("err = %v, want ErrFlushInProgress", err)
	}
	if got := client.Calls(); got != 1 {
		t.Errorf("second call should not reach client, calls=%d", got)
	}

	close(release)
	if err := <-firstDone; err != nil {
		t.Errorf("first SendNow failed: %v", err)
	}
}
