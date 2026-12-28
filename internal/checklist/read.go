// Package checklist reads a person's own list of discs from a Google Sheet
// and works out which film or show in the library each row is.
//
// It can only read. The sheet is fetched from a link that Google serves to
// anyone who has it, with plain GET requests and no Google sign-in, so there
// is nothing here that could change the sheet, and Google would refuse it if
// there were.
package checklist

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Mark is what a row's first column says.
type Mark string

const (
	Ripped  Mark = "ripped"  // ticked
	Todo    Mark = "todo"    // not ticked, or empty
	Failed  Mark = "failed"  // X
	Problem Mark = "problem" // ?
)

// Row is one disc of the list.
type Row struct {
	Row       int    `json:"row"` // as numbered in the sheet
	Mark      Mark   `json:"mark"`
	Title     string `json:"title"`
	Year      string `json:"year"`             // as written: "1999", or "2005-08" for a show
	Format    string `json:"format,omitempty"` // 4K, Blu-ray, DVD, or "" when the colour is not known
	Criterion bool   `json:"criterion,omitempty"`
	Note      string `json:"note,omitempty"`
}

// Sheet is the list as it was read.
type Sheet struct {
	Tab  string
	Rows []Row
	// Colours: the copy that was read has cell colours, which is where the
	// disc format is.
	Colours bool
}

// Reader fetches the list.
type Reader struct {
	// URL is the link made with File > Share > Publish to web, or the
	// address of a sheet that anyone with the link can view.
	URL string
	// Tab names the tab with the list.
	Tab string
	// Transport replaces the network (tests).
	Transport http.RoundTripper
}

const (
	maxDownload = 32 << 20
	timeout     = 45 * time.Second
)

var (
	published = regexp.MustCompile(`^/spreadsheets/(?:u/\d+/)?d/e/([\w-]+)(?:/|$)`)
	ordinary  = regexp.MustCompile(`^/spreadsheets/(?:u/\d+/)?d/([\w-]+)(?:/|$)`)
	digits    = regexp.MustCompile(`^\d+$`)
)

// address is one way to ask Google for the list.
type address struct {
	url string
	// oneTab: Google sends a single tab, the one the link names.
	oneTab bool
}

// addresses turns the link a person pasted into the downloads to try, best
// first: a workbook has the cell colours, a CSV file only the text.
func addresses(link string) ([]address, error) {
	link = strings.TrimSpace(link)
	if link == "" {
		return nil, errors.New("no link to a sheet is set")
	}
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.Host != "docs.google.com" {
		return nil, errors.New("this is not a Google Sheets link; it should start with https://docs.google.com/spreadsheets/")
	}
	gid := u.Query().Get("gid")
	if f, err := url.ParseQuery(u.Fragment); err == nil && gid == "" {
		gid = f.Get("gid")
	}
	if !digits.MatchString(gid) {
		gid = ""
	}
	build := func(path string, q url.Values) string {
		return (&url.URL{Scheme: "https", Host: "docs.google.com", Path: path, RawQuery: q.Encode()}).String()
	}
	if m := published.FindStringSubmatch(u.Path); m != nil {
		path := "/spreadsheets/d/e/" + m[1] + "/pub"
		if gid == "" {
			// As CSV this would be whichever tab comes first, without its name.
			return []address{{build(path, url.Values{"output": {"xlsx"}}), false}}, nil
		}
		one := url.Values{"gid": {gid}, "single": {"true"}}
		with := func(output string) url.Values {
			q := url.Values{"output": {output}}
			for k, v := range one {
				q[k] = v
			}
			return q
		}
		return []address{
			{build(path, with("xlsx")), true},
			{build(path, url.Values{"output": {"xlsx"}}), false},
			{build(path, with("csv")), true},
		}, nil
	}
	if m := ordinary.FindStringSubmatch(u.Path); m != nil {
		// The tab in an ordinary link is whichever was open when it was
		// copied, so the whole workbook is read and the tab found by name.
		return []address{{build("/spreadsheets/d/"+m[1]+"/export", url.Values{"format": {"xlsx"}}), false}}, nil
	}
	return nil, errors.New("this is not a link to a Google Sheet")
}

var errPrivate = errors.New("Google asks for a sign-in: the sheet is not published. In the sheet, choose File, Share, Publish to web, and paste the link it gives you")

// client follows Google's redirects to its download servers and nowhere else.
func (r *Reader) client() *http.Client {
	return &http.Client{
		Timeout:   timeout,
		Transport: r.Transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			host := req.URL.Hostname()
			switch {
			case host == "accounts.google.com":
				return errPrivate
			case len(via) > 6:
				return errors.New("Google redirected too many times")
			case req.URL.Scheme != "https" || (host != "docs.google.com" && !strings.HasSuffix(host, ".googleusercontent.com")):
				return fmt.Errorf("Google sent the request on to %s, which is not one of its download servers", host)
			}
			return nil
		},
	}
}

// Read fetches the list.
func (r *Reader) Read(ctx context.Context) (Sheet, error) {
	list, err := addresses(r.URL)
	if err != nil {
		return Sheet{}, err
	}
	c := r.client()
	var first error
	for _, a := range list {
		var sheet Sheet
		data, err := fetch(ctx, c, a.url)
		if err == nil {
			sheet, err = r.parse(data, a.oneTab)
		}
		if err == nil {
			return sheet, nil
		}
		if first == nil {
			first = err
		}
		// Another format does not help when Google cannot be reached or
		// will not show the sheet at all.
		var ue *url.Error
		if errors.Is(err, errPrivate) || errors.As(err, &ue) || ctx.Err() != nil {
			break
		}
	}
	return Sheet{}, first
}

func fetch(ctx context.Context, c *http.Client, addr string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		if errors.Is(err, errPrivate) {
			return nil, errPrivate
		}
		// The address is as good as a password for reading the list, so it
		// stays out of the message.
		var ue *url.Error
		if errors.As(err, &ue) {
			if strings.Contains(ue.Err.Error(), "Location header") { // quotes the address
				ue.Err = errors.New("Google sent the request on to an address that cannot be read")
			}
			return nil, &url.Error{Op: "read", URL: "the sheet", Err: ue.Err}
		}
		return nil, err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, errPrivate
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return nil, errors.New("Google does not know this link. It may have stopped being published; copy it again from File, Share, Publish to web")
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("Google answered %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDownload+1))
	if err != nil {
		return nil, &url.Error{Op: "read", URL: "the sheet", Err: err}
	}
	if len(data) > maxDownload {
		return nil, errors.New("the sheet is larger than 32 MB; publish only the tab with the list")
	}
	return data, nil
}

// parse goes by what arrived rather than what was asked for.
func (r *Reader) parse(data []byte, oneTab bool) (Sheet, error) {
	switch head := bytes.ToLower(bytes.TrimSpace(data[:min(len(data), 512)])); {
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		return parseWorkbook(data, r.Tab, oneTab)
	case bytes.HasPrefix(head, []byte("<!doctype html")) || bytes.HasPrefix(head, []byte("<html")):
		return Sheet{}, errors.New("Google sent a web page instead of the list. Publish the tab again and choose Microsoft Excel (.xlsx) instead of Web page")
	case oneTab:
		return parseCSV(data, r.Tab)
	}
	return Sheet{}, errors.New("Google sent something that is not a workbook")
}
