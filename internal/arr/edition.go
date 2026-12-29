package arr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
)

// Radarr keeps the edition with a movie's file. It takes it from the file name
// when it imports, but only the names it knows ("Final Cut", not "Workprint"),
// and ignores the one given with an import. So it is set on the file after.

// SetEdition has Radarr keep an edition with a movie's file; "" removes it. It
// reports whether Radarr had another one.
func (c *Client) SetEdition(ctx context.Context, fileID int, edition string) (bool, error) {
	if c.Kind != Radarr {
		return false, errors.New("editions need Radarr")
	}
	path := "/moviefile/" + strconv.Itoa(fileID)
	var raw map[string]any
	if err := c.do(ctx, http.MethodGet, path, nil, nil, &raw); err != nil {
		return false, err
	}
	if int(num(raw["id"])) != fileID {
		return false, fmt.Errorf("%s: file %d not found", c.Kind, fileID)
	}
	if had, _ := raw["edition"].(string); had == edition {
		return false, nil
	}
	raw["edition"] = edition
	return true, c.do(ctx, http.MethodPut, path, nil, raw, nil)
}

// RenameFile has Radarr name a movie's file by its format again. It does so
// when it is done with what it is at, which can be a long copy, so this does
// not wait for it.
func (c *Client) RenameFile(ctx context.Context, movieID, fileID int) error {
	if c.Kind != Radarr {
		return errors.New("movies need Radarr")
	}
	return c.do(ctx, http.MethodPost, "/command", nil, map[string]any{"name": "RenameFiles", "movieId": movieID, "files": []int{fileID}}, nil)
}

// EditionToken is what puts the edition into Radarr's file names so that Plex
// reads it.
const EditionToken = "{edition-{Edition Tags}}"

var reEditionToken = regexp.MustCompile(`(?i)\{[^{}a-z]*edition[ ._-]?tags[^{}]*\}`)

// Naming is how Radarr names movie files.
type Naming struct {
	Rename bool   `json:"renameMovies"`
	Format string `json:"standardMovieFormat"`
}

// Naming reads how Radarr names movie files.
func (c *Client) Naming(ctx context.Context) (Naming, error) {
	var n Naming
	if c.Kind != Radarr {
		return n, errors.New("movies need Radarr")
	}
	return n, c.do(ctx, http.MethodGet, "/config/naming", nil, nil, &n)
}

// HasEdition reports whether file names say the edition.
func (n Naming) HasEdition() bool { return reEditionToken.MatchString(n.Format) }
