package postprocess

import (
	"strings"
	"testing"
)

const joinDisc1 = `{"tracks":[
{"id":0,"type":"video","properties":{"codec_id":"V_MPEG4/ISO/AVC","pixel_dimensions":"1920x1080"}},
{"id":1,"type":"audio","properties":{"codec_id":"A_DTS","language":"eng","audio_channels":6,"audio_sampling_frequency":48000}},
{"id":2,"type":"audio","properties":{"codec_id":"A_AC3","language":"eng","audio_channels":2,"audio_sampling_frequency":48000}},
{"id":3,"type":"subtitles","properties":{"codec_id":"S_HDMV/PGS","language":"eng"}},
{"id":4,"type":"subtitles","properties":{"codec_id":"S_HDMV/PGS","language":"fre"}}]}`

// The second disc lists its tracks in another order, lacks the French
// subtitles and has a German sound track of its own.
const joinDisc2 = `{"tracks":[
{"id":0,"type":"video","properties":{"codec_id":"V_MPEG4/ISO/AVC","pixel_dimensions":"1920x1080"}},
{"id":1,"type":"audio","properties":{"codec_id":"A_AC3","language":"eng","audio_channels":2,"audio_sampling_frequency":48000}},
{"id":2,"type":"audio","properties":{"codec_id":"A_DTS","language":"eng","audio_channels":6,"audio_sampling_frequency":48000}},
{"id":3,"type":"audio","properties":{"codec_id":"A_AC3","language":"ger","audio_channels":2,"audio_sampling_frequency":48000}},
{"id":4,"type":"subtitles","properties":{"codec_id":"S_HDMV/PGS","language":"eng"}}]}`

func tracks(t *testing.T, doc string) []joinTrack {
	t.Helper()
	out, err := parseJoinTracks([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPlanJoinPairsTracks(t *testing.T) {
	d1, d2 := tracks(t, joinDisc1), tracks(t, joinDisc2)
	p, err := planJoin([][]joinTrack{d1, d2, d1})
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(joinArgs([]string{"/a.mkv", "/b.mkv", "/c.mkv"}, "/out.mkv", "Film", p), " ")
	// Disc 3 continues disc 2's tracks; its French subtitles would leave a
	// hole where disc 2 has none, so they stop with disc 1.
	want := "-o /out.mkv --title Film --append-to 1:0:0:0,1:1:0:2,1:2:0:1,1:4:0:3,2:0:1:0,2:1:1:2,2:2:1:1,2:3:1:4 /a.mkv" +
		" --video-tracks 0 --audio-tracks 1,2 --subtitle-tracks 4 +/b.mkv --video-tracks 0 --audio-tracks 1,2 --subtitle-tracks 3 +/c.mkv"
	if args != want {
		t.Fatalf("args\n got %s\nwant %s", args, want)
	}
	notes := strings.Join(p.notes, "; ")
	for _, n := range []string{"ger audio of disc 2 has no match", "fre subtitles ends with disc 1", "fre subtitles of disc 3 has no match"} {
		if !strings.Contains(notes, n) {
			t.Errorf("notes lack %q: %s", n, notes)
		}
	}
}

func TestPlanJoinRefusesDifferentFormats(t *testing.T) {
	d1 := tracks(t, joinDisc1)
	for name, change := range map[string][2]string{"picture": {"1920x1080", "720x480"}, "sound": {`"audio_channels":`, `"audio_channels":1`}} {
		other := tracks(t, strings.ReplaceAll(joinDisc1, change[0], change[1]))
		if _, err := planJoin([][]joinTrack{d1, other}); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
