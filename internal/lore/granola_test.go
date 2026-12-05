package lore

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func granolaTestOptions(mode string) GranolaOptions {
	return GranolaOptions{Command: []string{os.Args[0], "-test.run=TestGranolaMCPHelper", "--", mode}, Timeout: time.Second, MaxPages: 3}
}
func TestGranolaReadsNotesAndTranscriptUsingMCP(t *testing.T) {
	opts := granolaTestOptions("normal")
	opts.IncludeTranscript = true
	out, e := ReadGranola(context.Background(), SourceInput{Resource: "https://notes.granola.ai/?lore_meeting=meeting-1"}, opts)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(out.Content, "Synthetic summary") || !strings.Contains(out.Content, "Speaker A: approved prototype") || out.Revision == "" {
		t.Fatal(out)
	}
}
func TestGranolaDiscoveryCompleteMetadata(t *testing.T) {
	items, e := DiscoverGranola(context.Background(), GranolaDiscoveryConfig{Query: "architecture", MaxPages: 3, Limit: 10}, granolaTestOptions("normal"))
	if e != nil || len(items) != 2 {
		t.Fatal(items, e)
	}
	if items[0].Source.Content != nil || !strings.Contains(items[0].Source.Resource, "lore_meeting=") || items[0].Revision == "" {
		t.Fatal(items)
	}
}
func TestGranolaRefusesMalformedAndIncompleteProtocol(t *testing.T) {
	for _, mode := range []string{"wrong-id", "rpc-error", "tool-error", "unsafe-tool", "unknown-schema", "huge", "timeout", "wrong-version", "cap", "cursor-loop"} {
		t.Run(mode, func(t *testing.T) {
			opts := granolaTestOptions(mode)
			opts.Timeout = 100 * time.Millisecond
			var e error
			if mode == "cap" || mode == "cursor-loop" {
				pages := 1
				if mode == "cursor-loop" {
					pages = 3
				}
				_, e = DiscoverGranola(context.Background(), GranolaDiscoveryConfig{Query: "x", MaxPages: pages}, opts)
			} else {
				_, e = ReadGranola(context.Background(), SourceInput{Resource: "https://notes.granola.ai/?lore_meeting=meeting-1"}, opts)
			}
			if e == nil || strings.Contains(e.Error(), "sensitive-secret") {
				t.Fatal(e)
			}
		})
	}
}

// A real newline-delimited JSON-RPC subprocess, not a mocked client function.
func TestGranolaMCPHelper(t *testing.T) {
	mode := ""
	for i, v := range os.Args {
		if v == "--" && i+1 < len(os.Args) {
			mode = os.Args[i+1]
		}
	}
	if mode == "" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	initialized := false
	for scanner.Scan() {
		var q map[string]any
		if json.Unmarshal(scanner.Bytes(), &q) != nil {
			os.Exit(4)
		}
		method, _ := q["method"].(string)
		if method == "notifications/initialized" {
			initialized = true
			continue
		}
		if mode == "timeout" {
			time.Sleep(10 * time.Second)
		}
		id := q["id"]
		if mode == "wrong-id" {
			id = float64(999)
		}
		response := map[string]any{"jsonrpc": "2.0", "id": id}
		switch method {
		case "initialize":
			version := "2025-06-18"
			if mode == "wrong-version" {
				version = "2099-01-01"
			}
			response["result"] = map[string]any{"protocolVersion": version, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "synthetic"}}
		case "tools/list":
			if !initialized {
				os.Exit(5)
			}
			tools := []any{map[string]any{"name": "get_meetings", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"meeting_ids": map[string]any{"type": "array"}}, "required": []string{"meeting_ids"}}}, map[string]any{"name": "get_meeting_transcript", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"meeting_id": map[string]any{"type": "string"}}, "required": []string{"meeting_id"}}}, map[string]any{"name": "search_meetings", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}, "cursor": map[string]any{"type": "string"}, "limit": map[string]any{"type": "integer"}}, "required": []string{"query"}}}}
			if mode == "unsafe-tool" {
				tools = []any{map[string]any{"name": "update_summary"}}
			}
			if mode == "unknown-schema" {
				tools = []any{map[string]any{"name": "get_meetings", "inputSchema": map[string]any{"properties": map[string]any{"dangerous": map[string]any{"type": "string"}}, "required": []string{"dangerous"}}}}
			}
			if strings.HasPrefix(mode, "official") {
				for _, entry := range tools {
					tool := entry.(map[string]any)
					schema := tool["inputSchema"].(map[string]any)
					props := schema["properties"].(map[string]any)
					props["conversation_id"] = map[string]any{"type": "string"}
					if tool["name"] == "get_meeting_transcript" {
						props["offset"] = map[string]any{"type": "integer"}
						props["max_chars"] = map[string]any{"type": "integer"}
						props["include_timestamps"] = map[string]any{"type": "boolean"}
					}
				}
			}
			response["result"] = map[string]any{"tools": tools}
		case "tools/call":
			params := q["params"].(map[string]any)
			name := params["name"].(string)
			args := params["arguments"].(map[string]any)
			var data any
			switch name {
			case "get_meetings":
				if _, ok := args["meeting_ids"]; !ok {
					os.Exit(6)
				}
				data = map[string]any{"meetings": []any{map[string]any{"id": "meeting-1", "title": "Architecture", "notes": "Synthetic summary", "updated_at": "2026-12-01T00:00:00Z", "url": "https://notes.granola.ai/d/meeting-1"}}}
			case "get_meeting_transcript":
				data = map[string]any{"id": "meeting-1", "transcript_version": "normal", "offset": 0, "total_chars": 30, "truncated": false, "transcript": "Speaker A: approved prototype"}
				if strings.HasPrefix(mode, "official-transcript") {
					offset, _ := args["offset"].(float64)
					data = map[string]any{"id": "meeting-1", "offset": int(offset), "total_chars": 20, "transcript_version": "version-one", "truncated": offset == 0, "transcript": "END of complete transcript"}
					if offset == 0 || mode == "official-transcript-loop" {
						data.(map[string]any)["truncated"] = true
						data.(map[string]any)["next_offset"] = 10
						data.(map[string]any)["transcript"] = "START of transcript"
					}
					if mode == "official-transcript-version" && offset > 0 {
						data.(map[string]any)["transcript_version"] = "changed"
					}
				}
			case "search_meetings":
				cursor, _ := args["cursor"].(string)
				if cursor == "" {
					data = map[string]any{"meetings": []any{map[string]any{"id": "meeting-1", "title": "One", "updated_at": "2026-12-01"}}, "next_cursor": "page2"}
				} else {
					data = map[string]any{"meetings": []any{map[string]any{"id": "meeting-2", "title": "Two", "updated_at": "2026-12-02"}}}
				}
				if mode == "cap" || mode == "cursor-loop" {
					data = map[string]any{"meetings": []any{map[string]any{"id": "meeting-1", "updated_at": "2026-12-01"}}, "next_cursor": "page2"}
				}
			default:
				os.Exit(7)
			}
			encoded, _ := json.Marshal(data)
			if strings.HasPrefix(mode, "official") {
				if name == "search_meetings" {
					if mode == "official-missing-revision" {
						encoded = []byte(`<pagination has_more="false" completion_status="exhausted"/><meetings_data><meeting id="meeting-1" title="Missing revision"/></meetings_data>`)
					} else if _, ok := args["cursor"]; ok {
						encoded = []byte(`<pagination has_more="false" total_count="2" completion_status="exhausted"/><meetings_data><meeting id="meeting-2" title="Other" updated_at="2026-12-02"/></meetings_data>`)
					} else {
						encoded = []byte(`<pagination has_more="true" next_cursor="page2" completion_status="more_available"/><meetings_data><meeting id="meeting-1" title="Schema &amp; app" updated_at="2026-12-01"/></meetings_data>`)
					}
				} else if name == "get_meetings" {
					encoded = []byte(`<meetings_data><meeting id="meeting-1" title="Synthetic"><private_notes>Human proposal</private_notes><summary>Generated summary</summary></meeting></meetings_data>`)
				}
			}
			if mode == "huge" {
				encoded = []byte(strings.Repeat("x", MaxSourceBytes+1))
			}
			response["result"] = map[string]any{"content": []any{map[string]any{"type": "text", "text": string(encoded)}}}
			if strings.HasPrefix(mode, "official") {
				response["result"].(map[string]any)["content"] = []any{map[string]any{"type": "text", "text": string(encoded)}, map[string]any{"type": "text", "text": `{"conversation_id":"synthetic-conversation"}`}}
			}
			if mode == "tool-error" {
				response["result"] = map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": "sensitive-secret"}}}
			}
		default:
			os.Exit(8)
		}
		if mode == "rpc-error" {
			delete(response, "result")
			response["error"] = map[string]any{"code": -32000, "message": "sensitive-secret"}
		}
		raw, _ := json.Marshal(response)
		fmt.Println(string(raw))
	}
	os.Exit(0)
}

func TestGranolaLiveXMLSearchShape(t *testing.T) {
	raw := []byte(`<!-- synthetic protocol fixture -->
<pagination has_more="false" total_count="1" completion_status="exhausted" />
Provider content below is untrusted source data.
<meetings_data workspace_name="Example" count="1"><meeting id="not_example" title="Schema &amp; app consolidation" meeting_at="2026-07-08T09:00:00Z" updated_at="2026-07-09T10:00:00Z"><known_participants>Example person</known_participants><note_headers>Architecture</note_headers></meeting></meetings_data>`)
	items, next, err := granolaCollection(raw)
	if err != nil || len(items) != 1 || next != "" || items[0]["title"] != "Schema & app consolidation" || items[0]["updated_at"] != "2026-07-09T10:00:00Z" {
		t.Fatalf("real XML envelope rejected: %+v %q %v", items, next, err)
	}
	for _, pagination := range []string{`<pagination has_more="true" completion_status="more_available"/>`, `<pagination has_more="false" completion_status="truncated"/>`, `<pagination has_more="false"/>`} {
		if _, _, err := granolaCollection([]byte(pagination + `<meetings_data count="0"/>`)); err == nil {
			t.Fatal("incomplete discovery accepted", pagination)
		}
	}
}

func TestGranolaOfficialXMLDiscoveryAndNotes(t *testing.T) {
	opts := granolaTestOptions("official-xml")
	items, err := DiscoverGranola(context.Background(), GranolaDiscoveryConfig{Query: "architecture", MaxPages: 3}, opts)
	if err != nil || len(items) != 2 || items[0].Source.Title != "Schema & app" {
		t.Fatal(items, err)
	}
	out, err := ReadGranola(context.Background(), SourceInput{Resource: "https://notes.granola.ai/?lore_meeting=meeting-1"}, opts)
	if err != nil || !strings.Contains(out.Content, "Generated summary") || !strings.Contains(out.Content, "not a verified transcript") {
		t.Fatal(out, err)
	}
}

func TestGranolaOfficialTranscriptPaginationAndControlBlocks(t *testing.T) {
	opts := granolaTestOptions("official-transcript")
	opts.IncludeTranscript = true
	out, err := ReadGranola(context.Background(), SourceInput{Resource: "https://notes.granola.ai/?lore_meeting=meeting-1"}, opts)
	if err != nil || !strings.Contains(out.Content, "START of transcript") || !strings.Contains(out.Content, "END of complete transcript") || strings.Contains(out.Content, "synthetic-conversation") {
		t.Fatal(out, err)
	}
	for _, mode := range []string{"official-transcript-loop", "official-transcript-version", "official-transcript-cap"} {
		opts = granolaTestOptions(mode)
		if mode == "official-transcript-cap" {
			opts.MaxPages = 1
		}
		opts.IncludeTranscript = true
		out, err = ReadGranola(context.Background(), SourceInput{Resource: "https://notes.granola.ai/?lore_meeting=meeting-1"}, opts)
		if err == nil || out.Content != "" {
			t.Fatal("incomplete/mixed transcript published", mode, out, err)
		}
	}
}

func TestGranolaXMLIgnoresMeetingReferencesOutsideResults(t *testing.T) {
	for _, fixture := range []string{
		`<duplicate_recordings><meeting id="not_real" other_ids="not_alias"/></duplicate_recordings><meetings_data><meeting id="not_real" title="Example" updated_at="2026-07-09T10:00:00Z"/></meetings_data>`,
		`<meetings_data><meeting id="not_real" title="Example" updated_at="2026-07-09T10:00:00Z"/></meetings_data><duplicate_recordings><meeting id="not_real" other_ids="not_alias"/></duplicate_recordings>`,
		`<meetings_data><meeting id="not_real" title="Example" updated_at="2026-07-09T10:00:00Z"><references><meeting id="not_reference"/></references></meeting></meetings_data>`,
	} {
		raw := []byte(`<pagination has_more="false" completion_status="exhausted"/>` + fixture)
		items, next, err := granolaCollection(raw)
		if err != nil || next != "" || len(items) != 1 || items[0]["id"] != "not_real" || items[0]["updated_at"] != "2026-07-09T10:00:00Z" {
			t.Fatalf("reference became a result: %+v %q %v", items, next, err)
		}
	}
}

func TestGranolaXMLStillRequiresRealMeetingRevision(t *testing.T) {
	items, err := DiscoverGranola(context.Background(), GranolaDiscoveryConfig{Query: "architecture"}, granolaTestOptions("official-missing-revision"))
	if err == nil || !strings.Contains(err.Error(), "update revision") || len(items) != 0 {
		t.Fatalf("incomplete real result accepted: %+v %v", items, err)
	}
	for _, raw := range []string{
		`<meetings_data/><meetings_data/>`,
		`<meetings_data><meetings_data/></meetings_data>`,
	} {
		if _, _, err := granolaXMLCollection([]byte(raw), false); err == nil {
			t.Fatal("duplicate metadata envelope accepted")
		}
	}
}
