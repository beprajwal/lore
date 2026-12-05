package lore

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type GranolaOptions struct {
	Command           []string      `json:"command"`
	Timeout           time.Duration `json:"-"`
	MaxPages          int           `json:"maxPages,omitempty"`
	IncludeTranscript bool          `json:"includeTranscript,omitempty"`
}
type GranolaDiscoveryConfig struct {
	Query        string   `json:"query,omitempty"`
	Keywords     []string `json:"keywords,omitempty"`
	FromDate     string   `json:"fromDate,omitempty"`
	ToDate       string   `json:"toDate,omitempty"`
	UpdatedAfter string   `json:"updatedAfter,omitempty"`
	FolderID     string   `json:"folderID,omitempty"`
	MaxPages     int      `json:"maxPages,omitempty"`
	Limit        int      `json:"limit,omitempty"`
}
type granolaTool struct {
	Name        string `json:"name"`
	InputSchema struct {
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	} `json:"inputSchema"`
}
type granolaFrame struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code int `json:"code"`
	} `json:"error"`
}
type granolaRead struct {
	frame granolaFrame
	err   error
}
type granolaMCP struct {
	ctx            context.Context
	cancel         context.CancelFunc
	cmd            *exec.Cmd
	stdin          io.WriteCloser
	stdout         io.ReadCloser
	frames         chan granolaRead
	nextID         int
	tools          map[string]granolaTool
	maxPages       int
	conversationID string
}

func granolaPageLimit(n int) (int, error) {
	if n == 0 {
		n = 20
	}
	if n < 1 || n > 1000 {
		return 0, errors.New("Granola maxPages must be1..1000")
	}
	return n, nil
}
func newGranolaMCP(ctx context.Context, options GranolaOptions) (*granolaMCP, error) {
	if len(options.Command) == 0 {
		return nil, errors.New("Granola is not connected: configure an authorized OAuth MCP stdio bridge command")
	}
	for _, arg := range options.Command {
		if arg == "" {
			return nil, errors.New("Granola bridge argv contains an empty argument")
		}
	}
	pages, e := granolaPageLimit(options.MaxPages)
	if e != nil {
		return nil, e
	}
	timeout := options.Timeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	if timeout < 0 || timeout > 10*time.Minute {
		return nil, errors.New("Granola timeout must be positive and at most10minutes")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	cmd := exec.CommandContext(ctx, options.Command[0], options.Command[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = time.Second
	cmd.Stderr = io.Discard
	stdin, e := cmd.StdinPipe()
	if e != nil {
		cancel()
		return nil, errors.New("Granola bridge stdin unavailable")
	}
	stdout, e := cmd.StdoutPipe()
	if e != nil {
		stdin.Close()
		cancel()
		return nil, errors.New("Granola bridge stdout unavailable")
	}
	if e = cmd.Start(); e != nil {
		stdin.Close()
		stdout.Close()
		cancel()
		return nil, errors.New("Granola bridge could not start; verify configured executable and authorization")
	}
	client := &granolaMCP{ctx: ctx, cancel: cancel, cmd: cmd, stdin: stdin, stdout: stdout, frames: make(chan granolaRead, 1), tools: map[string]granolaTool{}, maxPages: pages}
	go client.scan()
	var init struct {
		ProtocolVersion string                     `json:"protocolVersion"`
		Capabilities    map[string]json.RawMessage `json:"capabilities"`
	}
	e = client.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "lore", "version": "1"}}, &init)
	if e == nil && !containsID([]string{"2025-06-18", "2025-03-26", "2024-11-05"}, init.ProtocolVersion) {
		e = errors.New("Granola bridge negotiated unsupported MCP version")
	}
	if e == nil {
		if _, ok := init.Capabilities["tools"]; !ok {
			e = errors.New("Granola MCP server has no tools capability")
		}
	}
	if e == nil {
		e = client.send(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	}
	if e == nil {
		e = client.listTools()
	}
	if e != nil {
		client.close()
		return nil, e
	}
	return client, nil
}
func (c *granolaMCP) scan() {
	scanner := bufio.NewScanner(c.stdout)
	scanner.Buffer(make([]byte, 65536), MaxSourceBytes+65536)
	total := 0
	send := func(v granolaRead) bool {
		select {
		case c.frames <- v:
			return true
		case <-c.ctx.Done():
			return false
		}
	}
	for scanner.Scan() {
		total += len(scanner.Bytes())
		if total > 8*MaxSourceBytes {
			send(granolaRead{err: errors.New("Granola MCP session output exceeds bound")})
			return
		}
		var frame granolaFrame
		if json.Unmarshal(scanner.Bytes(), &frame) != nil || frame.JSONRPC != "2.0" {
			send(granolaRead{err: errors.New("Granola bridge emitted invalid JSON-RPC")})
			return
		}
		if !send(granolaRead{frame: frame}) {
			return
		}
	}
	if scanner.Err() != nil {
		send(granolaRead{err: errors.New("Granola MCP frame exceeds bound or stream failed")})
	} else {
		send(granolaRead{err: errors.New("Granola bridge closed before completing the response")})
	}
}
func (c *granolaMCP) close() { c.stdin.Close(); c.cancel(); c.stdout.Close(); _ = c.cmd.Wait() }
func (c *granolaMCP) send(value any) error {
	data, e := json.Marshal(value)
	if e != nil || len(data) > MaxSourceBytes {
		return errors.New("Granola MCP request exceeds bound")
	}
	data = append(data, '\n')
	if _, e = c.stdin.Write(data); e != nil {
		return errors.New("Granola MCP request failed")
	}
	return nil
}
func (c *granolaMCP) call(method string, params any, result any) error {
	c.nextID++
	id := c.nextID
	if e := c.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); e != nil {
		return e
	}
	for skipped := 0; skipped < 100; skipped++ {
		select {
		case <-c.ctx.Done():
			return fmt.Errorf("Granola MCP interrupted: %w", c.ctx.Err())
		case read := <-c.frames:
			if read.err != nil {
				return read.err
			}
			frame := read.frame
			if frame.Method != "" {
				if len(frame.ID) > 0 {
					var value any
					if json.Unmarshal(frame.ID, &value) != nil {
						return errors.New("Granola invalid server request id")
					}
					if frame.Method == "ping" {
						if e := c.send(map[string]any{"jsonrpc": "2.0", "id": value, "result": map[string]any{}}); e != nil {
							return e
						}
					} else {
						if e := c.send(map[string]any{"jsonrpc": "2.0", "id": value, "error": map[string]any{"code": -32601, "message": "Client method not supported"}}); e != nil {
							return e
						}
					}
				}
				continue
			}
			if string(frame.ID) != strconv.Itoa(id) {
				return errors.New("Granola MCP response id mismatch")
			}
			if frame.Error != nil {
				return fmt.Errorf("Granola MCP request rejected (code%d); check bridge authorization and provider permissions", frame.Error.Code)
			}
			if len(frame.Result) == 0 {
				return errors.New("Granola MCP response missing result")
			}
			if e := json.Unmarshal(frame.Result, result); e != nil {
				return errors.New("Granola MCP result has unexpected shape")
			}
			return nil
		}
	}
	return errors.New("Granola MCP notification limit exceeded")
}
func (c *granolaMCP) listTools() error {
	cursor := ""
	seen := map[string]bool{}
	for page := 0; page < c.maxPages; page++ {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var result struct {
			Tools      []granolaTool `json:"tools"`
			NextCursor string        `json:"nextCursor"`
		}
		if e := c.call("tools/list", params, &result); e != nil {
			return e
		}
		for _, tool := range result.Tools {
			if _, exists := c.tools[tool.Name]; exists {
				return errors.New("Granola MCP returned duplicate tool names")
			}
			c.tools[tool.Name] = tool
		}
		if result.NextCursor == "" {
			return nil
		}
		if seen[result.NextCursor] {
			return errors.New("Granola tool-list cursor repeated")
		}
		seen[result.NextCursor] = true
		cursor = result.NextCursor
	}
	return errors.New("Granola tool-list page cap reached; incomplete discovery")
}
func granolaArgument(tool granolaTool, candidates []string) (string, error) {
	for _, name := range candidates {
		if _, ok := tool.InputSchema.Properties[name]; ok {
			return name, nil
		}
	}
	return "", errors.New("Granola tool schema lacks a supported input property")
}
func granolaArguments(tool granolaTool, args map[string]any) error {
	for _, key := range tool.InputSchema.Required {
		if _, ok := args[key]; !ok {
			return errors.New("Granola tool requires an unsupported argument; configure a compatible bridge/schema")
		}
	}
	for key, value := range args {
		schema, ok := tool.InputSchema.Properties[key]
		if !ok {
			return errors.New("Granola argument not advertised by tool schema")
		}
		var shape struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(schema, &shape) != nil {
			return errors.New("Granola tool input schema invalid")
		}
		switch shape.Type {
		case "string":
			if _, ok := value.(string); !ok {
				return errors.New("Granola tool argument type mismatch")
			}
		case "array":
			if _, ok := value.([]string); !ok {
				return errors.New("Granola tool argument type mismatch")
			}
		case "integer", "number":
			if _, ok := value.(int); !ok {
				return errors.New("Granola tool argument type mismatch")
			}
		}
	}
	return nil
}

var granolaAllowedTools = map[string]bool{"get_meetings": true, "get_meeting_transcript": true, "search_meetings": true, "list_meetings": true}

func (c *granolaMCP) tool(name string, args map[string]any) (json.RawMessage, string, error) {
	if !granolaAllowedTools[name] {
		return nil, "", errors.New("Granola tool is not on Lore's read-only allowlist")
	}
	tool, ok := c.tools[name]
	if !ok {
		return nil, "", errors.New("required read-only Granola tool unavailable for this account/plan")
	}
	if c.conversationID != "" {
		if _, ok := tool.InputSchema.Properties["conversation_id"]; ok {
			args["conversation_id"] = c.conversationID
		}
	}
	if e := granolaArguments(tool, args); e != nil {
		return nil, "", e
	}
	var result struct {
		IsError    bool            `json:"isError"`
		Structured json.RawMessage `json:"structuredContent"`
		Content    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if e := c.call("tools/call", map[string]any{"name": name, "arguments": args}, &result); e != nil {
		return nil, "", e
	}
	if result.IsError {
		return nil, "", errors.New("Granola read tool failed; check access, plan restrictions, or provider limits (provider diagnostics withheld)")
	}
	parts := []string{}
	for _, part := range result.Content {
		if part.Type == "text" {
			var metadata map[string]any
			if json.Unmarshal([]byte(part.Text), &metadata) == nil && len(metadata) == 1 {
				if value, ok := metadata["conversation_id"].(string); ok && value != "" && len(value) <= 200 {
					c.conversationID = value
					continue
				}
			}
			parts = append(parts, part.Text)
		}
	}
	text := strings.Join(parts, "\n")
	if len(text) > MaxSourceBytes || len(result.Structured) > MaxSourceBytes {
		return nil, "", errors.New("Granola tool content exceeds source bound")
	}
	raw := result.Structured
	if len(raw) == 0 && (json.Valid([]byte(text)) || strings.Contains(text, "<meetings_data") || strings.Contains(text, "<transcript") || strings.Contains(text, "<pagination")) {
		raw = json.RawMessage(text)
	}
	if len(text) == 0 && len(raw) > 0 {
		text = string(raw)
	}
	if len(text) == 0 {
		return nil, "", errors.New("Granola read tool returned no text or structured content")
	}
	return raw, text, nil
}

var granolaID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)

func granolaMeetingID(resource string) (string, error) {
	u, e := url.Parse(resource)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || !containsID([]string{"notes.granola.ai", "app.granola.ai", "granola.ai", "www.granola.ai", "grano.la"}, strings.ToLower(u.Hostname())) {
		return "", errors.New("expected a Granola meeting URL")
	}
	id := u.Query().Get("lore_meeting")
	if id == "" {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) == 2 && containsID([]string{"d", "t", "meeting"}, parts[0]) {
			id = parts[1]
		}
	}
	if !granolaID.MatchString(id) {
		return "", errors.New("Granola URL needs lore_meeting=ID or an explicit supported meeting path")
	}
	return id, nil
}
func ReadGranola(ctx context.Context, input SourceInput, options GranolaOptions) (ReaderOutput, error) {
	id, e := granolaMeetingID(input.Resource)
	if e != nil {
		return ReaderOutput{}, e
	}
	client, e := newGranolaMCP(ctx, options)
	if e != nil {
		return ReaderOutput{}, e
	}
	defer client.close()
	tool, ok := client.tools["get_meetings"]
	if !ok {
		return ReaderOutput{}, errors.New("Granola get_meetings unavailable; check account, workspace and plan")
	}
	key, e := granolaArgument(tool, []string{"meeting_ids", "meetingIds", "ids"})
	if e != nil {
		return ReaderOutput{}, e
	}
	rawNotes, notes, e := client.tool("get_meetings", map[string]any{key: []string{id}})
	if e != nil {
		return ReaderOutput{}, e
	}
	title := "Granola meeting " + id
	if len(rawNotes) == 0 {
		return ReaderOutput{}, errors.New("Granola notes lack verifiable meeting identity")
	}
	if len(rawNotes) > 0 {
		meetings, _, shapeErr := granolaCollection(rawNotes)
		if !json.Valid(rawNotes) {
			meetings, _, shapeErr = granolaXMLCollection(rawNotes, false)
		}
		if shapeErr != nil {
			return ReaderOutput{}, errors.New("Granola notes lack verifiable meeting identity")
		}
		if len(meetings) != 1 || granolaString(meetings[0], "id", "meeting_id", "meetingId", "document_id") != id {
			return ReaderOutput{}, errors.New("Granola returned a different meeting than requested")
		}
		if value := granolaString(meetings[0], "title", "name"); value != "" {
			title = value
		}
	}
	var content strings.Builder
	fmt.Fprintf(&content, "Granola meeting ID: %s\nSource: %s\nNotes below may include human private notes and generated summaries; they are not a verified transcript.\n\n%s\n", id, input.Resource, notes)
	if options.IncludeTranscript {
		tool, ok = client.tools["get_meeting_transcript"]
		if !ok {
			return ReaderOutput{}, errors.New("Granola transcript unavailable; paid plan/read-transcript permission may be required")
		}
		key, e = granolaArgument(tool, []string{"meeting_id", "meetingId", "id"})
		if e != nil {
			return ReaderOutput{}, e
		}
		transcript, e := client.completeTranscript(id, key)
		if e != nil {
			return ReaderOutput{}, e
		}
		fmt.Fprintf(&content, "\nProvider transcript (provider output, not independent verification):\n%s\n", transcript)
	}
	if content.Len() > MaxSourceBytes {
		return ReaderOutput{}, errors.New("Granola complete meeting exceeds source bound")
	}
	text := content.String()
	return ReaderOutput{Content: text, Title: title, Revision: Hash(text)}, nil
}
func granolaCollection(raw json.RawMessage) ([]map[string]any, string, error) {
	if len(raw) == 0 {
		return nil, "", errors.New("Granola discovery requires structured meeting metadata, not narrative search answers")
	}
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return granolaXMLCollection(raw, true)
	}
	cursor := ""
	var list []any
	switch data := value.(type) {
	case []any:
		list = data
	case map[string]any:
		for _, key := range []string{"next_cursor", "nextCursor", "next_page_token", "nextPageToken"} {
			if v, ok := data[key].(string); ok && v != "" {
				cursor = v
			}
		}
		for _, key := range []string{"meetings", "results", "items", "notes"} {
			if v, ok := data[key].([]any); ok {
				list = v
				break
			}
		}
		if list == nil {
			return nil, "", errors.New("Granola discovery response lacks meetings array")
		}
		for _, field := range []string{"has_more", "hasMore", "truncated", "incomplete"} {
			if more, ok := data[field].(bool); ok && more && cursor == "" {
				return nil, "", errors.New("Granola discovery indicates incomplete results without cursor")
			}
		}
	default:
		return nil, "", errors.New("Granola discovery response unsupported")
	}
	result := []map[string]any{}
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			return nil, "", errors.New("Granola discovery meeting metadata invalid")
		}
		result = append(result, m)
	}
	return result, cursor, nil
}
func granolaString(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if s, ok := m[key].(string); ok && s != "" {
			return s
		}
	}
	return ""
}
func DiscoverGranola(ctx context.Context, config GranolaDiscoveryConfig, options GranolaOptions) ([]DiscoveredSource, error) {
	pages, e := granolaPageLimit(config.MaxPages)
	if e != nil {
		return nil, e
	}
	if config.Limit < 0 || config.Limit > 1000 {
		return nil, errors.New("Granola limit must be0..1000")
	}
	client, e := newGranolaMCP(ctx, options)
	if e != nil {
		return nil, e
	}
	defer client.close()
	name := "list_meetings"
	if config.Query != "" || len(config.Keywords) > 0 || config.FromDate != "" || config.ToDate != "" || config.UpdatedAfter != "" || config.FolderID != "" {
		name = "search_meetings"
	} else if _, ok := client.tools[name]; !ok {
		name = "search_meetings"
		if config.Query == "" {
			return nil, errors.New("Granola list_meetings unavailable; provide an explicit discovery query")
		}
	}
	tool, ok := client.tools[name]
	if !ok {
		return nil, errors.New("Granola discovery tool unavailable")
	}
	args := map[string]any{}
	if config.Query != "" {
		key, e := granolaArgument(tool, []string{"query", "search_query", "searchQuery"})
		if e != nil {
			return nil, e
		}
		args[key] = config.Query
	}
	for key, value := range map[string]string{"from_date": config.FromDate, "to_date": config.ToDate, "updated_after": config.UpdatedAfter} {
		if value != "" {
			if len(value) > 100 {
				return nil, errors.New("Granola date filter exceeds bound")
			}
			if _, ok := tool.InputSchema.Properties[key]; !ok {
				return nil, errors.New("Granola schema does not support requested date filter")
			}
			args[key] = value
		}
	}
	if len(config.Keywords) > 0 {
		if len(config.Keywords) > 20 {
			return nil, errors.New("Granola keywords exceeds 20 alternatives")
		}
		if _, ok := tool.InputSchema.Properties["keywords"]; !ok {
			return nil, errors.New("Granola schema does not support literal keywords")
		}
		for _, v := range config.Keywords {
			if strings.TrimSpace(v) == "" || len(v) > 500 {
				return nil, errors.New("invalid Granola keyword")
			}
		}
		args["keywords"] = config.Keywords
	}
	if config.FolderID != "" {
		key, e := granolaArgument(tool, []string{"folder_id", "folderId"})
		if e != nil {
			return nil, e
		}
		args[key] = config.FolderID
	}
	if config.Limit > 0 {
		key, e := granolaArgument(tool, []string{"limit", "page_size", "pageSize"})
		if e != nil {
			return nil, e
		}
		args[key] = config.Limit
	}
	cursor := ""
	seenCursor := map[string]bool{}
	byID := map[string]DiscoveredSource{}
	for page := 0; page < pages; page++ {
		if cursor != "" {
			key, e := granolaArgument(tool, []string{"cursor", "page_token", "pageToken"})
			if e != nil {
				return nil, errors.New("Granola returned pagination but tool has no supported cursor argument")
			}
			args[key] = cursor
		}
		raw, _, e := client.tool(name, args)
		if e != nil {
			return nil, e
		}
		meetings, next, e := granolaCollection(raw)
		if e != nil {
			return nil, e
		}
		for _, m := range meetings {
			id := granolaString(m, "id", "meeting_id", "meetingId", "document_id")
			if !granolaID.MatchString(id) {
				return nil, errors.New("Granola meeting metadata lacks a valid stable id")
			}
			revision := granolaString(m, "updated_at", "updatedAt", "last_updated", "lastUpdated", "modified_at", "revision")
			if revision == "" {
				return nil, errors.New("Granola meeting metadata lacks an update revision; cannot safely checkpoint discovery")
			}
			resource := "https://notes.granola.ai/?lore_meeting=" + url.QueryEscape(id)
			title := granolaString(m, "title", "name")
			if title == "" {
				title = "Granola meeting " + id
			}
			providerJSON, _ := json.Marshal(m)
			entry := DiscoveredSource{Key: "granola:" + id, Revision: Hash(string(providerJSON)), Source: SourceInput{Kind: "url", Resource: resource, Title: title, Revision: revision, Retention: "reference"}}
			if prior, exists := byID[id]; exists && prior.Revision != entry.Revision {
				return nil, errors.New("Granola metadata changed during pagination; retry complete discovery")
			}
			byID[id] = entry
		}
		if next == "" {
			result := make([]DiscoveredSource, 0, len(byID))
			for _, entry := range byID {
				result = append(result, entry)
			}
			sort.Slice(result, func(i, j int) bool { return result[i].Key < result[j].Key })
			return result, nil
		}
		if seenCursor[next] {
			return nil, errors.New("Granola discovery cursor repeated")
		}
		seenCursor[next] = true
		cursor = next
	}
	return nil, errors.New("Granola discovery page cap reached; incomplete results not published")
}

// Official MCP results contain bounded XML fragments alongside prose. Only
// provider envelope attributes become discovery metadata; note bodies stay out.
func granolaXMLCollection(raw []byte, requirePagination bool) ([]map[string]any, string, error) {
	if len(raw) == 0 || len(raw) > MaxSourceBytes {
		return nil, "", errors.New("invalid Granola XML envelope size")
	}
	decoder := xml.NewDecoder(bytes.NewReader(raw))
	meetings := []map[string]any{}
	next := ""
	pagination := false
	envelope := false
	depth, envelopeDepth := 0, 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", errors.New("Granola XML envelope invalid")
		}
		switch t := token.(type) {
		case xml.Directive:
			return nil, "", errors.New("Granola XML directives unsupported")
		case xml.StartElement:
			depth++
			attrs := map[string]string{}
			for _, a := range t.Attr {
				attrs[a.Name.Local] = a.Value
			}
			switch t.Name.Local {
			case "pagination":
				if pagination {
					return nil, "", errors.New("Granola duplicate pagination metadata")
				}
				pagination = true
				more, ok := attrs["has_more"]
				if !ok || (more != "true" && more != "false") {
					return nil, "", errors.New("Granola pagination lacks explicit completeness")
				}
				next = attrs["next_cursor"]
				if next == "" {
					next = attrs["nextCursor"]
				}
				if more == "false" && (attrs["completion_status"] != "exhausted" || next != "") {
					return nil, "", errors.New("Granola results are not exhausted")
				}
				if more == "true" && (next == "" || attrs["completion_status"] != "more_available") {
					return nil, "", errors.New("Granola incomplete results lack cursor")
				}
			case "meetings_data":
				if envelope {
					return nil, "", errors.New("Granola duplicate metadata envelope")
				}
				envelope = true
				envelopeDepth = depth
			case "meeting":
				// Only direct result entries are meetings. Reference tags in note
				// text or duplicate_recordings have no update revision of their own.
				if envelopeDepth == 0 || depth != envelopeDepth+1 {
					continue
				}
				entry := map[string]any{}
				for k, v := range attrs {
					entry[k] = v
				}
				meetings = append(meetings, entry)
			}
		case xml.EndElement:
			if t.Name.Local == "meetings_data" && depth == envelopeDepth {
				envelopeDepth = 0
			}
			depth--
		}
	}
	if !envelope || (requirePagination && !pagination) {
		return nil, "", errors.New("Granola XML discovery lacks complete metadata envelope")
	}
	return meetings, next, nil
}

func (c *granolaMCP) completeTranscript(id, key string) (string, error) {
	tool := c.tools["get_meeting_transcript"]
	offset := 0
	version := ""
	total := -1
	var content strings.Builder
	for page := 0; page < c.maxPages; page++ {
		args := map[string]any{key: id}
		if _, ok := tool.InputSchema.Properties["max_chars"]; ok {
			args["max_chars"] = 100000
		}
		if _, ok := tool.InputSchema.Properties["include_timestamps"]; ok {
			args["include_timestamps"] = true
		}
		if offset > 0 {
			if _, ok := tool.InputSchema.Properties["offset"]; !ok {
				return "", errors.New("Granola transcript truncated without supported offset argument")
			}
			args["offset"] = offset
		}
		raw, _, err := c.tool("get_meeting_transcript", args)
		if err != nil {
			return "", err
		}
		var data map[string]any
		if json.Unmarshal(raw, &data) != nil {
			return "", errors.New("Granola transcript lacks structured completion metadata")
		}
		if granolaString(data, "id", "meeting_id", "meetingId") != id {
			return "", errors.New("Granola returned transcript for another meeting")
		}
		currentVersion := granolaString(data, "transcript_version")
		if currentVersion == "" {
			return "", errors.New("Granola transcript version missing")
		}
		if page == 0 {
			version = currentVersion
			fmt.Fprintf(&content, "Meeting ID: %s; transcript version: %s\n", id, version)
		} else if currentVersion != version {
			return "", errors.New("Granola transcript changed during pagination; retry complete read")
		}
		position, ok := granolaInteger(data["offset"])
		if !ok || position != offset {
			return "", errors.New("Granola transcript offset does not match request")
		}
		count, ok := granolaInteger(data["total_chars"])
		if !ok {
			return "", errors.New("Granola transcript total length missing")
		}
		if total < 0 {
			total = count
		} else if total != count {
			return "", errors.New("Granola transcript length changed during pagination")
		}
		transcript, ok := data["transcript"].(string)
		if !ok {
			return "", errors.New("Granola transcript text missing")
		}
		if content.Len()+len(transcript)+128 > MaxSourceBytes {
			return "", errors.New("Granola complete transcript exceeds source bound")
		}
		fmt.Fprintf(&content, "\n[provider transcript offset %d]\n%s\n", offset, transcript)
		more, ok := data["truncated"].(bool)
		if !ok {
			return "", errors.New("Granola transcript lacks explicit completion status")
		}
		if !more {
			return content.String(), nil
		}
		next, ok := granolaInteger(data["next_offset"])
		if !ok || next <= offset || next > total || transcript == "" {
			return "", errors.New("Granola transcript pagination did not advance")
		}
		offset = next
	}
	return "", errors.New("Granola transcript page cap reached; incomplete transcript not published")
}
func granolaInteger(value any) (int, bool) {
	n, ok := value.(float64)
	if !ok || n < 0 || n > 9007199254740991 || n != float64(int(n)) {
		return 0, false
	}
	return int(n), true
}
