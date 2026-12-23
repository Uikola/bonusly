package server

import (
	"io"
	"net/http"
	"regexp"
	"time"

	"github.com/go-chi/chi/v5"
)

var pageRx = regexp.MustCompile(`^[a-z]+$`)

// mountWeb serves the embedded legal pages.
func mountWeb(r chi.Router, fsys http.FileSystem) {
	r.Get("/legal/{page}", func(w http.ResponseWriter, req *http.Request) {
		page := chi.URLParam(req, "page")
		if !pageRx.MatchString(page) {
			http.NotFound(w, req)
			return
		}
		serveFile(fsys, "legal/"+page+".html")(w, req)
	})
}

// serveFile responds with an embedded file, or 404 when it is absent.
func serveFile(fsys http.FileSystem, name string) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		f, err := fsys.Open("/" + name)
		if err != nil {
			http.NotFound(w, req)
			return
		}
		defer f.Close()
		seeker, ok := f.(io.ReadSeeker)
		if !ok {
			http.Error(w, "not a seekable file", http.StatusInternalServerError)
			return
		}
		http.ServeContent(w, req, name, time.Time{}, seeker)
	}
}
