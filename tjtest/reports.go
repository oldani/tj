package tjtest

import (
	"context"
	"errors"
	"log/slog"
	"sync"
)

type reports struct {
	mu   sync.Mutex
	errs []error
}

type recorder struct {
	next slog.Handler
	r    *reports
}

func (h recorder) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= slog.LevelError || h.next.Enabled(ctx, level)
}

func (h recorder) Handle(ctx context.Context, rec slog.Record) error {
	if rec.Level >= slog.LevelError {
		rec.Attrs(func(a slog.Attr) bool {
			if err, ok := a.Value.Any().(error); ok && a.Key == "err" {
				h.r.mu.Lock()
				h.r.errs = append(h.r.errs, err)
				h.r.mu.Unlock()
			}
			return true
		})
	}
	if !h.next.Enabled(ctx, rec.Level) {
		return nil
	}
	return h.next.Handle(ctx, rec)
}

func (h recorder) WithAttrs(attrs []slog.Attr) slog.Handler {
	return recorder{h.next.WithAttrs(attrs), h.r}
}

func (h recorder) WithGroup(name string) slog.Handler {
	return recorder{h.next.WithGroup(name), h.r}
}

func (t *T) Reported() []error {
	t.reports.mu.Lock()
	defer t.reports.mu.Unlock()
	return append([]error(nil), t.reports.errs...)
}

func (t *T) AssertReported(target error) *T {
	t.Helper()
	for _, err := range t.Reported() {
		if errors.Is(err, target) {
			return t
		}
	}
	t.Fatalf("no reported error is %v; reported: %v", target, t.Reported())
	return t
}

func (t *T) AssertNotReported(target error) *T {
	t.Helper()
	for _, err := range t.Reported() {
		if errors.Is(err, target) {
			t.Fatalf("reported %v, want it not reported", err)
		}
	}
	return t
}

func (t *T) AssertReportedWhere[E error](match func(E) bool) *T {
	t.Helper()
	for _, err := range t.Reported() {
		if e, ok := errors.AsType[E](err); ok && match(e) {
			return t
		}
	}
	var zero E
	t.Fatalf("no reported %T matches; reported: %v", zero, t.Reported())
	return t
}

func (t *T) AssertNothingReported() *T {
	t.Helper()
	if errs := t.Reported(); len(errs) > 0 {
		t.Fatalf("reported %d errors, want none: %v", len(errs), errs)
	}
	return t
}
