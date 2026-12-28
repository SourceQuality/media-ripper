package checklist

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// cell is a cell's text and its fill colour ("6AA84F"), if any.
type cell struct{ text, fill string }

// columns is how many of a row's cells matter: mark, title, year, format and
// note.
const columns = 5

type line struct {
	number int
	cells  [columns]cell
}

// maxPart bounds one unpacked file of a workbook.
const maxPart = 32 << 20

type workbook struct{ files map[string]*zip.File }

func (w workbook) decode(name string, v any) error {
	f, ok := w.files[strings.TrimPrefix(name, "/")]
	if !ok {
		return fmt.Errorf("the workbook has no %s", name)
	}
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	lr := &io.LimitedReader{R: rc, N: maxPart}
	if err := xml.NewDecoder(lr).Decode(v); err != nil {
		if lr.N <= 0 {
			return errors.New("the workbook is too large")
		}
		return fmt.Errorf("the workbook cannot be read (%s): %w", name, err)
	}
	return nil
}

// richText is a string that may be split into runs with their own style.
type richText struct {
	T    string `xml:"t"`
	Runs []struct {
		T string `xml:"t"`
	} `xml:"r"`
}

func (r richText) String() string {
	s := r.T
	for _, x := range r.Runs {
		s += x.T
	}
	return s
}

// parseWorkbook reads the tab called want. When Google was asked for a single
// tab, the only tab there is will do, whatever its name.
func parseWorkbook(data []byte, want string, oneTab bool) (Sheet, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return Sheet{}, fmt.Errorf("the workbook cannot be opened: %w", err)
	}
	w := workbook{files: map[string]*zip.File{}}
	for _, f := range zr.File {
		w.files[f.Name] = f
	}
	var book struct {
		Sheets []struct {
			Name string `xml:"name,attr"`
			Rel  string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
		} `xml:"sheets>sheet"`
	}
	if err := w.decode("xl/workbook.xml", &book); err != nil {
		return Sheet{}, err
	}
	var names []string
	at := -1
	for i, s := range book.Sheets {
		names = append(names, s.Name)
		if sameName(s.Name, want) {
			at = i
		}
	}
	if at < 0 && oneTab && len(names) == 1 {
		at = 0
	}
	if at < 0 {
		return Sheet{}, fmt.Errorf("there is no tab called %q; the link shows: %s", want, strings.Join(names, ", "))
	}
	var rels struct {
		List []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	if err := w.decode("xl/_rels/workbook.xml.rels", &rels); err != nil {
		return Sheet{}, err
	}
	file := ""
	for _, r := range rels.List {
		if r.ID == book.Sheets[at].Rel {
			if file = r.Target; !strings.HasPrefix(file, "/") {
				file = path.Join("xl", file)
			}
		}
	}
	if file == "" {
		return Sheet{}, errors.New("the workbook does not say where the tab is")
	}
	var shared struct {
		Items []richText `xml:"si"`
	}
	if _, ok := w.files["xl/sharedStrings.xml"]; ok {
		if err := w.decode("xl/sharedStrings.xml", &shared); err != nil {
			return Sheet{}, err
		}
	}
	fills, err := w.fills()
	if err != nil {
		return Sheet{}, err
	}
	var tab struct {
		Rows []struct {
			N     int `xml:"r,attr"`
			Cells []struct {
				Ref    string   `xml:"r,attr"`
				Style  int      `xml:"s,attr"`
				Type   string   `xml:"t,attr"`
				V      string   `xml:"v"`
				Inline richText `xml:"is"`
			} `xml:"c"`
		} `xml:"sheetData>row"`
	}
	if err := w.decode(file, &tab); err != nil {
		return Sheet{}, err
	}
	var lines []line
	last := 0
	for _, r := range tab.Rows {
		l := line{number: r.N}
		if l.number == 0 { // the number may be left out when no row is skipped
			l.number = last + 1
		}
		last = l.number
		next := 0
		for _, c := range r.Cells {
			col := next
			if c.Ref != "" {
				col = column(c.Ref)
			}
			next = col + 1
			if col < 0 || col >= columns {
				continue
			}
			x := cell{text: c.V}
			switch c.Type {
			case "s":
				x.text = ""
				if i, err := strconv.Atoi(strings.TrimSpace(c.V)); err == nil && i >= 0 && i < len(shared.Items) {
					x.text = shared.Items[i].String()
				}
			case "inlineStr":
				x.text = c.Inline.String()
			case "b":
				x.text = map[bool]string{true: "TRUE", false: "FALSE"}[strings.TrimSpace(c.V) == "1"]
			case "e": // an error such as #REF!
				x.text = ""
			case "", "n":
				x.text = wholeNumber.ReplaceAllString(strings.TrimSpace(c.V), "$1")
			}
			if c.Style >= 0 && c.Style < len(fills) {
				x.fill = fills[c.Style]
			}
			l.cells[col] = x
		}
		lines = append(lines, l)
	}
	return list(names[at], lines, true)
}

// fills lists the fill colour of each cell style.
func (w workbook) fills() ([]string, error) {
	var st struct {
		Fills []struct {
			Pattern struct {
				Type string `xml:"patternType,attr"`
				Fg   struct {
					RGB string `xml:"rgb,attr"`
				} `xml:"fgColor"`
			} `xml:"patternFill"`
		} `xml:"fills>fill"`
		Cells []struct {
			Fill int `xml:"fillId,attr"`
		} `xml:"cellXfs>xf"`
	}
	if _, ok := w.files["xl/styles.xml"]; !ok {
		return nil, nil
	}
	if err := w.decode("xl/styles.xml", &st); err != nil {
		return nil, err
	}
	out := make([]string, len(st.Cells))
	for i, c := range st.Cells {
		if c.Fill >= 0 && c.Fill < len(st.Fills) && st.Fills[c.Fill].Pattern.Type == "solid" {
			if rgb := st.Fills[c.Fill].Pattern.Fg.RGB; len(rgb) >= 6 {
				out[i] = strings.ToUpper(rgb[len(rgb)-6:])
			}
		}
	}
	return out, nil
}

// column turns "B12" into 1.
func column(ref string) int {
	n := 0
	for _, r := range ref {
		if r < 'A' || r > 'Z' {
			break
		}
		if n = n*26 + int(r-'A') + 1; n > 1<<20 {
			break
		}
	}
	return n - 1
}

func parseCSV(data []byte, name string) (Sheet, error) {
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	r.FieldsPerRecord, r.LazyQuotes = -1, true
	var lines []line
	for n := 1; ; n++ {
		rec, err := r.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Sheet{}, fmt.Errorf("the list cannot be read: %w", err)
		}
		l := line{number: n}
		for i := range min(len(rec), columns) {
			l.cells[i].text = rec[i]
		}
		lines = append(lines, l)
	}
	return list(name, lines, false)
}

var header = []string{"title", "titles", "name", "movie", "movies", "film", "films"}

// list turns a tab's cells into rows: the mark in column A, the title in B,
// the year in C, the format in D (its colour, and C for Criterion) and a note
// in E.
func list(tab string, lines []line, colours bool) (Sheet, error) {
	s := Sheet{Tab: tab, Colours: colours}
	marks := 0
	for i, l := range lines {
		text := func(n int) string {
			s := []rune(strings.Join(strings.Fields(l.cells[n].text), " "))
			return string(s[:min(len(s), 500)])
		}
		title := text(1)
		mark, known := markOf(text(0))
		if title == "" || (i == 0 && !known && slices.Contains(header, strings.ToLower(title))) {
			continue
		}
		if known {
			marks++
		}
		r := Row{Row: l.number, Mark: mark, Title: title, Year: year(text(2)), Format: format(l.cells[3].fill), Criterion: strings.EqualFold(text(3), "C")}
		// The counters next to the first rows are not notes.
		if n := text(4); n != "" && !strings.HasSuffix(n, ":") {
			r.Note = n
		}
		s.Rows = append(s.Rows, r)
	}
	switch {
	case len(s.Rows) == 0:
		return Sheet{}, fmt.Errorf("the tab %q has no titles in its second column", tab)
	case marks*2 < len(s.Rows):
		return Sheet{}, fmt.Errorf("the tab %q does not look like the ripping list: the first column should be a tick box, X or ?, the second the title and the third the year", tab)
	}
	return s, nil
}

func markOf(s string) (m Mark, known bool) {
	switch strings.ToUpper(s) {
	case "TRUE":
		return Ripped, true
	case "FALSE":
		return Todo, true
	case "X":
		return Failed, true
	case "?":
		return Problem, true
	}
	return Todo, false
}

// wholeNumber is how a workbook may write a year, or a film called 1984:
// "1984.0".
var wholeNumber = regexp.MustCompile(`^(\d+)\.0+$`)

// year undoes what a sheet may make of "2005-08": the first day of August 2005,
// kept as a number of days.
func year(s string) string {
	if n, err := strconv.Atoi(s); err == nil && len(s) == 5 {
		return time.Date(1899, 12, 30+n, 0, 0, 0, 0, time.UTC).Format("2006-01")
	}
	return s
}

// format reads the disc format from the colour of its cell: green is 4K, blue
// is Blu-ray and grey is DVD, in any shade.
func format(rgb string) string {
	v, err := strconv.ParseUint(rgb, 16, 32)
	if err != nil || len(rgb) != 6 {
		return ""
	}
	r, g, b := float64(v>>16), float64(v>>8&0xff), float64(v&0xff)
	hi, lo := max(r, g, b), min(r, g, b)
	if hi-lo < 24 {
		if hi > 60 && hi < 235 {
			return "DVD"
		}
		return "" // black or white
	}
	switch {
	case hi == g && g-max(r, b) > 15:
		return "4K"
	case hi == b && b-max(r, g) > 15:
		return "Blu-ray"
	}
	return ""
}

func sameName(a, b string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(a), " "), strings.Join(strings.Fields(b), " "))
}
