package pipeline

import (
	"context"
	"fmt"
	"sync"

	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/store"
)

// Once a disc is ripped and out, its job needs the drive no more: the files
// are copied to the library, which can take longer than the rip, and imported
// while the drive rips the next disc. Copies still run one at a time.

// copyApart has a job whose disc is ripped go on without its drive. rest is
// what is left to do. detach takes the job's context, which cancel ends, off
// the drive's; it reports false when that is over already. finished is closed
// when the copies are done: there is no point in waiting for the eject longer
// than that. copyApart reports whether the job goes on apart; it is then no
// longer the drive's.
func (m *Manager) copyApart(ctx context.Context, cancel func(), detach func() bool, job *Job, finished <-chan struct{}, rest func()) bool {
	if ctx.Err() != nil || !m.awaitEject(ctx, job, finished) {
		return false
	}
	service, end, err := m.startImport()
	if err != nil {
		return false
	}
	if !detach() {
		end()
		return false
	}
	stop := context.AfterFunc(service, cancel)
	carriedOn := false
	job.set(func(j *Job) {
		j.ahead, carriedOn = true, j.carriedOn
		if j.Stage != StageRipping {
			return // the copy says what it is doing
		}
		j.Stage, j.Message, j.Progress, j.ETA = StageDelivering, "copying to library", -1, ""
		for _, a := range j.Activities {
			if a.Kind == "remux" {
				j.Stage, j.Message = StagePostProcess, "remuxing "+a.Item
			}
		}
		if j.copyWaiting {
			j.Message = waitingForCopy
		}
	})
	m.keepCopy(job)
	m.countAhead(job, carriedOn)
	m.goApart(ctx, cancel, func() { stop(); end() }, job, rest)
	return true
}

// goApart frees the drive of a job and does the rest of it in the background.
func (m *Manager) goApart(ctx context.Context, cancel, end func(), job *Job, rest func()) {
	m.setFinishing(job, true)
	r := m.runnerOf(job)
	if r != nil {
		r.release(job)
	}
	go func() {
		defer end()
		defer cancel()
		defer m.setFinishing(job, false)
		defer func() {
			if r != nil {
				r.keepLast(job)
			}
		}()
		stop := make(chan struct{})
		go m.liveProgress(ctx, job, stop)
		defer func() {
			if rec := recover(); rec != nil {
				m.log.Error("job panicked", "job", job.ID, "panic", rec)
				job.set(func(j *Job) { j.Error = fmt.Sprintf("internal error: %v", rec) })
				job.setStage(StageFailed, "internal error")
			}
			close(stop)
			m.finish(ctx, ejectedDrive{path: job.Drive}, job)
		}()
		rest()
	}()
}

// keepCopy keeps a job that copies without its drive as one to carry on, with
// the title it is to get, so that a crash does not lose it (pausedRips).
func (m *Manager) keepCopy(job *Job) {
	keepMu.Lock()
	defer keepMu.Unlock()
	s := job.Snapshot()
	if s.record == nil || !s.Ejected || s.Stage.Terminal() || s.cancelled || !job.rt.cfg.Output.Resume {
		return
	}
	err := markInterrupted(s.record.dir, s)
	if err == nil {
		err = s.record.keep(s.titleChange)
	}
	if err != nil {
		m.log.Warn("save job for a restart", "job", job.ID, "err", err)
	}
}

// keepMu has a job that ends (endPause) stay ended.
var keepMu sync.Mutex

// dropCopy has a copy that a person cancelled not be carried on by the next
// start, also when it hangs in the library and the job cannot end.
func (m *Manager) dropCopy(job *Job) {
	s := job.Snapshot()
	if !m.finishingJob(job) {
		return
	}
	dir := workDir(job.rt.cfg, job)
	if st, ok := readResumeState(dir); ok && st.JobID == s.ID {
		m.endPause(dir, s.titleChange)
	}
}

// aheadMu has the last one to count a disc know the most about it.
var aheadMu sync.Mutex

// countAhead has the next disc of a season go on after this one, whose files
// are still being copied (countDisc makes that final).
func (m *Manager) countAhead(job *Job, onlyLater bool) {
	aheadMu.Lock()
	defer aheadMu.Unlock()
	s, _ := m.corrected(job.Snapshot()) // also when it is to be ripped again
	var err error
	switch {
	case s.Fingerprint == "":
		m.countEpisodes(s, onlyLater)
	case s.Selection == nil || s.Selection.Kind != metadata.KindTV || s.Selection.NextEpisode <= 0 || s.Identity == nil:
		err = m.deps.Store.UncountAhead(s.Fingerprint)
	default:
		from := 0
		for _, p := range mainPicks(s.Selection) {
			if p.Episode > 0 && (from == 0 || p.Episode < from) {
				from = p.Episode
			}
		}
		err = m.deps.Store.CountAhead(s.Fingerprint, seriesKey(s.Identity), s.Identity.Season, from, s.Selection.NextEpisode, s.Identity.Disc, onlyLater)
	}
	if err != nil {
		m.log.Warn("record series progress", "job", s.ID, "err", err)
	}
}

// recount is countAhead for a job whose title may have changed since.
func (m *Manager) recount(job *Job) {
	ahead := false
	job.set(func(j *Job) { ahead = j.ahead })
	if ahead {
		m.countAhead(job, true)
	}
}

// carryAhead is countAhead for a job whose copies are carried on. Its season
// may count it already.
func (m *Manager) carryAhead(job *Job) {
	if !m.deps.Store.CountedAhead(job.Fingerprint) {
		m.countAhead(job, true)
	}
	job.set(func(j *Job) { j.ahead = true })
}

// asCorrected is a job as it will be once a correction that waits for its
// copies is applied (applyTitleChange).
func (m *Manager) asCorrected(s Job) Job {
	if c, again := m.corrected(s); !again {
		return c
	}
	return s
}

// corrected is that job, and whether the correction needs titles that were not
// ripped: the disc is to be ripped again then, and nothing of this rip is
// imported. It does not look at the files: the library may not answer.
func (m *Manager) corrected(s Job) (c Job, again bool) {
	if s.titleChange == nil {
		return s, false
	}
	c, e := s, *s.titleChange
	c.mu, c.titleChange = &sync.Mutex{}, nil
	plan, err := m.planSwitch(s, e)
	switch {
	case err != nil:
		return s, false
	case plan != nil:
		have := map[int]bool{}
		for _, o := range mainOutputs(s.Outputs) {
			have[o.TitleID] = o.Import != "imported"
		}
		if s.Selection != nil {
			for _, p := range s.Selection.Picks {
				have[p.Title.ID] = true
			}
		}
		again = len(plan.missing(have)) > 0
		setPlan(&c, plan, e)
	default:
		if s.Selection != nil {
			sel := *s.Selection
			sel.Skipped = sel.Skipped[:len(sel.Skipped):len(sel.Skipped)] // applyEdit adds to them
			c.Selection = &sel
		}
		edit := m.fillEpisodes(s, e)
		if applyEdit(&c, &edit) != nil {
			return s, false
		}
	}
	setNextEpisode(&c)
	return c, again
}

// filmDiscs is a film's record with the discs that are not in it yet because
// they are still being ripped or copied. coming are their numbers, reading
// those of them that are still in a drive. except is the disc that asks.
func (m *Manager) filmDiscs(setID, except string) (set store.FilmSet, coming, reading []int) {
	set, _ = m.deps.Store.FilmSet(setID)
	if set.Parts == nil {
		set.Parts = map[int]store.FilmPart{}
	}
	for _, s := range m.atWork() {
		if s.titleChange != nil {
			s = m.asCorrected(s)
		}
		if !s.Part.open() || !s.Identity.Identified() || s.Identity.Kind != metadata.KindMovie || filmSetID(s.Identity) != setID || s.Fingerprint == except {
			continue
		}
		set.Total = max(set.Total, s.Part.Total)
		if _, there := set.Parts[s.Part.Number]; there {
			continue
		}
		p := store.FilmPart{JobID: s.ID, Fingerprint: s.Fingerprint, Label: s.Label}
		if main := mainPicks(s.Selection); len(main) > 0 {
			p.Duration = main[0].Title.Duration
		}
		set.Parts[s.Part.Number] = p
		coming = append(coming, s.Part.Number)
		if !s.Ejected {
			reading = append(reading, s.Part.Number)
		}
	}
	return set, coming, reading
}

// atWork are the jobs that are not over, in a drive or without one.
func (m *Manager) atWork() []Job {
	var out []Job
	for _, j := range m.jobsAtWork() {
		if s := j.Snapshot(); !s.Stage.Terminal() {
			out = append(out, s)
		}
	}
	return out
}

func (m *Manager) jobsAtWork() []*Job {
	m.mu.Lock()
	jobs := append([]*Job(nil), m.finishing...)
	runners := append([]*runner(nil), m.runners...)
	m.mu.Unlock()
	for _, r := range runners {
		j := r.current()
		if j == nil {
			continue
		}
		known := false
		for _, o := range jobs {
			known = known || o == j
		}
		if !known {
			jobs = append(jobs, j)
		}
	}
	return jobs
}
