package pipeline

import (
	"strings"
	"testing"
	"time"

	"github.com/sourcequality/media-ripper/internal/makemkv"
	"github.com/sourcequality/media-ripper/internal/metadata"
	"github.com/sourcequality/media-ripper/internal/selector"
)

func TestDisplay(t *testing.T) {
	pick := func(size int64) selector.Pick {
		return selector.Pick{Title: &makemkv.Title{SizeBytes: size, Streams: []makemkv.Stream{{Type: "Video", VideoSize: "3840x2160"}}}}
	}
	s := Job{Stage: StageRipping, DiscType: "Blu-ray disc", Overall: 25, Current: 2, HashMatched: true,
		Identity:   &metadata.Identity{Kind: metadata.KindMovie, Title: "Heat", Year: 1995},
		Selection:  &selector.Selection{Picks: []selector.Pick{pick(100), pick(200), pick(300)}},
		Activities: []Activity{{Kind: "rip", Done: 50, Total: 200, Speed: 1}, {Kind: "copy", Done: 1, Total: 2, Speed: 9}}}
	p := display(s)
	if p.Kind != "read" || p.Word != "READING" || p.Percent != 25 || p.Left != 450*time.Second || !strings.HasPrefix(p.Title, "Heat") {
		t.Fatalf("ripping = %+v", p)
	}
	if on := strings.Join(p.Lamps, " "); on != "BD 4K MOVIE VERIFIED" {
		t.Fatalf("lamps = %s", on)
	}
	s.Selection.Picks[2].Title.SizeBytes = 0
	if left := readLeft(s); left != 0 {
		t.Fatalf("left with an unknown size = %s", left)
	}
	s.Activities = append(s.Activities, Activity{Kind: "backup", Done: 10, Total: 40, Speed: 3})
	if left := readLeft(s); left != 10*time.Second {
		t.Fatalf("left of a backup = %s", left)
	}
	s.Activities = nil
	for _, tc := range []struct {
		stage         Stage
		message, want string
	}{
		{StageScanning, "", "load LOADING"}, {StageSelecting, "", "find FINDING"}, {StageLabelling, "", "label LABEL"},
		{StageDelivering, "", "copy COPYING"}, {StageDelivering, "waiting to copy", "queue QUEUED"}, {StageHandoff, "", "find IMPORTING"},
	} {
		s.Stage, s.Message = tc.stage, tc.message
		if p := display(s); p.Kind+" "+p.Word != tc.want || p.Left != 0 {
			t.Errorf("%s %q = %+v", tc.stage, tc.message, p)
		}
	}
	display(Job{Stage: StageRipping, Activities: []Activity{{Kind: "rip", Total: 1, Speed: 1}}, Selection: &selector.Selection{}})
}
