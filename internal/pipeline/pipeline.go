// Package pipeline runs the unattended disc workflow for every drive.
package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sourcequality/media-ripper/internal/arr"
	"github.com/sourcequality/media-ripper/internal/config"
	"github.com/sourcequality/media-ripper/internal/discdb"
	"github.com/sourcequality/media-ripper/internal/drive"
	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/naming"
	"github.com/sourcequality/media-ripper/internal/notify"
	"github.com/sourcequality/media-ripper/internal/postprocess"
	"github.com/sourcequality/media-ripper/internal/selector"
	"github.com/sourcequality/media-ripper/internal/store"
	"github.com/sourcequality/media-ripper/internal/udf"
)

// Deps are the collaborators the pipeline needs. MakeMKV, Metadata and
// Notifier are optional overrides (used by tests); when nil they are built
// from the configuration and rebuilt whenever it changes.
type Deps struct {
	Config   *config.Config
	MakeMKV  *makemkv.Client
	Metadata metadata.Provider
	Store    *store.Store
	Notifier *notify.Notifier
	Logger   *slog.Logger
	// OpenDrive lets tests substitute a fake drive.
	OpenDrive func(path string) (drive.Drive, error)
	// Discover lists the drives present and Port says where one is
	// attached (tests substitute both).
	Discover func() []string
	Port     func(path string) string
	// OCRTools overrides the ffmpeg and tesseract binaries (tests).
	OCRTools []string
	// Catalog replaces TheDiscDB (tests).
	Catalog Catalog
	// DiscFiles lists a disc's files and sizes from its UDF filesystem
	// (tests replace the reader).
	DiscFiles func(device string) ([]udf.File, error)
	// FFmpeg is the ffmpeg binary for previews (tests use a fake).
	FFmpeg string
	// HTTPClient sends to TheDiscDB and TMDB, fetches episode pictures and
	// reads the Google Sheet (tests point it at a fake).
	HTTPClient *http.Client
	// ReadDisc lists a disc's files and reads the contents of those want
	// accepts, up to limit bytes (tests replace the reader).
	ReadDisc func(device string, want func(udf.File) bool, limit int64) ([]udf.File, map[string][]byte, error)
	// Updated: this start follows an update, so the trays stay as they are.
	Updated bool
}

// runtime is one immutable configuration generation with the components
// built from it. Jobs capture the generation they started under.
type runtime struct {
	cfg      *config.Config
	mk       *makemkv.Client
	provider metadata.Provider
	notifier *notify.Notifier
	radarr   *arr.Client
	sonarr   *arr.Client
	catalog  Catalog  // nil when TheDiscDB is off
	ocrTools []string // test hook: [ffmpeg, tesseract]
}

// Catalog finds the catalogued disc that matches a scan (TheDiscDB).
type Catalog interface {
	Find(ctx context.Context, kind discdb.Kind, title string, year int, scan []discdb.ScanTitle) (*discdb.Match, error)
	FindByHash(ctx context.Context, hash string, scan []discdb.ScanTitle) (*discdb.HashMatch, error)
	ReleaseDiscs(ctx context.Context, kind discdb.Kind, title string, year int, release string) ([]discdb.DiscInfo, error)
}

// Manager owns one runner per drive.
type Manager struct {
	deps    Deps
	rt      atomic.Pointer[runtime]
	log     *slog.Logger
	runners []*runner
	mu      sync.Mutex
	recent  []*Job
	started time.Time
	storage storageMonitor
	beta    betaKeyMonitor
	// runCtx is Run's context: once it is done the service is stopping,
	// and jobs ending then are paused, not cancelled.
	runCtx context.Context
	// until is the same from before Run, for what the web UI starts then.
	until context.Context
	// finishing are the jobs that go on without a drive: a paused job being
	// finished, and every import that a drive does not wait for.
	finishing []*Job
	// claimed are the discs whose files someone is working on (claim).
	claimed map[string]bool
	// turns are the movies and series being imported (titleTurn).
	turns map[string]chan struct{}
	// imports counts the imports Run waits for when it stops.
	imports sync.WaitGroup
	// checkMu lets one look through Radarr's and Sonarr's files at a time;
	// staged is what the last one found left in staging.
	checkMu sync.Mutex
	staged  StagedCopies
	// redelivering guards retryFailedDeliveries: one pass at a time.
	redelivering atomic.Bool
	// deliverSlot lets one copy run at a time: copies share the link to
	// the library, and two take longer than one after the other.
	deliverSlot chan struct{}
	// spaceMu lets one job at a time set room in the workspace aside
	// (reserve); space looks at a disk.
	spaceMu sync.Mutex
	space   spaceFunc
	// driveRetries holds, per drive (runner.key), the disc that failed with
	// the drive disconnecting.
	driveRetries map[string]*driveRetry
	// live is each job's Discord message, kept across settings changes
	// and restarts.
	live *notify.LiveMessages
	// folderWanted maps a disc fingerprint to the job whose TheDiscDB
	// folder should be read when that disc goes in.
	folderWanted map[string]folderRequest
	// folderReading are the jobs whose disc is being read right now.
	folderReading map[string]bool
	// running counts Run calls still winding down.
	running sync.WaitGroup
	// labelWait are the discs waiting for a person's labels.
	labelWait map[string]chan LabelDecision
	// discRead serialises preview reads of the disc; previews cancels
	// those running when labelling ends.
	discRead sync.Mutex
	previews map[*context.CancelFunc]bool
	// fileReads are the previews reading ripped files, by job; stillSlot
	// and playSlots limit them. liveMaking lets one live picture be made
	// at a time.
	fileReads  map[string]*fileReads
	stillSlot  chan struct{}
	playSlots  chan struct{}
	liveMaking chan struct{}
	// guides are the seasons looked up lately, for their pictures.
	guides guideCache
	// art has the posters and wide pictures being looked up or downloaded.
	art artCache
	// joining are the films whose discs are being put together.
	joining map[string]bool
	// filmFiles are Radarr's files of films whose discs could not be joined
	// here, as last looked up.
	filmFiles map[string]AppFile
	// checklist is a person's own list of discs, as last read.
	checklist checklistCache
	// working counts, by job, the work being done from a saved record;
	// clearing are the jobs whose record is being removed.
	working  map[string]int
	clearing map[string]bool
	// asked counts what people asked for that is still being done.
	asked atomic.Int32
	// answering counts, per disc, the Discord buttons whose answer waits for
	// its import, which can take hours.
	answering map[string]int
	// used is when that last changed, and previewed when a preview last
	// began or sent something, in Unix nanoseconds.
	used, previewed atomic.Int64
}

// New builds a manager. Drives are opened lazily by Run.
func New(deps Deps) *Manager {
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	if deps.OpenDrive == nil {
		deps.OpenDrive = drive.Open
	}
	if deps.Discover == nil {
		deps.Discover = drive.Discover
	}
	if deps.Port == nil {
		deps.Port = drive.Port
	}
	m := &Manager{deps: deps, log: deps.Logger, started: time.Now(), deliverSlot: make(chan struct{}, 1), space: diskSpace,
		fileReads: map[string]*fileReads{}, stillSlot: make(chan struct{}, 1), playSlots: make(chan struct{}, maxPlaying), liveMaking: make(chan struct{}, 1)}
	m.beta.wake = make(chan struct{}, 1)
	m.live = &notify.LiveMessages{File: filepath.Join(deps.Config.StateDir(), "discord-messages.json")}
	m.SetConfig(deps.Config)
	return m
}

// Config returns the active configuration. Treat it as read-only.
func (m *Manager) Config() *config.Config { return m.rt.Load().cfg }

// SetConfig swaps in a new configuration. Jobs already running finish under
// the old one. It returns the keys that need a restart to take effect.
func (m *Manager) SetConfig(cfg *config.Config) []string {
	var restart []string
	if prev := m.rt.Load(); prev != nil {
		restart = prev.cfg.NeedsRestart(cfg)
	}
	m.rt.Store(m.build(cfg))
	m.guides.forget() // another Sonarr or TMDB key may know more
	m.art.forget()
	if cfg.MakeMKV.WriteSettings {
		if err := makemkv.WriteSettings(cfg.MakeMKV.SettingsDir, cfg.MakeMKV.Key, makemkv.SelectionString(cfg.Selection.Languages)); err != nil {
			m.log.Warn("write makemkv settings", "err", err)
		}
	}
	m.lookAtKey(cfg)
	m.wakeBetaKey()
	return restart
}

// provider assembles the identification chain for the configured mode.
func (m *Manager) provider(cfg *config.Config, rt *runtime) metadata.Provider {
	var chain metadata.Chain
	mode := cfg.Metadata.Provider
	if mode == "none" {
		return metadata.NoneProvider{}
	}
	if (mode == "auto" || mode == "tmdb") && cfg.Metadata.TMDBAPIKey != "" {
		t := metadata.NewTMDB(cfg.Metadata.TMDBAPIKey, cfg.Metadata.Language, cfg.Metadata.Timeout.D())
		t.Logger = m.log
		chain = append(chain, t)
	}
	if (mode == "auto" || mode == "arr") && (rt.radarr != nil || rt.sonarr != nil) {
		p := &metadata.ArrProvider{Logger: m.log}
		if rt.radarr != nil {
			p.Radarr = arr.LookupAdapter{Client: rt.radarr}
		}
		if rt.sonarr != nil {
			p.Sonarr = arr.LookupAdapter{Client: rt.sonarr}
		}
		chain = append(chain, p)
	}
	if len(chain) == 0 {
		switch mode {
		case "tmdb":
			m.log.Warn("metadata.tmdb_api_key not set; discs will not be identified")
		case "arr":
			m.log.Warn("no radarr or sonarr configured; discs will not be identified")
		default:
			m.log.Warn("no metadata source configured (tmdb key or radarr/sonarr); discs will not be identified")
		}
		return metadata.NoneProvider{}
	}
	return chain
}

func (m *Manager) build(cfg *config.Config) *runtime {
	rt := &runtime{cfg: cfg, mk: m.deps.MakeMKV, provider: m.deps.Metadata, notifier: m.deps.Notifier, ocrTools: m.deps.OCRTools}
	if rt.mk == nil {
		rt.mk = &makemkv.Client{
			Binary:      cfg.MakeMKV.Binary,
			MinLength:   cfg.MakeMKV.MinLength,
			ScanTimeout: cfg.MakeMKV.ScanTimeout.D(),
			RipTimeout:  cfg.MakeMKV.Timeout.D(),
			ExtraArgs:   cfg.MakeMKV.ExtraArgs,
			Logger:      m.log,
		}
	}
	rt.radarr = arr.New(arr.Radarr, cfg.Arr.Radarr, cfg.Metadata.Timeout.D()*3, m.log)
	rt.sonarr = arr.New(arr.Sonarr, cfg.Arr.Sonarr, cfg.Metadata.Timeout.D()*3, m.log)
	if rt.provider == nil {
		rt.provider = m.provider(cfg, rt)
	}
	switch {
	case m.deps.Catalog != nil:
		rt.catalog = m.deps.Catalog
	case cfg.Metadata.TheDiscDB.Enabled:
		c := discdb.New(cfg.Metadata.TheDiscDB.Repo, filepath.Join(cfg.StateDir(), "thediscdb"))
		c.Logger, c.API = m.log, cfg.Metadata.TheDiscDB.API
		rt.catalog = c
	}
	if rt.notifier == nil {
		rt.notifier = &notify.Notifier{WebhookURL: cfg.Notify.WebhookURL, NtfyURL: cfg.Notify.NtfyURL, NtfyToken: cfg.Notify.NtfyToken, Logger: m.log,
			Discord: &notify.Discord{BotToken: cfg.Notify.Discord.BotToken, ChannelID: cfg.Notify.Discord.ChannelID, WebhookURL: cfg.Notify.Discord.WebhookURL,
				Buttons: cfg.Notify.Discord.Buttons, Panel: cfg.Notify.Discord.Panel, Logger: m.log, Live: m.live},
			Owner: &notify.Discord{BotToken: cfg.Notify.Discord.BotToken, ChannelID: cfg.Notify.Discord.OwnerChannelID, WebhookURL: cfg.Notify.Discord.OwnerWebhookURL,
				Buttons: cfg.Notify.Discord.Buttons, Panel: cfg.Notify.Discord.Panel, Logger: m.log}}
	}
	return rt
}

// Until tells the manager, before Run, which context Run will get: the web UI
// is up earlier, and an import that is started there has to end with it.
func (m *Manager) Until(ctx context.Context) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.until = ctx
}

// Run blocks until ctx is cancelled, watching every configured drive.
func (m *Manager) Run(ctx context.Context) error {
	m.running.Add(1)
	defer m.running.Done()
	if ctx.Err() != nil { // told to stop before the start was over
		m.waitImports()
		return ctx.Err()
	}
	cfg := m.Config()
	paths := cfg.Drives
	if len(paths) == 0 {
		paths = m.deps.Discover()
	}
	if len(paths) == 0 {
		m.log.Warn("no optical drives found; waiting for one to appear")
	}
	if err := os.MkdirAll(cfg.RipDir(), 0o775); err != nil {
		return err
	}
	m.mu.Lock()
	m.runCtx = ctx
	m.mu.Unlock()
	m.cleanWorkspace()
	m.cleanStills()
	m.closeOldReviews()

	var wg sync.WaitGroup
	m.resumeFilmSets()
	paused := m.pausedRips() // before a drive takes the next disc
	wg.Add(10)
	go func() {
		defer wg.Done()
		<-ctx.Done()
		m.savePausedJobs()
	}()
	go func() {
		defer wg.Done()
		m.watchFailedImports(ctx, arr.Radarr)
	}()
	go func() {
		defer wg.Done()
		m.watchFailedImports(ctx, arr.Sonarr)
	}()
	go func() {
		defer wg.Done()
		m.watchImportChecks(ctx)
	}()
	go func() {
		defer wg.Done()
		m.finishEjected(ctx, paused)
	}()
	go func() {
		defer wg.Done()
		m.watchKeptRips(ctx)
	}()
	go func() {
		defer wg.Done()
		m.watchStorage(ctx)
	}()
	go func() {
		defer wg.Done()
		m.watchBetaKey(ctx)
	}()
	go func() {
		defer wg.Done()
		m.resumeImports(ctx)
	}()
	go func() {
		defer wg.Done()
		m.backfillBoxSets(ctx)
	}()
	seen := map[string]bool{}
	startRunner := func(p string) {
		if seen[p] {
			return
		}
		seen[p] = true
		rctx, stop := context.WithCancel(ctx)
		r := &runner{m: m, path: p, port: m.deps.Port(p), stop: stop, log: m.log.With("drive", p), backAt: time.Now()}
		m.mu.Lock()
		m.runners = append(m.runners, r)
		m.mu.Unlock()
		m.handOver()
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer stop()
			r.loop(rctx)
		}()
	}
	for _, p := range paths {
		startRunner(p)
	}
	// Hot-plug: when no drives were configured, keep discovering.
	if len(cfg.Drives) == 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t := time.NewTicker(hotplugEvery)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					for _, p := range m.deps.Discover() {
						if !seen[p] {
							m.log.Info("new drive", "drive", p)
							startRunner(p)
						}
					}
					m.handOver()
					for _, r := range m.ghostRunners() {
						m.log.Info("drive came back under another name; no longer watching the old one", "old", r.path, "port", r.at())
						r.stop()
						m.dropRunner(r)
						delete(seen, r.path)
					}
				}
			}
		}()
	}
	wg.Wait()
	m.waitImports()
	return ctx.Err()
}

// cleanWorkspace removes leftovers from rips interrupted by a crash or power
// loss. Finished files were already moved out, so anything here is partial.
func (m *Manager) cleanWorkspace() {
	ripDir := m.Config().RipDir()
	entries, err := os.ReadDir(ripDir)
	if err != nil {
		return
	}
	cfg := m.Config()
	now := time.Now()
	for _, e := range entries {
		if !e.IsDir() || strings.HasSuffix(e.Name(), ".keep") {
			continue
		}
		p := filepath.Join(ripDir, e.Name())
		if m.deps.Updated && !cfg.Output.Resume && cfg.Output.KeepWorkspaceOnError && !paused(p) {
			continue // a failed rip, kept until a person restarts the service
		}
		if !staleWorkspace(p, cfg.Output.Resume, cfg.Output.ResumeMaxAge.D(), now) {
			m.log.Info("keeping workspace for resume", "path", p)
			continue
		}
		m.log.Info("removing stale workspace", "path", p)
		if st, ok := readResumeState(p); ok && undelivered(st) {
			m.log.Warn("removing a kept rip that never reached the library", "label", st.Label, "job", st.JobID)
			m.rt.Load().notifier.Send(context.Background(), notify.Event{Type: "expiring", Label: st.Label,
				Summary: "Not copied to the library. Rip deleted. Reinsert the disc to rip again."})
		}
		_ = os.RemoveAll(p)
	}
}

// DriveStatus is the per-drive view for the UI.
type DriveStatus struct {
	Path      string `json:"path"`
	Name      string `json:"name,omitempty"`  // what the person calls it
	Model     string `json:"model,omitempty"` // e.g. "HL-DT-ST BD-RE BU40N"
	Status    string `json:"status"`
	Label     string `json:"label,omitempty"`
	Job       *Job   `json:"job,omitempty"`
	LastError string `json:"last_error,omitempty"`
	Ignored   bool   `json:"ignored,omitempty"` // disc present but already handled
	// Finishing is the job, going on without a drive, that the disc in this
	// one belongs to.
	Finishing string `json:"finishing,omitempty"`
	// NextDisc is how the next disc is handled instead of the configured
	// mode: "contribute" (TheDiscDB only) or "label".
	NextDisc string `json:"next_disc,omitempty"`
}

// Snapshot is the whole system state for the UI.
type Snapshot struct {
	Drives []DriveStatus `json:"drives"`
	Recent []Job         `json:"recent"`
	// Finishing are the jobs that go on without a drive, as an import does.
	Finishing []Job          `json:"finishing,omitempty"`
	Started   time.Time      `json:"started"`
	Storage   *StorageStatus `json:"storage,omitempty"`
	// Staged are the staged copies of files Radarr and Sonarr have.
	Staged StagedCopies `json:"staged"`
}

// Snapshot returns the current state.
func (m *Manager) Snapshot() Snapshot {
	m.mu.Lock()
	runners := append([]*runner(nil), m.runners...)
	recent := append([]*Job(nil), m.recent...)
	finishing := append([]*Job(nil), m.finishing...)
	s := Snapshot{Started: m.started, Staged: m.staged, Drives: []DriveStatus{}, Recent: []Job{}}
	m.mu.Unlock()
	names := m.Config().DriveNames
	for _, r := range runners {
		d := r.status()
		d.Name = names[d.Path]
		s.Drives = append(s.Drives, d)
	}
	sort.Slice(s.Drives, func(i, j int) bool { return s.Drives[i].Path < s.Drives[j].Path })
	if st := m.storage.get(); st.State != "" {
		s.Storage = &st
	}
	for i := len(recent) - 1; i >= 0; i-- {
		s.Recent = append(s.Recent, recent[i].Snapshot())
	}
	for _, j := range finishing {
		s.Finishing = append(s.Finishing, j.Snapshot())
	}
	return s
}

func (m *Manager) remember(j *Job) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rememberLocked(j)
}

func (m *Manager) rememberLocked(j *Job) {
	m.recent = append(m.recent, j)
	if len(m.recent) > 50 {
		m.recent = m.recent[len(m.recent)-50:]
	}
}

func (m *Manager) runner(path string) (*runner, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.runners {
		if r.path == path {
			return r, nil
		}
	}
	return nil, fmt.Errorf("unknown drive %q", path)
}

// Eject opens the tray of a drive that is not ripping.
func (m *Manager) Eject(path string) error {
	r, err := m.runner(path)
	if err != nil {
		return err
	}
	if j := r.current(); j != nil && !j.Snapshot().Stage.Terminal() {
		return errors.New("drive is busy")
	}
	d, err := m.deps.OpenDrive(path)
	if err != nil {
		return err
	}
	return d.Eject()
}

// Rescan forces the inserted disc to be processed even if it was ripped
// before.
func (m *Manager) Rescan(path string) error {
	r, err := m.runner(path)
	if err != nil {
		return err
	}
	if j := r.current(); j != nil && !j.Snapshot().Stage.Terminal() {
		return errors.New("drive is busy")
	}
	r.mu.Lock()
	again := r.again
	r.mu.Unlock()
	if again != "" {
		return errors.New("disc is still being copied")
	}
	r.force()
	return nil
}

// Cancel aborts a running job, or one that waits for its drive. The disc
// stays in, and is left alone.
func (m *Manager) Cancel(jobID string) error {
	if j := m.recentJob(jobID); j != nil && m.endWaiting(j, true) {
		return nil
	}
	m.mu.Lock()
	jobs := append([]*Job(nil), m.finishing...)
	runners := append([]*runner(nil), m.runners...)
	m.mu.Unlock()
	for _, r := range runners {
		if j := r.current(); j != nil {
			jobs = append(jobs, j)
		}
	}
	for _, j := range jobs {
		if j.currentID() == jobID {
			j.mu.Lock()
			c := j.cancel
			j.cancelled = c != nil
			j.mu.Unlock()
			if c != nil {
				c()
				m.dropCopy(j)
				return nil
			}
		}
	}
	return fmt.Errorf("no running job %q", jobID)
}

// Job finds a job by id among those in memory.
func (m *Manager) Job(id string) (Job, bool) {
	if j := m.liveJob(id); j != nil {
		return j.Snapshot(), true
	}
	return Job{}, false
}

// ---------------------------------------------------------------------------

type runner struct {
	m    *Manager
	path string
	log  *slog.Logger

	mu        sync.Mutex
	job       *Job
	handled   string // fingerprint already processed while the disc stays in
	forced    bool
	lastErr   string
	lastState drive.Status
	lastLabel string
	// again is the unfinished job (Finishing) of the disc in the drive.
	again   string
	ignored bool
	// next is how the next disc is handled instead of the configured mode:
	// "contribute" (TheDiscDB only: scanned and kept, not ripped) or
	// "label" (held for a person to label its titles first). It was chosen at
	// nextAt.
	next   string
	nextAt time.Time
	// drv is read live while a job runs: the loop does not poll then, and
	// the job ejects part-way through.
	drv   drive.Drive
	model string
	// asking is held while the web UI's question to the drive is open. tray is
	// the drive's last answer, to that or to the loop. openFor is the job
	// after whose eject tray was set to open.
	asking  sync.Mutex
	tray    drive.Status
	openFor string
	// port is where the drive is attached (drive.Port), once it is there;
	// stop ends this runner when its drive has come back under another name.
	port string
	stop context.CancelFunc
	// backAt is when the drive was last seen to come back, or first seen;
	// lostAt since when lastErr is set.
	backAt, lostAt time.Time
	// busy: the loop is running a job.
	busy bool
}

func (r *runner) at() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.port
}

func (r *runner) current() *Job {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.job
}

func (r *runner) force() {
	r.mu.Lock()
	r.forced = true
	r.handled = ""
	r.mu.Unlock()
}

func (r *runner) status() DriveStatus {
	r.mu.Lock()
	s := DriveStatus{Path: r.path, Model: r.model, LastError: r.lastErr, Label: r.lastLabel, Ignored: r.ignored, Finishing: r.again, NextDisc: r.next}
	// The job first, then the tray: a job marks itself ejected only after
	// the eject, so the two never disagree.
	if r.job != nil {
		j := r.job.Snapshot()
		s.Job = &j
		if j.Ejected && r.openFor != j.ID { // until the drive says otherwise
			r.tray, r.openFor = drive.TrayOpen, j.ID
		}
	}
	// A drive that is being read has its disc in, and is not asked: the web
	// UI looks every two seconds, and USB bridges are fragile.
	d, ask := r.drv, r.job != nil && r.drv != nil && !s.Job.reading()
	r.mu.Unlock()
	if ask {
		r.askTray(d)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s.Status = r.tray.String()
	return s
}

// trayWait is how long the web UI waits for a drive's answer.
var trayWait = 500 * time.Millisecond

// askTray asks a drive for its state. One that hangs is not waited for, nor
// asked again before it has answered: the web UI needs to stay up. An answer
// that comes late is there for the next time.
func (r *runner) askTray(d drive.Drive) {
	late := time.After(trayWait)
	for !r.asking.TryLock() {
		select {
		case <-late:
			return
		case <-time.After(5 * time.Millisecond):
		}
	}
	answered := make(chan struct{})
	go func() {
		defer close(answered)
		defer r.asking.Unlock()
		if st, err := d.Status(); err == nil {
			r.mu.Lock()
			r.tray = st
			r.mu.Unlock()
		}
	}()
	select {
	case <-answered:
	case <-late:
	}
}

func (r *runner) loop(ctx context.Context) {
	d, err := r.m.deps.OpenDrive(r.path)
	late := err != nil
	if late {
		r.log.Error("cannot open drive", "err", err)
		r.mu.Lock()
		r.lastErr, r.lostAt = err.Error(), time.Now()
		r.mu.Unlock()
	}
	for err != nil { // it may be switched off
		select {
		case <-ctx.Done():
			return
		case <-time.After(r.m.Config().PollInterval.D()):
		}
		if d, err = r.m.deps.OpenDrive(r.path); err == nil {
			r.log.Info("drive is there now")
			r.plugged()
		}
	}
	r.mu.Lock()
	r.drv = d
	r.model = drive.Model(r.path)
	r.mu.Unlock()
	if r.m.Config().Eject.CloseTrayOnStart && !r.m.deps.Updated && !late {
		_ = d.CloseTray()
	}
	r.m.running.Add(1)
	go func() {
		defer r.m.running.Done()
		r.watchDrive(ctx, d)
	}()
	errCount := 0
	for {
		rt := r.m.rt.Load()
		cfg := rt.cfg
		select {
		case <-ctx.Done():
			return
		case <-time.After(cfg.PollInterval.D()):
		}
		st, err := d.Status()
		if err != nil {
			errCount++
			if errCount == 1 || errCount%100 == 0 {
				r.log.Warn("drive status", "err", err)
			}
			r.mu.Lock()
			r.lastErr = err.Error()
			if errCount == 1 {
				r.lostAt = time.Now()
			}
			r.mu.Unlock()
			continue
		}
		if errCount > 0 {
			r.plugged() // the watcher may not have got there yet
		}
		errCount = 0
		r.mu.Lock()
		r.lastState, r.tray = st, st
		r.lastErr = ""
		if st != drive.DiscOK {
			r.handled = ""
			r.lastLabel, r.again = "", ""
			r.ignored = false
			r.mu.Unlock()
			if (st == drive.TrayOpen || st == drive.NoDisc) && r.settled() {
				r.m.clearDriveRetry(r.key()) // the disc was taken out
			}
			continue
		}
		handled, forced, next := r.handled, r.forced, r.next
		r.mu.Unlock()
		contribute := next == "contribute"

		fp, label, err := d.Fingerprint()
		if err != nil {
			// Drive is still spinning up; try again next tick.
			continue
		}
		again := r.m.finishingID(fp)
		finishing := again != ""
		r.mu.Lock()
		r.lastLabel, r.again = label, again
		r.mu.Unlock()
		if id, ok := r.m.takeFolderRequest(fp); ok {
			// Put back in to read its folder for TheDiscDB, not to rip.
			r.readRequestedFolder(ctx, d, id)
			r.mu.Lock()
			r.handled = ""
			r.mu.Unlock()
			continue
		}
		if fp == handled && !forced {
			continue
		}
		rec, known := r.m.deps.Store.Disc(fp)
		ripped := known && !forced && !contribute && !cfg.Eject.ReripSameDisc && !r.m.reripWanted(fp)
		if finishing && !ripped {
			continue // its paused job is still being finished
		}
		if r.m.endingElsewhere(r) {
			continue
		}
		if forced {
			r.m.clearDriveRetry(r.key())
		}
		retried := r.m.driveRetryOf(r.key(), fp)
		if retried.gaveUp != nil {
			r.log.Info("given up on or cancelled; disc not started again", "label", label)
			r.keepGivenUp(retried.gaveUp, fp)
			continue
		}
		var cut *Job
		if !contribute {
			cut = pausedJob(cfg, fp)
		}
		if finishing && (retried.runs > 0 || cut != nil) {
			continue // carried on once an earlier rip of the disc is imported
		}
		r.mu.Lock()
		r.handled = fp
		r.forced = false
		r.ignored = false
		r.mu.Unlock()
		if cut != nil && next == "label" {
			cut.Labelled = false // asked for once more
		}
		// A run that is tried again or carried on got past this the first time.
		if finishing || ripped && retried.runs == 0 && cut == nil {
			r.log.Info("disc already ripped; ejecting", "label", label, "ripped_at", rec.RippedAt.Format(time.RFC3339))
			rt.notifier.Send(ctx, notify.Event{Type: "skipped", Drive: r.path, Label: label, Title: rec.Title, Error: "already ripped"})
			r.mu.Lock()
			r.ignored = true
			r.mu.Unlock()
			if cfg.Eject.OnSuccess {
				if d.Eject() == nil {
					rt.notifier.Send(ctx, notify.Event{Type: "ready", Drive: r.path, Label: label, Title: rec.Title,
						Summary: fmt.Sprintf("**%s** already ripped.", rec.Title)})
				}
				// The tray is open; whatever comes next is a new insertion.
				r.mu.Lock()
				r.handled = ""
				r.mu.Unlock()
			}
			continue
		}

		job := newJob(r.path, rt)
		job.Fingerprint = fp
		job.Label = label
		job.port = r.at()
		job.Contribute = contribute
		job.Manual = !contribute && (next == "label" || cfg.Mode == "manual" || retried.label || cut != nil && cut.Manual)
		job.cut, job.again = cut, known
		if !r.m.begin(r, job) {
			r.mu.Lock()
			r.handled = "" // look again
			r.mu.Unlock()
			continue
		}
		r.setBusy(true)
		ejected := r.m.runJob(ctx, d, job)
		r.setBusy(false)
		retry := false
		job.set(func(j *Job) { retry = j.retryDisc })
		if ejected || retry {
			// We ejected, so the next disc-ok is a fresh insertion even if it
			// arrives before we observe the open tray. A disc to retry counts
			// as a fresh insertion too.
			r.mu.Lock()
			r.handled = ""
			r.mu.Unlock()
		}
		r.m.deliverKept(job)
	}
}

// ---------------------------------------------------------------------------

// ScanOnly runs scan, identify and select for a drive without ripping. It is
// what `media-ripper scan` prints.
func (m *Manager) ScanOnly(ctx context.Context, path string) (*Job, error) {
	d, err := m.deps.OpenDrive(path)
	if err != nil {
		return nil, err
	}
	job := newJob(path, m.rt.Load())
	job.DryRun = true
	if fp, label, err := d.Fingerprint(); err == nil {
		job.Fingerprint, job.Label = fp, label
	}
	_, _, err = m.scanIdentifySelect(ctx, job)
	return job, err
}

// runJob drives one disc through the pipeline and reports whether the disc
// was ejected afterwards.
func (m *Manager) runJob(ctx context.Context, d drive.Drive, job *Job) (ejected bool) {
	cfg := job.rt.cfg
	apart := false // goes on without the drive (goApart)
	// The drive's context ends the job's until then.
	drv := ctx
	ctx, cancel := context.WithCancel(context.WithoutCancel(drv))
	detach := context.AfterFunc(drv, cancel)
	defer func() {
		if !apart {
			detach()
			cancel()
		}
	}()
	job.set(func(j *Job) { j.cancel = cancel })
	log := m.log.With("drive", job.Drive, "job", job.ID)

	defer func() {
		if apart {
			ejected = true
			return
		}
		if rec := recover(); rec != nil {
			log.Error("job panicked", "panic", rec)
			job.set(func(j *Job) { j.Error = fmt.Sprintf("internal error: %v", rec) })
			job.setStage(StageFailed, "internal error")
		}
		ejected = m.finish(ctx, d, job)
	}()

	_ = d.Lock(true)
	defer d.Lock(false)

	disc, sel, err := m.scanIdentifySelect(ctx, job)
	if job.Snapshot().Contribute {
		m.contributeOnly(ctx, d, job, err)
		return
	}
	if job.Snapshot().Manual {
		if err != nil && !errors.Is(err, selector.ErrNothingToRip) {
			m.fail(job, err)
			return
		}
		dec, ok := labelsBefore(job.cut, disc)
		if ok { // with the names of its episodes
			job.set(func(j *Job) { j.Identity = j.cut.Identity })
		} else {
			var shown *ReviewEdit
			job.set(func(j *Job) {
				if shown = j.titleChange; shown != nil {
					j.Identity = correctedIdentity(*j, *shown)
				}
			})
			if dec, ok = m.waitForLabels(ctx, d, job, disc, sel); ok {
				// The title is confirmed, or changed again, with the labels.
				// One corrected since then is still to be applied.
				job.set(func(j *Job) {
					if j.titleChange == shown {
						j.titleChange, j.PendingTitle = nil, ""
					}
				})
			}
		}
		if !ok {
			if !job.Snapshot().moved {
				job.setStage(StageCancelled, "cancelled")
			}
			return
		}
		switch dec.Action {
		case "contribute":
			job.set(func(j *Job) { j.Contribute, j.Labels = true, dec.Labels })
			m.contributeOnly(ctx, d, job, nil)
			return
		case "eject":
			why := "ejected without ripping"
			if dec.removed {
				why = discRemoved
			}
			job.set(func(j *Job) {
				j.Labels, j.removed = dec.Labels, dec.removed
				j.Ejected = j.Ejected || dec.replaced // the disc in the drive is not this one
			})
			job.setStage(StageSkipped, why)
			return
		}
		if sel, err = m.applyLabels(job, disc, dec); err != nil {
			m.fail(job, err)
			return
		}
		_ = d.Lock(true)
	}
	if err != nil {
		if errors.Is(err, selector.ErrNothingToRip) {
			job.setStage(StageSkipped, "nothing to rip")
			return
		}
		m.fail(job, err)
		return
	}

	workDir := workDir(cfg, job)
	if !cfg.Output.Resume {
		_ = os.RemoveAll(workDir)
	}
	if err := os.MkdirAll(workDir, 0o775); err != nil {
		m.fail(job, err)
		return
	}
	rs := openResume(workDir, job, cfg.Output.Resume)
	if id, started, ok := rs.restarted(); ok {
		// Carried on under the same id, however often the service restarts.
		job.set(func(j *Job) {
			if j.cut == nil { // not known to be at the start
				j.ID, j.StartedAt = id, started
			}
		})
		job.logf("resumed after restart")
	}
	if rs.resumable() {
		job.logf("resuming, reusing finished titles")
	}
	if err := rs.begin(job.ID, job.StartedAt); err != nil {
		log.Warn("resume state", "err", err)
	}
	job.set(func(j *Job) { j.cut, j.carriedOn, j.record = nil, j.cut != nil, rs }) // taken over
	backupOnly := cfg.Output.Backup == "only"
	var backupBytes int64
	if cfg.Output.Backup != "off" {
		job.mu.Lock()
		for _, f := range job.discFiles {
			backupBytes += f.Size
		}
		job.mu.Unlock()
	}
	spaceSel := sel
	if backupOnly {
		spaceSel = &selector.Selection{}
	}
	others := m.usage(job)
	if m.keptForLater() {
		others.gives += m.keptBytes(job)
	}
	// Nothing is copied before all titles are ripped.
	copiesLast := needsOCR(job.rt, job.Snapshot())
	if warning, err := checkSpace(workDir, cfg.Output.Path, spaceSel, rs, backupBytes, others, copiesLast, m.spaceOf(cfg)); err != nil {
		m.fail(job, fmt.Errorf("not enough space: %w", err))
		return
	} else if warning != "" {
		job.logf("%s", warning)
	}
	job.rt.notifier.Send(ctx, m.event(job, "started"))
	stopProgress := make(chan struct{})
	go m.liveProgress(ctx, job, stopProgress)
	defer close(stopProgress)

	// Rip everything before anything else needs the disc so it can leave the
	// drive as early as possible. When the disc is already identified, each
	// title is remuxed and delivered in the background while the next one
	// rips: the drive, the local disk and the network are separate limits.
	// OCR needs the ripped files before anything is named, so it keeps the
	// strict order.
	job.set(func(j *Job) { j.Total = len(sel.Picks) })
	files := make([]string, len(sel.Picks))
	// done marks picks an earlier attempt already delivered.
	done := make([]bool, len(sel.Picks))
	finishPick := func(i int) error {
		err := m.copyTitle(ctx, job, rs, disc, sel.Picks[i], files[i])
		if err == nil {
			job.letGo(sel.Picks[i].Title.ID)
		}
		return err
	}

	var (
		work     chan int      // nil: nothing in the background
		finished chan struct{} // closed when the background is done
		bgMu     sync.Mutex
		bgErr    error
	)
	bgFailed := func() error {
		bgMu.Lock()
		defer bgMu.Unlock()
		return bgErr
	}
	allRipped := sync.OnceFunc(func() {
		if work != nil {
			close(work)
		}
	})
	stopWorker := func() {
		allRipped()
		if work != nil {
			<-finished
		}
	}
	// Runs before the deferred finish, which removes the workspace.
	defer func() {
		if !apart {
			stopWorker()
		}
	}()
	if !copiesLast {
		work, finished = make(chan int, len(sel.Picks)), make(chan struct{})
		go func() {
			defer close(finished)
			for i := range work {
				if ctx.Err() != nil || bgFailed() != nil {
					continue
				}
				if err := finishPick(i); err != nil {
					bgMu.Lock()
					bgErr = err
					bgMu.Unlock()
				}
			}
		}()
	}

	job.set(func(j *Job) { j.ripping, j.copiesLast = true, copiesLast })
	for i, pick := range sel.Picks {
		if backupOnly {
			break
		}
		if ctx.Err() != nil {
			job.setStage(StageCancelled, "cancelled")
			return
		}
		if err := bgFailed(); err != nil {
			break
		}
		job.set(func(j *Job) { j.Current = i + 1 })
		if out, ok := rs.delivered(pick.Title.ID); ok {
			job.logf("%s already delivered to %s", pickName(pick), out.Path)
			job.set(func(j *Job) { j.Outputs = append(j.Outputs, out) })
			done[i] = true
			continue
		}
		if file, ok := rs.ripped(pick.Title.ID); ok {
			job.logf("%s already ripped; reusing %s", pickName(pick), filepath.Base(file))
			files[i] = file
			job.hold(pick.Title, rs.processed(pick.Title.ID))
		} else {
			waited, err := m.waitForSpace(ctx, job, pick.Title, workDir, bgFailed)
			if errors.Is(err, errCopyFailed) {
				break
			}
			if err == nil && waited {
				err = stillIn(d, job)
			}
			if err != nil {
				m.fail(job, err)
				return
			}
			file, err := m.ripPick(ctx, job, disc, pick, workDir, i, len(sel.Picks))
			if err != nil {
				m.fail(job, err)
				return
			}
			job.hold(pick.Title, false)
			files[i] = file
			if err := rs.markRipped(pick.Title.ID, file); err != nil {
				log.Warn("resume state", "err", err)
			}
		}
		if work != nil {
			work <- i
		}
	}
	if cfg.Output.Backup != "off" && bgFailed() == nil && ctx.Err() == nil {
		if err := m.backupDisc(ctx, job); err != nil {
			if backupOnly || ctx.Err() != nil {
				m.fail(job, err)
				return
			}
			job.warn("full-disc backup failed: " + err.Error())
			job.logf("full-disc backup failed: %v", err)
		}
	}
	job.set(func(j *Job) { j.ripping, j.copiesLast = false, false })
	if bgFailed() == nil && ctx.Err() == nil {
		// While the disc is still in: for contributing it to TheDiscDB.
		m.keepFolder(ctx, job, d.Path())
		job.set(func(j *Job) { // it reports over a background copy's state
			if j.copyWaiting {
				j.Message = waitingForCopy
			}
		})
	}
	if bgFailed() == nil && cfg.Eject.AfterRip && cfg.Eject.OnSuccess {
		_ = d.Lock(false)
		if err := d.Eject(); err != nil {
			log.Warn("eject", "err", err)
			job.set(func(j *Job) { j.ejectPending = true }) // for when the drive is back
		} else {
			job.set(func(j *Job) { j.Ejected = true })
			job.logf("ejected")
			log.Info("ejected", "stage", "ripped")
			ev := m.event(job, "ready")
			if line, _ := m.partLine(job.Snapshot()); line != "" {
				ev.Summary = fmt.Sprintf("**%s** ripped. %s", ev.Title, line)
			}
			job.rt.notifier.Send(ctx, ev)
		}
	}

	if backupOnly {
		stopWorker()
		job.setStage(StageDone, "done")
		return false
	}
	allRipped()
	if work == nil {
		m.ocrIdentify(ctx, job, disc, sel, files)
		if ctx.Err() == nil {
			if err := rs.markTitleCard(); err != nil {
				log.Warn("resume state", "err", err)
			}
		}
	}
	// copied has every title in the library, under the right name, and reports
	// whether the job goes on from there.
	copied := func() bool {
		stopWorker()
		if err := bgFailed(); err != nil {
			m.fail(job, err)
			return false
		}
		for i := range sel.Picks {
			if ctx.Err() != nil {
				job.setStage(StageCancelled, "cancelled")
				return false
			}
			if work != nil || done[i] {
				continue
			}
			job.set(func(j *Job) { j.Current = i + 1 })
			if err := finishPick(i); err != nil {
				m.fail(job, err)
				return false
			}
		}
		if !m.applyTitleChange(job) {
			job.setStage(StageDone, "done")
			return false
		}
		return true
	}
	if apart = m.copyApart(ctx, cancel, detach, job, finished, func() {
		defer stopWorker() // also when it is cut short
		if !copied() {
			return
		}
		if s := job.Snapshot(); len(s.Outputs) > 0 && job.rt.arrFor(s.Identity) != nil {
			m.countDisc(job)
			m.keepImport(job)
		}
		m.settle(ctx, job)
	}); apart {
		return true
	}
	if !copied() {
		return
	}
	if apart = m.importApart(ctx, job); apart {
		return true
	}
	m.settle(ctx, job)
	return false // the deferred finish sets the real value
}

func (m *Manager) fail(job *Job, err error) {
	if errors.Is(err, context.Canceled) {
		job.setStage(StageCancelled, "cancelled")
		return
	}
	job.logf("error: %v", err)
	var re readError
	job.set(func(j *Job) { j.Error, j.readFailed = err.Error(), errors.As(err, &re) })
	job.setStage(StageFailed, "failed")
}

// finish runs after every job: history, state, notifications, cleanup, eject.
// It reports whether the disc was ejected.
func (m *Manager) finish(ctx context.Context, d drive.Drive, job *Job) bool {
	cfg := job.rt.cfg
	snap := job.Snapshot()
	log := m.log.With("drive", job.Drive, "job", job.ID)
	workDir := workDir(cfg, job)

	m.forgetStills(job.ID)
	job.set(func(j *Job) { j.held, j.reserved = nil, 0 })
	if m.pausedByShutdown(snap) {
		m.pauseForRestart(ctx, d, job)
		return snap.Ejected
	}
	if m.pauseForDrive(ctx, d, job) {
		return false
	}
	m.driveRetryOver(job, false)
	if snap.Stage == StageCancelled && snap.Fingerprint != "" && !snap.Ejected && !snap.restarting {
		m.leaveAlone(job)
	}
	switch {
	case snap.onlyRead():
	case snap.Stage == StageFailed && snap.asked() && cfg.Output.Resume:
		m.savePaused(job, snap)
	default:
		title := snap.titleChange
		if st, ok := readResumeState(workDir); ok && st.JobID != "" && st.JobID != snap.ID {
			title = st.TitleChange // of the job whose copy is still to be made
		}
		m.endPause(workDir, title)
	}
	snap = job.Snapshot() // giving up rewrites the error

	switch {
	case snap.Contribute && snap.Stage == StageDone:
		if !snap.onlyRead() {
			dropWork(workDir, snap)
		}
		m.saveInventory(job)
		log.Info("saved for TheDiscDB, not ripped", "title", displayTitle(job))
		ev := m.event(job, "done")
		ev.Items, ev.Summary, ev.Elapsed = nil, "Saved for TheDiscDB, not ripped", snap.Elapsed
		job.rt.notifier.Send(context.WithoutCancel(ctx), ev)
	case snap.Stage == StageDone || snap.Stage == StageReview:
		m.countDisc(job)
		_ = os.RemoveAll(workDir)
		m.reripDone(job)
		m.markBoxSet(snap)
		m.saveInventory(job)
		log.Info("done", "title", displayTitle(job), "files", len(snap.Outputs), "elapsed", snap.Elapsed, "warnings", len(snap.Warnings))
		ev := m.doneEvent(job)
		if lines, summary := progressLines(snap); lines != nil {
			ev.Items = lines
			if ev.Type != "part" && ev.Type != "interrupted" {
				ev.Summary = summary
			}
		}
		job.rt.notifier.Send(context.WithoutCancel(ctx), ev)
	case snap.Stage == StageFailed || snap.Stage == StageCancelled:
		if snap.Stage == StageCancelled {
			if err := m.deps.Store.UncountLast(snap.Fingerprint); err != nil {
				log.Warn("record series progress", "err", err)
			}
		}
		if !cfg.Output.KeepWorkspaceOnError && !cfg.Output.Resume {
			_ = os.RemoveAll(workDir)
		}
		log.Error("job "+string(snap.Stage), "title", displayTitle(job), "err", snap.Error)
		ev := m.event(job, "failed")
		ev.Error, ev.Elapsed = snap.Error, snap.Elapsed
		if lines, summary := progressLines(snap); lines != nil {
			ev.Items, ev.Summary = lines, summary
		}
		if snap.Stage == StageFailed {
			_, err := m.redeliverable(snap)
			ev.RetryDelivery = err == nil
		}
		var restarting bool
		job.set(func(j *Job) { restarting = j.restarting })
		if restarting {
			// Stopped to be ripped again with a corrected title: its message
			// says so, nobody is alerted.
			ev.Type, ev.Summary = "interrupted", "⏸ Title changed. Ripping the missing titles."
		}
		job.rt.notifier.Send(context.WithoutCancel(ctx), ev)
	case snap.Stage == StageSkipped:
		dropWork(workDir, snap)
		log.Info("skipped", "label", snap.Label)
		ev := m.event(job, "skipped")
		ev.Error = snap.Message
		job.rt.notifier.Send(context.WithoutCancel(ctx), ev)
	}
	// Meanwhile a person may have chosen what to do with a file.
	if now := job.Snapshot(); now.Stage == snap.Stage {
		snap.Outputs, snap.Warnings = now.Outputs, now.Warnings
	}
	if err := m.deps.Store.AppendHistory(historyRecord(snap)); err != nil {
		log.Warn("write history", "err", err)
	}

	_ = d.Lock(false)
	already := false
	job.set(func(j *Job) { // the watcher may have got there first
		already = j.Ejected
		j.ejectPending = false
	})
	if already {
		return true
	}
	// A cancel is a person at the web UI, usually about to change settings
	// and rescan, so the disc stays in. Failures eject for the next disc.
	eject := (snap.Stage == StageDone || snap.Stage == StageReview || snap.Stage == StageSkipped) && cfg.Eject.OnSuccess ||
		snap.Stage == StageFailed && cfg.Eject.OnFailure
	if eject {
		if err := d.Eject(); err != nil {
			log.Warn("eject", "err", err)
			job.set(func(j *Job) { j.ejectPending = true }) // for when the drive is back
			if snap.Fingerprint != "" {
				m.leaveAlone(job)
			}
			return false
		}
		log.Info("ejected", "stage", snap.Stage)
		m.driveRetryOver(job, true)
		job.rt.notifier.Send(context.WithoutCancel(ctx), m.readyEvent(job))
	}
	return eject
}

// dropWork deletes the workspace of a disc that is not ripped after all. What
// an earlier job ripped stays, and so does what this one did before its disc
// was taken out.
func dropWork(dir string, s Job) {
	st, ok := readResumeState(dir)
	if ok && len(st.Titles) > 0 && (st.JobID != s.ID || s.removed) {
		return
	}
	_ = os.RemoveAll(dir)
}

// countDisc remembers a disc as ripped, and where its season goes on, once.
func (m *Manager) countDisc(job *Job) {
	var counted, carriedOn, ahead, left bool
	job.set(func(j *Job) {
		counted, j.counted, carriedOn, ahead, left = j.counted, true, j.carriedOn, j.ahead, j.reripLeft
	})
	if counted {
		return
	}
	s := job.Snapshot()
	var outs []string
	for _, o := range s.Outputs {
		outs = append(outs, o.Path)
	}
	if err := m.deps.Store.MarkDisc(store.DiscRecord{Fingerprint: s.Fingerprint, Label: s.Label, Title: displayTitleSnap(s), Outputs: outs}); err != nil {
		m.log.Warn("record disc", "job", s.ID, "err", err)
	}
	if ahead && left {
		return // it keeps its episodes until it is ripped again
	}
	if ahead { // unless a person has set the season to another episode since
		if _, err := m.deps.Store.SettleAhead(s.Fingerprint); err != nil {
			m.log.Warn("record series progress", "job", s.ID, "err", err)
		}
		return
	}
	// Without its drive or carried on, later discs of the season may be done
	// already.
	m.countEpisodes(s, carriedOn || m.finishingJob(job))
}

// countEpisodes remembers where a disc's season goes on; with onlyLater, not
// if that is behind what is known.
func (m *Manager) countEpisodes(s Job, onlyLater bool) {
	if s.Selection == nil || s.Selection.Kind != metadata.KindTV || s.Selection.NextEpisode <= 0 || s.Identity == nil {
		return
	}
	count := m.deps.Store.SetNextEpisode
	if onlyLater {
		count = m.deps.Store.Advance
	}
	if err := count(seriesKey(s.Identity), s.Identity.Season, s.Selection.NextEpisode, s.Identity.Disc); err != nil {
		m.log.Warn("record series progress", "job", s.ID, "err", err)
	}
}

type historyEntry struct {
	ID           string              `json:"id"`
	Drive        string              `json:"drive"`
	Label        string              `json:"label"`
	Fingerprint  string              `json:"fingerprint,omitempty"`
	DiscType     string              `json:"disc_type,omitempty"`
	Contribute   bool                `json:"contribute,omitempty"`
	Labels       []TitleLabel        `json:"labels,omitempty"`
	Part         *DiscPart           `json:"part,omitempty"`
	Backup       *Output             `json:"backup,omitempty"`
	CatalogDisc  *CatalogDisc        `json:"catalog_disc,omitempty"`
	Title        string              `json:"title"`
	Kind         string              `json:"kind"`
	Stage        Stage               `json:"stage"`
	Error        string              `json:"error,omitempty"`
	Outputs      []Output            `json:"outputs,omitempty"`
	StartedAt    time.Time           `json:"started_at"`
	FinishedAt   time.Time           `json:"finished_at"`
	Elapsed      string              `json:"elapsed"`
	Identity     *metadata.Identity  `json:"identity,omitempty"`
	Selection    *selector.Selection `json:"selection,omitempty"`
	Titles       []TitleSummary      `json:"titles,omitempty"`
	Catalog      string              `json:"catalog,omitempty"`
	Matched      int                 `json:"catalog_matched,omitempty"`
	Compared     int                 `json:"catalog_compared,omitempty"`
	Hash         string              `json:"content_hash,omitempty"`
	HashOK       bool                `json:"hash_matched,omitempty"`
	Verification string              `json:"verification,omitempty"`
	Warnings     []string            `json:"warnings,omitempty"`
	Renumbered   bool                `json:"renumbered,omitempty"`
}

func historyRecord(s Job) historyEntry {
	h := historyEntry{ID: s.ID, Drive: s.Drive, Label: s.Label, Fingerprint: s.Fingerprint, DiscType: s.DiscType, Contribute: s.Contribute, Labels: s.Labels, Part: s.Part, Backup: s.Backup, CatalogDisc: s.CatalogDisc, Title: displayTitleSnap(s), Stage: s.Stage, Error: s.Error, Outputs: s.Outputs,
		StartedAt: s.StartedAt, FinishedAt: s.FinishedAt, Elapsed: s.Elapsed, Identity: s.Identity, Selection: s.Selection, Titles: s.Titles,
		Catalog: s.Catalog, Matched: s.CatalogMatched, Compared: s.CatalogCompared, Hash: s.ContentHash, HashOK: s.HashMatched,
		Verification: s.Verification, Warnings: s.Warnings, Renumbered: s.Renumbered}
	if s.Identity != nil {
		h.Kind = string(s.Identity.Kind)
	}
	return h
}

func displayTitle(j *Job) string { return displayTitleSnap(j.Snapshot()) }

func displayTitleSnap(s Job) string {
	if s.Identity != nil && s.Identity.Identified() {
		t := s.Identity.Title
		if s.Identity.Kind == metadata.KindTV && s.Identity.Season > 0 {
			t += fmt.Sprintf(" S%02d", s.Identity.Season)
			if s.Identity.Disc > 0 {
				t += fmt.Sprintf(" D%d", s.Identity.Disc)
			}
		} else if s.Identity.Year > 0 {
			t += fmt.Sprintf(" (%d)", s.Identity.Year)
		}
		return t
	}
	if s.Label != "" {
		return s.Label
	}
	return "unknown disc"
}

func seriesKey(id *metadata.Identity) string {
	if id.TMDBID > 0 {
		return fmt.Sprintf("tmdb:%d", id.TMDBID)
	}
	return id.Title
}

// scanIdentifySelect runs the three decision stages and fills the job.
func (m *Manager) scanIdentifySelect(ctx context.Context, job *Job) (*makemkv.Disc, *selector.Selection, error) {
	cfg := job.rt.cfg
	log := m.log.With("drive", job.Drive, "job", job.ID)

	// 1. Scan.
	job.setStage(StageScanning, "scanning disc")
	var disc *makemkv.Disc
	var err error
	for attempt := 1; ; attempt++ {
		disc, err = job.rt.mk.Info(ctx, job.Drive)
		if err == nil {
			break
		}
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		log.Warn("scan failed", "try", attempt, "err", err)
		job.logf("scan failed: %v", err)
		if attempt > cfg.MakeMKV.Retries || !m.waitToRetry(ctx, job, scanRetryWait, false) {
			break
		}
		job.logf("scan retry %d", attempt)
	}
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	if err != nil {
		return nil, nil, readError{fmt.Errorf("scan: %w", err)}
	}
	label := disc.Label()
	if label == "" {
		label = job.Snapshot().Label
	}
	job.set(func(j *Job) {
		j.Label = label
		j.DiscType = disc.Type
		j.Titles = summarize(disc)
	})
	if data, err := json.Marshal(disc); err == nil && !job.Snapshot().DryRun {
		if err := m.deps.Store.SaveScan(job.ID, data); err != nil {
			log.Warn("save disc scan", "err", err)
		}
	}
	job.logf("%s, %d titles", disc.Type, len(disc.Titles))
	for _, t := range disc.Titles {
		job.logf("  title %d: %s, %d chapters, %d audio, %d subs, %s", t.ID, t.Duration.Round(time.Second), t.Chapters, t.AudioCount(), t.SubtitleCount(), t.Size)
	}

	m.hashDisc(job)

	// 2. Identify.
	job.setStage(StageIdentifying, "identifying "+label)
	hint := metadata.ParseLabel(applyOverride(cfg, label))
	job.logf("label %q → query %q year=%d season=%d disc=%d", label, hint.Query, hint.Year, hint.Season, hint.Disc)
	var id *metadata.Identity
	confirmed, isConfirmed := m.deps.Store.DiscMatch(job.Fingerprint)
	if !isConfirmed {
		if sel := job.identifiedBefore(disc); sel != nil {
			job.logf("identified before: %s, %d title(s)", displayTitle(job), len(sel.Picks))
			return disc, sel, nil
		}
	}
	if isConfirmed {
		id = confirmedIdentity(confirmed, hint)
		job.logf("title confirmed manually on %s", confirmed.ConfirmedAt.Format("2 Jan 2006"))
	} else {
		ictx, icancel := context.WithTimeout(ctx, maxDur(cfg.Metadata.Timeout.D()*4, time.Minute))
		id, err = job.rt.provider.Identify(ictx, hint, discHints(job, disc))
		icancel()
		if err != nil {
			log.Warn("identify", "err", err)
			job.logf("lookup failed: %v (continuing unidentified)", err)
		}
	}
	if id == nil {
		id = &metadata.Identity{Kind: metadata.KindUnknown, Hint: hint}
	}
	if id.Hint.Raw != "" {
		hint = id.Hint // what the lookup made of the label
	}
	// A label that says nothing ("BD_ROM"): the disc's content still can.
	var byHash *discdb.Match
	if !id.Identified() {
		if hid, hm := m.identifyByHash(ctx, job, disc, hint); hid != nil {
			id, byHash = hid, hm
		}
	}
	if id.Season == 0 && hint.Season > 0 {
		id.Season = hint.Season
	}
	if id.Disc == 0 {
		id.Disc = hint.Disc
	}
	if id.Identified() {
		job.logf("identified: %s %s (%d) [%s %.2f]", id.Kind, id.Title, id.Year, id.Source, id.Confidence)
	} else {
		job.logf("not identified")
	}
	job.set(func(j *Job) { j.Identity = id })

	// 3. Select.
	job.setStage(StageSelecting, "selecting titles")
	opts := m.selectOptions(cfg, job.Fingerprint, id)
	var sel *selector.Selection
	if labels := labelsOf(confirmed); isConfirmed && confirmed.Rerip && len(labels) > 0 {
		// Every title as it was labeled in the review, extras included.
		dec := LabelDecision{Action: "rip", Labels: labels, Identity: editOf(confirmed)}
		if err = m.labelSelection(job, disc, dec); err == nil {
			s := job.Snapshot()
			id, sel = s.Identity, s.Selection
		}
	} else if isConfirmed && len(confirmed.Episodes) > 0 {
		sel, err = selector.SelectFromCatalog(disc, id, confirmedEntries(confirmed), "Confirmed", cfg.Selection.EpisodeVersion)
	} else if entries, source := m.catalogEntries(ctx, job, disc, id, byHash); entries != nil {
		sel, err = selector.SelectFromCatalog(disc, id, entries, source, cfg.Selection.EpisodeVersion)
		adoptCatalogSeason(job, id, sel)
	} else {
		sel, err = selector.Select(disc, id, opts)
	}
	if sel != nil {
		var said *store.DiscMatch
		if isConfirmed {
			said = &confirmed
		}
		findEdition(disc, id, sel, hint, job.Snapshot().CatalogDisc, said)
		job.set(func(j *Job) { j.Selection = sel })
		if e := jobEdition(job.Snapshot()); e != "" {
			job.logf("edition: %s", e)
		}
		if part := m.detectPart(job, id, sel, said); part != nil {
			job.set(func(j *Job) { j.Part = part })
			job.logf("disc %d of %d", part.Number, part.Total)
		}
		for _, p := range sel.Picks {
			if p.Episode > 0 {
				job.logf("pick title %d → S%02dE%02d %s (%s)", p.Title.ID, p.Season, p.Episode, p.EpisodeTitle, p.Reason)
			} else {
				job.logf("pick title %d (%s)", p.Title.ID, p.Reason)
			}
		}
		for _, s := range sel.Skipped {
			job.logf("skip title %d (%s): %s", s.TitleID, s.Duration.Round(time.Second), s.Reason)
		}
		for _, n := range sel.Notes {
			job.logf("note: %s", n)
		}
	}
	if err != nil {
		return disc, sel, err
	}
	return disc, sel, nil
}

// discHints are the facts of a disc that help to identify it.
func discHints(job *Job, disc *makemkv.Disc) metadata.DiscHints {
	h := selector.DiscHints(disc)
	first := 1996 // no disc of its kind is older
	if strings.Contains(strings.ToLower(disc.Type), "blu-ray") {
		first = 2006
	}
	job.mu.Lock()
	defer job.mu.Unlock()
	for _, f := range job.discFiles {
		if plausibleDate(f.Modified) && f.Modified.Year() >= first {
			h.Year = max(h.Year, f.Modified.Year())
		}
	}
	return h
}

func applyOverride(cfg *config.Config, label string) string {
	for k, v := range cfg.Metadata.LabelOverrides {
		if strings.EqualFold(strings.TrimSpace(k), strings.TrimSpace(label)) {
			return v
		}
	}
	return label
}

func maxDur(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}

func (m *Manager) ripPick(ctx context.Context, job *Job, disc *makemkv.Disc, pick selector.Pick, workDir string, idx, total int) (string, error) {
	cfg := job.rt.cfg
	what := fmt.Sprintf("title %d", pick.Title.ID)
	if pick.Episode > 0 {
		what = fmt.Sprintf("S%02dE%02d", pick.Season, pick.Episode)
	}
	msg := fmt.Sprintf("ripping %s", what)
	if total > 1 {
		msg = fmt.Sprintf("ripping %d/%d: %s", idx+1, total, what)
	}
	job.setStage(StageRipping, msg)
	job.logf("rip title %d (%s)", pick.Title.ID, pick.Title.Duration.Round(time.Second))

	// Each title gets its own folder so MakeMKV's output name cannot collide.
	dir := filepath.Join(workDir, fmt.Sprintf("t%02d", pick.Title.ID))
	// An interrupted earlier attempt may have left a partial file here.
	_ = os.RemoveAll(dir)
	defer job.watchRip(dir, pick.Title.ID)()
	job.startReading()
	var lastErr error
	for attempt := 1; ; attempt++ {
		var plog progressLog
		// MakeMKV runs a short analysis phase before "Saving to MKV file";
		// only the save moves the title's bytes, so only it is metered.
		var rate meter
		saving := false
		file, err := job.rt.mk.Rip(ctx, job.Drive, pick.Title, dir, func(p makemkv.Progress) {
			if p.Task != "" {
				saving = strings.Contains(strings.ToLower(p.Task), "sav")
				rate.reset()
			}
			var eta time.Duration
			if saving && p.Percent >= 0 && pick.Title.SizeBytes > 0 {
				done := int64(float64(pick.Title.SizeBytes) * p.Percent / 100)
				_, eta = job.track(&rate, "rip", pickName(pick), done, pick.Title.SizeBytes)
			}
			job.set(func(j *Job) {
				if p.Percent >= 0 {
					j.Progress = p.Percent
					j.Overall = (float64(idx) + p.Percent/100) / float64(total) * 100
					switch {
					case eta > 0:
						j.ETA = eta.String()
					case p.Remaining > 0:
						j.ETA = p.Remaining.Round(time.Second).String()
					}
				}
				if p.Task != "" {
					j.Message = msg + " · " + p.Task
				}
			})
			if plog.due(p) {
				m.log.Info("rip progress", "drive", job.Drive, "job", job.ID, "pct", int(p.Percent), "eta", p.Remaining.Round(time.Second))
			}
		})
		job.untrack("rip")
		if err == nil {
			job.logf("ripped %s", filepath.Base(file))
			return file, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			job.logf("rip failed: %v", err)
			return "", ctx.Err()
		}
		m.log.Warn("rip failed", "drive", job.Drive, "job", job.ID, "title", pick.Title.ID, "try", attempt, "err", err)
		job.logf("rip failed: %v", err)
		if attempt > cfg.MakeMKV.Retries || !m.waitToRetry(ctx, job, ripRetryWait, true) {
			break
		}
		job.logf("rip retry %d", attempt)
		_ = os.RemoveAll(dir)
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return "", readError{fmt.Errorf("rip title %d: %w", pick.Title.ID, lastErr)}
}

// How long a failed read of the disc waits before it is tried again.
var (
	scanRetryWait = 5 * time.Second
	ripRetryWait  = 10 * time.Second
)

// progressLog throttles rip progress logging to one line per 10 points.
// MakeMKV reports each phase of a rip (analysis, then saving) from 0 to 100,
// so the threshold starts over when a new phase begins or the percentage
// drops; otherwise the analysis phase reaching 100 silences the whole save.
type progressLog struct {
	last    float64
	started bool
}

func (l *progressLog) due(p makemkv.Progress) bool {
	if p.Task != "" {
		l.started = false
	}
	if p.Percent < 0 {
		return false
	}
	if !l.started || p.Percent < l.last || p.Percent-l.last >= 10 {
		l.last, l.started = p.Percent, true
		return true
	}
	return false
}

// pickName names a pick in progress messages: "S01E03" for an episode,
// "title 2" otherwise.
func pickName(p selector.Pick) string {
	if p.Episode > 0 {
		return fmt.Sprintf("S%02dE%02d", p.Season, p.Episode)
	}
	return fmt.Sprintf("title %d", p.Title.ID)
}

// extraLabel is how a bonus title is shown: "Trailer: Teaser".
func extraLabel(p selector.Pick) string {
	name := p.ExtraName
	if name == "" {
		name = fmt.Sprintf("Title %d", p.Title.ID)
	}
	return strings.TrimSuffix(p.Extra, "s") + ": " + name
}

// copyTitle post-processes a ripped title, copies it to the library and
// records that. A title an earlier attempt has processed is only copied.
func (m *Manager) copyTitle(ctx context.Context, job *Job, rs *resume, disc *makemkv.Disc, pick selector.Pick, file string) error {
	id := pick.Title.ID
	rippedAs := rs.rippedAs(id, file)
	if !rs.processed(id) {
		var err error
		if file, err = m.postProcess(ctx, job, rs, pick, file); err != nil {
			return err
		}
	}
	job.processed(id)
	out, err := m.deliver(ctx, job, disc, pick, file)
	if err != nil {
		return err
	}
	out.RippedAs = rippedAs
	job.set(func(j *Job) {
		for k := range j.Outputs {
			if j.Outputs[k].Path == out.Path {
				j.Outputs[k].RippedAs = out.RippedAs
			}
		}
	})
	if err := rs.markDelivered(id, out); err != nil {
		m.log.Warn("resume state", "job", job.ID, "err", err)
	}
	return nil
}

func (m *Manager) postProcess(ctx context.Context, job *Job, rs *resume, pick selector.Pick, file string) (string, error) {
	cfg := job.rt.cfg
	if cfg.PostProcess.Mode == "none" {
		return file, nil
	}
	if err := m.waitToRewrite(ctx, job, pick, file); err != nil {
		return "", err
	}
	job.stepStage(StagePostProcess, "remuxing "+pickName(pick))
	var rate meter
	defer job.untrack("remux")
	opts := postOptions(cfg)
	opts.Logger = m.log
	opts.Progress = func(done, total int64) {
		job.track(&rate, "remux", pickName(pick), done, total)
	}
	opts.Written = func(output string) {
		if err := rs.markProcessed(pick.Title.ID, output); err != nil {
			m.log.Warn("resume state", "job", job.ID, "err", err)
		}
	}
	res, err := postprocess.Run(ctx, file, mkvTitle(job, pick), opts)
	if err != nil {
		return "", fmt.Errorf("postprocess: %w", err)
	}
	if res.Skipped {
		job.logf("postprocess skipped: %s", res.Reason)
	} else {
		job.logf("postprocess with %s", res.Tool)
	}
	return res.Output, nil
}

func postOptions(cfg *config.Config) postprocess.Options {
	return postprocess.Options{
		Mode:          cfg.PostProcess.Mode,
		Tool:          cfg.PostProcess.Tool,
		Languages:     cfg.Selection.Languages,
		SetTitle:      cfg.PostProcess.SetTitle,
		CustomCommand: cfg.PostProcess.CustomCommand,
		CustomExt:     cfg.PostProcess.CustomExt,
		Timeout:       cfg.PostProcess.Timeout.D(),
	}
}

func mkvTitle(job *Job, pick selector.Pick) string {
	s := job.Snapshot()
	if s.Identity == nil || !s.Identity.Identified() {
		return ""
	}
	if pick.Extra != "" {
		return extraLabel(pick)
	}
	if s.Identity.Kind == metadata.KindTV && pick.Episode > 0 {
		t := fmt.Sprintf("%s S%02dE%02d", s.Identity.Title, pick.Season, pick.Episode)
		if pick.EpisodeTitle != "" {
			t += " " + pick.EpisodeTitle
		}
		return t
	}
	if s.Identity.Year > 0 {
		return fmt.Sprintf("%s (%d)", s.Identity.Title, s.Identity.Year)
	}
	return s.Identity.Title
}

const waitingForCopy = "waiting to copy"

func (m *Manager) deliver(ctx context.Context, job *Job, disc *makemkv.Disc, pick selector.Pick, file string) (Output, error) {
	cfg := job.rt.cfg
	select {
	case m.deliverSlot <- struct{}{}:
	default:
		job.stepStage(StageDelivering, waitingForCopy)
		job.set(func(j *Job) { j.copyWaiting = true })
		defer job.set(func(j *Job) { j.copyWaiting = false })
		select {
		case m.deliverSlot <- struct{}{}:
		case <-ctx.Done():
			return Output{}, ctx.Err()
		}
		job.set(func(j *Job) { j.copyWaiting = false })
	}
	defer func() { <-m.deliverSlot }()
	job.stepStage(StageDelivering, "copying "+pickName(pick)+" to library")
	dest, err := destPath(cfg, job.rt, job.Snapshot(), pick, filepath.Ext(file), disc.IsBluray())
	if err != nil {
		return Output{}, err
	}
	plain := dest
	free := func() string {
		if cfg.Output.Overwrite && !m.beingImported(plain) {
			return plain
		}
		return uniquePath(plain)
	}
	var record *resume
	job.set(func(j *Job) { record = j.record })
	if record != nil { // a copy that was cut off may have had another name
		if was := record.cutOff(pick.Title.ID); was != "" {
			_ = os.Remove(was + ".part")
		}
	}
	out := Output{TitleID: pick.Title.ID, Duration: pick.Title.Duration, Extra: pick.Extra}
	var rate meter
	place := func(from string, size int64) (string, error) {
		namesMu.Lock()
		defer namesMu.Unlock()
		out.Path, out.Size = free(), size
		if record != nil { // a crash from here on does not lose the file
			if err := record.markPlaced(out.TitleID, out, from != file); err != nil {
				m.log.Warn("resume state", "job", job.ID, "err", err)
			}
		}
		return out.Path, os.Rename(from, out.Path)
	}
	var size int64
	for try := 1; ; try++ {
		dest = free()
		if err := mkdirAll(filepath.Dir(dest), os.FileMode(cfg.Output.DirMode)); err != nil {
			return Output{}, fmt.Errorf("create %s: %w", filepath.Dir(dest), err)
		}
		dest, size, err = moveFileAs(ctx, file, dest, os.FileMode(cfg.Output.FileMode), place, func(done, total int64) {
			job.track(&rate, "copy", pickName(pick), done, total)
		})
		// The folder is gone again when the last file in it was moved away
		// meanwhile, by a corrected title or an import.
		if try == 3 || !errors.Is(err, os.ErrNotExist) {
			break
		}
	}
	job.untrack("copy")
	if err != nil {
		return Output{}, fmt.Errorf("deliver %s: %w", dest, err)
	}
	job.logf("delivered %s (%.2f GB)", dest, float64(size)/1e9)
	job.set(func(j *Job) { j.Outputs = append(j.Outputs, out) })
	return out, nil
}

func resolutionName(videoSize string) string {
	// MakeMKV reports "1920x1080", "3840x2160", "720x480" ...
	_, h, ok := strings.Cut(videoSize, "x")
	if !ok {
		return ""
	}
	switch {
	case strings.HasPrefix(h, "2160"):
		return "2160p"
	case strings.HasPrefix(h, "1080"):
		return "1080p"
	case strings.HasPrefix(h, "720"):
		return "720p"
	case h == "576" || h == "480":
		return h + "p"
	}
	return ""
}

func uniquePath(p string) string {
	if _, err := os.Stat(p); errors.Is(err, os.ErrNotExist) {
		return p
	}
	ext := filepath.Ext(p)
	base := strings.TrimSuffix(p, ext)
	for i := 2; i < 1000; i++ {
		c := fmt.Sprintf("%s (%d)%s", base, i, ext)
		if _, err := os.Stat(c); errors.Is(err, os.ErrNotExist) {
			return c
		}
	}
	return p
}

// moveFile renames when possible, otherwise copies through a temp name,
// verifies the size and removes the source. Returns the final size.
func moveFile(ctx context.Context, src, dst string, mode os.FileMode, progress func(done, total int64)) (int64, error) {
	_, size, err := moveFileAs(ctx, src, dst, mode, func(from string, _ int64) (string, error) { return dst, os.Rename(from, dst) }, progress)
	return size, err
}

// moveFileAs is moveFile with place to give the finished file, from, its name,
// which it returns also when that failed. dst is the name that is expected.
func moveFileAs(ctx context.Context, src, dst string, mode os.FileMode, place func(from string, size int64) (string, error), progress func(done, total int64)) (string, int64, error) {
	st, err := os.Stat(src)
	if err != nil {
		return dst, 0, err
	}
	// Rename when the workspace and library share a filesystem. Any failure,
	// EXDEV or otherwise (network filesystems reject renames for odd reasons),
	// falls back to a verified copy.
	dst, err = place(src, st.Size())
	if err == nil {
		_ = os.Chmod(dst, mode)
		return dst, st.Size(), nil
	}
	tmp := dst + ".part"
	in, err := os.Open(src)
	if err != nil {
		return dst, 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return dst, 0, err
	}
	n, err := copyCtx(ctx, &syncingWriter{f: out}, in, func(done int64) {
		if progress != nil {
			progress(done, st.Size())
		}
	})
	if err == nil {
		err = out.Sync()
	}
	if err != nil {
		abandon(out, tmp)
		return dst, 0, err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return dst, 0, err
	}
	if n != st.Size() {
		_ = os.Remove(tmp)
		return dst, 0, fmt.Errorf("copied %d of %d bytes", n, st.Size())
	}
	path, err := place(tmp, n)
	if err != nil {
		_ = os.Remove(tmp)
		return dst, 0, err
	}
	_ = os.Chmod(path, mode) // the umask applied when it was created
	_ = os.Remove(src)
	return path, n, nil
}

// copySyncEvery bounds what a copy leaves in the kernel's write cache. Left
// alone, Linux caches gigabytes for a slow share: the progress bar runs ahead
// of the network, anything else touching the share waits behind it, and the
// process cannot exit until it has drained.
const copySyncEvery = 64 << 20

type syncingWriter struct {
	f     *os.File
	dirty int64
}

func (w *syncingWriter) Write(p []byte) (int, error) {
	n, err := w.f.Write(p)
	w.dirty += int64(n)
	if err == nil && w.dirty >= copySyncEvery {
		w.dirty = 0
		err = w.f.Sync()
	}
	return n, err
}

// abandonWait is how long a stopped copy waits for its file to close.
var abandonWait = 3 * time.Second

// abandon closes and removes a copy that stopped, without waiting on a slow
// share for long: closing flushes what is cached. A leftover .part is
// overwritten by the next attempt.
func abandon(f *os.File, tmp string) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = f.Close()
		_ = os.Remove(tmp)
	}()
	select {
	case <-done:
	case <-time.After(abandonWait):
	}
}

// mkdirAll creates dir and its missing parents with exactly mode: the
// service's umask (usually 022) would otherwise take away the group write
// that output.dir_mode asks for.
func mkdirAll(dir string, mode os.FileMode) error {
	var missing []string
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		if _, err := os.Stat(d); err == nil {
			break
		}
		missing = append(missing, d)
		if filepath.Dir(d) == d {
			break
		}
	}
	if err := os.MkdirAll(dir, mode); err != nil {
		return err
	}
	for _, d := range missing {
		_ = os.Chmod(d, mode)
	}
	return nil
}

// copyCtx copies until EOF or cancellation, reporting the running total
// about twice a second.
func copyCtx(ctx context.Context, dst io.Writer, src io.Reader, progress func(done int64)) (int64, error) {
	buf := make([]byte, 4<<20)
	var total int64
	var last time.Time
	for {
		if progress != nil && time.Since(last) >= 500*time.Millisecond {
			progress(total)
			last = time.Now()
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, rerr := src.Read(buf)
		if n > 0 {
			w, werr := dst.Write(buf[:n])
			total += int64(w)
			if werr != nil {
				return total, werr
			}
		}
		if rerr == io.EOF {
			return total, nil
		}
		if rerr != nil {
			return total, rerr
		}
	}
}

// event fills in what every notification about a job carries: the title,
// the drive, how the disc was matched and what is being ripped.
func (m *Manager) event(job *Job, typ string) notify.Event {
	s := job.Snapshot()
	ev := notify.Event{Type: typ, JobID: s.ID, Drive: s.Drive, DriveName: drive.Model(s.Drive), Label: s.Label, Title: displayTitleSnap(s), Warnings: s.Warnings}
	if typ == "started" || typ == "done" || typ == "part" || typ == "review" {
		ev.TitleFixable = m.titleProblem(s) == nil
	}
	ev.Match, ev.Panel = verification(s), display(s)
	if s.Selection != nil {
		for _, p := range s.Selection.Picks {
			switch {
			case p.Episode > 0 && p.EpisodeEnd > p.Episode:
				ev.Items = append(ev.Items, strings.TrimSpace(fmt.Sprintf("S%02dE%02d-E%02d %s", p.Season, p.Episode, p.EpisodeEnd, p.EpisodeTitle)))
			case p.Episode > 0:
				ev.Items = append(ev.Items, strings.TrimSpace(fmt.Sprintf("S%02dE%02d %s", p.Season, p.Episode, p.EpisodeTitle)))
			case p.Extra != "":
				ev.Items = append(ev.Items, extraLabel(p))
			default:
				name := fmt.Sprintf("Title %d", p.Title.ID)
				if p.Edition != "" {
					name = p.Edition
				}
				ev.Items = append(ev.Items, fmt.Sprintf("%s (%s)", name, p.Title.Duration.Round(time.Minute)))
			}
		}
	}
	return ev
}

// TestNotify sends a test message to every configured target.
func (m *Manager) TestNotify(ctx context.Context) error {
	return m.rt.Load().notifier.Test(ctx)
}

// verification says, for people, how far the titles of a disc can be
// trusted: checked title by title against TheDiscDB, or only chosen by
// length after the disc was identified, or not identified at all.
func verification(s Job) string {
	id := s.Identity
	if id == nil {
		return ""
	}
	if id.Source == sourceManual {
		return "✅ Confirmed manually"
	}
	if !id.Identified() {
		label := s.Label
		if label == "" {
			label = "none"
		}
		return fmt.Sprintf("⚠️ Not identified (label: %s)", label)
	}
	if s.Catalog != "" {
		catalog := strings.TrimSuffix(strings.TrimPrefix(s.Catalog, "TheDiscDB ("), ")")
		if s.HashMatched {
			return fmt.Sprintf("✅ TheDiscDB: exact match, %s", catalog)
		}
		if s.CatalogMatched > 0 && s.CatalogMatched == s.CatalogCompared {
			return fmt.Sprintf("✅ TheDiscDB: all %d titles match %s", s.CatalogMatched, catalog)
		}
		return fmt.Sprintf("☑️ TheDiscDB: %d of %d titles match %s", s.CatalogMatched, s.CatalogCompared, catalog)
	}
	name := id.Title
	if id.Year > 0 {
		name = fmt.Sprintf("%s (%d)", id.Title, id.Year)
	}
	how := "titles selected by length"
	if s.Selection != nil && len(s.Selection.Picks) > 0 && s.Selection.Picks[0].Episode > 0 {
		p := s.Selection.Picks[0]
		how = fmt.Sprintf("episodes numbered from S%02dE%02d", p.Season, p.Episode)
	}
	return fmt.Sprintf("⚠️ Unverified: %s (%s), %s", name, sourceName(id.Source), how)
}

func sourceName(src string) string {
	switch strings.ToLower(src) {
	case "sonarr":
		return "Sonarr"
	case "radarr":
		return "Radarr"
	case "tmdb":
		return "TMDB"
	case "ocr":
		return "title card"
	case "":
		return "lookup"
	}
	return src
}

// destPath is where a title is delivered: the library layout from the
// naming templates, or the Radarr/Sonarr staging folder when an app will
// import it.
func destPath(cfg *config.Config, rt *runtime, s Job, pick selector.Pick, ext string, bluray bool) (string, error) {
	vars := naming.Vars{Label: s.Label, TitleID: pick.Title.ID, Date: s.StartedAt}
	if v := pick.Title.Video(); v != nil {
		vars.Resolution = resolutionName(v.VideoSize)
	}
	if bluray {
		vars.Source = "bluray"
	} else {
		vars.Source = "dvd"
	}
	var tmpl, sub string
	tag := false // the edition goes at the end of the name
	switch {
	case s.Identity != nil && s.Identity.Kind == metadata.KindMovie && s.Identity.Identified():
		tmpl, sub = cfg.Output.MovieTemplate, cfg.Output.MoviesSubdir
		vars.Title, vars.Year, vars.Edition = s.Identity.Title, s.Identity.Year, metadata.CleanEdition(pick.Edition)
		tag = !strings.Contains(tmpl, "{edition}")
	case s.Identity != nil && s.Identity.Kind == metadata.KindTV && s.Identity.Identified():
		tmpl, sub = cfg.Output.TVTemplate, cfg.Output.TVSubdir
		vars.Series, vars.Title, vars.Year = s.Identity.Title, s.Identity.Title, s.Identity.Year
		vars.Season, vars.Episode, vars.EpisodeEnd, vars.EpisodeTitle = pick.Season, pick.Episode, pick.EpisodeEnd, pick.EpisodeTitle
	default:
		tmpl, sub = cfg.Output.UnknownTemplate, cfg.Output.UnidentifiedDir
		vars.Title = s.Label
		if vars.Label == "" {
			vars.Label = "disc"
		}
		if pick.Episode > 0 { // unidentified TV set
			tmpl = "{label} {date}/{label} - S{season:02}E{episode:02}.mkv"
			vars.Season, vars.Episode, vars.EpisodeEnd = pick.Season, pick.Episode, pick.EpisodeEnd
		}
	}
	if pick.Extra != "" && pick.Episode == 0 && s.Identity != nil && s.Identity.Kind == metadata.KindTV {
		vars.Season, vars.Episode = 1, 1 // only the show's folder is used
	}
	rel, err := naming.Render(tmpl, vars)
	if err != nil {
		return "", err
	}
	if ext != "" && !strings.EqualFold(filepath.Ext(rel), ext) {
		rel = strings.TrimSuffix(rel, filepath.Ext(rel)) + ext
	}
	if tag && pick.Extra == "" {
		rel = tagEdition(rel, pick.Edition)
	}
	if pick.Extra != "" {
		// Next to the feature, in the folder Plex and Jellyfin read: the
		// movie's folder, or the show's (the first folder of its path).
		name := pick.ExtraName
		if name == "" {
			name = fmt.Sprintf("Title %d", pick.Title.ID)
		}
		item := filepath.Dir(rel)
		if s.Identity != nil && s.Identity.Kind == metadata.KindTV {
			item = strings.SplitN(filepath.ToSlash(rel), "/", 2)[0]
		}
		rel = filepath.Join(item, pick.Extra, naming.Sanitize(name)+ext)
		if rt.arrFor(s.Identity) != nil {
			// Kept apart from what Radarr/Sonarr import (they would take
			// a bonus video for the feature) and placed after the import.
			return filepath.Join(cfg.Output.Path, cfg.Arr.StagingSubdir, extrasSubdir, filepath.Base(s.ID), rel), nil
		}
		return filepath.Join(cfg.Output.Path, sub, rel), nil
	}
	if s.Part.open() && s.Identity.Identified() && s.Identity.Kind == metadata.KindMovie {
		return partPath(cfg, s.Identity, s.Part.Number, filepath.Ext(rel)), nil
	}
	if rt.arrFor(s.Identity) != nil || maybeHalf(s, cfg) {
		// Radarr/Sonarr will move it into their own library layout, or a
		// person has to look at it before it goes into the library.
		sub = cfg.Arr.StagingSubdir
	}
	return filepath.Join(cfg.Output.Path, sub, rel), nil
}

// extrasSubdir, under the staging folder, holds extras until Radarr/Sonarr
// have imported the feature they go with.
const extrasSubdir = "_extras"

// hashDisc computes the disc's TheDiscDB content hash from its file
// inventory, read straight from the device's UDF filesystem. It runs after
// MakeMKV's scan so the two never read the drive at once; a failure only
// means the hash is not available.
func (m *Manager) hashDisc(job *Job) {
	list := m.deps.DiscFiles
	if list == nil {
		list = udf.ListDevice
	}
	type result struct {
		files []udf.File
		hash  string
		err   error
	}
	done := make(chan result, 1)
	go func() {
		files, err := list(job.Drive)
		if err != nil {
			done <- result{err: err}
			return
		}
		h, err := udf.ContentHash(files)
		done <- result{files, h, err}
	}()
	select {
	case r := <-done:
		if r.err != nil {
			job.logf("content hash: %v", r.err)
			return
		}
		// The inventory is kept for the disc manifest (TheDiscDB export).
		job.set(func(j *Job) { j.ContentHash, j.discFiles = r.hash, r.files })
		job.logf("content hash %s (%d files on the disc)", r.hash, len(r.files))
	case <-time.After(time.Minute):
		job.logf("content hash: the disc's file list took over a minute; skipped")
	}
}
