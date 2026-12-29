package main

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestResolveFastRetriesRejectedLinks(t *testing.T) {
	oldR, oldP := ytdlpResolve, probeStream
	defer func() { ytdlpResolve, probeStream = oldR, oldP }()
	calls := 0
	ytdlpResolve = func(ctx context.Context, id, pref string, extra ...string) (Stream, error) {
		calls++
		return Stream{URL: "u"}, nil
	}
	probeStream = func(ctx context.Context, s Stream) error {
		if calls < 3 {
			return errors.New("HTTP 403")
		}
		return nil
	}
	if _, err := resolveFast(context.Background(), "abcdefghijk", "opus"); err != nil || calls != 3 {
		t.Fatalf("want success on the third link: calls=%d err=%v", calls, err)
	}
	calls = 0
	probeStream = func(context.Context, Stream) error { return errors.New("HTTP 403") }
	if _, err := resolveFast(context.Background(), "abcdefghijk", "opus"); err == nil || calls != fastAttempts {
		t.Fatalf("must give up after %d links: calls=%d err=%v", fastAttempts, calls, err)
	}
	calls = 0
	ytdlpResolve = func(ctx context.Context, id, pref string, extra ...string) (Stream, error) {
		calls++
		return Stream{}, errors.New("unavailable")
	}
	if _, err := resolveFast(context.Background(), "abcdefghijk", "opus"); err == nil || calls != 1 {
		t.Fatalf("a resolver failure is not retried: calls=%d err=%v", calls, err)
	}
}

func TestPrefetchBudget(t *testing.T) {
	budget.recent, budget.paused = nil, time.Time{}
	defer func() { budget.recent, budget.paused = nil, time.Time{} }()
	now := time.Unix(1_800_000_000, 0)
	for i := 0; i < prefetchBudget; i++ {
		if !mayPrefetch(now) {
			t.Fatalf("lookup %d should be allowed", i)
		}
	}
	if mayPrefetch(now) {
		t.Fatal("over budget")
	}
	later := now.Add(prefetchWindow + time.Second)
	if !mayPrefetch(later) {
		t.Fatal("the budget comes back")
	}
	pausePrefetch(later)
	if mayPrefetch(later.Add(time.Minute)) {
		t.Fatal("paused after a failure")
	}
}
