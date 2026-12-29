package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"regexp"
)

// A CDN or tunnel in front of the server (Cloudflare does this) may tell browsers
// to keep .js and .css files for hours, so a new version would not reach them.
// The page therefore asks for each file by the version of the whole build.

var assetRef = regexp.MustCompile(`(src|href)="(/[\w./-]+\.(?:js|css))"`)

func assetVersion(static fs.FS) string {
	h := sha256.New()
	fs.WalkDir(static, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(static, p)
		h.Write([]byte(p))
		h.Write(b)
		return err
	})
	return hex.EncodeToString(h.Sum(nil))[:10]
}

// appFiles serves the web app, with versioned asset links in the main page.
func appFiles(static fs.FS) http.Handler {
	files := http.FileServer(http.FS(static))
	page, err := fs.ReadFile(static, "index.html")
	if err != nil {
		return files
	}
	page = assetRef.ReplaceAll(page, []byte(`$1="$2?v=`+assetVersion(static)+`"`))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write(page)
			return
		}
		files.ServeHTTP(w, r)
	})
}
