package lore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

type LinearDiscoveryConfig struct {
	Projects        []string `json:"projects"`
	Since           string   `json:"since,omitempty"`
	MaxPages        int      `json:"maxPages,omitempty"`
	PageSize        int      `json:"pageSize,omitempty"`
	IncludeArchived bool     `json:"includeArchived,omitempty"`
}

const linearDiscoverProjectQuery = `query LoreLinearDiscoverProject($id:String!,$first:Int!,$after:String){viewer { id organization { id urlKey } } project(id:$id){id slugId name url updatedAt archivedAt comments(first:$first,includeArchived:true){nodes{id updatedAt} pageInfo{hasNextPage endCursor}} history(first:$first,includeArchived:true){nodes{id updatedAt} pageInfo{hasNextPage endCursor}} projectUpdates(first:$first,after:$after,includeArchived:true){nodes{id updatedAt comments(first:$first,includeArchived:true){nodes{id updatedAt} pageInfo{hasNextPage endCursor}}} pageInfo{hasNextPage endCursor}}}}`
const linearDiscoverIssuesQuery = `query LoreLinearDiscoverIssues($id:String!,$first:Int!,$after:String,$archived:Boolean!){viewer { id organization { id urlKey } } project(id:$id){id issues(first:$first,after:$after,includeArchived:$archived){nodes{id url updatedAt archivedAt comments(first:$first,includeArchived:true){nodes{id updatedAt} pageInfo{hasNextPage endCursor}} history(first:$first,includeArchived:true){nodes{id updatedAt} pageInfo{hasNextPage endCursor}}} pageInfo{hasNextPage endCursor}}}}`
const linearDiscoverIssueCommentsQuery = `query LoreLinearDiscoverIssueComments($id:String!,$first:Int!,$after:String){viewer { id organization { id urlKey } } issue(id:$id){id comments(first:$first,after:$after,includeArchived:true){nodes{id updatedAt} pageInfo{hasNextPage endCursor}}}}`
const linearDiscoverIssueHistoryQuery = `query LoreLinearDiscoverIssueHistory($id:String!,$first:Int!,$after:String){viewer { id organization { id urlKey } } issue(id:$id){id history(first:$first,after:$after,includeArchived:true){nodes{id updatedAt} pageInfo{hasNextPage endCursor}}}}`
const linearDiscoverProjectCommentsQuery = `query LoreLinearDiscoverProjectComments($id:String!,$first:Int!,$after:String){viewer { id organization { id urlKey } } project(id:$id){id comments(first:$first,after:$after,includeArchived:true){nodes{id updatedAt} pageInfo{hasNextPage endCursor}}}}`
const linearDiscoverProjectHistoryQuery = `query LoreLinearDiscoverProjectHistory($id:String!,$first:Int!,$after:String){viewer { id organization { id urlKey } } project(id:$id){id history(first:$first,after:$after,includeArchived:true){nodes{id updatedAt} pageInfo{hasNextPage endCursor}}}}`
const linearDiscoverUpdatesQuery = `query LoreLinearDiscoverUpdates($id:String!,$first:Int!,$after:String){viewer { id organization { id urlKey } } project(id:$id){id projectUpdates(first:$first,after:$after,includeArchived:true){nodes{id updatedAt comments(first:$first,includeArchived:true){nodes{id updatedAt} pageInfo{hasNextPage endCursor}}} pageInfo{hasNextPage endCursor}}}}`
const linearDiscoverUpdateCommentsQuery = `query LoreLinearDiscoverUpdateComments($id:String!,$first:Int!,$after:String){viewer { id organization { id urlKey } } projectUpdate(id:$id){id comments(first:$first,after:$after,includeArchived:true){nodes{id updatedAt} pageInfo{hasNextPage endCursor}}}}`

type linearDiscoveryNode struct {
	SlugID     string                     `json:"slugId"`
	ID         string                     `json:"id"`
	Name       string                     `json:"name"`
	URL        string                     `json:"url"`
	UpdatedAt  string                     `json:"updatedAt"`
	ArchivedAt *string                    `json:"archivedAt"`
	Comments   *linearDiscoveryConnection `json:"comments"`
	History    *linearDiscoveryConnection `json:"history"`
	Updates    *linearDiscoveryConnection `json:"projectUpdates"`
	Issues     *linearDiscoveryConnection `json:"issues"`
}
type linearDiscoveryConnection struct {
	Nodes    []linearDiscoveryNode `json:"nodes"`
	PageInfo *struct {
		HasNextPage *bool   `json:"hasNextPage"`
		EndCursor   *string `json:"endCursor"`
	} `json:"pageInfo"`
}
type linearDiscoveryData struct {
	Project *linearDiscoveryNode `json:"project"`
	Issue   *linearDiscoveryNode `json:"issue"`
	Update  *linearDiscoveryNode `json:"projectUpdate"`
}
type linearDiscoveryScan struct {
	ctx         context.Context
	options     LinearOptions
	pages, size int
	archived    bool
	metadata    int
}

var linearDiscoveryStableSlug = regexp.MustCompile(`^[a-f0-9]{12}$`)
var linearDiscoveryID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,199}$`)

func linearDiscoveryURL(raw, workspace, kind string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "linear.app" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" {
		return "", errors.New("invalid Linear discovery source URL")
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if kind == "project" && len(parts) == 4 && parts[3] == "overview" {
		parts = parts[:3]
	}
	if len(parts) < 3 || parts[0] != workspace || parts[1] != kind || !linearDiscoveryID.MatchString(parts[2]) || kind == "project" && len(parts) != 3 || kind == "issue" && len(parts) > 4 {
		return "", errors.New("Linear discovery URL is outside selected workspace or resource kind")
	}
	if kind == "issue" {
		if !linearKey.MatchString(parts[2]) {
			return "", errors.New("invalid Linear issue identifier")
		}
		parts = parts[:3]
	} else {
		pieces := strings.Split(parts[2], "-")
		stable := pieces[len(pieces)-1]
		if !linearDiscoveryStableSlug.MatchString(stable) {
			return "", errors.New("Linear project URL omitted stable slug ID")
		}
		parts[2] = stable
	}
	return "https://linear.app/" + strings.Join(parts, "/"), nil
}
func (s *linearDiscoveryScan) query(query, id, after string) (*linearDiscoveryNode, error) {
	var out linearDiscoveryData
	v := map[string]any{"id": id, "first": s.size, "after": nil, "archived": s.archived}
	if after != "" {
		v["after"] = after
	}
	if err := linearQuery(s.ctx, s.options, query, v, &out); err != nil {
		return nil, err
	}
	parent := out.Project
	if out.Issue != nil {
		parent = out.Issue
	}
	if out.Update != nil {
		parent = out.Update
	}
	if parent == nil || !linearDiscoveryID.MatchString(parent.ID) {
		return nil, errors.New("Linear discovery omitted parent identity")
	}
	return parent, nil
}
func linearDiscoveryPart(n *linearDiscoveryNode, kind string) *linearDiscoveryConnection {
	switch kind {
	case "comments":
		return n.Comments
	case "history":
		return n.History
	case "updates":
		return n.Updates
	case "issues":
		return n.Issues
	}
	return nil
}
func (s *linearDiscoveryScan) connection(parentID, kind, query string, first *linearDiscoveryConnection) ([]linearDiscoveryNode, error) {
	var all []linearDiscoveryNode
	seenNodes := map[string]bool{}
	seenCursors := map[string]bool{}
	page := first
	for count := 0; count < s.pages; count++ {
		if page == nil || page.Nodes == nil || page.PageInfo == nil || page.PageInfo.HasNextPage == nil || len(page.Nodes) > s.size {
			return nil, errors.New("Linear discovery connection is incomplete")
		}
		for _, n := range page.Nodes {
			if !linearDiscoveryID.MatchString(n.ID) || seenNodes[n.ID] {
				return nil, errors.New("Linear discovery returned invalid or duplicate metadata identity")
			}
			if _, err := time.Parse(time.RFC3339Nano, n.UpdatedAt); err != nil {
				return nil, errors.New("Linear discovery metadata omitted valid update timestamp")
			}
			seenNodes[n.ID] = true
			s.metadata++
			if s.metadata > 1000000 {
				return nil, errors.New("Linear discovery metadata exceeds bounds")
			}
			all = append(all, n)
		}
		if !*page.PageInfo.HasNextPage {
			return all, nil
		}
		if page.PageInfo.EndCursor == nil || *page.PageInfo.EndCursor == "" || len(*page.PageInfo.EndCursor) > 4096 || seenCursors[*page.PageInfo.EndCursor] {
			return nil, errors.New("Linear discovery cursor is missing or repeated")
		}
		cursor := *page.PageInfo.EndCursor
		seenCursors[cursor] = true
		if count+1 == s.pages {
			return nil, errors.New("Linear discovery pagination exceeds maxPages")
		}
		next, err := s.query(query, parentID, cursor)
		if err != nil {
			return nil, err
		}
		if next.ID != parentID {
			return nil, errors.New("Linear discovery parent identity changed during pagination")
		}
		page = linearDiscoveryPart(next, kind)
	}
	return nil, errors.New("Linear discovery pagination incomplete")
}
func linearDiscoveryStamp(kind string, n linearDiscoveryNode) string {
	return kind + ":" + n.ID + ":" + n.UpdatedAt
}
func (s *linearDiscoveryScan) children(n linearDiscoveryNode, kind string) ([]string, time.Time, error) {
	stamps := []string{linearDiscoveryStamp(kind, n)}
	latest, err := time.Parse(time.RFC3339Nano, n.UpdatedAt)
	if err != nil {
		return nil, time.Time{}, errors.New("Linear discovery parent omitted update timestamp")
	}
	queries := map[string]string{"comments": linearDiscoverProjectCommentsQuery, "history": linearDiscoverProjectHistoryQuery}
	if kind == "issue" {
		queries = map[string]string{"comments": linearDiscoverIssueCommentsQuery, "history": linearDiscoverIssueHistoryQuery}
	}
	for _, part := range []string{"comments", "history"} {
		nodes, err := s.connection(n.ID, part, queries[part], linearDiscoveryPart(&n, part))
		if err != nil {
			return nil, time.Time{}, err
		}
		for _, child := range nodes {
			stamps = append(stamps, linearDiscoveryStamp(part, child))
			at, _ := time.Parse(time.RFC3339Nano, child.UpdatedAt)
			if at.After(latest) {
				latest = at
			}
		}
	}
	if kind == "project" {
		updates, err := s.connection(n.ID, "updates", linearDiscoverUpdatesQuery, n.Updates)
		if err != nil {
			return nil, time.Time{}, err
		}
		for _, update := range updates {
			stamps = append(stamps, linearDiscoveryStamp("update", update))
			at, _ := time.Parse(time.RFC3339Nano, update.UpdatedAt)
			if at.After(latest) {
				latest = at
			}
			comments, err := s.connection(update.ID, "comments", linearDiscoverUpdateCommentsQuery, update.Comments)
			if err != nil {
				return nil, time.Time{}, err
			}
			for _, c := range comments {
				stamps = append(stamps, linearDiscoveryStamp("update-comment", c))
				at, _ := time.Parse(time.RFC3339Nano, c.UpdatedAt)
				if at.After(latest) {
					latest = at
				}
			}
		}
	}
	sort.Strings(stamps)
	return stamps, latest, nil
}

// DiscoverLinear scans only explicitly selected projects. Since is applied after
// complete child metadata scans, so editing an old comment still discovers it.
func DiscoverLinear(ctx context.Context, config LinearDiscoveryConfig, options LinearOptions) ([]DiscoveredSource, error) {
	if len(config.Projects) == 0 || len(config.Projects) > 10000 {
		return nil, errors.New("Linear discovery requires selected project IDs or URLs")
	}
	if options.Workspace == "" || options.OrganizationID == "" || options.UserID == "" {
		return nil, errors.New("Linear discovery requires bound workspace, organization and user")
	}
	if config.MaxPages != 0 {
		options.MaxPages = config.MaxPages
	}
	if config.PageSize != 0 {
		options.PageSize = config.PageSize
	}
	pages, size, err := linearBounds(options)
	if err != nil {
		return nil, err
	}
	since := time.Time{}
	if config.Since != "" {
		since, err = time.Parse(time.RFC3339Nano, config.Since)
		if err != nil {
			return nil, errors.New("Linear discovery since must be an ISO timestamp")
		}
	}
	scan := linearDiscoveryScan{ctx: ctx, options: options, pages: pages, size: size, archived: config.IncludeArchived}
	result := []DiscoveredSource{}
	seen := map[string]bool{}
	add := func(n linearDiscoveryNode, kind string) error {
		canonical, err := linearDiscoveryURL(n.URL, options.Workspace, kind)
		if err != nil {
			return err
		}
		if kind == "project" && (!linearDiscoveryStableSlug.MatchString(n.SlugID) || canonical != "https://linear.app/"+options.Workspace+"/project/"+n.SlugID) {
			return errors.New("Linear project URL disagrees with stable slug ID")
		}
		stamps, latest, err := scan.children(n, kind)
		if err != nil {
			return err
		}
		if !since.IsZero() && latest.Before(since) {
			return nil
		}
		key := "linear:" + kind + ":" + n.ID
		if seen[key] {
			return nil
		}
		seen[key] = true
		b, _ := json.Marshal(stamps)
		hash := sha256.Sum256(b)
		result = append(result, DiscoveredSource{Key: key, Revision: hex.EncodeToString(hash[:]), Source: SourceInput{Kind: "url", Resource: canonical, Title: n.Name, Retention: "reference"}})
		if len(result) > 10000 {
			return errors.New("Linear discovery exceeds 10000 sources")
		}
		return nil
	}
	selected := map[string]bool{}
	for _, raw := range config.Projects {
		id := raw
		expectedURL := ""
		if strings.Contains(raw, "://") {
			expectedURL, err = linearDiscoveryURL(raw, options.Workspace, "project")
			if err != nil {
				return nil, err
			}
			parts := strings.Split(expectedURL, "/")
			id = parts[len(parts)-1]
		} else if !linearDiscoveryID.MatchString(id) {
			return nil, errors.New("invalid selected Linear project ID")
		}
		n, err := scan.query(linearDiscoverProjectQuery, id, "")
		if err != nil {
			return nil, err
		}
		canonical, err := linearDiscoveryURL(n.URL, options.Workspace, "project")
		if err != nil {
			return nil, err
		}
		if expectedURL != "" && canonical != expectedURL || expectedURL == "" && n.ID != id {
			return nil, errors.New("Linear discovery resolved a different selected project")
		}
		if selected[n.ID] {
			continue
		}
		selected[n.ID] = true
		if n.ArchivedAt != nil && !config.IncludeArchived {
			continue
		}
		if err = add(*n, "project"); err != nil {
			return nil, err
		}
		issueParent, err := scan.query(linearDiscoverIssuesQuery, n.ID, "")
		if err != nil {
			return nil, err
		}
		if issueParent.ID != n.ID {
			return nil, errors.New("Linear discovery returned wrong issue project")
		}
		issues, err := scan.connection(n.ID, "issues", linearDiscoverIssuesQuery, issueParent.Issues)
		if err != nil {
			return nil, err
		}
		for _, issue := range issues {
			if issue.ArchivedAt != nil && !config.IncludeArchived {
				continue
			}
			if err = add(issue, "issue"); err != nil {
				return nil, fmt.Errorf("Linear issue discovery: %w", err)
			}
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Key < result[j].Key })
	return result, nil
}
