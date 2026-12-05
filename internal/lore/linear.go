package lore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// LinearOptions binds an existing CLI account. Lore never reads CLI credentials.
type LinearOptions struct {
	Binary, Workspace, OrganizationID, UserID string
	Timeout                                   time.Duration
	MaxPages, PageSize                        int
}

var linearSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,99}$`)
var linearKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*-[1-9][0-9]*$`)
var linearID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,199}$`)
var linearProjectSlugID = regexp.MustCompile(`^[a-f0-9]{12}$`)
var linearUUID = regexp.MustCompile(`^[a-fA-F0-9]{8}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{4}-[a-fA-F0-9]{12}$`)

type linearResource struct{ kind, workspace, id, canonical string }

func linearError(message string) error { return errors.New("Linear: " + message) }
func linearBounds(o LinearOptions) (int, int, error) {
	pages, size := o.MaxPages, o.PageSize
	if pages == 0 {
		pages = 20
	}
	if size == 0 {
		size = 50
	}
	if pages < 1 || pages > 100 || size < 1 || size > 100 {
		return 0, 0, linearError("MaxPages must be 1..100 and PageSize 1..100")
	}
	return pages, size, nil
}
func validateLinearOptions(o LinearOptions) error {
	if !linearSlug.MatchString(o.Workspace) || !linearID.MatchString(o.OrganizationID) || !linearID.MatchString(o.UserID) {
		return linearError("workspace, expected organization ID and expected user ID are required")
	}
	_, _, err := linearBounds(o)
	if o.Timeout < 0 {
		return linearError("invalid timeout")
	}
	return err
}
func parseLinearResource(raw string, o LinearOptions) (linearResource, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "linear.app" || u.User != nil || u.RawQuery != "" || u.RawPath != "" {
		return linearResource{}, linearError("expected a canonical https://linear.app workspace issue or project URL")
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 3 || len(parts) > 4 || !linearSlug.MatchString(parts[0]) || parts[0] != o.Workspace {
		return linearResource{}, linearError("source URL must match the configured workspace")
	}
	r := linearResource{workspace: parts[0], kind: parts[1], id: parts[2]}
	if r.kind == "issue" {
		if !linearKey.MatchString(r.id) {
			return linearResource{}, linearError("expected an issue identifier URL")
		}
	} else if r.kind == "project" {
		if !linearID.MatchString(r.id) {
			return linearResource{}, linearError("invalid project URL")
		}
		// The final 12-hex slug ID is stable when the mutable name prefix
		// changes. UUID routes are already stable and must remain intact.
		if !linearUUID.MatchString(r.id) {
			if dash := strings.LastIndexByte(r.id, '-'); dash > 0 && linearProjectSlugID.MatchString(r.id[dash+1:]) {
				r.id = r.id[dash+1:]
			}
			if !linearProjectSlugID.MatchString(r.id) {
				return linearResource{}, linearError("expected a native project slug ID or UUID URL")
			}
		}
		if len(parts) == 4 && parts[3] != "overview" && parts[3] != "updates" && parts[3] != "issues" {
			return linearResource{}, linearError("unsupported project URL view")
		}
	} else {
		return linearResource{}, linearError("use an issue or project URL")
	}
	if len(parts) == 4 && (parts[3] == "" || !linearID.MatchString(parts[3])) {
		return linearResource{}, linearError("invalid Linear URL slug")
	}
	r.canonical = "https://linear.app/" + r.workspace + "/" + r.kind + "/" + r.id
	return r, nil
}

const linearIdentitySelection = `viewer { id organization { id urlKey } }`
const linearUserFields = `id name`
const linearCommentFields = `id body quotedText parentId createdAt updatedAt url user { id name }`
const linearIssueQuery = `query LoreLinearIssue($id:String!){ ` + linearIdentitySelection + ` issue(id:$id){id identifier title url description createdAt updatedAt creator {id name} state {id name type}}}`
const linearIssueCommentsQuery = `query LoreLinearIssueComments($id:String!,$first:Int!,$after:String){ ` + linearIdentitySelection + ` issue(id:$id){id comments(first:$first,after:$after,includeArchived:true){nodes {` + linearCommentFields + `} pageInfo {hasNextPage endCursor}}}}`
const linearIssueHistoryQuery = `query LoreLinearIssueHistory($id:String!,$first:Int!,$after:String){ ` + linearIdentitySelection + ` issue(id:$id){id history(first:$first,after:$after,includeArchived:true){nodes {id createdAt updatedAt actor {id name} fromState {id name} toState {id name} fromTitle toTitle updatedDescription} pageInfo {hasNextPage endCursor}}}}`
const linearProjectQuery = `query LoreLinearProject($id:String!){ ` + linearIdentitySelection + ` project(id:$id){id name slugId url description content createdAt updatedAt creator {id name} status {id name type}}}`
const linearProjectCommentsQuery = `query LoreLinearProjectComments($id:String!,$first:Int!,$after:String){ ` + linearIdentitySelection + ` project(id:$id){id comments(first:$first,after:$after,includeArchived:true){nodes {` + linearCommentFields + `} pageInfo {hasNextPage endCursor}}}}`
const linearProjectHistoryQuery = `query LoreLinearProjectHistory($id:String!,$first:Int!,$after:String){ ` + linearIdentitySelection + ` project(id:$id){id history(first:$first,after:$after,includeArchived:true){nodes {id createdAt updatedAt entries} pageInfo {hasNextPage endCursor}}}}`
const linearProjectUpdatesQuery = `query LoreLinearProjectUpdates($id:String!,$first:Int!,$after:String){ ` + linearIdentitySelection + ` project(id:$id){id projectUpdates(first:$first,after:$after,includeArchived:true){nodes {id body createdAt updatedAt url user {id name} health commentCount} pageInfo {hasNextPage endCursor}}}}`
const linearUpdateCommentsQuery = `query LoreLinearUpdateComments($id:String!,$first:Int!,$after:String){ ` + linearIdentitySelection + ` projectUpdate(id:$id){id project{id} comments(first:$first,after:$after,includeArchived:true){nodes {` + linearCommentFields + `} pageInfo {hasNextPage endCursor}}}}`

// linearQuery runs only caller-owned fixed named read queries. CLI diagnostics
// are never returned: they may contain source text, workspace data or credentials.
// out receives the unwrapped data object after account verification.
func linearQuery(parent context.Context, o LinearOptions, query string, variables map[string]any, out any) error {
	if err := validateLinearOptions(o); err != nil {
		return err
	}
	if !strings.HasPrefix(strings.TrimSpace(query), "query LoreLinear") || !strings.Contains(query, linearIdentitySelection) || strings.Contains(query, "mutation") {
		return linearError("unsupported fixed read query")
	}
	params, err := json.Marshal(variables)
	if err != nil || len(params) > 65536 {
		return linearError("invalid query variables")
	}
	timeout := o.Timeout
	if timeout == 0 {
		timeout = 45 * time.Second
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	binary := o.Binary
	if binary == "" {
		binary = os.Getenv("LORE_LINEAR_BIN")
	}
	if binary == "" {
		binary = "linear"
	}
	command := exec.CommandContext(ctx, binary, "api", "--workspace", o.Workspace, "--variables-json", string(params))
	command.WaitDelay = time.Second
	command.Stdin = strings.NewReader(query)
	output := &boundedBuffer{max: 16 << 20}
	command.Stdout = output
	command.Stderr = io.Discard
	if err = command.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return linearError("CLI read query failed")
	}
	if !utf8.Valid(output.Bytes()) {
		return linearError("CLI returned invalid UTF-8")
	}
	var envelope struct {
		Data   json.RawMessage `json:"data"`
		Errors json.RawMessage `json:"errors"`
	}
	if json.Unmarshal(output.Bytes(), &envelope) != nil || len(envelope.Data) == 0 || string(envelope.Data) == "null" {
		return linearError("CLI returned invalid GraphQL envelope")
	}
	if len(envelope.Errors) > 0 && string(envelope.Errors) != "null" && string(envelope.Errors) != "[]" {
		return linearError("GraphQL returned errors; partial source data was not captured")
	}
	var identity struct {
		Viewer struct {
			ID           string `json:"id"`
			Organization struct {
				ID     string `json:"id"`
				URLKey string `json:"urlKey"`
			} `json:"organization"`
		} `json:"viewer"`
	}
	if json.Unmarshal(envelope.Data, &identity) != nil || identity.Viewer.ID != o.UserID || identity.Viewer.Organization.ID != o.OrganizationID || identity.Viewer.Organization.URLKey != o.Workspace {
		return linearError("CLI account does not match configured user, organization and workspace")
	}
	if json.Unmarshal(envelope.Data, out) != nil {
		return linearError("GraphQL returned invalid source structure")
	}
	return nil
}

type linearAuthor struct{ ID, Name string }

func (a *linearAuthor) label() string {
	if a == nil {
		return "Unknown (no user attribution returned)"
	}
	return a.Name + " [" + a.ID + "]"
}

type linearState struct{ ID, Name, Type string }
type linearIssue struct {
	ID, Identifier, Title, URL, Description, CreatedAt, UpdatedAt string
	Creator                                                       *linearAuthor
	State                                                         *linearState
}
type linearProject struct {
	ID, Name, SlugID, URL, Description, Content, CreatedAt, UpdatedAt string
	Creator                                                           *linearAuthor
	Status                                                            *linearState
}
type linearComment struct {
	ID, Body, QuotedText, ParentID, CreatedAt, UpdatedAt, URL string
	User                                                      *linearAuthor
}
type linearHistory struct {
	ID, CreatedAt, UpdatedAt string
	Actor                    *linearAuthor
	FromState, ToState       *linearState
	FromTitle, ToTitle       *string
	UpdatedDescription       bool
	Entries                  json.RawMessage
}
type linearUpdate struct {
	ID, Body, CreatedAt, UpdatedAt, URL, Health string
	User                                        *linearAuthor
	CommentCount                                int
}
type linearConnection struct {
	Nodes    []json.RawMessage `json:"nodes"`
	PageInfo *struct {
		HasNextPage *bool   `json:"hasNextPage"`
		EndCursor   *string `json:"endCursor"`
	} `json:"pageInfo"`
}

func linearPageNext(connection linearConnection, seen map[string]bool) (string, bool, error) {
	if connection.Nodes == nil || connection.PageInfo == nil || connection.PageInfo.HasNextPage == nil {
		return "", false, linearError("incomplete pagination response")
	}
	if !*connection.PageInfo.HasNextPage {
		return "", false, nil
	}
	cursor := connection.PageInfo.EndCursor
	if cursor == nil || *cursor == "" || len(*cursor) > 4096 || seen[*cursor] {
		return "", false, linearError("pagination did not advance")
	}
	seen[*cursor] = true
	return *cursor, true, nil
}

// ReadLinear preserves full requested Markdown bodies and selected provider
// history, with explicit coverage limits rather than generated summaries.
func ReadLinear(parent context.Context, input SourceInput, o LinearOptions) (ReaderOutput, error) {
	if err := validateLinearOptions(o); err != nil {
		return ReaderOutput{}, err
	}
	if input.Kind != "" && input.Kind != "url" {
		return ReaderOutput{}, linearError("reader requires URL source")
	}
	resource, err := parseLinearResource(input.Resource, o)
	if err != nil {
		return ReaderOutput{}, err
	}
	timeout := o.Timeout
	if timeout == 0 {
		timeout = 90 * time.Second
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	reader := linearReader{options: o}
	if resource.kind == "issue" {
		return reader.issue(ctx, resource)
	}
	return reader.project(ctx, resource)
}

type linearReader struct {
	options  LinearOptions
	calls    int
	rawBytes int
	body     strings.Builder
}

func (r *linearReader) append(text string) error {
	if !utf8.ValidString(text) || r.body.Len()+len(text) > MaxSourceBytes {
		return linearError("source exceeds 2 MiB or contains invalid UTF-8")
	}
	r.body.WriteString(text)
	return nil
}
func (r *linearReader) query(ctx context.Context, query string, vars map[string]any, out any) error {
	r.calls++
	if r.calls > 500 {
		return linearError("source exceeds operation limit; narrow scope")
	}
	return linearQuery(ctx, r.options, query, vars, out)
}
func (r *linearReader) connection(ctx context.Context, query, key, connection, id, projectID string) ([]json.RawMessage, error) {
	maxPages, size, _ := linearBounds(r.options)
	cursor := ""
	seen := map[string]bool{}
	ids := map[string]bool{}
	nodes := []json.RawMessage{}
	for page := 0; page < maxPages; page++ {
		vars := map[string]any{"id": id, "first": size, "after": nil}
		if cursor != "" {
			vars["after"] = cursor
		}
		var data map[string]json.RawMessage
		if err := r.query(ctx, query, vars, &data); err != nil {
			return nil, err
		}
		var entity map[string]json.RawMessage
		if json.Unmarshal(data[key], &entity) != nil {
			return nil, linearError("missing source entity")
		}
		var returnedID string
		json.Unmarshal(entity["id"], &returnedID)
		if returnedID != id {
			return nil, linearError("paginated entity identity changed")
		}
		if projectID != "" {
			var project struct{ ID string }
			if json.Unmarshal(entity["project"], &project) != nil || project.ID != projectID {
				return nil, linearError("project update belongs to another project")
			}
		}
		var result linearConnection
		if json.Unmarshal(entity[connection], &result) != nil {
			return nil, linearError("invalid source connection")
		}
		if len(result.Nodes) > size {
			return nil, linearError("provider exceeded page bounds")
		}
		for _, node := range result.Nodes {
			r.rawBytes += len(node)
			if r.rawBytes > 16<<20 {
				return nil, linearError("source metadata exceeds aggregate bounds")
			}
			var identity struct{ ID string }
			if json.Unmarshal(node, &identity) != nil || !linearID.MatchString(identity.ID) || ids[identity.ID] {
				return nil, linearError("invalid or duplicated source event identity")
			}
			ids[identity.ID] = true
			nodes = append(nodes, node)
		}
		next, more, err := linearPageNext(result, seen)
		if err != nil {
			return nil, err
		}
		if !more {
			return nodes, nil
		}
		cursor = next
	}
	return nil, linearError("pagination limit reached; complete source was not captured")
}
func linearEventDate(value string) error {
	if _, err := time.Parse(time.RFC3339Nano, value); err != nil {
		return linearError("source event has an invalid timestamp")
	}
	return nil
}
func (r *linearReader) comments(ctx context.Context, query, key, id, projectID string) error {
	nodes, err := r.connection(ctx, query, key, "comments", id, projectID)
	if err != nil {
		return err
	}
	comments := []linearComment{}
	for _, node := range nodes {
		var c linearComment
		if json.Unmarshal(node, &c) != nil || !linearScopedURL(c.URL, r.options.Workspace) || c.Body == "" || linearEventDate(c.CreatedAt) != nil || linearEventDate(c.UpdatedAt) != nil {
			return linearError("invalid full comment body or timestamp")
		}
		comments = append(comments, c)
	}
	sort.SliceStable(comments, func(i, j int) bool {
		return linearEventLess(comments[i].CreatedAt, comments[i].ID, comments[j].CreatedAt, comments[j].ID)
	})
	for _, c := range comments {
		text := fmt.Sprintf("\n### Comment %s\nAuthor: %s\nCreated: %s\nUpdated: %s\nURL: %s\n", c.ID, c.User.label(), c.CreatedAt, c.UpdatedAt, c.URL)
		if c.ParentID != "" {
			if !linearID.MatchString(c.ParentID) {
				return linearError("invalid comment parent identity")
			}
			text += "Thread parent: " + c.ParentID + "\n"
		}
		if c.QuotedText != "" {
			text += "\nQuoted passage (provider quotedText):\n" + c.QuotedText + "\n"
		}
		text += "\n" + c.Body + "\n"
		if err = r.append(text); err != nil {
			return err
		}
	}
	return nil
}
func (r *linearReader) history(ctx context.Context, query, key, id string) error {
	nodes, err := r.connection(ctx, query, key, "history", id, "")
	if err != nil {
		return err
	}
	events := []linearHistory{}
	for _, node := range nodes {
		var e linearHistory
		if json.Unmarshal(node, &e) != nil || linearEventDate(e.CreatedAt) != nil {
			return linearError("invalid history event")
		}
		events = append(events, e)
	}
	sort.SliceStable(events, func(i, j int) bool {
		return linearEventLess(events[i].CreatedAt, events[i].ID, events[j].CreatedAt, events[j].ID)
	})
	for _, e := range events {
		text := fmt.Sprintf("\n### History event %s\nRecorded: %s\n", e.ID, e.CreatedAt)
		if key == "issue" {
			text += "Actor: " + e.Actor.label() + "\n"
			if e.FromState != nil || e.ToState != nil {
				from, to := "(not returned)", "(not returned)"
				if e.FromState != nil {
					from = e.FromState.Name
				}
				if e.ToState != nil {
					to = e.ToState.Name
				}
				text += "Status: " + from + " -> " + to + "\n"
			}
			if e.FromTitle != nil {
				text += "Previous title: " + *e.FromTitle + "\n"
			}
			if e.ToTitle != nil {
				text += "New title: " + *e.ToTitle + "\n"
			}
			if e.UpdatedDescription {
				text += "Description edit recorded; prior text is not exposed by this history selection.\n"
			}
		} else {
			if len(e.Entries) == 0 || string(e.Entries) == "null" {
				return linearError("missing project history entries")
			}
			var entry any
			if json.Unmarshal(e.Entries, &entry) != nil {
				return linearError("invalid project history entries")
			}
			encoded, _ := json.MarshalIndent(entry, "", "  ")
			text += "Provider entries (actor attribution not separately exposed):\n```json\n" + string(encoded) + "\n```\n"
		}
		if err = r.append(text); err != nil {
			return err
		}
	}
	return nil
}
func (r *linearReader) issue(ctx context.Context, resource linearResource) (ReaderOutput, error) {
	var data struct{ Issue *linearIssue }
	if err := r.query(ctx, linearIssueQuery, map[string]any{"id": resource.id}, &data); err != nil {
		return ReaderOutput{}, err
	}
	issue := data.Issue
	if issue == nil || !linearID.MatchString(issue.ID) || issue.Identifier != resource.id || issue.Title == "" || issue.State == nil {
		return ReaderOutput{}, linearError("issue identity or metadata is invalid")
	}
	returned, err := parseLinearResource(issue.URL, r.options)
	if err != nil || returned.kind != "issue" || returned.id != resource.id {
		return ReaderOutput{}, linearError("provider returned another issue URL")
	}
	if err = linearEventDate(issue.CreatedAt); err != nil {
		return ReaderOutput{}, err
	}
	if err = linearEventDate(issue.UpdatedAt); err != nil {
		return ReaderOutput{}, err
	}
	if err = r.append(fmt.Sprintf("# %s %s\nURL: %s\nCreator: %s\nCreated: %s\nUpdated: %s\nCurrent status: %s (%s)\n\n## Description\n%s\n\n## Comments\n", issue.Identifier, issue.Title, issue.URL, issue.Creator.label(), issue.CreatedAt, issue.UpdatedAt, issue.State.Name, issue.State.Type, issue.Description)); err != nil {
		return ReaderOutput{}, err
	}
	if err = r.comments(ctx, linearIssueCommentsQuery, "issue", issue.ID, ""); err != nil {
		return ReaderOutput{}, err
	}
	if err = r.append("\n## History\n"); err != nil {
		return ReaderOutput{}, err
	}
	if err = r.history(ctx, linearIssueHistoryQuery, "issue", issue.ID); err != nil {
		return ReaderOutput{}, err
	}
	if err = r.append("\n## Retrieval coverage\nFull accessible issue description and paginated comments, including archived entries; selected state/title history and description-edit markers. Deleted/inaccessible entries, prior full descriptions, attachments, reactions and external linked documents are not included. Current status is provider workflow state, not evidence of decision acceptance.\n"); err != nil {
		return ReaderOutput{}, err
	}
	content := r.body.String()
	return ReaderOutput{Content: content, Title: issue.Identifier + " " + issue.Title, Revision: issue.UpdatedAt + ":" + Hash(content)}, nil
}
func (r *linearReader) project(ctx context.Context, resource linearResource) (ReaderOutput, error) {
	var data struct{ Project *linearProject }
	if err := r.query(ctx, linearProjectQuery, map[string]any{"id": resource.id}, &data); err != nil {
		return ReaderOutput{}, err
	}
	project := data.Project
	if project == nil || !linearID.MatchString(project.ID) || project.Name == "" || project.Status == nil {
		return ReaderOutput{}, linearError("project identity or metadata is invalid")
	}
	returned, err := parseLinearResource(project.URL, r.options)
	if err != nil || returned.kind != "project" || !linearProjectSlugID.MatchString(project.SlugID) || returned.id != project.SlugID {
		return ReaderOutput{}, linearError("provider returned another project URL")
	}
	if linearUUID.MatchString(resource.id) {
		if !strings.EqualFold(project.ID, resource.id) {
			return ReaderOutput{}, linearError("provider returned another project UUID")
		}
	} else if project.SlugID != resource.id {
		return ReaderOutput{}, linearError("provider returned another project slug ID")
	}
	if err = linearEventDate(project.CreatedAt); err != nil {
		return ReaderOutput{}, err
	}
	if err = linearEventDate(project.UpdatedAt); err != nil {
		return ReaderOutput{}, err
	}
	if err = r.append(fmt.Sprintf("# %s\nURL: %s\nCreator: %s\nCreated: %s\nUpdated: %s\nCurrent status: %s (%s)\n\n## Description\n%s\n\n## Content\n%s\n\n## Project overview comments\n", project.Name, project.URL, project.Creator.label(), project.CreatedAt, project.UpdatedAt, project.Status.Name, project.Status.Type, project.Description, project.Content)); err != nil {
		return ReaderOutput{}, err
	}
	if err = r.comments(ctx, linearProjectCommentsQuery, "project", project.ID, ""); err != nil {
		return ReaderOutput{}, err
	}
	if err = r.append("\n## Project history\n"); err != nil {
		return ReaderOutput{}, err
	}
	if err = r.history(ctx, linearProjectHistoryQuery, "project", project.ID); err != nil {
		return ReaderOutput{}, err
	}
	nodes, err := r.connection(ctx, linearProjectUpdatesQuery, "project", "projectUpdates", project.ID, "")
	if err != nil {
		return ReaderOutput{}, err
	}
	updates := []linearUpdate{}
	for _, node := range nodes {
		var update linearUpdate
		if json.Unmarshal(node, &update) != nil || !linearScopedURL(update.URL, r.options.Workspace) || update.User == nil || linearEventDate(update.CreatedAt) != nil || linearEventDate(update.UpdatedAt) != nil {
			return ReaderOutput{}, linearError("invalid full project update")
		}
		updates = append(updates, update)
	}
	sort.SliceStable(updates, func(i, j int) bool {
		return linearEventLess(updates[i].CreatedAt, updates[i].ID, updates[j].CreatedAt, updates[j].ID)
	})
	for _, update := range updates {
		if err = r.append(fmt.Sprintf("\n## Project update %s\nAuthor: %s\nCreated: %s\nUpdated: %s\nURL: %s\nHealth: %s\n\n%s\n", update.ID, update.User.label(), update.CreatedAt, update.UpdatedAt, update.URL, update.Health, update.Body)); err != nil {
			return ReaderOutput{}, err
		}
		if err = r.comments(ctx, linearUpdateCommentsQuery, "projectUpdate", update.ID, project.ID); err != nil {
			return ReaderOutput{}, err
		}
	}
	if err = r.append("\n## Retrieval coverage\nFull accessible project description/content, paginated overview comments, raw project history entries, authored project updates and each update's paginated comments, including archived entries. Project history actor attribution is not separately exposed by the schema. Deleted/inaccessible entries, prior full content, attachments, reactions, linked documents and member issue bodies are not included. Workflow status and update health do not establish decision acceptance.\n"); err != nil {
		return ReaderOutput{}, err
	}
	content := r.body.String()
	return ReaderOutput{Content: content, Title: project.Name, Revision: project.UpdatedAt + ":" + Hash(content)}, nil
}

func linearEventLess(at, id, otherAt, otherID string) bool {
	a, _ := time.Parse(time.RFC3339Nano, at)
	b, _ := time.Parse(time.RFC3339Nano, otherAt)
	if a.Equal(b) {
		return id < otherID
	}
	return a.Before(b)
}

func linearScopedURL(raw, workspace string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "linear.app" || u.User != nil || u.RawQuery != "" || u.RawPath != "" {
		return false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 3 || parts[0] != workspace || (parts[1] != "issue" && parts[1] != "project") {
		return false
	}
	for _, part := range parts[2:] {
		if !linearID.MatchString(part) {
			return false
		}
	}
	return true
}
