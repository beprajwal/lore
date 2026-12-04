package lore

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// GitHubOptions selects an existing authenticated gh CLI. Lore uses only gh api
// GET requests and never reads, prints, or modifies provider credentials.
type GitHubOptions struct {
	Binary  string
	Timeout time.Duration
}
type GitHubDiscoveryConfig struct {
	Repositories []string `json:"repositories" yaml:"repositories"`
	Query        string   `json:"query,omitempty" yaml:"query,omitempty"`
	After        string   `json:"after,omitempty" yaml:"after,omitempty"`
	MaxPages     int      `json:"maxPages,omitempty" yaml:"maxPages,omitempty"`
	PageSize     int      `json:"pageSize,omitempty" yaml:"pageSize,omitempty"`
}

const githubJSONLimit = 16 * 1024 * 1024
const githubConversationPages = 10

var githubRepoPart = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}$`)
var githubCommit = regexp.MustCompile(`^[a-fA-F0-9]{40}$`)

func githubError(s string) error { return errors.New("GitHub: " + s) }
func (o GitHubOptions) binary() string {
	if o.Binary != "" {
		return o.Binary
	}
	if b := os.Getenv("LORE_GH_BIN"); b != "" {
		return b
	}
	return "gh"
}
func validGitHubRepo(repo string) bool {
	parts := strings.Split(repo, "/")
	return len(parts) == 2 && githubRepoPart.MatchString(parts[0]) && githubRepoPart.MatchString(parts[1]) && parts[0] != "." && parts[0] != ".." && parts[1] != "." && parts[1] != ".."
}

type githubResource struct{ repo, kind, number, commit, path, canonical string }

func parseGitHubResource(resource string) (githubResource, error) {
	if len(resource) > 8192 {
		return githubResource{}, githubError("source URL exceeds limit")
	}
	u, e := url.Parse(resource)
	if e != nil || u.Scheme != "https" || u.User != nil || strings.ToLower(u.Hostname()) != "github.com" || (u.Port() != "" && u.Port() != "443") || u.RawQuery != "" {
		return githubResource{}, githubError("a supported github.com HTTPS URL is required")
	}
	p := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(p) < 4 || !validGitHubRepo(strings.Join(p[:2], "/")) {
		return githubResource{}, githubError("unsupported GitHub source identity")
	}
	repo := strings.Join(p[:2], "/")
	if p[2] == "pull" {
		n, e := strconv.ParseUint(p[3], 10, 32)
		if e != nil || n == 0 || strconv.FormatUint(n, 10) != p[3] || len(p) > 5 || (len(p) == 5 && p[4] != "files" && p[4] != "commits") {
			return githubResource{}, githubError("invalid pull request identity")
		}
		return githubResource{repo: repo, kind: "pr", number: p[3], canonical: "https://github.com/" + repo + "/pull/" + p[3]}, nil
	}
	if p[2] == "blob" && len(p) >= 5 && githubCommit.MatchString(p[3]) {
		for _, part := range p[4:] {
			if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "\x00\r\n") {
				return githubResource{}, githubError("invalid pinned document path")
			}
		}
		r := githubResource{repo: repo, kind: "blob", commit: strings.ToLower(p[3]), path: strings.Join(p[4:], "/")}
		escaped := make([]string, len(p[4:]))
		for i, v := range p[4:] {
			escaped[i] = url.PathEscape(v)
		}
		r.canonical = "https://github.com/" + repo + "/blob/" + r.commit + "/" + strings.Join(escaped, "/")
		return r, nil
	}
	return githubResource{}, githubError("use a pull request or commit-pinned blob URL")
}

type githubResponse struct {
	body []byte
	link string
}

func runGitHub(ctx context.Context, o GitHubOptions, endpoint string, params map[string]string, raw bool) (githubResponse, error) {
	if endpoint != "search/issues" && !strings.HasPrefix(endpoint, "repos/") {
		return githubResponse{}, githubError("unsupported read endpoint")
	}
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	accept := "application/vnd.github+json"
	if raw {
		accept = "application/vnd.github.raw+json"
	}
	args := []string{"api", endpoint, "--method", "GET", "--hostname", "github.com", "--include", "--header", "Accept: " + accept, "--header", "X-GitHub-Api-Version: 2022-11-28"}
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "--raw-field", k+"="+params[k])
	}
	cmd := exec.CommandContext(ctx, o.binary(), args...)
	cmd.WaitDelay = time.Second
	stdout := &boundedBuffer{max: githubJSONLimit}
	stderr := &boundedBuffer{max: 16384}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if e := cmd.Run(); e != nil {
		if ctx.Err() != nil {
			return githubResponse{}, fmt.Errorf("GitHub read interrupted: %w", ctx.Err())
		}
		return githubResponse{}, githubError("read command failed; check gh access separately")
	}
	response, e := http.ReadResponse(bufio.NewReader(bytes.NewReader(stdout.Bytes())), nil)
	if e != nil {
		return githubResponse{}, githubError("read command returned malformed HTTP output")
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return githubResponse{}, githubError("provider returned an unsuccessful response")
	}
	body, e := io.ReadAll(io.LimitReader(response.Body, githubJSONLimit+1))
	if e != nil || len(body) > githubJSONLimit {
		return githubResponse{}, githubError("provider response exceeds size limit")
	}
	if !raw && !json.Valid(body) {
		return githubResponse{}, githubError("provider returned malformed JSON")
	}
	return githubResponse{body: body, link: response.Header.Get("Link")}, nil
}

// Only the next page number is used from Link; no provider-supplied URL is fetched.
func githubNextPage(link, endpoint string, page int) (bool, error) {
	for _, entry := range strings.Split(link, ",") {
		entry = strings.TrimSpace(entry)
		if !strings.Contains(entry, `rel="next"`) {
			continue
		}
		left := strings.Index(entry, "<")
		right := strings.Index(entry, ">")
		if left < 0 || right <= left {
			return false, githubError("invalid pagination link")
		}
		u, e := url.Parse(entry[left+1 : right])
		if e != nil || u.Scheme != "https" || u.Host != "api.github.com" || u.Path != "/"+endpoint || u.Query().Get("page") != strconv.Itoa(page+1) {
			return false, githubError("invalid pagination continuation")
		}
		return true, nil
	}
	return false, nil
}
func githubList(ctx context.Context, o GitHubOptions, endpoint string) ([]json.RawMessage, error) {
	all := []json.RawMessage{}
	for page := 1; page <= githubConversationPages; page++ {
		response, e := runGitHub(ctx, o, endpoint, map[string]string{"page": strconv.Itoa(page), "per_page": "100"}, false)
		if e != nil {
			return nil, e
		}
		var items []json.RawMessage
		if json.Unmarshal(response.body, &items) != nil || string(response.body) == "null" || len(items) > 100 {
			return nil, githubError("malformed conversation page")
		}
		all = append(all, items...)
		next, e := githubNextPage(response.link, endpoint, page)
		if e != nil {
			return nil, e
		}
		if !next {
			return all, nil
		}
	}
	return nil, githubError("conversation exceeded10 pages; no partial source returned")
}

// ReadGitHub reads a whole PR conversation, or a commit-pinned UTF-8 file. Closed
// and merged are separate fields; review submissions remain attributable sources.
func ReadGitHub(ctx context.Context, input SourceInput, o GitHubOptions) (ReaderOutput, error) {
	r, e := parseGitHubResource(input.Resource)
	if e != nil {
		return ReaderOutput{}, e
	}
	if r.kind == "blob" {
		return readGitHubBlob(ctx, r, o)
	}
	return readGitHubPR(ctx, r, o)
}

type githubUser struct {
	Login string `json:"login"`
}
type githubPR struct {
	Number  int        `json:"number"`
	Title   string     `json:"title"`
	Body    string     `json:"body"`
	State   string     `json:"state"`
	HTMLURL string     `json:"html_url"`
	Draft   bool       `json:"draft"`
	Created string     `json:"created_at"`
	Updated string     `json:"updated_at"`
	Closed  string     `json:"closed_at"`
	Merged  string     `json:"merged_at"`
	User    githubUser `json:"user"`
	Head    struct {
		SHA string `json:"sha"`
		Ref string `json:"ref"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}
type githubConversation struct {
	ID           int64      `json:"id"`
	Body         string     `json:"body"`
	State        string     `json:"state"`
	User         githubUser `json:"user"`
	Created      string     `json:"created_at"`
	Updated      string     `json:"updated_at"`
	Submitted    string     `json:"submitted_at"`
	Path         string     `json:"path"`
	Line         *int       `json:"line"`
	OriginalLine *int       `json:"original_line"`
	InReplyTo    int64      `json:"in_reply_to_id"`
	CommitID     string     `json:"commit_id"`
	DiffHunk     string     `json:"diff_hunk"`
}

func githubWrite(b *boundedBuffer, format string, args ...any) error {
	if _, e := fmt.Fprintf(b, format, args...); e != nil {
		return githubError("readable source exceeded the bounded size limit")
	}
	return nil
}
func readGitHubPR(ctx context.Context, r githubResource, o GitHubOptions) (ReaderOutput, error) {
	endpoint := "repos/" + r.repo + "/pulls/" + r.number
	response, e := runGitHub(ctx, o, endpoint, nil, false)
	if e != nil {
		return ReaderOutput{}, e
	}
	var pr githubPR
	if json.Unmarshal(response.body, &pr) != nil || strconv.Itoa(pr.Number) != r.number {
		return ReaderOutput{}, githubError("returned pull request identity is invalid")
	}
	if pr.HTMLURL != "" {
		actual, err := parseGitHubResource(pr.HTMLURL)
		if err != nil || actual.kind != "pr" || !strings.EqualFold(actual.repo, r.repo) || actual.number != r.number {
			return ReaderOutput{}, githubError("returned pull request identity is invalid")
		}
	}
	b := &boundedBuffer{max: MaxSourceBytes}
	e = githubWrite(b, "Source: %s\nTitle: %s\nAuthor: %s\nState: %s\nDraft: %t\nCreatedAt: %s\nUpdatedAt: %s\nClosedAt: %s\nMerged: %t\nMergedAt: %s\nHeadSHA: %s\nHeadRef: %s\nBaseRef: %s\nCoverage: PR body, issue comments, review submissions, and inline review comments. Commit diffs, external links, attachments, deleted comments, and separately resolved review-thread status are not included. A proposal in the body may be corrected later in the conversation.\n\n--- Pull request body ---\n%s\n", r.canonical, googleLine(pr.Title), googleLine(pr.User.Login), googleLine(pr.State), pr.Draft, googleLine(pr.Created), googleLine(pr.Updated), googleLine(pr.Closed), pr.Merged != "", googleLine(pr.Merged), googleLine(pr.Head.SHA), googleLine(pr.Head.Ref), googleLine(pr.Base.Ref), pr.Body)
	if e != nil {
		return ReaderOutput{}, e
	}
	collections := []struct{ endpoint, label, anchor string }{{"repos/" + r.repo + "/issues/" + r.number + "/comments", "Issue comment", "issuecomment-"}, {endpoint + "/reviews", "Review submission", "pullrequestreview-"}, {endpoint + "/comments", "Inline review comment", "discussion_r"}}
	for _, collection := range collections {
		items, e := githubList(ctx, o, collection.endpoint)
		if e != nil {
			return ReaderOutput{}, e
		}
		for _, item := range items {
			var c githubConversation
			if json.Unmarshal(item, &c) != nil || c.ID <= 0 {
				return ReaderOutput{}, githubError("invalid attributed conversation entry")
			}
			e = githubWrite(b, "\n--- %s ---\nURL: %s#%s%d\nID: %d\nAuthor: %s\nCreatedAt: %s\nUpdatedAt: %s\nSubmittedAt: %s\nReviewState: %s\nPath: %s\nInReplyTo: %d\nCommitID: %s\n", collection.label, r.canonical, collection.anchor, c.ID, c.ID, googleLine(c.User.Login), googleLine(c.Created), googleLine(c.Updated), googleLine(c.Submitted), googleLine(c.State), googleLine(c.Path), c.InReplyTo, googleLine(c.CommitID))
			if e != nil {
				return ReaderOutput{}, e
			}
			if c.Line != nil {
				if e = githubWrite(b, "Line: %d\n", *c.Line); e != nil {
					return ReaderOutput{}, e
				}
			}
			if c.OriginalLine != nil {
				if e = githubWrite(b, "OriginalLine: %d\n", *c.OriginalLine); e != nil {
					return ReaderOutput{}, e
				}
			}
			if e = githubWrite(b, "\n%s\n", c.Body); e != nil {
				return ReaderOutput{}, e
			}
			if c.DiffHunk != "" {
				if e = githubWrite(b, "\nReview diff context:\n%s\n", c.DiffHunk); e != nil {
					return ReaderOutput{}, e
				}
			}
		}
	}
	content := b.String()
	if !utf8.ValidString(content) {
		return ReaderOutput{}, githubError("source is not valid UTF-8 text")
	}
	return ReaderOutput{Content: content, Title: googleLine(pr.Title), Revision: pr.Head.SHA + ":" + Hash(content)}, nil
}
func readGitHubBlob(ctx context.Context, r githubResource, o GitHubOptions) (ReaderOutput, error) {
	parts := strings.Split(r.path, "/")
	for i, v := range parts {
		parts[i] = url.PathEscape(v)
	}
	endpoint := "repos/" + r.repo + "/contents/" + strings.Join(parts, "/")
	response, e := runGitHub(ctx, o, endpoint, map[string]string{"ref": r.commit}, false)
	if e != nil {
		return ReaderOutput{}, e
	}
	var f struct {
		Type     string `json:"type"`
		Path     string `json:"path"`
		Encoding string `json:"encoding"`
		Content  string `json:"content"`
		SHA      string `json:"sha"`
		Size     int64  `json:"size"`
	}
	if json.Unmarshal(response.body, &f) != nil || f.Type != "file" || f.Path != r.path || f.Size < 0 || f.Size > MaxSourceBytes {
		return ReaderOutput{}, githubError("pinned file metadata is invalid or oversized")
	}
	var body []byte
	switch f.Encoding {
	case "base64":
		encoded := strings.NewReplacer("\n", "", "\r", "").Replace(f.Content)
		body, e = base64.StdEncoding.Strict().DecodeString(encoded)
		if e != nil {
			return ReaderOutput{}, githubError("pinned file has malformed base64 content")
		}
	case "none":
		response, e = runGitHub(ctx, o, endpoint, map[string]string{"ref": r.commit}, true)
		if e != nil {
			return ReaderOutput{}, e
		}
		body = response.body
	default:
		return ReaderOutput{}, githubError("pinned file encoding is unsupported")
	}
	if len(body) > MaxSourceBytes || !utf8.Valid(body) || bytes.IndexByte(body, 0) >= 0 {
		return ReaderOutput{}, githubError("pinned file is binary or exceeds text size limit")
	}
	if strings.TrimSpace(string(body)) == "" {
		return ReaderOutput{}, githubError("pinned file returned no readable text")
	}
	content := "Source: " + r.canonical + "\nCommit: " + r.commit + "\nBlobSHA: " + googleLine(f.SHA) + "\nCoverage: commit-pinned file text only; linked documents and conversation are not included.\n\n" + string(body)
	if len(content) > MaxSourceBytes {
		return ReaderOutput{}, githubError("readable source exceeded the bounded size limit")
	}
	return ReaderOutput{Content: content, Title: r.path, Revision: r.commit + ":" + f.SHA}, nil
}

// DiscoverGitHub searches only explicit repositories and returns body-free PR
// metadata. GitHub's1000-result search cap and incomplete responses fail visibly.
func DiscoverGitHub(ctx context.Context, c GitHubDiscoveryConfig, o GitHubOptions) ([]DiscoveredSource, error) {
	if len(c.Repositories) == 0 || len(c.Repositories) > 100 || len(c.Query) > 4096 {
		return nil, githubError("provide explicit bounded repository scopes")
	}
	if c.PageSize == 0 {
		c.PageSize = 100
	}
	if c.MaxPages == 0 {
		c.MaxPages = 2
	}
	if c.PageSize < 1 || c.PageSize > 100 || c.MaxPages < 1 || c.MaxPages > 10 {
		return nil, githubError("invalid discovery page bounds")
	}
	after := ""
	if c.After != "" {
		t, e := time.Parse(time.RFC3339, c.After)
		if e != nil {
			t, e = time.Parse("2006-01-02", c.After)
		}
		if e != nil {
			return nil, githubError("After must be an RFC3339 timestamp or date")
		}
		if len(c.After) == 10 {
			after = t.Format("2006-01-02")
		} else {
			after = t.UTC().Format(time.RFC3339)
		}
	}
	found := map[string]DiscoveredSource{}
	seenRepos := map[string]bool{}
	for _, repo := range c.Repositories {
		if !validGitHubRepo(repo) {
			return nil, githubError("repository scope must be owner/name")
		}
		lower := strings.ToLower(repo)
		if seenRepos[lower] {
			continue
		}
		seenRepos[lower] = true
		query := "is:pr repo:" + repo
		if strings.TrimSpace(c.Query) != "" {
			query += " " + c.Query
		}
		if after != "" {
			query += " updated:>=" + after
		}
		seenResults := map[string]bool{}
		expected := -1
		for page := 1; page <= c.MaxPages; page++ {
			response, e := runGitHub(ctx, o, "search/issues", map[string]string{"q": query, "page": strconv.Itoa(page), "per_page": strconv.Itoa(c.PageSize), "sort": "updated", "order": "asc"}, false)
			if e != nil {
				return nil, e
			}
			var result struct {
				Total      *int              `json:"total_count"`
				Incomplete *bool             `json:"incomplete_results"`
				Items      []json.RawMessage `json:"items"`
			}
			if json.Unmarshal(response.body, &result) != nil || result.Total == nil || result.Incomplete == nil || *result.Total < 0 || result.Items == nil {
				return nil, githubError("search returned malformed metadata")
			}
			if *result.Incomplete {
				return nil, githubError("search reported incomplete results")
			}
			if *result.Total > 1000 {
				return nil, githubError("search exceeds GitHub1000-result cap; narrow the query")
			}
			if len(result.Items) > c.PageSize {
				return nil, githubError("search returned an oversized page")
			}
			if expected < 0 {
				expected = *result.Total
			} else if expected != *result.Total {
				return nil, githubError("search changed during pagination; retry the scan")
			}
			for _, item := range result.Items {
				var pr struct {
					Number      int    `json:"number"`
					Title       string `json:"title"`
					URL         string `json:"html_url"`
					Updated     string `json:"updated_at"`
					PullRequest *struct {
						URL string `json:"url"`
					} `json:"pull_request"`
				}
				if json.Unmarshal(item, &pr) != nil || pr.PullRequest == nil || pr.Number <= 0 || pr.Title == "" {
					return nil, githubError("search returned an issue or incomplete PR metadata")
				}
				r, e := parseGitHubResource(pr.URL)
				if e != nil || r.kind != "pr" || !strings.EqualFold(r.repo, repo) || r.number != strconv.Itoa(pr.Number) {
					return nil, githubError("search returned a PR outside its repository scope")
				}
				if _, e = time.Parse(time.RFC3339, pr.Updated); e != nil {
					return nil, githubError("search returned an invalid update timestamp")
				}
				key := "github:" + strings.ToLower(r.repo) + "/pull/" + r.number
				if seenResults[key] {
					return nil, githubError("search repeated a PR across pages; retry the scan")
				}
				seenResults[key] = true
				found[key] = DiscoveredSource{Key: key, Revision: pr.Updated, Source: SourceInput{Kind: "url", Resource: r.canonical, Title: pr.Title, Retention: "reference"}}
			}
			if len(seenResults) == expected {
				break
			}
			if len(seenResults) > expected || len(result.Items) == 0 {
				return nil, githubError("search metadata count is inconsistent")
			}
			if page == c.MaxPages {
				return nil, githubError("discovery exceeded page bounds; narrow the query")
			}
		}
	}
	keys := make([]string, 0, len(found))
	for k := range found {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]DiscoveredSource, 0, len(keys))
	for _, k := range keys {
		out = append(out, found[k])
	}
	return out, nil
}
