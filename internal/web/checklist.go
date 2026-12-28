package web

import (
	"encoding/json"
	"net/http"

	"github.com/sourcequality/media-ripper/internal/store"
)

// checklist compares the person's Google Sheet with the library. ?fresh=1
// reads both again instead of using what was read a few minutes ago.
func (s *Server) checklist(w http.ResponseWriter, r *http.Request) {
	v, err := s.Manager.Checklist(r.Context(), r.URL.Query().Get("fresh") != "")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// testChecklist reads a sheet that is not saved yet: {"url": "...", "tab":
// "..."}. Without a link the saved one is used.
func (s *Server) testChecklist(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL string `json:"url"`
		Tab string `json:"tab"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	t, err := s.Manager.TestSheet(r.Context(), in.URL, in.Tab)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// checklistTitles searches the library: ?kind=movie|tv&q=words.
func (s *Server) checklistTitles(w http.ResponseWriter, r *http.Request) {
	list, err := s.Manager.LibraryTitles(r.Context(), r.URL.Query().Get("kind"), r.URL.Query().Get("q"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// pickChecklistTitle remembers which film or show a row is: {"key": "...",
// "pick": {"kind": "movie", "id": 603, "title": "...", "year": 1999}}. An id
// of 0 says the library does not have it; no pick forgets what was said.
func (s *Server) pickChecklistTitle(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Key  string           `json:"key"`
		Pick *store.SheetPick `json:"pick"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.Manager.PickTitle(in.Key, in.Pick); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
