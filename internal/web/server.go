// Package web serves the status UI and a small JSON API.
package web

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/pipeline"
	"github.com/sourcequality/media-ripper/internal/store"
	"github.com/sourcequality/media-ripper/internal/updates"
)

//go:embed ui/*
var uiFS embed.FS

// Server exposes the manager over HTTP.
type Server struct {
	Manager *pipeline.Manager
	Store   *store.Store
	Version string
	Logger  *slog.Logger
	Updates *updates.Watcher
	// TLS describes the HTTPS certificate in use (nil when off).
	TLS *TLSInfo
	// Restart starts the app again; now does not wait for what is going on.
	// Nil: that is not possible.
	Restart func(now bool)
	// CanStart says why the app would not start with the saved settings.
	CanStart func() error
	// Stopping reports that the app is about to stop or restart: the page is
	// still served, but nothing new is started.
	Stopping func() bool

	// What a person started and may ask for again.
	importCheck, stagedDelete, clearing task

	mu              sync.Mutex
	restartRequired []string
	restarting      restartState
	auth            authState
}

// Handler builds the mux.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	ui, _ := fs.Sub(uiFS, "ui")
	mux.Handle("GET /", http.FileServer(http.FS(ui)))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /api/status", s.status)
	mux.HandleFunc("GET /api/history", s.history)
	mux.HandleFunc("POST /api/history/clear", s.clearHistory)
	mux.HandleFunc("GET /api/history/clear", s.clearing.answer)
	mux.HandleFunc("POST /api/history/clear/files", s.clearFiles)
	mux.HandleFunc("GET /api/series", s.series)
	mux.HandleFunc("GET /api/config", s.getConfig)
	mux.HandleFunc("PUT /api/config", s.putConfig)
	mux.HandleFunc("GET /api/jobs/{id}", s.job)
	mux.HandleFunc("POST /api/jobs/{id}/cancel", s.cancel)
	mux.HandleFunc("POST /api/jobs/{id}/retry-import", s.retryImport)
	mux.HandleFunc("POST /api/jobs/{id}/replace-library", s.replaceLibrary)
	mux.HandleFunc("POST /api/jobs/{id}/keep-library", s.keepLibrary)
	mux.HandleFunc("POST /api/jobs/{id}/choose-files", s.chooseFiles)
	mux.HandleFunc("POST /api/imports/check", s.checkImports)
	mux.HandleFunc("GET /api/imports/check", s.importCheck.answer)
	mux.HandleFunc("DELETE /api/imports/staged", s.deleteStaged)
	mux.HandleFunc("GET /api/imports/staged", s.stagedDelete.answer)
	mux.HandleFunc("POST /api/jobs/{id}/retry-delivery", s.retryDelivery)
	mux.HandleFunc("POST /api/jobs/{id}/title", s.correctTitle)
	mux.HandleFunc("POST /api/drives/{drive}/eject", s.eject)
	mux.HandleFunc("POST /api/drives/{drive}/rescan", s.rescan)
	mux.HandleFunc("POST /api/drives/{drive}/next", s.nextDisc)
	mux.HandleFunc("POST /api/series/reset", s.resetSeries)
	mux.HandleFunc("POST /api/series/next", s.setNextEpisode)
	mux.HandleFunc("GET /api/film-sets", s.filmSets)
	mux.HandleFunc("POST /api/film-sets/{id}/finish", s.finishFilmSet)
	mux.HandleFunc("POST /api/film-sets/{id}/discs", s.filmSetDiscs)
	mux.HandleFunc("POST /api/film-sets/{id}/done", s.filmSetDone)
	mux.HandleFunc("DELETE /api/film-sets/{id}", s.forgetFilmSet)
	mux.HandleFunc("GET /api/setup-check", s.setupCheck)
	mux.HandleFunc("POST /api/update/check", s.checkUpdate)
	mux.HandleFunc("POST /api/update/install", s.installUpdate)
	mux.HandleFunc("POST /api/restart", s.restart)
	mux.HandleFunc("DELETE /api/restart", s.cancelRestart)
	mux.HandleFunc("POST /api/arr/{app}/test", s.testApp)
	mux.HandleFunc("GET /api/checklist", s.checklist)
	mux.HandleFunc("POST /api/checklist/test", s.testChecklist)
	mux.HandleFunc("GET /api/checklist/titles", s.checklistTitles)
	mux.HandleFunc("POST /api/checklist/pick", s.pickChecklistTitle)
	mux.HandleFunc("POST /api/discs/forget", s.forgetDisc)
	mux.HandleFunc("POST /api/notify/test", s.testNotify)
	mux.HandleFunc("GET /api/reviews", s.reviews)
	mux.HandleFunc("POST /api/reviews/{id}/approve", s.approveReview)
	mux.HandleFunc("POST /api/reviews/{id}/discard", s.discardReview)
	mux.HandleFunc("GET /api/lookup", s.lookup)
	mux.HandleFunc("GET /api/boxsets", s.boxSets)
	mux.HandleFunc("GET /api/stats", s.stats)
	mux.HandleFunc("GET /metrics", s.metrics)
	mux.HandleFunc("GET /api/jobs/{id}/manifest", s.discManifest)
	mux.HandleFunc("GET /api/jobs/{id}/files", s.discFiles)
	mux.HandleFunc("GET /api/jobs/{id}/missing", s.missingTitles)
	mux.HandleFunc("GET /api/jobs/{id}/disc-folder", s.discFolder)
	mux.HandleFunc("POST /api/jobs/{id}/disc-folder/read", s.discFolderRead)
	mux.HandleFunc("DELETE /api/jobs/{id}/disc-folder/read", s.discFolderRead)
	mux.HandleFunc("POST /api/jobs/{id}/disc-folder/nas", s.discFolderNAS)
	mux.HandleFunc("DELETE /api/jobs/{id}/disc-folder/nas", s.discFolderNAS)
	mux.HandleFunc("GET /api/jobs/{id}/disc-folder.zip", s.discFolderZip)
	mux.HandleFunc("GET /api/jobs/{id}/makemkv-log", s.makemkvLog)
	mux.HandleFunc("POST /api/jobs/{id}/labels", s.submitLabels)
	mux.HandleFunc("GET /api/jobs/{id}/titles/{title}/thumb", s.titleThumb)
	mux.HandleFunc("GET /api/jobs/{id}/titles/{title}/preview", s.titlePreview)
	mux.HandleFunc("GET /api/jobs/{id}/live", s.livePicture)
	mux.HandleFunc("GET /api/episodes", s.episodes)
	mux.HandleFunc("GET /api/episodes/picture", s.episodePicture)
	mux.HandleFunc("GET /api/art", s.art)
	mux.HandleFunc("POST /api/jobs/{id}/makemkv-log/send", s.makemkvLogSend)
	mux.HandleFunc("GET /api/jobs/{id}/contribution", s.contribution)
	mux.HandleFunc("GET /api/auth/status", s.authStatus)
	mux.HandleFunc("POST /api/auth/setup", s.authSetup)
	mux.HandleFunc("POST /api/auth/login", s.authLogin)
	mux.HandleFunc("POST /api/auth/logout", s.authLogout)
	mux.HandleFunc("POST /api/auth/password", s.authPassword)
	mux.HandleFunc("POST /api/auth/token", s.authToken)
	mux.HandleFunc("DELETE /api/auth/token", s.authToken)
	return logRequests(s.guard(s.count(mux)), s.Logger)
}

// count tells the manager about requests that a restart would cut short:
// everything that changes something, and downloads.
func (s *Server) count(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		restarts := r.URL.Path == "/api/restart" || strings.HasPrefix(r.URL.Path, "/api/update/")
		// Anyone can keep a request to a public path open.
		counts := !isPublic(r.URL.Path) && (r.Method != http.MethodGet || strings.HasSuffix(r.URL.Path, ".zip"))
		if counts && s.Stopping != nil && s.Stopping() {
			writeErr(w, http.StatusServiceUnavailable, errors.New("Media Ripper is restarting"))
			return
		}
		if counts && !restarts {
			defer s.Manager.Begin()()
		}
		h.ServeHTTP(w, r)
	})
}

func logRequests(h http.Handler, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if log != nil && r.Method != http.MethodGet {
			log.Info("http", "method", r.Method, "path", r.URL.Path)
		}
		h.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", " ")
	_ = enc.Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	snap := s.Manager.Snapshot()
	if r.URL.Query().Get("lean") != "" {
		// Asked for every two seconds by the web page, which reads a job's
		// log and the finished jobs elsewhere.
		snap.Recent = []pipeline.Job{}
		for i, d := range snap.Drives {
			if d.Job != nil {
				j := *d.Job
				j.Log, j.Titles = nil, nil
				snap.Drives[i].Job = &j
			}
		}
		for i := range snap.Finishing {
			snap.Finishing[i].Log, snap.Finishing[i].Titles = nil, nil
		}
	}
	reviews := []string{}
	for _, j := range s.Manager.Reviews() {
		reviews = append(reviews, j.ID)
	}
	cfg := s.Manager.Config()
	writeJSON(w, http.StatusOK, map[string]any{
		// Whether the tray opens as soon as the disc is read.
		"ejects_after_rip": cfg.Eject.AfterRip && cfg.Eject.OnSuccess,
		"version":          s.Version,
		"started":          snap.Started,
		"now":              time.Now(),
		"drives":           snap.Drives,
		"recent":           snap.Recent,
		"reviews":          reviews,
		"history":          s.Store.HistoryStamp(),
		"film_sets":        s.Manager.FilmSets(),
		"previews":         s.Manager.PreviewsAvailable() == nil,
		"pictures":         s.Manager.PicturesAvailable() == nil,
		"mode":             cfg.Mode,
		"finishing":        snap.Finishing,
		"storage":          snap.Storage,
		"staged":           snap.Staged,
		"makemkv_key":      s.Manager.BetaKey(),
		"update":           s.Updates.Status(),
		"restart":          s.restartView(),
		"next_url":         s.nextURL(r),
	})
}

// checkUpdate looks for a newer release now and returns it, null for none.
func (s *Server) checkUpdate(w http.ResponseWriter, r *http.Request) {
	if s.Updates == nil {
		writeErr(w, http.StatusNotFound, errors.New("updates are not available here"))
		return
	}
	if err := s.Updates.Check(r.Context()); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, s.Updates.Status())
}

// installUpdate installs the newer release once nothing is going on.
func (s *Server) installUpdate(w http.ResponseWriter, r *http.Request) {
	if err := s.Updates.Install(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusAccepted, s.Updates.Status())
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 1000 {
		limit = v
	}
	h, err := s.Store.History(limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if h == nil {
		h = []json.RawMessage{}
	}
	s.markRetryDelivery(h)
	writeJSON(w, http.StatusOK, h)
}

// clearBody is which records to clear, and the staged files that go with them
// as /api/history/clear/files gave them.
func clearBody(w http.ResponseWriter, r *http.Request) (ids []string, files []pipeline.StagedFile, ok bool) {
	var in struct {
		IDs   []string              `json:"ids"`
		Files []pipeline.StagedFile `json:"files"`
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&in)
	if err == nil && len(in.IDs) == 0 {
		err = errors.New("ids required")
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
	}
	return in.IDs, in.Files, err == nil
}

// clearFiles lists the staged files that clearing records would delete.
func (s *Server) clearFiles(w http.ResponseWriter, r *http.Request) {
	ids, _, ok := clearBody(w, r)
	if !ok {
		return
	}
	files, err := s.Manager.StagedFiles(ids)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": files})
}

// clearHistory removes the records of discs that came to nothing, with their
// files in the staging folder: {"ids": ["20261228-181401-123"], "files": [...]}.
func (s *Server) clearHistory(w http.ResponseWriter, r *http.Request) {
	ids, files, ok := clearBody(w, r)
	if !ok {
		return
	}
	if s.clearing.running() {
		writeErr(w, http.StatusConflict, errors.New("already clearing records"))
		return
	}
	s.runTask(w, r, &s.clearing, func(ctx context.Context) (any, error) { return s.Manager.ClearRecords(ctx, ids, files) })
}

func (s *Server) series(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Store.Series())
}

// configResponse is what the settings page works with. Secrets never leave
// the server; "secrets" says which are set so the form can show that.
type configResponse struct {
	Config          config.Config   `json:"config"`
	Secrets         map[string]bool `json:"secrets"`
	Env             []string        `json:"env"`
	Path            string          `json:"path"`
	RestartRequired []string        `json:"restart_required"`
	TLS             *TLSInfo        `json:"tls,omitempty"`
}

func (s *Server) configView() configResponse {
	cfg := s.Manager.Config()
	red, secrets := cfg.Redacted()
	s.mu.Lock()
	restart := append([]string(nil), s.restartRequired...)
	s.mu.Unlock()
	env := cfg.EnvOverrides
	if env == nil {
		env = []string{}
	}
	if restart == nil {
		restart = []string{}
	}
	return configResponse{Config: red, Secrets: secrets, Env: env, Path: cfg.Path, RestartRequired: restart, TLS: s.TLS}
}

func (s *Server) getConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.configView())
}

// putConfig validates, saves and applies a full configuration. Keys set by
// the environment keep their current values because the environment would
// win again on the next start.
func (s *Server) putConfig(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Config       json.RawMessage `json:"config"`
		ClearSecrets []string        `json:"clear_secrets"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	prev := s.Manager.Config()
	next := config.Default()
	dec := json.NewDecoder(bytes.NewReader(body.Config))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&next); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	next.MergeSecrets(prev, body.ClearSecrets)
	next.KeepEnvOverrides(prev)
	if err := next.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	path := prev.Path
	if path == "" {
		path = config.DefaultPath()
	}
	if err := next.Save(path); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	restart := s.Manager.SetConfig(&next)
	s.mu.Lock()
	s.restartRequired = mergeKeys(s.restartRequired, restart)
	if s.restarting.State == "failed" {
		s.restarting = restartState{} // it may work now
	}
	s.mu.Unlock()
	if s.Logger != nil {
		s.Logger.Info("config saved", "file", path, "restart_required", restart)
	}
	writeJSON(w, http.StatusOK, s.configView())
}

func mergeKeys(a, b []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, k := range append(a, b...) {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	return out
}

func (s *Server) job(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if j, ok := s.Manager.Job(id); ok {
		writeJSON(w, http.StatusOK, j)
		return
	}
	// Jobs from before a restart are only in the saved history, which
	// keeps the outcome but not the step-by-step log.
	h, err := s.Store.History(0)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	for _, raw := range h {
		var rec struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &rec) == nil && rec.ID == id {
			writeJSON(w, http.StatusOK, raw)
			return
		}
	}
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
}

func (s *Server) cancel(w http.ResponseWriter, r *http.Request) {
	if err := s.Manager.Cancel(r.PathValue("id")); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func drivePath(r *http.Request) string {
	d := r.PathValue("drive")
	if !strings.HasPrefix(d, "/dev/") {
		d = "/dev/" + d
	}
	return d
}

func (s *Server) eject(w http.ResponseWriter, r *http.Request) {
	if err := s.Manager.Eject(drivePath(r)); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) rescan(w http.ResponseWriter, r *http.Request) {
	if err := s.Manager.Rescan(drivePath(r)); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// nextDisc sets how the drive's next disc (or the one in it) is handled:
// {"mode": "contribute" | "label" | ""}.
func (s *Server) nextDisc(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.Manager.NextDisc(drivePath(r), in.Mode); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) resetSeries(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Series string `json:"series"`
		Season int    `json:"season"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Series == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "series required"})
		return
	}
	if err := s.Store.ResetSeries(body.Series, body.Season); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// setNextEpisode says which episode the next disc of a season starts with:
// {"series": "tmdb:1668", "season": 1, "next": 5}.
func (s *Server) setNextEpisode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Series string `json:"series"`
		Season int    `json:"season"`
		Next   int    `json:"next"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if in.Series == "" || in.Season < 0 || in.Next < 1 {
		writeErr(w, http.StatusBadRequest, errors.New("series, season and episode are required"))
		return
	}
	disc := 0
	for _, p := range s.Store.Series() {
		if strings.EqualFold(p.Series, in.Series) && p.Season == in.Season {
			disc = p.LastDisc
		}
	}
	if err := s.Store.SetNextEpisode(in.Series, in.Season, in.Next, disc); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// filmSets lists the films waiting for more of their discs.
func (s *Server) filmSets(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Manager.FilmSets())
}

// finishFilmSet makes a film of the discs that are there, in the background.
func (s *Server) finishFilmSet(w http.ResponseWriter, r *http.Request) {
	if err := s.Manager.FinishFilmSet(r.PathValue("id")); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
}

// filmSetDiscs says how many discs a film has: {"total": 3}.
func (s *Server) filmSetDiscs(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Total int `json:"total"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.Manager.SetFilmDiscs(r.PathValue("id"), in.Total); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// filmSetDone closes a film that was finished outside Media Ripper; its files
// stay.
func (s *Server) filmSetDone(w http.ResponseWriter, r *http.Request) {
	done, err := s.Manager.MarkFilmDone(r.Context(), r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, done)
}

// forgetFilmSet stops waiting for a film's discs; its files stay.
func (s *Server) forgetFilmSet(w http.ResponseWriter, r *http.Request) {
	folder, err := s.Manager.ForgetFilmSet(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"folder": folder})
}

func (s *Server) setupCheck(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Manager.SetupCheck(r.Context()))
}

// testApp tries a Radarr or Sonarr address: {"url": "...", "api_key": "..."}.
// Without a key the saved one is used, for the saved address only.
func (s *Server) testApp(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL    string `json:"url"`
		APIKey string `json:"api_key"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	about, err := s.Manager.TestApp(r.Context(), arr.Kind(r.PathValue("app")), in.URL, in.APIKey)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, about)
}

func (s *Server) forgetDisc(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Fingerprint string `json:"fingerprint"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Fingerprint == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "fingerprint required"})
		return
	}
	if err := s.Store.ForgetDisc(body.Fingerprint); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// testNotify sends a test message with the saved notification settings.
func (s *Server) testNotify(w http.ResponseWriter, r *http.Request) {
	if err := s.Manager.TestNotify(r.Context()); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) reviews(w http.ResponseWriter, r *http.Request) {
	list := s.Manager.Reviews()
	if list == nil {
		list = []pipeline.Job{}
	}
	writeJSON(w, http.StatusOK, list)
}

// answerWait is how long a request waits for an import. A large one takes
// longer, even hours: it goes on, and the page follows it like any disc.
var answerWait = 10 * time.Second

// importing answers with what fn, an import, returns; or, when that takes too
// long, with 202 and later's answer.
func (s *Server) importing(w http.ResponseWriter, fn func(ctx context.Context) (any, error), later func() any) {
	type result struct {
		v   any
		err error
	}
	answer := make(chan result, 1)
	done, err := s.Manager.Background(answerWait, func(ctx context.Context) {
		v, err := fn(ctx)
		answer <- result{v, err}
		if err != nil && s.Logger != nil {
			s.Logger.Warn("import", "err", err) // nobody may be waiting for it
		}
	})
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	if !done {
		writeJSON(w, http.StatusAccepted, later())
		return
	}
	r := <-answer
	if r.err != nil {
		writeErr(w, http.StatusBadRequest, r.err)
		return
	}
	writeJSON(w, http.StatusOK, r.v)
}

// runningJob is a disc as it is while its import goes on.
type runningJob struct {
	pipeline.Job
	Running bool `json:"running"`
}

func (s *Server) running(id string) runningJob {
	j, _ := s.Manager.Record(id)
	return runningJob{j, true}
}

// task is something that can take longer than a request may. One runs at a
// time, and its outcome is kept for whoever asks.
type task struct {
	mu   sync.Mutex
	done chan struct{} // closed when it is over; nil before the first
	v    any
	err  error
}

// start runs fn, unless it is still running.
func (t *task) start(m *pipeline.Manager, fn func(ctx context.Context) (any, error)) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done != nil {
		select {
		case <-t.done:
		default:
			return nil
		}
	}
	done := make(chan struct{})
	if _, err := m.Background(0, func(ctx context.Context) {
		v, err := fn(ctx)
		t.mu.Lock()
		defer t.mu.Unlock()
		t.v, t.err = v, err
		close(done)
	}); err != nil {
		return err
	}
	t.done = done
	return nil
}

func (t *task) running() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.done == nil {
		return false
	}
	select {
	case <-t.done:
		return false
	default:
		return true
	}
}

// answer gives the outcome, or 202 while it is still running.
func (t *task) answer(w http.ResponseWriter, r *http.Request) {
	t.mu.Lock()
	done := t.done
	t.mu.Unlock()
	if done == nil {
		writeErr(w, http.StatusNotFound, errors.New("not started"))
		return
	}
	select {
	case <-done:
	case <-r.Context().Done():
		return
	case <-time.After(answerWait):
		writeJSON(w, http.StatusAccepted, map[string]bool{"running": true})
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.err != nil {
		writeErr(w, http.StatusBadRequest, t.err)
		return
	}
	writeJSON(w, http.StatusOK, t.v)
}

// approveReview imports a held disc, with the person's correction when the
// body carries one.
func (s *Server) approveReview(w http.ResponseWriter, r *http.Request) {
	var edit *pipeline.ReviewEdit
	if r.ContentLength != 0 {
		var e pipeline.ReviewEdit
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&e); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, err)
			return
		} else if err == nil {
			edit = &e
		}
	}
	id := r.PathValue("id")
	s.importing(w, func(ctx context.Context) (any, error) { return s.Manager.ApproveReview(ctx, id, edit) },
		func() any { return s.running(id) })
}

// correctTitle corrects a disc's title (and kind) in whatever state it is:
// running, held for review or done.
func (s *Server) correctTitle(w http.ResponseWriter, r *http.Request) {
	var e pipeline.ReviewEdit
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&e); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	id := r.PathValue("id")
	s.importing(w, func(ctx context.Context) (any, error) {
		j, msg, err := s.Manager.CorrectTitle(ctx, id, e)
		return map[string]any{"job": j, "message": msg}, err
	}, func() any { return map[string]any{"job": s.running(id), "message": "Import in progress"} })
}

// retryImport runs a finished disc's Radarr/Sonarr import again. It keeps
// going if the browser leaves; a restart picks it up again.
func (s *Server) retryImport(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.importing(w, func(ctx context.Context) (any, error) { return s.Manager.RetryImport(ctx, id) },
		func() any { return s.running(id) })
}

// replaceLibrary imports a finished disc's files in the place of the ones
// Radarr/Sonarr has.
func (s *Server) replaceLibrary(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	shown, _, ok := shownFiles(w, r)
	if !ok {
		return
	}
	s.importing(w, func(ctx context.Context) (any, error) { return s.Manager.ReplaceLibrary(ctx, id, shown) },
		func() any { return s.running(id) })
}

// keepLibrary deletes a finished disc's files from staging in favour of the
// ones Radarr/Sonarr has.
func (s *Server) keepLibrary(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	shown, _, ok := shownFiles(w, r)
	if !ok {
		return
	}
	s.importing(w, func(ctx context.Context) (any, error) { return s.Manager.KeepLibrary(ctx, id, shown) },
		func() any { return s.running(id) })
}

// chooseFiles does either for each file of a disc that has several versions of
// an episode: the rips of the titles go in, the others are deleted.
func (s *Server) chooseFiles(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	shown, titles, ok := shownFiles(w, r)
	if !ok {
		return
	}
	s.importing(w, func(ctx context.Context) (any, error) { return s.Manager.ChooseFiles(ctx, id, shown, titles) },
		func() any { return s.running(id) })
}

// shownFiles reads the library files that a person chose about, and the titles
// to import where the choice is made for each.
func shownFiles(w http.ResponseWriter, r *http.Request) ([]pipeline.AppFile, []int, bool) {
	var in struct {
		Library []pipeline.AppFile `json:"library"`
		Titles  []int              `json:"titles"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("invalid library files"))
		return nil, nil, false
	}
	return in.Library, in.Titles, true
}

// checkImports compares the failed imports with Radarr and Sonarr and marks
// the ones that made it.
func (s *Server) checkImports(w http.ResponseWriter, r *http.Request) {
	s.runTask(w, r, &s.importCheck, func(ctx context.Context) (any, error) { return s.Manager.CheckImports(ctx) })
}

// deleteStaged deletes the staged copies of files Radarr and Sonarr have.
func (s *Server) deleteStaged(w http.ResponseWriter, r *http.Request) {
	s.runTask(w, r, &s.stagedDelete, func(ctx context.Context) (any, error) { return s.Manager.DeleteStaged(ctx) })
}

func (s *Server) runTask(w http.ResponseWriter, r *http.Request, t *task, fn func(ctx context.Context) (any, error)) {
	if err := t.start(s.Manager, fn); err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	t.answer(w, r)
}

// markRetryDelivery flags the failed jobs that can be delivered without their
// disc, which depends on what is in the workspace now, not when they failed.
func (s *Server) markRetryDelivery(history []json.RawMessage) {
	failed, at := []pipeline.Job{}, []int{}
	for i, raw := range history {
		var j pipeline.Job
		if json.Unmarshal(raw, &j) == nil && j.Stage == pipeline.StageFailed {
			failed, at = append(failed, j), append(at, i)
		}
	}
	can := s.Manager.RetryDeliveries(failed)
	for n, i := range at {
		var fields map[string]json.RawMessage
		if !can[failed[n].ID] || json.Unmarshal(history[i], &fields) != nil {
			continue
		}
		fields["retry_delivery"] = json.RawMessage("true")
		if out, err := json.Marshal(fields); err == nil {
			history[i] = out
		}
	}
}

// retryDelivery finishes a failed job from its kept rip, in the background.
func (s *Server) retryDelivery(w http.ResponseWriter, r *http.Request) {
	j, err := s.Manager.RetryDelivery(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusAccepted, j)
}

func (s *Server) discardReview(w http.ResponseWriter, r *http.Request) {
	if err := s.Manager.DiscardReview(r.PathValue("id")); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) lookup(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "q required"})
		return
	}
	if r.URL.Query().Get("kind") == "all" {
		res, why, err := s.Manager.LookupAll(r.Context(), q)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err)
			return
		}
		_, edition := metadata.SplitEdition(pipeline.SearchText(q))
		if res == nil {
			res = []pipeline.LookupResult{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"results": res, "missing": why, "edition": edition})
		return
	}
	res, err := s.Manager.Lookup(r.Context(), metadata.Kind(r.URL.Query().Get("kind")), q)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) boxSets(w http.ResponseWriter, r *http.Request) {
	sets := s.Manager.BoxSets(r.Context())
	if sets == nil {
		sets = []pipeline.BoxSetView{}
	}
	writeJSON(w, http.StatusOK, sets)
}

// discManifest downloads a finished disc's Optical Disc Manifest, to upload
// on thediscdb.com/contribute.
// discFolder says whether a disc's folder for TheDiscDB can be offered.
func (s *Server) discFolder(w http.ResponseWriter, r *http.Request) {
	st, err := s.Manager.DiscFolderStatus(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// discFolderRead reads the folder when the disc is next put in.
func (s *Server) discFolderRead(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		s.Manager.CancelDiscFolder(r.PathValue("id"))
		writeJSON(w, http.StatusOK, map[string]bool{"waiting": false})
		return
	}
	if err := s.Manager.RequestDiscFolder(r.PathValue("id")); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"waiting": true})
}

// discFolderNAS puts the folder on the library share (POST) or removes it.
func (s *Server) discFolderNAS(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if r.Method == http.MethodDelete {
		if err := s.Manager.RemoveDiscFolderNAS(id); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	p, err := s.Manager.WriteDiscFolderNAS(id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"path": p})
}

// makemkvLog is the disc's MakeMKV scan log, for TheDiscDB.
func (s *Server) makemkvLog(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	b, err := s.Manager.ScanLog(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	if r.URL.Query().Get("download") != "" {
		name := "makemkv-log"
		if st, err := s.Manager.DiscFolderStatus(id); err == nil && st.Name != "" {
			name = st.Name + " makemkv-log"
		}
		w.Header().Set("Content-Disposition", `attachment; filename="`+strings.ReplaceAll(name, `"`, "_")+`.txt"`)
	}
	_, _ = w.Write(b)
}

// submitLabels takes a person's labels and decision for a disc waiting
// in the drive: {"action": "rip"|"contribute"|"eject", "labels": [...],
// "identity": {...}}.
func (s *Server) submitLabels(w http.ResponseWriter, r *http.Request) {
	var dec pipeline.LabelDecision
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&dec); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.Manager.SubmitLabels(r.PathValue("id"), dec); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func titleID(r *http.Request) (int, bool) {
	n, err := strconv.Atoi(r.PathValue("title"))
	return n, err == nil
}

// titleThumb is a still from a title: of the disc while it is being
// labelled, of the ripped file afterwards. ?place= picks one of several.
func (s *Server) titleThumb(w http.ResponseWriter, r *http.Request) {
	t, ok := titleID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, errors.New("invalid title"))
		return
	}
	place, _ := strconv.Atoi(r.URL.Query().Get("place"))
	b, err := s.Manager.Thumbnail(r.Context(), r.PathValue("id"), t, place)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(b)
}

// livePicture is a recent frame of the title a job is ripping. X-Next says
// in how many seconds there can be a new one. There is none (204) before
// MakeMKV starts writing.
func (s *Server) livePicture(w http.ResponseWriter, r *http.Request) {
	p, ok, err := s.Manager.LivePicture(r.Context(), r.PathValue("id"))
	w.Header().Set("Cache-Control", "no-store")
	if !p.Next.IsZero() {
		w.Header().Set("X-Next", strconv.Itoa(1+int(max(time.Until(p.Next), 0).Seconds())))
	}
	switch {
	case err != nil:
		writeErr(w, http.StatusNotFound, err)
	case !ok:
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("X-Title", strconv.Itoa(p.Title))
		w.Header().Set("X-Position", strconv.Itoa(int(p.At.Seconds())))
		_, _ = w.Write(p.JPEG)
	}
}

func seasonRef(r *http.Request) pipeline.SeasonRef {
	n := func(name string) int {
		v, _ := strconv.Atoi(r.URL.Query().Get(name))
		return max(v, 0)
	}
	return pipeline.SeasonRef{TMDBID: n("tmdb_id"), TVDBID: n("tvdb_id"), Season: n("season")}
}

// episodes lists the episodes of a season (?tvdb_id= or ?tmdb_id=, and
// ?season=) and which have an official picture.
func (s *Server) episodes(w http.ResponseWriter, r *http.Request) {
	g, err := s.Manager.Guide(r.Context(), seasonRef(r))
	switch no := pipeline.NoGuide(""); {
	case errors.As(err, &no):
		writeErr(w, http.StatusNotFound, err)
	case err != nil:
		writeErr(w, http.StatusBadGateway, err)
	default:
		writeJSON(w, http.StatusOK, g)
	}
}

// episodePicture passes on the official picture of an episode.
func (s *Server) episodePicture(w http.ResponseWriter, r *http.Request) {
	ep, _ := strconv.Atoi(r.URL.Query().Get("episode"))
	img, kind, err := s.Manager.EpisodePicture(r.Context(), seasonRef(r), ep)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	_, _ = w.Write(img)
}

// art passes on the poster (or, with picture=backdrop, the wide picture) of a
// movie or a show.
func (s *Server) art(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ref := pipeline.ArtRef{Kind: metadata.Kind(q.Get("kind"))}
	ref.TMDBID, _ = strconv.Atoi(q.Get("tmdb_id"))
	ref.TVDBID, _ = strconv.Atoi(q.Get("tvdb_id"))
	img, kind, err := s.Manager.Art(r.Context(), ref, q.Get("picture") == "backdrop")
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=604800")
	_, _ = w.Write(img)
}

// titlePreview streams a title from ?start= seconds, converted live for the
// browser: from the disc while it is being labelled, from the ripped file
// afterwards.
func (s *Server) titlePreview(w http.ResponseWriter, r *http.Request) {
	t, ok := titleID(r)
	if !ok {
		writeErr(w, http.StatusBadRequest, errors.New("invalid title"))
		return
	}
	start, _ := strconv.Atoi(r.URL.Query().Get("start"))
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "no-store")
	// The first bytes come once ffmpeg has opened the title; errors before
	// that are reported as JSON.
	pw := &previewWriter{w: w}
	if err := s.Manager.Preview(r.Context(), r.PathValue("id"), t, time.Duration(max(start, 0))*time.Second, pw); err != nil && !pw.started {
		w.Header().Set("Content-Type", "application/json")
		writeErr(w, http.StatusBadRequest, err)
	}
}

// previewWriter flushes each chunk so the video starts playing at once.
type previewWriter struct {
	w       http.ResponseWriter
	started bool
}

// SetWriteDeadline frees a write that waits for a browser that is paused.
func (p *previewWriter) SetWriteDeadline(t time.Time) error {
	return http.NewResponseController(p.w).SetWriteDeadline(t)
}

func (p *previewWriter) Write(b []byte) (int, error) {
	p.started = true
	n, err := p.w.Write(b)
	if f, ok := p.w.(http.Flusher); ok {
		f.Flush()
	}
	return n, err
}

// makemkvLogSend posts the kept log to the TheDiscDB address pasted in
// {"url": "..."} and reports TheDiscDB's answer.
func (s *Server) makemkvLogSend(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 2*time.Minute)
	defer cancel()
	code, body, err := s.Manager.SendScanLog(ctx, r.PathValue("id"), in.URL)
	if err != nil {
		status := http.StatusBadGateway // could not reach TheDiscDB
		if errors.Is(err, pipeline.ErrLogURL) || errors.Is(err, pipeline.ErrNoScanLog) {
			status = http.StatusBadRequest
		}
		writeErr(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": code, "ok": code >= 200 && code < 300, "answer": body})
}

// discFolderZip streams the folder as a zip.
func (s *Server) discFolderZip(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	st, err := s.Manager.DiscFolderStatus(id)
	if err != nil || !st.Kept {
		if err == nil {
			err = errors.New("no disc folder saved, read the disc first")
		}
		writeErr(w, http.StatusNotFound, err)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+strings.ReplaceAll(st.Name, `"`, "_")+`.zip"`)
	if err := s.Manager.WriteDiscFolderZip(w, id); err != nil && s.Logger != nil {
		s.Logger.Warn("disc folder zip", "job", id, "err", err)
	}
}

// discFiles lists the files on a disc, as read for its content hash.
func (s *Server) discFiles(w http.ResponseWriter, r *http.Request) {
	inv, err := s.Manager.DiscFiles(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	writeJSON(w, http.StatusOK, inv)
}

// missingTitles lists the ripped titles whose files are gone.
func (s *Server) missingTitles(w http.ResponseWriter, r *http.Request) {
	titles, err := s.Manager.MissingTitles(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string][]int{"titles": titles})
}

func (s *Server) discManifest(w http.ResponseWriter, r *http.Request) {
	m, err := s.Manager.DiscManifest(r.PathValue("id"), s.Version)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	name := strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == '"' || r < 32 {
			return '_'
		}
		return r
	}, m.Disc.Name)
	if name == "" {
		name = "disc"
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`.odm.json"`)
	writeJSON(w, http.StatusOK, m)
}

// contribution is the title-by-title mapping to enter with the manifest.
func (s *Server) contribution(w http.ResponseWriter, r *http.Request) {
	text, err := s.Manager.ContributionText(r.PathValue("id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(text))
}

// TLSInfo is shown in Settings so the certificate a browser asks about can
// be checked against the one the ripper uses.
type TLSInfo struct {
	Mode        string    `json:"mode"`
	Fingerprint string    `json:"fingerprint"`
	Expires     time.Time `json:"expires"`
}
