// Package github is a read-only client for the parts of the GitHub API the dashboard needs.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/evref/inda-grading-dashboard/internal/grading"
)

// MaxConcurrent caps requests in flight during a sync (spec 4).
const MaxConcurrent = 8

// errNotGET is returned by getOnlyTransport for anything but a GET.
var errNotGET = errors.New("refused: this program only reads from GitHub")

// getOnlyTransport is the read-only guarantee (spec 2.1). Every request to
// GitHub goes through it, so a non-GET can't leave this program.
type getOnlyTransport struct{ next http.RoundTripper }

func (t getOnlyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodGet {
		return nil, fmt.Errorf("%w (%s %s)", errNotGET, r.Method, r.URL.Path)
	}
	return t.next.RoundTrip(r)
}

// Client reads from the GitHub API. Its only way of talking to GitHub is get.
type Client struct {
	base  *url.URL
	token string
	http  *http.Client
}

// NewClient returns a read-only client for a GitHub API base URL.
func NewClient(baseURL, token string) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(baseURL, "/"))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid base_url %q", baseURL)
	}
	return &Client{
		base:  u,
		token: token,
		http: &http.Client{
			Timeout:   30 * time.Second,
			Transport: getOnlyTransport{next: http.DefaultTransport},
		},
	}, nil
}

var (
	linkNext = regexp.MustCompile(`<([^>]+)>\s*;\s*rel="next"`)
	linkLast = regexp.MustCompile(`<([^>]+)>\s*;\s*rel="last"`)
)

// getAll fetches every page of a list endpoint, appending into out one page at
// a time through decode.
func (c *Client) getAll(ctx context.Context, path string, decode func([]byte) error) error {
	next := c.base.String() + path
	for next != "" {
		body, link, err := c.get(ctx, next)
		if err != nil {
			return err
		}
		if err := decode(body); err != nil {
			return fmt.Errorf("unexpected response from GitHub: %w", err)
		}
		next = ""
		if m := linkNext.FindStringSubmatch(link); m != nil {
			next = m[1]
		}
	}
	return nil
}

func (c *Client) get(ctx context.Context, raw string) (body []byte, link string, err error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, "", err
	}
	// Pagination links come from the response, so never send the token elsewhere.
	if u.Host != c.base.Host {
		return nil, "", fmt.Errorf("refusing to follow a link to another host (%s)", u.Host)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", "token "+c.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", c.networkError(err)
	}
	defer resp.Body.Close()
	body, err = io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", c.networkError(err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", c.statusError(resp, u.Path)
	}
	return body, resp.Header.Get("Link"), nil
}

func (c *Client) networkError(err error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	var netErr net.Error
	var dnsErr *net.DNSError
	if errors.As(err, &netErr) || errors.As(err, &dnsErr) {
		return fmt.Errorf("couldn't reach %s. Are you on a network that can reach KTH?", c.base.Host)
	}
	return fmt.Errorf("couldn't read from %s: %w", c.base.Host, err)
}

func (c *Client) statusError(resp *http.Response, path string) error {
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		return errors.New("GitHub rejected the token in your repobee config (401)")
	case http.StatusForbidden, http.StatusTooManyRequests:
		if resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != "" {
			return fmt.Errorf("GitHub rate limit reached (%d). Try again later", resp.StatusCode)
		}
		return fmt.Errorf("GitHub denied access to %s (%d)", path, resp.StatusCode)
	default:
		return fmt.Errorf("GitHub answered %d for %s", resp.StatusCode, path)
	}
}

// Repo is a repository in the org.
type Repo struct {
	Name string `json:"name"`
	URL  string `json:"html_url"`
}

// ListRepos returns every repository in org. The first page says how many there
// are, and the rest are fetched at the same time, at most MaxConcurrent at once.
func (c *Client) ListRepos(ctx context.Context, org string) ([]Repo, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	path := "/orgs/" + url.PathEscape(org) + "/repos?per_page=100"
	first, link, err := c.repoPage(ctx, c.base.String()+path)
	if err != nil {
		return nil, err
	}
	last, pageURL := lastPage(link)
	if last == 0 {
		// No usable page count: follow the next links one by one.
		if m := linkNext.FindStringSubmatch(link); m != nil {
			return c.followRepos(ctx, first, m[1])
		}
		return first, nil
	}

	pages := make([][]Repo, last)
	pages[0] = first
	var (
		wg       sync.WaitGroup
		errOnce  sync.Once
		firstErr error
		sem      = make(chan struct{}, MaxConcurrent)
		lastLink string // the last page's Link header
	)
loop:
	for n := 2; n <= last; n++ {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break loop
		}
		wg.Go(func() {
			defer func() { <-sem }()
			repos, link, err := c.repoPage(ctx, pageURL(n))
			if err != nil {
				errOnce.Do(func() { firstErr = err; cancel() })
				return
			}
			pages[n-1] = repos
			if n == last {
				lastLink = link
			}
		})
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	repos := slices.Concat(pages...)
	// The list may have grown by a page since the first one was fetched.
	if m := linkNext.FindStringSubmatch(lastLink); m != nil {
		return c.followRepos(ctx, repos, m[1])
	}
	return repos, nil
}

// followRepos appends the page at next, and every page after it, to repos.
func (c *Client) followRepos(ctx context.Context, repos []Repo, next string) ([]Repo, error) {
	for next != "" {
		page, link, err := c.repoPage(ctx, next)
		if err != nil {
			return nil, err
		}
		repos = append(repos, page...)
		next = ""
		if m := linkNext.FindStringSubmatch(link); m != nil {
			next = m[1]
		}
	}
	return repos, nil
}

func (c *Client) repoPage(ctx context.Context, raw string) (repos []Repo, link string, err error) {
	body, link, err := c.get(ctx, raw)
	if err != nil {
		return nil, "", err
	}
	if err := json.Unmarshal(body, &repos); err != nil {
		return nil, "", fmt.Errorf("unexpected response from GitHub: %w", err)
	}
	return repos, link, nil
}

// lastPage reads the number of the last page from a Link header, and returns a
// function giving any page's URL. The number is 0 when the header has none.
func lastPage(link string) (int, func(n int) string) {
	m := linkLast.FindStringSubmatch(link)
	if m == nil {
		return 0, nil
	}
	u, err := url.Parse(m[1])
	if err != nil {
		return 0, nil
	}
	last, err := strconv.Atoi(u.Query().Get("page"))
	if err != nil || last < 2 {
		return 0, nil
	}
	return last, func(n int) string {
		page := *u
		q := page.Query()
		q.Set("page", strconv.Itoa(n))
		page.RawQuery = q.Encode()
		return page.String()
	}
}

type apiIssue struct {
	Number      int             `json:"number"`
	Title       string          `json:"title"`
	State       string          `json:"state"`
	CreatedAt   time.Time       `json:"created_at"`
	URL         string          `json:"html_url"`
	Comments    int             `json:"comments"`
	PullRequest json.RawMessage `json:"pull_request"`
	User        struct {
		Login string `json:"login"`
	} `json:"user"`
}

// ListGradingIssues returns a repo's grading issues, open and closed. Pull
// requests and every other issue are dropped here and never stored. Each open
// Komp issue with comments also gets its LastComment.
func (c *Client) ListGradingIssues(ctx context.Context, org, repo string) ([]grading.Issue, error) {
	base := "/repos/" + url.PathEscape(org) + "/" + url.PathEscape(repo) + "/issues"
	issues := []grading.Issue{}
	var withComments []int // indexes into issues of open komps that have comments
	err := c.getAll(ctx, base+"?state=all&per_page=100", func(b []byte) error {
		var page []apiIssue
		if err := json.Unmarshal(b, &page); err != nil {
			return err
		}
		for _, i := range page {
			if i.PullRequest != nil || !grading.IsGradingTitle(i.Title) {
				continue
			}
			if i.State == "open" && grading.Grade(i.Title) == grading.StatusKomp && i.Comments > 0 {
				withComments = append(withComments, len(issues))
			}
			issues = append(issues, grading.Issue{Number: i.Number, Title: i.Title, State: i.State, Author: i.User.Login, CreatedAt: i.CreatedAt, URL: i.URL})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, n := range withComments {
		last, err := c.lastComment(ctx, fmt.Sprintf("%s/%d/comments?per_page=100", base, issues[n].Number))
		if err != nil {
			return nil, err
		}
		issues[n].LastComment = last
	}
	return issues, nil
}

type apiComment struct {
	CreatedAt time.Time `json:"created_at"`
	User      struct {
		Login string `json:"login"`
	} `json:"user"`
}

// lastComment returns the newest of an issue's comments, or nil if it has none.
func (c *Client) lastComment(ctx context.Context, path string) (*grading.Comment, error) {
	var last *grading.Comment
	err := c.getAll(ctx, path, func(b []byte) error {
		var page []apiComment
		if err := json.Unmarshal(b, &page); err != nil {
			return err
		}
		for _, cm := range page {
			if last == nil || !cm.CreatedAt.Before(last.CreatedAt) {
				last = &grading.Comment{Author: cm.User.Login, CreatedAt: cm.CreatedAt}
			}
		}
		return nil
	})
	return last, err
}
