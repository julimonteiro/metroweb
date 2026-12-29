package main

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	prefetching   sync.Map                 // id|pref -> true while a prefetch runs
	prefetchSlots = make(chan struct{}, 3) // resolving in the background, at most three at once
	prefetchQueue atomic.Int32             // how many are waiting or running
)

// Looking songs up ahead of time must not look like a bot: YouTube blocks the
// whole IP (search included) when it does. So background lookups have a budget,
// and stop for a while after one fails.
const (
	prefetchBudget = 40 // lookups...
	prefetchWindow = 10 * time.Minute
)

var budget struct {
	sync.Mutex
	recent []time.Time
	paused time.Time // no background lookups before this
}

func mayPrefetch(now time.Time) bool {
	budget.Lock()
	defer budget.Unlock()
	if now.Before(budget.paused) {
		return false
	}
	for len(budget.recent) > 0 && now.Sub(budget.recent[0]) > prefetchWindow {
		budget.recent = budget.recent[1:]
	}
	if len(budget.recent) >= prefetchBudget {
		return false
	}
	budget.recent = append(budget.recent, now)
	return true
}

func pausePrefetch(now time.Time) {
	budget.Lock()
	defer budget.Unlock()
	budget.paused = now.Add(prefetchWindow)
}

// prefetch warms up the next song of the queue so it starts without a gap:
// nothing to do for songs served from Jellyfin; otherwise either resolve (and
// cache) the stream URL or, where direct streaming doesn't work, download the
// file into the cache.
func prefetch(id, pref, title, artist string) {
	if _, ok := streamJF.Find(title, artist); ok {
		return
	}
	key := id + "|" + pref
	if _, busy := prefetching.LoadOrStore(key, true); busy {
		return
	}
	defer prefetching.Delete(key)
	if prefetchQueue.Add(1) > 12 { // someone hovering over everything: skip the extras
		prefetchQueue.Add(-1)
		return
	}
	defer prefetchQueue.Add(-1)
	prefetchSlots <- struct{}{}
	defer func() { <-prefetchSlots }()
	if streamCacheDir != "" && cachedFile(id, pref) != "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if _, bad := directFails.Load(key); bad {
		ensureCached(ctx, id, pref)
		return
	}
	if cached(key) || !mayPrefetch(time.Now()) {
		return
	}
	if _, err := ResolveStream(ctx, id, pref); err != nil {
		pausePrefetch(time.Now())
	}
}

// cached reports whether a usable link for this song is already known.
func cached(key string) bool {
	cache.mu.Lock()
	defer cache.mu.Unlock()
	s, ok := cache.m[key]
	return ok && time.Until(s.Expires) > 10*time.Minute
}

func prefetchHandler(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/prefetch/")
	if !idRe.MatchString(id) {
		http.Error(w, "bad id", 400)
		return
	}
	pref := r.URL.Query().Get("fmt")
	if pref != "aac" {
		pref = "opus"
	}
	t, a := r.URL.Query().Get("t"), r.URL.Query().Get("a")
	if len(t) > 200 || len(a) > 200 {
		http.Error(w, "bad request", 400)
		return
	}
	go prefetch(id, pref, t, a)
	w.WriteHeader(http.StatusNoContent)
}
