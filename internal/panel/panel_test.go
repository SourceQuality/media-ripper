package panel

import (
	"bytes"
	"image/gif"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGIF(t *testing.T) {
	for name, tc := range map[string]struct {
		s      State
		frames int
	}{
		"reading": {State{Kind: "read", Word: "READING", Title: "Heat (1995)", Percent: 43, Left: 78 * time.Minute, Lamps: []string{"BD", "MOVIE", "VERIFIED"}}, 12},
		"copying": {State{Kind: "copy", Word: "COPYING", Title: "Amélie (2001)", Percent: 100}, 24},
		"loading": {State{Kind: "load", Word: "LOADING", Percent: -1}, 12},
		"joining": {State{Kind: "join", Word: "JOINING", Title: "Lawrence of Arabia (1962)", Percent: 20}, 12},
		"done":    {State{Kind: "done", Word: "DONE", Title: "The Lord of the Rings: The Fellowship of the Ring (2001)", Percent: 100, Lamps: Lamps}, 1},
		"review":  {State{Kind: "label", Word: "REVIEW", Tone: "you", Title: "FARGO_D1", Percent: -1}, 1},
		"error":   {State{Kind: "bad", Word: "ERROR", Tone: "bad", Title: "千と千尋の神隠し", Percent: 43}, 1},
	} {
		b, err := tc.s.GIF()
		if err != nil {
			t.Fatal(name, err)
		}
		g, err := gif.DecodeAll(bytes.NewReader(b))
		if err != nil || len(g.Image) != tc.frames || (tc.frames > 1 && g.LoopCount != 0) || g.Config.Width != width {
			t.Fatalf("%s: %d frames, %v", name, len(g.Image), err)
		}
		if len(b) > 200<<10 {
			t.Errorf("%s: %d bytes", name, len(b))
		}
		if dir := os.Getenv("PANEL_OUT"); dir != "" { // to look at them
			_ = os.WriteFile(filepath.Join(dir, name+".gif"), b, 0o644)
		}
	}
}

func TestPlain(t *testing.T) {
	for in, want := range map[string]string{"Amélie (2001)": "AMELIE 2001", "Tom & Jerry": "TOM + JERRY", "WALL·E": "WALL-E", "千と千尋": "", "FARGO_D1": "FARGO D1"} {
		if got := Plain(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func BenchmarkGIF(b *testing.B) {
	s := State{Kind: "copy", Word: "COPYING", Title: "Lawrence of Arabia (1962)", Percent: 43}
	for range b.N {
		_, _ = s.GIF()
	}
}
