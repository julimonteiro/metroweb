package main

import (
	"net/http/httptest"
	"regexp"
	"testing"
	"testing/fstest"
)

func TestPageAsksForVersionedAssets(t *testing.T) {
	site := fstest.MapFS{
		"index.html": {Data: []byte(`<link rel="stylesheet" href="/app.css"><link rel="icon" href="/icon.svg"><script src="/app.js"></script>`)},
		"app.css":    {Data: []byte("a")}, "app.js": {Data: []byte("b")},
	}
	get := func(f fstest.MapFS, path string) string {
		w := httptest.NewRecorder()
		appFiles(f).ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w.Body.String()
	}
	page := get(site, "/")
	for _, re := range []string{`href="/app\.css\?v=[0-9a-f]{10}"`, `src="/app\.js\?v=[0-9a-f]{10}"`, `href="/icon\.svg"`} {
		if !regexp.MustCompile(re).MatchString(page) {
			t.Fatalf("missing %s in %s", re, page)
		}
	}
	if get(site, "/app.js") != "b" {
		t.Fatal("files are still served")
	}
	site["app.js"] = &fstest.MapFile{Data: []byte("changed")}
	if get(site, "/") == page {
		t.Fatal("a new build must ask for new URLs")
	}
}
