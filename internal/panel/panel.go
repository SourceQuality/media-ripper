// Package panel draws a disc player's display as an animated GIF: the
// turning disc, segment letters and lamps the web UI shows, for places that
// only take a picture, like a Discord message.
package panel

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"
)

// State is what the display says.
type State struct {
	Kind    string        // the inner ring: read, load, find, join, copy, queue, done, label, bad; empty is dark
	Word    string        // the word at the top, e.g. "READING"
	Tone    string        // "you" (amber), "bad" (red) or empty
	Title   string        // the disc
	Percent float64       // 0..100, -1 when unknown
	Left    time.Duration // time left, 0 when unknown
	Lamps   []string      // which of Lamps are lit
}

// Lamps are the words that are lit or dark along the bottom.
var Lamps = []string{"DVD", "BD", "4K", "MOVIE", "TV", "VERIFIED"}

// Text says the display in words.
func (s State) Text() string {
	word := s.Word
	if word != "" {
		word = word[:1] + strings.ToLower(word[1:])
	}
	if s.Percent >= 0 {
		word += fmt.Sprintf(" %d%%", int(s.Percent))
	}
	if s.Title != "" {
		word += ", " + s.Title
	}
	return word
}

const (
	width, height = 880, 264
	ringSize      = 224.0 // across the 120 units the disc is drawn in
	textX         = 278.0
	textRight     = width - 26.0
)

var (
	glass = color.RGBA{0x04, 0x12, 0x11, 0xff}
	dark  = color.RGBA{0x0f, 0x2b, 0x2a, 0xff}
	lit   = color.RGBA{0x6f, 0xe9, 0xd8, 0xff}
	hot   = color.RGBA{0xea, 0xff, 0xfb, 0xff}
	amber = color.RGBA{0xff, 0xa7, 0x2b, 0xff}
	red   = color.RGBA{0xff, 0x6b, 0x5e, 0xff}
)

var palette = func() color.Palette {
	p := color.Palette{glass}
	const steps = 48
	for _, c := range []color.RGBA{lit, hot, amber, red} {
		for i := 1; i <= steps; i++ {
			p = append(p, mix(glass, c, float64(i)/steps))
		}
	}
	return append(p, dark)
}()

func mix(a, b color.RGBA, t float64) color.RGBA {
	f := func(x, y uint8) uint8 { return uint8(math.Round(float64(x) + (float64(y)-float64(x))*t)) }
	return color.RGBA{f(a.R, b.R), f(a.G, b.G), f(a.B, b.B), 0xff}
}

type point struct{ x, y float64 }

// fill paints a polygon with smooth edges: each pixel row is cut into
// lines, and a pixel is covered as far as the lines inside reach.
func fill(img *image.RGBA, poly []point, c color.RGBA, opacity float64) {
	const lines = 4
	x0, y0, x1, y1 := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, p := range poly {
		x0, y0, x1, y1 = min(x0, p.x), min(y0, p.y), max(x1, p.x), max(y1, p.y)
	}
	r := image.Rect(int(math.Floor(x0)), int(math.Floor(y0)), int(math.Ceil(x1))+1, int(math.Ceil(y1))+1).Intersect(img.Rect)
	if r.Empty() {
		return
	}
	cover := make([]float64, r.Dx())
	var cuts []float64
	for y := r.Min.Y; y < r.Max.Y; y++ {
		clear(cover)
		for l := range lines {
			at := float64(y) + (float64(l)+.5)/lines
			cuts = cuts[:0]
			for i, a := range poly {
				if b := poly[(i+1)%len(poly)]; (a.y > at) != (b.y > at) {
					cuts = append(cuts, (b.x-a.x)*(at-a.y)/(b.y-a.y)+a.x)
				}
			}
			slices.Sort(cuts)
			for i := 0; i+1 < len(cuts); i += 2 {
				from, to := max(cuts[i], float64(r.Min.X)), min(cuts[i+1], float64(r.Max.X))
				for x := int(from); float64(x) < to; x++ {
					cover[x-r.Min.X] += (min(to, float64(x+1)) - max(from, float64(x))) / lines
				}
			}
		}
		for i, v := range cover {
			if v > 0 {
				img.SetRGBA(r.Min.X+i, y, mix(img.RGBAAt(r.Min.X+i, y), c, opacity*min(1, v)))
			}
		}
	}
}

// GIF draws the display. The disc turns when Kind is a step that is running.
func (s State) GIF() ([]byte, error) {
	base := image.NewRGBA(image.Rect(0, 0, width, height))
	for i := 0; i < len(base.Pix); i += 4 {
		base.Pix[i], base.Pix[i+1], base.Pix[i+2], base.Pix[i+3] = glass.R, glass.G, glass.B, glass.A
	}
	tone := lit
	switch s.Tone {
	case "you":
		tone = amber
	case "bad":
		tone = red
	}
	s.text(base, tone)
	s.ring(base, 0)

	known := map[color.RGBA]uint8{}
	indexed := func(src *image.RGBA, r image.Rectangle) *image.Paletted {
		dst := image.NewPaletted(r, palette)
		for y := r.Min.Y; y < r.Max.Y; y++ {
			for x := r.Min.X; x < r.Max.X; x++ {
				c := src.RGBAAt(x, y)
				i, ok := known[c]
				if !ok {
					i = uint8(palette.Index(c))
					known[c] = i
				}
				dst.SetColorIndex(x, y, i)
			}
		}
		return dst
	}
	frames, delay := 1, 0
	switch s.Kind {
	case "read":
		frames, delay = 12, 9
	case "load", "join":
		frames, delay = 12, 14
	case "find":
		frames, delay = 3, 30
	case "queue":
		frames, delay = 12, 60
	case "copy":
		frames, delay = 24, 7
	}
	out := &gif.GIF{Config: image.Config{ColorModel: palette, Width: width, Height: height},
		Image: []*image.Paletted{indexed(base, base.Rect)}, Delay: []int{delay}, Disposal: []byte{gif.DisposalNone}}
	// Only the disc moves: a frame holds what changed since the one before.
	last := base
	disc := image.Rect(16, 16, 16+int(ringSize)+8, 16+int(ringSize)+8)
	for f := 1; f < frames; f++ {
		img := image.NewRGBA(disc)
		for i := 0; i < len(img.Pix); i += 4 {
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = glass.R, glass.G, glass.B, glass.A
		}
		s.ring(img, f)
		out.Image, out.Delay, out.Disposal = append(out.Image, indexed(img, changed(last, img))), append(out.Delay, delay), append(out.Disposal, gif.DisposalNone)
		last = img
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, out); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// changed is the part of next that differs from what is shown.
func changed(shown, next *image.RGBA) image.Rectangle {
	var r image.Rectangle
	for y := next.Rect.Min.Y; y < next.Rect.Max.Y; y++ {
		for x := next.Rect.Min.X; x < next.Rect.Max.X; x++ {
			if shown.RGBAAt(x, y) != next.RGBAAt(x, y) {
				r = r.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	if r.Empty() { // a frame holds at least a pixel
		r = image.Rectangle{Min: next.Rect.Min, Max: next.Rect.Min.Add(image.Pt(1, 1))}
	}
	return r
}

// ring draws the disc at one step of its turn: the outer ring is how much
// is done, the inner one what is going on.
func (s State) ring(img *image.RGBA, step int) {
	const scale, cx, cy = ringSize / 120, 20 + ringSize/2, 20 + ringSize/2
	seg := func(i, of int, r1, r2, gap float64, c color.RGBA, opacity float64) {
		i = ((i % of) + of) % of
		var poly []point
		arc := func(r float64, back bool) {
			from, to := 2*math.Pi*float64(i)/float64(of)+gap/2/r, 2*math.Pi*float64(i+1)/float64(of)-gap/2/r
			if back {
				from, to = to, from
			}
			for k := range 9 {
				a := from + (to-from)*float64(k)/8
				poly = append(poly, point{cx + scale*r*math.Sin(a), cy - scale*r*math.Cos(a)})
			}
		}
		arc(r2, false)
		arc(r1, true)
		fill(img, poly, c, opacity)
	}
	outer := func(i int, c color.RGBA) { seg(i, 24, 44, 56, 2.2, c, 1) }
	inner := func(i int, c color.RGBA, opacity float64) { seg(i, 12, 27, 39, 2.6, c, opacity) }

	on := lit
	if s.Kind == "bad" {
		on = red
	}
	done := 0
	if s.Percent >= 0 {
		done = int(math.Round(min(100, s.Percent) * .24))
	}
	for i := range 24 {
		c := dark
		if i < done {
			c = on
		}
		if s.Kind == "copy" && i == step%24 {
			c = hot
		}
		outer(i, c)
	}
	for i := range 12 {
		inner(i, dark, 1)
	}
	switch s.Kind {
	case "read":
		for i, o := range []float64{1, .7, .45, .25, .12} {
			inner(step-i, lit, o)
		}
	case "load":
		for i := range 10 {
			inner(step+2+i, lit, 1)
		}
	case "find":
		for i := range 4 {
			inner(step+3*i, lit, 1)
		}
	case "join":
		for i := range 3 {
			inner(step+i, lit, 1)
			inner(6+i-step, lit, .55)
		}
	case "queue":
		inner(step, lit, 1)
	case "done":
		for i := range 12 {
			inner(i, lit, 1)
		}
	case "label":
		for i := range 12 {
			inner(i, amber, 1)
		}
	case "bad":
		for i := range 6 {
			inner(2*i, red, 1)
		}
	}
	if s.Percent >= 0 {
		t := fmt.Sprintf("%d%%", int(min(100, s.Percent)))
		sc := 1.5
		if len(t) > 3 {
			sc = 1.25
		}
		segments(img, t, cx-textWidth(t)*sc/2, cy-segH*sc/2, sc, on, true)
	}
}

func (s State) text(img *image.RGBA, tone color.RGBA) {
	segments(img, s.Word, textX, 32, 1.7, tone, true)
	if s.Left > 0 {
		m := int(math.Ceil(s.Left.Minutes()))
		t := fmt.Sprintf("%d:%02d", m/60, m%60)
		x := textRight - textWidth(t)*2.7
		segments(img, t, x, 28, 2.7, lit, true)
		segments(img, "LEFT", x-textWidth("LEFT")*1.1-10, 28+segH*(2.7-1.1), 1.1, lit, false)
	}
	title := Plain(s.Title)
	scale := 2.3
	for scale > 1.4 && textWidth(title)*scale > textRight-textX {
		scale -= .1
	}
	for title != "" && textWidth(title)*scale > textRight-textX {
		r := []rune(title)
		title = strings.TrimSpace(string(r[:len(r)-1]))
	}
	c := hot
	if s.Tone != "" {
		c = tone
	}
	segments(img, title, textX, 112+segH*(2.3-scale)/2, scale, c, true)
	x := textX
	for _, l := range Lamps {
		c := dark
		for _, on := range s.Lamps {
			if on == l {
				c = lit
			}
		}
		segments(img, l, x, 204, 1.1, c, false)
		x += textWidth(l)*1.1 + 20
	}
}

// ---- segment letters: a digit has seven bars, a letter fourteen ----

const segW, segH = 12.0, 21.0

var bars = map[rune][4]float64{
	'a': {0, 0, segW, 0}, 'b': {segW, 0, segW, segH / 2}, 'c': {segW, segH / 2, segW, segH}, 'd': {0, segH, segW, segH},
	'e': {0, segH / 2, 0, segH}, 'f': {0, 0, 0, segH / 2}, 'g': {0, segH / 2, segW / 2, segH / 2}, 'n': {segW / 2, segH / 2, segW, segH / 2},
	'G': {0, segH / 2, segW, segH / 2}, 'i': {segW / 2, 1.2, segW / 2, segH / 2}, 'l': {segW / 2, segH / 2, segW / 2, segH - 1.2},
	'h': {1.7, 2.2, segW/2 - .9, segH/2 - 1.2}, 'j': {segW - 1.7, 2.2, segW/2 + .9, segH/2 - 1.2},
	'k': {1.7, segH - 2.2, segW/2 - .9, segH/2 + 1.2}, 'm': {segW - 1.7, segH - 2.2, segW/2 + .9, segH/2 + 1.2},
}

const allDigit, allLetter = "abcdefG", "abcdefgnhijklm"

var glyphs = map[rune]string{
	'0': "abcdef", '1': "bc", '2': "abdeG", '3': "abcdG", '4': "bcfG", '5': "acdfG", '6': "acdefG", '7': "abc", '8': "abcdefG", '9': "abcdfG",
	'A': "abcefgn", 'B': "abcdiln", 'C': "adef", 'D': "abcdil", 'E': "adefgn", 'F': "aefgn", 'G': "acdefn", 'H': "bcefgn", 'I': "adil",
	'J': "bcde", 'K': "efgjm", 'L': "def", 'M': "bcefhj", 'N': "bcefhm", 'O': "abcdef", 'P': "abefgn", 'Q': "abcdefm", 'R': "abefgnm",
	'S': "acdfgn", 'T': "ail", 'U': "bcdef", 'V': "efkj", 'W': "bcefkm", 'X': "hjkm", 'Y': "hjl", 'Z': "adjk",
	'-': "gn", '+': "gnil", '/': "jk", '\'': "i", '?': "abnl",
}

func advance(r rune) float64 {
	switch r {
	case ' ':
		return 10
	case ':', '.':
		return 5.6
	case '%':
		return 15
	}
	return segW + 5.2
}

// textWidth is how wide text is at scale 1, without the last gap.
func textWidth(text string) float64 {
	w := 0.0
	for _, r := range text {
		w += advance(r)
	}
	return max(0, w-3)
}

// segments draws text; ghosts also shows the bars that are not lit.
func segments(img *image.RGBA, text string, x, y, scale float64, c color.RGBA, ghosts bool) {
	draw := func(c color.RGBA, pts ...point) {
		for i, p := range pts { // the letters lean a little
			pts[i] = point{x + scale*(p.x+.105*(segH-p.y)), y + scale*p.y}
		}
		fill(img, pts, c, 1)
	}
	box := func(x0, y0, x1, y1 float64) { draw(c, point{x0, y0}, point{x1, y0}, point{x1, y1}, point{x0, y1}) }
	for _, r := range text {
		switch r {
		case ' ':
		case ':':
			box(-.6, 5.5, 2.2, 8.3)
			box(-.6, 13.5, 2.2, 16.3)
		case '.':
			box(-.6, 18.5, 2.2, 21.3)
		case '%':
			box(0, 1, 4, 5)
			box(7, 16, 11, 20)
			draw(c, point{9, 1}, point{11.4, 1}, point{2.4, 20}, point{0, 20})
		default:
			on, all, thick := glyphs[r], allLetter, 2.7
			if r >= '0' && r <= '9' {
				all, thick = allDigit, 2.5
			}
			if ghosts {
				for _, k := range all {
					if !strings.ContainsRune(on, k) {
						draw(dark, bar(bars[k], thick)...)
					}
				}
			}
			for _, k := range on {
				draw(c, bar(bars[k], thick)...)
			}
		}
		x += advance(r) * scale
	}
}

// bar is one segment: a line with pointed ends.
func bar(l [4]float64, t float64) []point {
	n := math.Hypot(l[2]-l[0], l[3]-l[1])
	ux, uy := (l[2]-l[0])/n, (l[3]-l[1])/n
	const g = .45
	o := g + t/2
	var out []point
	for _, p := range [][2]float64{{g, 0}, {o, 1}, {n - o, 1}, {n - g, 0}, {n - o, -1}, {o, -1}} {
		out = append(out, point{l[0] + ux*p[0] - uy*p[1]*t/2, l[1] + uy*p[0] + ux*p[1]*t/2})
	}
	return out
}

var plain = func() map[rune]string {
	m := map[rune]string{'&': "+", '’': "'", '‘': "'", '–': "-", '—': "-", ',': ".", '!': ".", 'ß': "SS", 'Æ': "AE", 'Œ': "OE", 'Ø': "O", 'Ð': "D", 'Þ': "TH", 'Ł': "L", '·': "-", '_': " "}
	for to, from := range map[string]string{"A": "ÀÁÂÃÄÅĀĂĄ", "C": "ÇĆČ", "D": "ĎĐ", "E": "ÈÉÊËĒĖĘĚ", "G": "ĞĢ", "I": "ÌÍÎÏĪĮİ", "N": "ÑŃŇ", "O": "ÒÓÔÕÖŌŐ", "R": "ŘŔ", "S": "ŚŠŞȘ", "T": "ŤȚŢ", "U": "ÙÚÛÜŪŮŰ", "Y": "ÝŸ", "Z": "ŹŻŽ"} {
		for _, r := range from {
			m[r] = to
		}
	}
	return m
}()

// Plain is text in the letters the display has; others, such as the
// brackets around a year, are left out.
func Plain(text string) string {
	var b strings.Builder
	for _, r := range text {
		r = unicode.ToUpper(r)
		switch s, ok := plain[r]; {
		case ok:
			b.WriteString(s)
		case glyphs[r] != "", r == ' ', r == ':', r == '.', r == '%':
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}
