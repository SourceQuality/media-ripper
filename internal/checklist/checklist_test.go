package checklist

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// book makes a workbook as Google exports it. Each tab is a list of rows of
// cells as XML; styles 1, 2 and 3 are green, blue and grey.
func book(t *testing.T, tabs ...[2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	put := func(name, body string) {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+body)
	}
	const ns = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`
	var sheets, rels string
	for i, tab := range tabs {
		// Google numbers the relations its own way, so the order says nothing.
		sheets += fmt.Sprintf(`<sheet name="%s" sheetId="%d" r:id="rId%d"/>`, tab[0], i+1, 40-i)
		rels += fmt.Sprintf(`<Relationship Id="rId%d" Target="worksheets/sheet%d.xml"/>`, 40-i, i+1)
		put(fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1), `<worksheet `+ns+`><sheetData>`+tab[1]+`</sheetData></worksheet>`)
	}
	put("xl/workbook.xml", `<workbook `+ns+`><sheets>`+sheets+`</sheets></workbook>`)
	put("xl/_rels/workbook.xml.rels", `<Relationships>`+rels+`</Relationships>`)
	put("xl/sharedStrings.xml", `<sst `+ns+`><si><t>Shared &amp; Found</t></si><si><r><t>Two </t></r><r><rPr><b/></rPr><t>Runs</t></r></si></sst>`)
	fill := func(rgb string) string {
		return `<fill><patternFill patternType="solid"><fgColor rgb="` + rgb + `"/></patternFill></fill>`
	}
	put("xl/styles.xml", `<styleSheet `+ns+`><fills><fill><patternFill patternType="none"/></fill>`+fill("FF6AA84F")+fill("FF0000FF")+fill("FFB7B7B7")+`</fills>
		<cellXfs><xf fillId="0"/><xf fillId="1"/><xf fillId="2"/><xf fillId="3"/></cellXfs></styleSheet>`)
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func text(ref, s string) string {
	return `<c r="` + ref + `" t="inlineStr"><is><t>` + s + `</t></is></c>`
}

const discs = `
<row r="1"><c r="A1" t="b"><v>1</v></c><c r="B1" t="s"><v>0</v></c><c r="C1"><v>1999.0</v></c><c r="D1" s="1" t="inlineStr"><is><t>C</t></is></c><c r="E1" t="inlineStr"><is><t>Ripped:</t></is></c><c r="F1"><v>2</v></c></row>
<row r="2"><c r="A2" t="b"><v>0</v></c><c r="B2" t="s"><v>1</v></c><c r="C2" t="str"><v>2001-04</v></c><c r="D2" s="2"/></row>
<row r="4"><c r="A4" t="inlineStr"><is><t>x</t></is></c><c r="B4" t="inlineStr"><is><t>  Bad   Disc </t></is></c><c r="C4" t="inlineStr"><is><t>1980</t></is></c><c r="D4" s="3"/><c r="E4" t="inlineStr"><is><t>scratched</t></is></c></row>
<row r="5"><c r="A5" t="inlineStr"><is><t>?</t></is></c><c r="B5"><v>1984.0</v></c></row>
<row r="6"><c r="A6" t="b"><v>0</v></c></row>`

func TestYear(t *testing.T) {
	for s, want := range map[string]string{"1999": "1999", "2005-08": "2005-08", "38565": "2005-08", "": "", "2019-": "2019-"} {
		if got := year(s); got != want {
			t.Errorf("year(%s) = %s, want %s", s, got, want)
		}
	}
}

func TestWorkbook(t *testing.T) {
	r := Reader{Tab: "ripping  checklist"}
	other := `<row r="1">` + text("B1", "Title") + `</row>`
	s, err := r.parse(book(t, [2]string{"Data", other}, [2]string{"Ripping Checklist", discs}), false)
	if err != nil {
		t.Fatal(err)
	}
	want := []Row{
		{Row: 1, Mark: Ripped, Title: "Shared & Found", Year: "1999", Format: "4K", Criterion: true},
		{Row: 2, Mark: Todo, Title: "Two Runs", Year: "2001-04", Format: "Blu-ray"},
		{Row: 4, Mark: Failed, Title: "Bad Disc", Year: "1980", Format: "DVD", Note: "scratched"},
		{Row: 5, Mark: Problem, Title: "1984"},
	}
	if !slices.Equal(s.Rows, want) || !s.Colours || s.Tab != "Ripping Checklist" {
		t.Fatalf("got %+v", s)
	}
}

// The wrong tab is never read in place of the right one.
func TestTabByName(t *testing.T) {
	r := Reader{Tab: "Ripping Checklist"}
	one := book(t, [2]string{"Sheet1", discs})
	if _, err := r.parse(one, false); err == nil || !strings.Contains(err.Error(), "Sheet1") {
		t.Fatalf("a workbook without the tab: %v", err)
	}
	if s, err := r.parse(one, true); err != nil || len(s.Rows) != 4 {
		t.Fatalf("the one tab that was asked for: %v", err)
	}
	catalogue := `<row r="1">` + text("B1", "Title") + `</row><row r="2">` + text("A2", "G") + text("B2", "A Film") + `</row><row r="3">` + text("B3", "Another") + `</row>`
	if _, err := r.parse(book(t, [2]string{"Data", catalogue}), true); err == nil || !strings.Contains(err.Error(), "does not look like") {
		t.Fatalf("another list: %v", err)
	}
}

func TestCSV(t *testing.T) {
	r := Reader{Tab: "Ripping Checklist"}
	s, err := r.parse([]byte("\xef\xbb\xbfRipped,Title,Year\r\nTRUE,\"One, Two\",1999,C\r\nFALSE,\"A \"\"Quoted\"\" One\",2001\r\nX,Three\r\n"), true)
	if err != nil {
		t.Fatal(err)
	}
	want := []Row{{Row: 2, Mark: Ripped, Title: "One, Two", Year: "1999", Criterion: true}, {Row: 3, Mark: Todo, Title: `A "Quoted" One`, Year: "2001"}, {Row: 4, Mark: Failed, Title: "Three"}}
	if !slices.Equal(s.Rows, want) || s.Colours {
		t.Fatalf("got %+v", s)
	}
}

func TestDamagedWorkbook(t *testing.T) {
	good := book(t, [2]string{"Ripping Checklist", discs})
	r := Reader{Tab: "Ripping Checklist"}
	for n := 4; n < len(good); n += 97 {
		if _, err := r.parse(good[:n], false); err == nil {
			t.Fatalf("a workbook cut off at %d of %d was accepted", n, len(good))
		}
	}
}

func TestFormat(t *testing.T) {
	for rgb, want := range map[string]string{"6AA84F": "4K", "00FF00": "4K", "0000FF": "Blu-ray", "3C78D8": "Blu-ray", "B7B7B7": "DVD", "999999": "DVD", "FFFFFF": "", "000000": "", "FF0000": "", "": ""} {
		if got := format(rgb); got != want {
			t.Errorf("format(%s) = %q, want %q", rgb, got, want)
		}
	}
}

func TestAddresses(t *testing.T) {
	for link, want := range map[string]string{
		"https://docs.google.com/spreadsheets/d/e/2PACX-1v_x/pub?output=xlsx":                          "https://docs.google.com/spreadsheets/d/e/2PACX-1v_x/pub?output=xlsx",
		" https://docs.google.com/spreadsheets/d/e/2PACX-1v_x/pubhtml?gid=12&single=true ":             "https://docs.google.com/spreadsheets/d/e/2PACX-1v_x/pub?gid=12&output=xlsx&single=true",
		"https://docs.google.com/spreadsheets/d/e/2PACX-1v_x/pub?gid=12&single=true&output=csv&x=evil": "https://docs.google.com/spreadsheets/d/e/2PACX-1v_x/pub?gid=12&output=xlsx&single=true",
		"https://docs.google.com/spreadsheets/d/abc-DEF_1/edit?gid=7#gid=7":                            "https://docs.google.com/spreadsheets/d/abc-DEF_1/export?format=xlsx",
		"https://docs.google.com/spreadsheets/u/0/d/abc/edit":                                          "https://docs.google.com/spreadsheets/d/abc/export?format=xlsx",
	} {
		got, err := addresses(link)
		if err != nil || got[0].url != want {
			t.Errorf("addresses(%s) = %v, %v; want %s first", link, got, err, want)
		}
	}
	for _, link := range []string{"", "x", "http://docs.google.com/spreadsheets/d/abc/edit", "https://docs.google.com.evil.test/spreadsheets/d/abc", "https://docs.google.com@evil.test/spreadsheets/d/abc",
		"https://docs.google.com:8443/spreadsheets/d/abc", "https://docs.google.com/document/d/abc/edit", "https://script.google.com/macros/s/abc/exec", "https://192.168.1.1/spreadsheets/d/abc"} {
		if got, err := addresses(link); err == nil {
			t.Errorf("addresses(%q) = %v, want an error", link, got)
		}
	}
}

type fakeGoogle func(*http.Request) *http.Response

func (f fakeGoogle) RoundTrip(r *http.Request) (*http.Response, error) {
	resp := f(r)
	if resp == nil {
		return nil, errors.New("no route to host")
	}
	resp.Request = r
	if resp.Header == nil {
		resp.Header = http.Header{}
	}
	return resp, nil
}

func answer(code int, body []byte) *http.Response {
	return &http.Response{StatusCode: code, Status: fmt.Sprint(code, " ", http.StatusText(code)), Body: io.NopCloser(bytes.NewReader(body))}
}

func redirect(to string) *http.Response {
	r := answer(307, nil)
	r.Header = http.Header{"Location": {to}}
	return r
}

// Whatever Google answers, the sheet is only ever asked for: no other kind of
// request, no body, and nothing that says who is asking.
func TestOnlyReads(t *testing.T) {
	good := book(t, [2]string{"Ripping Checklist", discs})
	const secret = "2PACX-secret"
	link := "https://docs.google.com/spreadsheets/d/e/" + secret + "/pub?gid=5&single=true&output=xlsx"
	for name, c := range map[string]struct {
		google fakeGoogle
		link   string
		rows   int
		err    string
	}{
		"direct": {func(*http.Request) *http.Response { return answer(200, good) }, link, 4, ""},
		"download server": {func(r *http.Request) *http.Response {
			if r.URL.Host == "docs.google.com" {
				return redirect("https://doc-0s-sheets.googleusercontent.com/pub/x")
			}
			return answer(200, good)
		}, link, 4, ""},
		"only csv": {func(r *http.Request) *http.Response {
			if r.URL.Query().Get("output") != "csv" {
				return answer(400, []byte("Sorry"))
			}
			return answer(200, []byte("TRUE,One,1999\nFALSE,Two,2000\n"))
		}, link, 2, ""},
		"no such tab, whole document": {func(r *http.Request) *http.Response {
			if r.URL.Query().Get("output") == "csv" { // whichever tab is first
				return answer(200, []byte("TRUE,A Record,1959\n"))
			}
			return answer(200, book(t, [2]string{"Records", discs}, [2]string{"Discs", discs}))
		}, "https://docs.google.com/spreadsheets/d/e/" + secret + "/pub", 0, "the link shows: Records, Discs"},
		"broken redirect": {func(*http.Request) *http.Response {
			return redirect("https://doc-0.googleusercontent.com/" + secret + "/%zz")
		}, link, 0, "cannot be read"},
		"web page":            {func(*http.Request) *http.Response { return answer(200, []byte("<!DOCTYPE html><html>")) }, link, 0, "web page instead"},
		"not published":       {func(*http.Request) *http.Response { return redirect("https://accounts.google.com/ServiceLogin?x=1") }, link, 0, "not published"},
		"refused":             {func(*http.Request) *http.Response { return answer(401, nil) }, link, 0, "not published"},
		"stopped publishing":  {func(*http.Request) *http.Response { return answer(404, nil) }, link, 0, "stopped being published"},
		"sent elsewhere":      {func(*http.Request) *http.Response { return redirect("https://192.168.1.1/admin") }, link, 0, "192.168.1.1"},
		"sent to plain http":  {func(*http.Request) *http.Response { return redirect("http://docs.google.com/x") }, link, 0, "docs.google.com"},
		"sent round in loops": {func(r *http.Request) *http.Response { return redirect(r.URL.String()) }, link, 0, "too many times"},
		"no network":          {func(*http.Request) *http.Response { return nil }, link, 0, "no route"},
		"ordinary link":       {func(*http.Request) *http.Response { return answer(200, good) }, "https://docs.google.com/spreadsheets/d/" + secret + "/edit#gid=0", 4, ""},
	} {
		t.Run(name, func(t *testing.T) {
			asked := 0
			r := Reader{URL: c.link, Tab: "Ripping Checklist", Transport: fakeGoogle(func(req *http.Request) *http.Response {
				asked++
				if req.Method != http.MethodGet || req.Body != nil || len(req.Cookies()) != 0 || req.Header.Get("Authorization") != "" {
					t.Errorf("sent %s %s with %v", req.Method, req.URL, req.Header)
				}
				if h := req.URL.Hostname(); h != "docs.google.com" && !strings.HasSuffix(h, ".googleusercontent.com") {
					t.Errorf("asked %s", h)
				}
				return c.google(req)
			})}
			s, err := r.Read(context.Background())
			if c.err == "" {
				if err != nil || len(s.Rows) != c.rows {
					t.Fatalf("rows %d, err %v", len(s.Rows), err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Fatalf("err = %v, want %q", err, c.err)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("the message gives the link away: %v", err)
			}
			if asked > 10 {
				t.Errorf("asked %d times", asked)
			}
		})
	}
}

func TestSeasons(t *testing.T) {
	for title, want := range map[string][]int{
		"Some Show: Seasons 1-3": {1, 2, 3}, "Some Show: Seasons 1 & 2": {1, 2}, "Some Show (Season 4)": {4}, "Some Show, Seasons 1, 2 and 5": {1, 2, 5},
		"Some Show: Seasons 1-2 (Slip Cover)": {1, 2}, "Some Show: Season 3 [Steelbook] (Imported)": {3}, "Some Show: Season 2 - Steelbook": {2},
		"Some Show: The Complete Second Season": {2}, "Some Show - Season One (Steelbook)": {1}, "The Seventh Seal": nil,
		"Some Show": nil, "Open Season": nil, "Open Season 2": {2},
	} {
		if got := (Row{Title: title}).Seasons(); !slices.Equal(got, want) {
			t.Errorf("Seasons(%s) = %v, want %v", title, got, want)
		}
	}
}

// A cell full of rubbish costs no time.
func TestHugeCell(t *testing.T) {
	var ranges []string
	for i := range 4000 {
		ranges = append(ranges, fmt.Sprintf("%d-%d", i*100, i*100+99))
	}
	start := time.Now()
	s, err := parseCSV([]byte("TRUE,\"Show Seasons "+strings.Join(ranges, ",")+"\",1999\nTRUE,"+strings.Repeat("(a)", 20000)+",1999\n"), "x")
	if err != nil || len(s.Rows) != 2 {
		t.Fatalf("%d rows, %v", len(s.Rows), err)
	}
	ix := NewIndex([]Entry{{Titles: []string{"Show"}, Year: 1999}})
	for _, r := range s.Rows {
		ix.Find(r)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %s", d)
	}
}

func TestFind(t *testing.T) {
	library := []Entry{
		0:  {Titles: []string{"Final Stop"}, Year: 2000},
		1:  {Titles: []string{"The Final Stop"}, Year: 2009},
		2:  {Titles: []string{"Rome"}, Year: 1972},
		3:  {Titles: []string{"Rome"}, Year: 2018},
		4:  {Titles: []string{"Rise of the Island of Cats"}, Year: 2011},
		5:  {Titles: []string{"Der Himmel über Köln", "The Sky over Cologne"}, Year: 1987},
		6:  {Titles: []string{"(500) Nights of Winter"}, Year: 2009},
		7:  {Titles: []string{"Spider-Boy II"}, Year: 2004},
		8:  {Titles: []string{"The Festival Film"}, Year: 2024, OtherYear: 2022},
		9:  {Titles: []string{"Small Snail with Boots On"}, Year: 2022},
		10: {Titles: []string{"Same Name"}, Year: 1999},
		11: {Titles: []string{"Same Name"}, Year: 1999},
		12: {Titles: []string{"WALL·E", "Wall-E"}, Year: 2008},
		13: {Titles: []string{"Seekers of the Lost Barque"}, Year: 1981},
		14: {Titles: []string{"The Legend of Lora"}, Year: 2012},
		15: {Titles: []string{"Amélie", "Le Fabuleux Destin d'Amélie Poulain"}, Year: 2001},
		16: {Titles: []string{"The Fall Girl"}, Year: 2024},
		17: {Titles: []string{"寄生虫", "기생충"}, Year: 2019},
		18: {Titles: []string{"Visitor"}, Year: 1979},
		19: {Titles: []string{"Visitor Returns"}, Year: 1997},
		20: {Titles: []string{"Closed Season 2"}, Year: 2008},
	}
	ix := NewIndex(library)
	for _, c := range []struct {
		title, year string
		at          int
		maybe, like []int
	}{
		{"Final Stop", "2000", 0, nil, nil},
		{"The Final Stop", "2009", 1, nil, nil},
		{"Final Stop", "2009", 1, nil, nil}, // the year tells them apart
		{"Rome", "1972", 2, nil, nil},
		{"Rome", "2018", 3, nil, nil},
		{"Rome", "1990", -1, []int{2, 3}, nil},
		{"Island of Cats, Rise of the", "2011", 4, nil, nil},
		{"The Sky over Cologne (Der Himmel über Köln)", "1987", 5, nil, nil},
		{"Sky Over Cologne (Der Himmel uber Koln)", "1987", 5, nil, nil},
		{"(500) Nights of Winter", "2009", 6, nil, nil},
		{"Spiderboy 2 (Steelbook)", "2004", 7, nil, nil},
		{"The Festival Film (Fancy Slip Cover)", "2022", 8, nil, nil},
		{"Small Snail with Boots On", "2021", 9, nil, nil}, // off by one, only one of that name
		{"Small Snail with Boots On", "2005", -1, []int{9}, nil},
		{"Same Name", "1999", -1, []int{10, 11}, nil},
		{"Wall-E: Collector's Edition", "2008", 12, nil, nil},
		{"(Jo Bones and the) Seekers of the Lost Barque", "1981", 13, nil, nil},
		{"Avatars: The Legend of Lora", "2012-14", 14, nil, nil},
		{"Amelie", "2001", 15, nil, nil},
		{"Amelie", "", 15, nil, nil},
		{"The Fall", "2006", -1, nil, nil},
		{"The Fall", "2023", -1, nil, []int{16}},
		{"Cat Max: The Fall Girl Returns Home", "2024", -1, nil, nil}, // shares words, not a title
		{"Parasites (기생충)", "2019", 17, nil, nil},
		{"Visitor: Returns - Special Edition", "1997", 19, nil, nil},
		{"Visitor: Returns - Two-Disc Limited Edition - Steelbook", "1997", 19, nil, nil},
		{"Visitor - Director's Edition", "1979", 18, nil, nil},
		{"Closed Season 2", "2008", 20, nil, nil},
		{"Nowhere to Be Found", "1999", -1, nil, nil},
	} {
		got := ix.Find(Row{Title: c.title, Year: c.year})
		if got.At != c.at || !slices.Equal(got.Maybe, c.maybe) || !slices.Equal(got.Like, c.like) {
			t.Errorf("Find(%s, %s) = %+v, want %d %v %v", c.title, c.year, got, c.at, c.maybe, c.like)
		}
	}
	if got := ix.Search("final st", 9); !slices.Equal(got, []int{0, 1}) {
		t.Errorf("Search = %v", got)
	}
	if got := ix.Search("  ", 9); got != nil {
		t.Errorf("Search for nothing = %v", got)
	}
}

func TestShows(t *testing.T) {
	ix := NewIndex([]Entry{{Titles: []string{"Harbour (2017)"}, Year: 2017}, {Titles: []string{"Long Runner"}, Year: 2003}})
	for _, c := range []struct {
		title, year string
		at          int
	}{
		{"Harbour", "2017-19", 0},
		{"Harbour", "1981-89", -1},              // the older show of that name
		{"Long Runner: Season 4", "2006-07", 1}, // a later season of it
		{"Long Runner: Season 4 (Slip Cover)", "2006", 1},
		{"Long Runner: The Complete Series", "2003", 1},
		{"Long Runner: The Complete Third Season", "2005", 1},
		{"Long Runner: Season 1", "2018-19", -1}, // a new show of that name
		{"Long Runner", "2010-12", -1},
	} {
		r := Row{Title: c.title, Year: c.year}
		if !r.TV() {
			t.Errorf("%s %s is a show", c.title, c.year)
		}
		if got := ix.Find(r); got.At != c.at {
			t.Errorf("Find(%s, %s) = %+v, want %d", c.title, c.year, got, c.at)
		}
	}
	for _, title := range []string{"A Film", "Agent Bold: The Complete Collection", "A Film (Steelbook)"} {
		if (Row{Title: title, Year: "1999"}).TV() {
			t.Errorf("%s is not a show", title)
		}
	}
}
