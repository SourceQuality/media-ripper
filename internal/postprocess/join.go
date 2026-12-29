package postprocess

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// CanJoin reports whether films on several discs can be put into one file.
func CanJoin() bool { return has("mkvmerge") }

// joinTrack is a track with what must be equal for another file's track to
// continue it.
type joinTrack struct {
	ID    int
	Type  string
	Lang  string
	codec string
	shape string // picture size, or channels and sample rate
}

func (t joinTrack) key() string { return t.Type + "|" + t.codec + "|" + t.shape + "|" + t.Lang }

func (t joinTrack) String() string {
	lang := t.Lang
	if lang == "" {
		lang = "untagged"
	}
	return lang + " " + t.Type
}

func identifyForJoin(ctx context.Context, file string) ([]joinTrack, error) {
	out, err := exec.CommandContext(ctx, "mkvmerge", "-J", file).Output()
	if err != nil {
		return nil, fmt.Errorf("mkvmerge -J %s: %w", file, err)
	}
	return parseJoinTracks(out)
}

func parseJoinTracks(data []byte) ([]joinTrack, error) {
	var doc struct {
		Tracks []struct {
			ID         int    `json:"id"`
			Type       string `json:"type"`
			Properties struct {
				Codec    string  `json:"codec_id"`
				Language string  `json:"language"`
				Pixels   string  `json:"pixel_dimensions"`
				Channels int     `json:"audio_channels"`
				Rate     float64 `json:"audio_sampling_frequency"`
			} `json:"properties"`
		} `json:"tracks"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	var out []joinTrack
	for _, t := range doc.Tracks {
		j := joinTrack{ID: t.ID, Type: t.Type, Lang: t.Properties.Language, codec: t.Properties.Codec}
		switch t.Type {
		case "video":
			j.shape = t.Properties.Pixels
		case "audio":
			j.shape = fmt.Sprintf("%d/%g", t.Properties.Channels, t.Properties.Rate)
		}
		out = append(out, j)
	}
	return out, nil
}

// joinPlan says how each later file's tracks continue the first file's.
type joinPlan struct {
	keep  []map[string][]int // per file after the first: track ids by type
	links []string           // mkvmerge --append-to entries
	notes []string           // tracks that do not run through the whole film
}

// planJoin pairs the tracks of consecutive discs: same kind, codec, shape and
// language, in the order they appear. mkvmerge refuses a track it has nothing
// to append to, so those are left out and named in the notes.
func planJoin(files [][]joinTrack) (joinPlan, error) {
	var p joinPlan
	if len(files) < 2 {
		return p, errors.New("need at least two files to join")
	}
	type chain struct {
		track      joinTrack
		file, id   int // where it ends so far
		appendable bool
	}
	var chains []*chain
	for _, t := range files[0] {
		chains = append(chains, &chain{track: t, file: 0, id: t.ID, appendable: true})
	}
	for i, tracks := range files[1:] {
		n := i + 1
		used := map[*chain]bool{}
		keep := map[string][]int{}
		for _, t := range tracks {
			var to *chain
			for _, c := range chains {
				if !used[c] && c.appendable && c.track.key() == t.key() {
					to = c
					break
				}
			}
			if to == nil {
				p.notes = append(p.notes, fmt.Sprintf("%s of disc %d dropped, not on earlier discs", t, n+1))
				continue
			}
			used[to] = true
			p.links = append(p.links, fmt.Sprintf("%d:%d:%d:%d", n, t.ID, to.file, to.id))
			to.file, to.id = n, t.ID
			keep[t.Type] = append(keep[t.Type], t.ID)
		}
		if len(keep["video"]) == 0 {
			return p, fmt.Errorf("disc %d has a different video format than disc %d", n+1, n)
		}
		if len(keep["audio"]) == 0 {
			return p, fmt.Errorf("disc %d has no audio track matching disc %d", n+1, n)
		}
		for _, c := range chains {
			if c.appendable && !used[c] {
				c.appendable = false // a gap in the middle would shift what follows
				p.notes = append(p.notes, fmt.Sprintf("%s ends with disc %d", c.track, c.file+1))
			}
		}
		p.keep = append(p.keep, keep)
	}
	return p, nil
}

func ids(list []int) string {
	sort.Ints(list)
	s := make([]string, len(list))
	for i, n := range list {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(s, ",")
}

func joinArgs(inputs []string, output, title string, p joinPlan) []string {
	args := []string{"-o", output}
	if title != "" {
		args = append(args, "--title", title)
	}
	args = append(args, "--append-to", strings.Join(p.links, ","), inputs[0])
	for i, in := range inputs[1:] {
		k := p.keep[i]
		args = append(args, "--video-tracks", ids(k["video"]), "--audio-tracks", ids(k["audio"]))
		if len(k["subtitles"]) > 0 {
			args = append(args, "--subtitle-tracks", ids(k["subtitles"]))
		} else {
			args = append(args, "--no-subtitles")
		}
		args = append(args, "+"+in)
	}
	return args
}

// joinStall is how long a join that has used up its timeout may go without
// writing anything before it is stopped. Longer than a share is usually away.
var joinStall = 30 * time.Minute

// limitJoin returns a context that ends once timeout has passed and the output
// has not grown for joinStall: 170 GB over a slow link takes longer than any
// fixed limit, and stopping it throws all of it away. grown is to be called
// with the output's size.
func limitJoin(ctx context.Context, timeout time.Duration) (limited context.Context, grown func(size int64), stop func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	if timeout <= 0 {
		return ctx, func(int64) {}, func() { cancel(nil) }
	}
	stall := joinStall // once: a last check can still run when the join is over
	var mu sync.Mutex
	size, last := int64(0), time.Now()
	var t *time.Timer
	check := func() {
		mu.Lock()
		defer mu.Unlock()
		if left := stall - time.Since(last); left > 0 {
			t.Reset(left)
			return
		}
		cancel(fmt.Errorf("no progress for %.0f minutes", time.Since(last).Minutes()))
	}
	mu.Lock()
	t = time.AfterFunc(timeout, check)
	mu.Unlock()
	return ctx, func(n int64) {
		mu.Lock()
		defer mu.Unlock()
		if n > size {
			size, last = n, time.Now()
		}
	}, func() { t.Stop(); cancel(nil) }
}

// Join appends inputs, in order, into one MKV without re-encoding; chapters
// carry on from disc to disc. The inputs are left as they are. The notes name
// tracks that do not run through the whole film. A join that takes longer than
// timeout goes on for as long as it makes progress.
func Join(ctx context.Context, inputs []string, output, title string, timeout time.Duration, progress func(done, total int64)) ([]string, error) {
	if !CanJoin() {
		return nil, errors.New("joining needs mkvmerge (mkvtoolnix), which is not installed")
	}
	ctx, grown, release := limitJoin(ctx, timeout)
	defer release()
	var files [][]joinTrack
	var total int64
	for _, in := range inputs {
		st, err := os.Stat(in)
		if err != nil {
			return nil, err
		}
		total += st.Size()
		tracks, err := identifyForJoin(ctx, in)
		if err != nil {
			return nil, err
		}
		files = append(files, tracks)
	}
	plan, err := planJoin(files)
	if err != nil {
		return nil, err
	}
	stop := watchOutput(output, total, func(done, total int64) {
		grown(done)
		if progress != nil {
			progress(done, total)
		}
	})
	cmd := exec.CommandContext(ctx, "mkvmerge", joinArgs(inputs, output, title, plan)...)
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.CombinedOutput()
	stop()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 1 { // warnings only
		plan.notes = append(plan.notes, "mkvmerge: "+tail(string(out)))
		err = nil
	}
	if err != nil {
		_ = os.Remove(output)
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		return nil, fmt.Errorf("mkvmerge: %w: %s", err, tail(string(out)))
	}
	if st, e := os.Stat(output); e != nil || st.Size() == 0 {
		_ = os.Remove(output)
		return nil, errors.New("mkvmerge produced no output")
	}
	return plan.notes, nil
}
