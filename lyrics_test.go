package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestParseLRC(t *testing.T) {
	got := parseLRC("[ar:Daft Punk]\n[00:12.50] Around the world\r\n[00:20.0]\n[01:05.123][02:00.5] Chorus line\n[length: 5:21]\nnot a lyric line")
	want := []LyricLine{{12.5, "Around the world"}, {20, ""}, {65.123, "Chorus line"}, {120.5, "Chorus line"}}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i].Text != want[i].Text || got[i].T < want[i].T-0.001 || got[i].T > want[i].T+0.001 {
			t.Fatalf("line %d: got %+v want %+v", i, got[i], want[i])
		}
	}
}

func TestPickLyricsPrefersSyncedAndMatchingDuration(t *testing.T) {
	list := []lrclibTrack{
		{ArtistName: "Someone Else", Duration: 321, SyncedLyrics: "[00:01.00] x"},
		{ArtistName: "Daft Punk", Duration: 400, SyncedLyrics: "[00:01.00] live version"},   // far duration
		{ArtistName: "Daft Punk", Duration: 320, PlainLyrics: "plain only"},                 // plain
		{ArtistName: "Daft Punk", Duration: 322, SyncedLyrics: "[00:01.00] studio version"}, // best
	}
	if got := pickLyrics(list, "Daft Punk", 321); got == nil || got.SyncedLyrics != "[00:01.00] studio version" {
		t.Fatalf("picked %+v", got)
	}
	if pickLyrics(list, "Nobody", 321) != nil {
		t.Fatal("a different artist must never match")
	}
}

func TestLyricsServiceLookupAndCache(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch r.URL.Path {
		case "/api/get":
			http.NotFound(w, r) // exact lookup misses -> falls back to search
		case "/api/search":
			if r.URL.Query().Get("track_name") == "One More Time" {
				json.NewEncoder(w).Encode([]lrclibTrack{{TrackName: "One More Time", ArtistName: "Daft Punk", Duration: 321,
					SyncedLyrics: "[00:10.00] One more time\n[00:14.20] We're gonna celebrate"}})
				return
			}
			json.NewEncoder(w).Encode([]lrclibTrack{})
		}
	}))
	defer srv.Close()
	s := NewLyricsService(true)
	s.base = srv.URL
	res, err := s.Get(context.Background(), "", "One More Time (Radio Edit)", "Daft Punk, Romanthony", "Discovery", 321)
	if err != nil || !res.Found || len(res.Synced) != 2 || res.Synced[1].T != 14.2 {
		t.Fatalf("lookup: %+v %v", res, err)
	}
	before := calls
	if _, err := s.Get(context.Background(), "", "One More Time (Radio Edit)", "Daft Punk", "Discovery", 321); err != nil || calls != before {
		t.Fatalf("second lookup must come from the cache (calls %d -> %d)", before, calls)
	}
	if miss, _ := s.Get(context.Background(), "", "Unknown Song", "Daft Punk", "", 200); miss.Found {
		t.Fatal("nothing should be found for an unknown song")
	}
}

func TestLyricsDisabled(t *testing.T) {
	if NewLyricsService(false) != nil {
		t.Fatal("disabled service must be nil")
	}
	var s *LyricsService
	if r, err := s.Get(context.Background(), "", "a", "b", "", 1); err != nil || r.Found {
		t.Fatal("nil service must answer 'nothing found'")
	}
}

func TestClipAllowList(t *testing.T) {
	if clipAllowed("abcdefghijk") {
		t.Fatal("unknown clip must not be allowed")
	}
	allowClip("abcdefghijk")
	if !clipAllowed("abcdefghijk") {
		t.Fatal("vouched clip must be allowed")
	}
}

func TestParseTimedLyrics(t *testing.T) {
	var resp map[string]any
	json.Unmarshal([]byte(`{"a":{"timedLyricsData":[
		{"lyricLine":"Rules the nation","cueRange":{"startTimeMilliseconds":"4420"}},
		{"lyricLine":"Television","cueRange":{"startTimeMilliseconds":"840"}},
		{"lyricLine":"no time"}]}}`), &resp)
	got := parseTimedLyrics(resp)
	if len(got) != 2 || got[0] != (LyricLine{0.84, "Television"}) || got[1] != (LyricLine{4.42, "Rules the nation"}) {
		t.Fatalf("got %+v", got)
	}
}

func TestLyricsPreferTimingOfThePlayedAudio(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/search" {
			w.WriteHeader(404)
			return
		}
		w.Write([]byte(`[{"artistName":"A","duration":200,"syncedLyrics":"[00:09.00] from lrclib"}]`))
	}))
	defer srv.Close()
	s := NewLyricsService(true)
	s.base = srv.URL
	s.timed = func(_ context.Context, id string) ([]LyricLine, error) {
		if id == "aaaaaaaaaaa" {
			return []LyricLine{{1, "from youtube"}}, nil
		}
		return nil, nil
	}
	for id, want := range map[string]string{"aaaaaaaaaaa": "from youtube", "bbbbbbbbbbb": "from lrclib", "": "from lrclib"} {
		got, err := s.Get(context.Background(), id, "Song", "A", "", 200)
		if err != nil || len(got.Synced) != 1 || got.Synced[0].Text != want {
			t.Fatalf("id %q: got %+v err %v, want %q", id, got, err, want)
		}
	}
}

func TestLyricsKeepSearchingWhenTheExactMatchHasNoTiming(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("track_name") {
		case "Timed":
			if r.URL.Path == "/api/get" {
				w.Write([]byte(`{"artistName":"A","duration":223,"plainLyrics":"words"}`))
			} else {
				w.Write([]byte(`[{"artistName":"A","duration":223,"syncedLyrics":"[00:01.00] words"}]`))
			}
		default: // nobody has timing: the plain text is still better than nothing
			if r.URL.Path == "/api/get" {
				w.Write([]byte(`{"artistName":"A","duration":223,"plainLyrics":"words"}`))
			} else {
				w.Write([]byte(`[]`))
			}
		}
	}))
	defer srv.Close()
	s := NewLyricsService(true)
	s.base = srv.URL
	if got, err := s.Get(context.Background(), "", "Timed", "A", "Album", 223); err != nil || len(got.Synced) != 1 {
		t.Fatalf("want the timed version, got %+v %v", got, err)
	}
	if got, err := s.Get(context.Background(), "", "Plain", "A", "Album", 223); err != nil || got.Plain != "words" {
		t.Fatalf("want the plain text, got %+v %v", got, err)
	}
}
