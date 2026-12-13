// SPDX-FileCopyrightText: 2026 Kate O'Grady
// SPDX-License-Identifier: AGPL-3.0-or-later

package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Repo is where releases are published.
const Repo = "kate-0713/linnet"

// Release is a published release.
type Release struct {
	Version     Version
	URL         string // its page on GitHub
	PublishedAt time.Time
	Assets      map[string]string // file name → download URL
}

// Status is what the checker knows.
type Status struct {
	Current   string
	Latest    *Release // nil until a check succeeds
	CheckedAt time.Time
	Err       string
}

// UpdateAvailable reports whether Latest is newer than this build. Builds
// that aren't releases never are: there's nothing to compare.
func (s Status) UpdateAvailable() bool {
	cur, ok := ParseVersion(s.Current)
	return ok && s.Latest != nil && cur.Less(s.Latest.Version)
}

// Checker asks GitHub for the newest release, once a day while enabled.
// Nothing is sent but the request itself (with Linnet's version in the
// User-Agent): no instance details.
type Checker struct {
	Current string
	// Enabled says whether checking is on (an admin setting).
	Enabled func(context.Context) (bool, error)
	// API is GitHub's API root; tests point it elsewhere.
	API    string
	Client *http.Client
	Log    *slog.Logger
	now    func() time.Time

	mu     sync.Mutex
	status Status
}

// NewChecker returns a Checker for this build.
func NewChecker(current string, enabled func(context.Context) (bool, error), log *slog.Logger) *Checker {
	return &Checker{
		Current: current, Enabled: enabled, API: "https://api.github.com", Log: log,
		Client: &http.Client{Timeout: 20 * time.Second},
		now:    time.Now, status: Status{Current: current},
	}
}

// Status returns what the last check found.
func (c *Checker) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

// Run checks at start and then daily, while enabled, until ctx ends.
func (c *Checker) Run(ctx context.Context) {
	t := time.NewTicker(24 * time.Hour)
	defer t.Stop()
	for {
		if on, err := c.Enabled(ctx); err == nil && on {
			if err := c.Check(ctx); err != nil {
				c.Log.Warn("release check", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Check asks for the latest release now. Pre-releases and drafts aren't
// "latest" on GitHub, so they never show.
func (c *Checker) Check(ctx context.Context) error {
	r, err := c.latest(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.status.CheckedAt = c.now()
	if err != nil {
		c.status.Err = err.Error()
		return err
	}
	c.status.Latest, c.status.Err = r, ""
	return nil
}

type ghRelease struct {
	TagName     string    `json:"tag_name"`
	HTMLURL     string    `json:"html_url"`
	PublishedAt time.Time `json:"published_at"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	Assets      []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

func (c *Checker) latest(ctx context.Context) (*Release, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.API, "/")+"/repos/"+Repo+"/releases/latest", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "linnet/"+c.Current)
	resp, err := c.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("couldn't reach GitHub: %w", err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return nil, errors.New("no release has been published yet")
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("GitHub answered %d", resp.StatusCode)
	}
	var g ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&g); err != nil {
		return nil, fmt.Errorf("GitHub's answer couldn't be read: %w", err)
	}
	v, ok := ParseVersion(g.TagName)
	if !ok || g.Draft || g.Prerelease {
		return nil, fmt.Errorf("the latest release %q isn't a version", g.TagName)
	}
	r := &Release{Version: v, URL: g.HTMLURL, PublishedAt: g.PublishedAt, Assets: map[string]string{}}
	if !strings.HasPrefix(r.URL, "https://github.com/"+Repo+"/") {
		r.URL = "https://github.com/" + Repo + "/releases/tag/" + v.String()
	}
	for _, a := range g.Assets {
		r.Assets[a.Name] = a.URL
	}
	return r, nil
}
