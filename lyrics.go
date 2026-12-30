package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LyricLine is one line of time-synced lyrics (t in seconds).
type LyricLine struct {
	T    float64 `json:"t"`
	Text string  `json:"text"`
}

type Lyrics struct {
	Enabled      bool        `json:"enabled"`
	Found        bool        `json:"found"`
	Synced       []LyricLine `json:"synced,omitempty"`
	Plain        string      `json:"plain,omitempty"`
	Instrumental bool        `json:"instrumental,omitempty"`
}

// LyricsService asks YouTube Music first, whose timing belongs to the very audio
// being played, and falls back to LRCLIB (https://lrclib.net), a free, open
// lyrics database that only gets the song title, artist, album and duration.
type LyricsService struct {
	base   string
	client *http.Client
	mu     sync.Mutex
	cache  map[string]lyricsEntry
	timed  func(ctx context.Context, videoID string) ([]LyricLine, error)
}

type lyricsEntry struct {
	v  Lyrics
	at time.Time
}

func NewLyricsService(enabled bool) *LyricsService {
	if !enabled {
		return nil
	}
	return &LyricsService{base: "https://lrclib.net", client: &http.Client{Timeout: 12 * time.Second}, cache: map[string]lyricsEntry{}, timed: youtubeTimedLyrics}
}

type lrclibTrack struct {
	TrackName    string  `json:"trackName"`
	ArtistName   string  `json:"artistName"`
	Duration     float64 `json:"duration"`
	Instrumental bool    `json:"instrumental"`
	PlainLyrics  string  `json:"plainLyrics"`
	SyncedLyrics string  `json:"syncedLyrics"`
}

func (s *LyricsService) fetch(ctx context.Context, path string, q url.Values, out any) (int, error) {
	req, _ := http.NewRequestWithContext(ctx, "GET", s.base+path+"?"+q.Encode(), nil)
	req.Header.Set("User-Agent", "metroweb/1.0 (https://github.com/julimonteiro/metroweb)")
	resp, err := s.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
		return resp.StatusCode, nil
	}
	return 200, json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

// Get returns lyrics for a song, preferring time-synced ones. Results (and
// misses) are cached in memory.
func (s *LyricsService) Get(ctx context.Context, id, title, artist, album string, durSec int) (Lyrics, error) {
	if s == nil {
		return Lyrics{}, nil
	}
	artist = strings.TrimSpace(strings.Split(artist, ",")[0])
	key := id + "|" + fold(title) + "|" + fold(artist) + "|" + strconv.Itoa(durSec/3)
	s.mu.Lock()
	if e, ok := s.cache[key]; ok && time.Since(e.at) < map[bool]time.Duration{true: 24 * time.Hour, false: time.Hour}[e.v.Found] {
		s.mu.Unlock()
		return e.v, nil
	}
	s.mu.Unlock()

	if id != "" && s.timed != nil {
		// any failure here just means using LRCLIB
		if lines, err := s.timed(ctx, id); err == nil && len(lines) > 0 {
			res := Lyrics{Enabled: true, Found: true, Synced: lines}
			s.store(key, res)
			return res, nil
		}
	}

	best, err := s.find(ctx, title, artist, album, durSec)
	if err != nil {
		return Lyrics{}, err
	}
	res := Lyrics{Enabled: true}
	if best != nil {
		res.Instrumental = best.Instrumental
		res.Synced = parseLRC(best.SyncedLyrics)
		res.Plain = strings.TrimSpace(best.PlainLyrics)
		res.Found = len(res.Synced) > 0 || res.Plain != "" || best.Instrumental
	}
	s.store(key, res)
	return res, nil
}

func (s *LyricsService) store(key string, res Lyrics) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.cache) > 500 {
		s.cache = map[string]lyricsEntry{}
	}
	s.cache[key] = lyricsEntry{res, time.Now()}
}

// youtubeTimedLyrics returns the line timing YouTube Music shows in its own
// app for this video, or nothing when it has none.
func youtubeTimedLyrics(ctx context.Context, videoID string) ([]LyricLine, error) {
	next, err := innertube(ctx, webRemix, "next", map[string]any{"videoId": videoID, "isAudioOnly": true})
	if err != nil {
		return nil, err
	}
	var endpoints []map[string]any
	findAll(next, "browseEndpoint", &endpoints)
	for _, e := range endpoints {
		if browseID := str(e, "browseId"); strings.HasPrefix(browseID, "MPLY") {
			resp, err := innertube(ctx, androidMusic, "browse", map[string]any{"browseId": browseID})
			if err != nil {
				return nil, err
			}
			return parseTimedLyrics(resp), nil
		}
	}
	return nil, nil
}

func parseTimedLyrics(v any) []LyricLine {
	var out []LyricLine
	var walk func(any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			if rows, ok := x["timedLyricsData"].([]any); ok {
				for _, r := range rows {
					ms, err := strconv.Atoi(str(r, "cueRange", "startTimeMilliseconds"))
					if err != nil {
						continue
					}
					text := strings.TrimSpace(str(r, "lyricLine"))
					if text == "♪" {
						text = ""
					}
					out = append(out, LyricLine{T: float64(ms) / 1000, Text: text})
				}
				return
			}
			for _, c := range x {
				walk(c)
			}
		case []any:
			for _, c := range x {
				walk(c)
			}
		}
	}
	walk(v)
	sort.SliceStable(out, func(i, j int) bool { return out[i].T < out[j].T })
	return out
}

func (s *LyricsService) find(ctx context.Context, title, artist, album string, durSec int) (*lrclibTrack, error) {
	// 1) exact lookup (best quality when title/album/duration match). Without
	// timing it is only kept in case the search has nothing better.
	var plain *lrclibTrack
	if durSec > 0 && album != "" {
		var t lrclibTrack
		code, err := s.fetch(ctx, "/api/get", url.Values{"artist_name": {artist}, "track_name": {title}, "album_name": {album}, "duration": {strconv.Itoa(durSec)}}, &t)
		if err != nil {
			return nil, err
		}
		if code == 200 && (t.SyncedLyrics != "" || t.PlainLyrics != "" || t.Instrumental) {
			if t.SyncedLyrics != "" || t.Instrumental {
				return &t, nil
			}
			plain = &t
		}
	}
	// 2) search by cleaned title ("One More Time (Radio Edit)" -> "One More Time")
	for _, name := range uniqueStrings(title, strings.TrimSpace(baseTitle(title))) {
		var list []lrclibTrack
		code, err := s.fetch(ctx, "/api/search", url.Values{"track_name": {name}, "artist_name": {artist}}, &list)
		if err != nil {
			return nil, err
		}
		if code != 200 {
			continue
		}
		if t := pickLyrics(list, artist, durSec); t != nil && (t.SyncedLyrics != "" || plain == nil) {
			return t, nil
		}
	}
	return plain, nil
}

func uniqueStrings(v ...string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range v {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// pickLyrics chooses the result by the same artist and the closest duration,
// preferring synced lyrics.
func pickLyrics(list []lrclibTrack, artist string, durSec int) *lrclibTrack {
	type scored struct {
		t     *lrclibTrack
		score float64
	}
	var cands []scored
	for i := range list {
		t := &list[i]
		if fold(t.ArtistName) != fold(artist) && !strings.Contains(fold(t.ArtistName), fold(artist)) {
			continue
		}
		if t.SyncedLyrics == "" && t.PlainLyrics == "" && !t.Instrumental {
			continue
		}
		diff := 0.0
		if durSec > 0 && t.Duration > 0 {
			diff = math.Abs(t.Duration - float64(durSec))
			if diff > 6 {
				continue // a different recording/version
			}
		}
		score := diff
		if t.SyncedLyrics == "" {
			score += 3
		}
		cands = append(cands, scored{t, score})
	}
	if len(cands) == 0 {
		return nil
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].score < cands[j].score })
	return cands[0].t
}

var lrcTime = regexp.MustCompile(`\[(\d{1,3}):(\d{2})(?:[.:](\d{1,3}))?\]`)

// parseLRC turns "[01:23.45] text" lines into sorted LyricLines. Blank lines
// are kept (instrumental breaks); metadata tags like [ar:..] are ignored.
func parseLRC(s string) []LyricLine {
	var out []LyricLine
	for _, raw := range strings.Split(strings.ReplaceAll(s, "\r", ""), "\n") {
		ms := lrcTime.FindAllStringSubmatchIndex(raw, -1)
		if len(ms) == 0 {
			continue
		}
		text := strings.TrimSpace(raw[ms[len(ms)-1][1]:])
		for _, m := range ms {
			min, _ := strconv.Atoi(raw[m[2]:m[3]])
			sec, _ := strconv.Atoi(raw[m[4]:m[5]])
			frac := 0.0
			if m[6] >= 0 {
				f := raw[m[6]:m[7]]
				v, _ := strconv.Atoi(f)
				frac = float64(v) / math.Pow(10, float64(len(f)))
			}
			out = append(out, LyricLine{T: float64(min*60+sec) + frac, Text: text})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].T < out[j].T })
	return out
}

func durationFromParam(s string) int {
	if strings.Contains(s, ":") {
		return durationSeconds(s)
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > 4*3600 {
		return 0
	}
	return n
}

func lyricsHandler(svc *LyricsService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeJSON(w, 200, Lyrics{})
			return
		}
		q := r.URL.Query()
		title, artist := strings.TrimSpace(q.Get("title")), strings.TrimSpace(q.Get("artist"))
		if title == "" || artist == "" || len(title) > 200 || len(artist) > 200 || len(q.Get("album")) > 200 {
			apiErr(w, 400, "title and artist are required")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		id := q.Get("id")
		if !videoIDRe.MatchString(id) {
			id = ""
		}
		res, err := svc.Get(ctx, id, title, artist, strings.TrimSpace(q.Get("album")), durationFromParam(q.Get("duration")))
		if err != nil {
			apiErr(w, 502, fmt.Sprintf("lyrics lookup failed: %v", err))
			return
		}
		res.Enabled = true
		writeJSON(w, 200, res)
	}
}
