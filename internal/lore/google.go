package lore

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

// GoogleOptions selects an existing authenticated gws CLI. No credentials are read
// by Lore and no shell, authentication, or provider mutation commands are run.
type GoogleOptions struct {
	Binary          string
	Timeout         time.Duration
	IncludeComments bool
}

// GoogleDiscoveryConfig contains explicit provider query scopes. After optionally
// adds an RFC3339/date lower bound on Drive modification and Gmail delivery time.
type GoogleDiscoveryConfig struct {
	DriveQueries []string `json:"driveQueries,omitempty" yaml:"driveQueries,omitempty"`
	MailQueries  []string `json:"mailQueries,omitempty" yaml:"mailQueries,omitempty"`
	PageSize     int      `json:"pageSize,omitempty" yaml:"pageSize,omitempty"`
	MaxPages     int      `json:"maxPages,omitempty" yaml:"maxPages,omitempty"`
	After        string   `json:"after,omitempty" yaml:"after,omitempty"`
}

const googleJSONLimit = 16 * 1024 * 1024
const googleDownloadLimit = 8 * 1024 * 1024

var googleDocID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)
var googleMailID = regexp.MustCompile(`^[a-fA-F0-9]{1,64}$`)
var googleBase64 = regexp.MustCompile(`^[A-Za-z0-9_-]*={0,2}$`)

const googleDOCX = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
const googleDoc = "application/vnd.google-apps.document"

// Avoid the embedded bytes.Buffer.WriteString bypassing boundedBuffer.Write.
func googleWrite(w *boundedBuffer, text string) (int, error) { return w.Write([]byte(text)) }

func googleError(message string) error { return errors.New("Google: " + message) }
func (o GoogleOptions) binary() string {
	if o.Binary != "" {
		return o.Binary
	}
	if b := os.Getenv("LORE_GWS_BIN"); b != "" {
		return b
	}
	return "gws"
}
func (o GoogleOptions) timeout() time.Duration {
	if o.Timeout > 0 {
		return o.Timeout
	}
	return 45 * time.Second
}

// runGoogle has a fixed read-method allowlist and deliberately discards provider
// stderr, which can contain bearer tokens, account identifiers, or source data.
func runGoogle(ctx context.Context, o GoogleOptions, route []string, params any, output string) ([]byte, error) {
	method := strings.Join(route, " ")
	switch method {
	case "docs documents get", "drive files get", "drive files list", "drive comments list", "gmail users messages get", "gmail users threads get", "gmail users messages list":
	default:
		return nil, googleError("unsupported read operation")
	}
	payload, e := json.Marshal(params)
	if e != nil {
		return nil, googleError("invalid read parameters")
	}
	ctx, cancel := context.WithTimeout(ctx, o.timeout())
	defer cancel()
	args := append(append([]string{}, route...), "--params", string(payload), "--format", "json")
	if output != "" {
		args = append(args, "--output", output)
	}
	cmd := exec.CommandContext(ctx, o.binary(), args...)
	cmd.WaitDelay = time.Second
	stdout := &boundedBuffer{max: googleJSONLimit}
	stderr := &boundedBuffer{max: 16384}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if output != "" {
		cmd.Dir = filepath.Dir(output)
	}
	// Bound a native file download while it is being written as well as after exit.
	done := make(chan struct{})
	oversize := make(chan struct{}, 1)
	if output != "" {
		go func() {
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-done:
					return
				case <-ctx.Done():
					return
				case <-ticker.C:
					if s, e := os.Lstat(output); e == nil && (s.Size() > googleDownloadLimit || s.Mode()&os.ModeSymlink != 0) {
						select {
						case oversize <- struct{}{}:
						default:
						}
						cancel()
						return
					}
				}
			}
		}()
	}
	e = cmd.Run()
	close(done)
	select {
	case <-oversize:
		return nil, googleError("download exceeded the bounded size limit")
	default:
	}
	if e != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("Google read interrupted: %w", ctx.Err())
		}
		return nil, googleError("read command failed; check gws access separately")
	}
	if output != "" {
		return stdout.Bytes(), nil
	}
	var response map[string]json.RawMessage
	if json.Unmarshal(stdout.Bytes(), &response) != nil || response == nil {
		return nil, googleError("read command returned malformed JSON")
	}
	if _, ok := response["error"]; ok {
		return nil, googleError("provider returned an unsuccessful response")
	}
	return stdout.Bytes(), nil
}

type googleResource struct{ kind, id, canonical string }

func parseGoogleResource(resource string) (googleResource, error) {
	if len(resource) > 4096 {
		return googleResource{}, googleError("source URL exceeds limit")
	}
	u, e := url.Parse(resource)
	if e != nil || u.Scheme != "https" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return googleResource{}, googleError("a supported HTTPS source URL is required")
	}
	host := strings.ToLower(u.Hostname())
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch host {
	case "docs.google.com":
		if len(parts) >= 3 && parts[0] == "document" && parts[1] == "d" && googleDocID.MatchString(parts[2]) {
			id := parts[2]
			return googleResource{"document", id, "https://docs.google.com/document/d/" + id + "/edit"}, nil
		}
	case "drive.google.com":
		id := ""
		if len(parts) >= 3 && parts[0] == "file" && parts[1] == "d" {
			id = parts[2]
		} else if u.Path == "/open" {
			id = u.Query().Get("id")
		}
		if googleDocID.MatchString(id) {
			return googleResource{"file", id, "https://drive.google.com/file/d/" + id + "/view"}, nil
		}
	case "mail.google.com":
		q, e := url.ParseQuery(u.RawQuery)
		if e != nil || u.Fragment != "" {
			return googleResource{}, googleError("Gmail requires a stable lore_message or lore_thread query ID")
		}
		mid, tid := q["lore_message"], q["lore_thread"]
		if len(mid) == 1 && len(tid) == 0 && googleMailID.MatchString(mid[0]) {
			return googleResource{"message", mid[0], "https://mail.google.com/mail/u/0/?lore_message=" + mid[0]}, nil
		}
		if len(tid) == 1 && len(mid) == 0 && googleMailID.MatchString(tid[0]) {
			return googleResource{"thread", tid[0], "https://mail.google.com/mail/u/0/?lore_thread=" + tid[0]}, nil
		}
	}
	return googleResource{}, googleError("unsupported Google source identity")
}

// GoogleReader resolves a single full source through read-only gws methods. It
// never substitutes Gmail snippets, tab titles, or unsupported binary bytes.
func GoogleReader(ctx context.Context, input SourceInput, o GoogleOptions) (ReaderOutput, error) {
	r, e := parseGoogleResource(input.Resource)
	if e != nil {
		return ReaderOutput{}, e
	}
	var out ReaderOutput
	switch r.kind {
	case "document":
		out, e = readGoogleDocument(ctx, r, o)
		if e != nil && ctx.Err() == nil {
			// Office documents may use docs.google.com URLs although the Docs API does
			// not support them. Only a confirmed supported Drive MIME type may fall back.
			if fallback, err := readGoogleFile(ctx, r, o); err == nil {
				out, e = fallback, nil
			}
		}
	case "file":
		out, e = readGoogleFile(ctx, r, o)
	default:
		out, e = readGoogleMail(ctx, r, o)
	}
	if e != nil {
		return ReaderOutput{}, e
	}
	if o.IncludeComments && (r.kind == "document" || r.kind == "file") {
		comments, err := readGoogleComments(ctx, r, o)
		if err != nil {
			return ReaderOutput{}, err
		}
		// Change only Lore's coverage header, never text inside the source body.
		header, body, found := strings.Cut(out.Content, "\n\n")
		if found {
			out.Content = strings.ReplaceAll(header, "comments, ", "") + "\n\n" + body
		}
		if len(out.Content)+len(comments) > MaxSourceBytes {
			return ReaderOutput{}, googleError("source and comments exceeded the bounded text limit")
		}
		out.Content += comments
	}
	if len(out.Content) > MaxSourceBytes {
		return ReaderOutput{}, googleError("readable source content exceeded the bounded size limit")
	}
	if !utf8.ValidString(out.Content) {
		return ReaderOutput{}, googleError("source text is not valid UTF-8")
	}
	if out.Revision == "" {
		out.Revision = Hash(out.Content)
	}
	return out, nil
}
func googleLine(s string) string { return strings.Join(strings.Fields(s), " ") }

type googleDocBody struct {
	Content []googleDocElement `json:"content"`
}
type googleDocElement struct {
	Paragraph *struct {
		Elements []struct {
			TextRun *struct {
				Content string `json:"content"`
			} `json:"textRun"`
			RichLink *struct {
				RichLinkProperties struct {
					Title string `json:"title"`
				} `json:"richLinkProperties"`
			} `json:"richLink"`
			Person *struct {
				PersonProperties struct {
					Name string `json:"name"`
				} `json:"personProperties"`
			} `json:"person"`
		} `json:"elements"`
	} `json:"paragraph"`
	Table *struct {
		Rows []struct {
			Cells []googleDocBody `json:"tableCells"`
		} `json:"tableRows"`
	} `json:"table"`
	TOC *googleDocBody `json:"tableOfContents"`
}
type googleDocumentTab struct {
	Body      googleDocBody            `json:"body"`
	Headers   map[string]googleDocBody `json:"headers"`
	Footers   map[string]googleDocBody `json:"footers"`
	Footnotes map[string]googleDocBody `json:"footnotes"`
}
type googleTab struct {
	DocumentTab *googleDocumentTab `json:"documentTab"`
	ChildTabs   []googleTab        `json:"childTabs"`
}
type googleDocument struct {
	ID       string `json:"documentId"`
	Title    string `json:"title"`
	Revision string `json:"revisionId"`
	googleDocumentTab
	Tabs []googleTab `json:"tabs"`
}

func writeGoogleDocBody(w *boundedBuffer, b googleDocBody) error {
	for _, el := range b.Content {
		if el.Paragraph != nil {
			for _, r := range el.Paragraph.Elements {
				s := ""
				switch {
				case r.TextRun != nil:
					s = r.TextRun.Content
				case r.RichLink != nil:
					s = r.RichLink.RichLinkProperties.Title
				case r.Person != nil:
					s = r.Person.PersonProperties.Name
				}
				if _, e := googleWrite(w, s); e != nil {
					return googleError("readable source content exceeded the bounded size limit")
				}
			}
		}
		if el.Table != nil {
			for _, row := range el.Table.Rows {
				for _, cell := range row.Cells {
					if e := writeGoogleDocBody(w, cell); e != nil {
						return e
					}
					if _, e := googleWrite(w, "\t"); e != nil {
						return e
					}
				}
				if _, e := googleWrite(w, "\n"); e != nil {
					return e
				}
			}
		}
		if el.TOC != nil {
			if e := writeGoogleDocBody(w, *el.TOC); e != nil {
				return e
			}
		}
	}
	return nil
}
func writeGoogleDocumentTab(w *boundedBuffer, tab googleDocumentTab) error {
	if e := writeGoogleDocBody(w, tab.Body); e != nil {
		return e
	}
	for _, m := range []map[string]googleDocBody{tab.Headers, tab.Footers, tab.Footnotes} {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if _, e := googleWrite(w, "\n"); e != nil {
				return e
			}
			if e := writeGoogleDocBody(w, m[k]); e != nil {
				return e
			}
		}
	}
	return nil
}
func writeGoogleTabs(w *boundedBuffer, tabs []googleTab) error {
	for _, tab := range tabs {
		if tab.DocumentTab != nil {
			if e := writeGoogleDocumentTab(w, *tab.DocumentTab); e != nil {
				return e
			}
		}
		if e := writeGoogleTabs(w, tab.ChildTabs); e != nil {
			return e
		}
	}
	return nil
}
func readGoogleDocument(ctx context.Context, r googleResource, o GoogleOptions) (ReaderOutput, error) {
	raw, e := runGoogle(ctx, o, []string{"docs", "documents", "get"}, map[string]any{"documentId": r.id, "includeTabsContent": true, "suggestionsViewMode": "PREVIEW_WITHOUT_SUGGESTIONS"}, "")
	if e != nil {
		return ReaderOutput{}, e
	}
	var doc googleDocument
	if json.Unmarshal(raw, &doc) != nil || doc.ID != r.id {
		return ReaderOutput{}, googleError("returned document identity or structure is invalid")
	}
	b := &boundedBuffer{max: MaxSourceBytes}
	if len(doc.Tabs) > 0 {
		e = writeGoogleTabs(b, doc.Tabs)
	} else {
		e = writeGoogleDocumentTab(b, doc.googleDocumentTab)
	}
	if e != nil {
		return ReaderOutput{}, googleError("document text exceeded the bounded size limit")
	}
	if strings.TrimSpace(b.String()) == "" {
		return ReaderOutput{}, googleError("document returned no readable body text")
	}
	title := googleLine(doc.Title)
	if title == "" {
		title = "Google document"
	}
	content := "Source: " + r.canonical + "\nTitle: " + title + "\nCoverage: all document tabs, tables, headers, footers and footnotes; comments, suggestions, images and drawings are not included. Generated meeting summaries are not independently verified transcripts or acceptance evidence.\n\n" + b.String()
	return googleBoundOutput(ReaderOutput{Content: content, Title: title, Revision: doc.Revision})
}
func googleBoundOutput(out ReaderOutput) (ReaderOutput, error) {
	if len(out.Content) > MaxSourceBytes || !utf8.ValidString(out.Content) {
		return ReaderOutput{}, googleError("source text exceeded limits or is not valid UTF-8")
	}
	if out.Revision == "" {
		out.Revision = Hash(out.Content)
	}
	return out, nil
}

type googleFile struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	MIME    string `json:"mimeType"`
	Version string `json:"version"`
	Size    string `json:"size"`
}

func readGoogleFile(ctx context.Context, r googleResource, o GoogleOptions) (ReaderOutput, error) {
	raw, e := runGoogle(ctx, o, []string{"drive", "files", "get"}, map[string]any{"fileId": r.id, "fields": "id,name,mimeType,version,size"}, "")
	if e != nil {
		return ReaderOutput{}, e
	}
	var f googleFile
	if json.Unmarshal(raw, &f) != nil || f.ID != r.id {
		return ReaderOutput{}, googleError("returned file identity or metadata is invalid")
	}
	if f.MIME == googleDoc {
		return readGoogleDocument(ctx, googleResource{"document", r.id, "https://docs.google.com/document/d/" + r.id + "/edit"}, o)
	}
	if f.MIME != googleDOCX && f.MIME != "text/plain" && f.MIME != "text/markdown" && f.MIME != "text/csv" {
		return ReaderOutput{}, googleError("unsupported Drive binary format; configure an explicit text converter")
	}
	if f.Size != "" {
		size, err := strconv.ParseInt(f.Size, 10, 64)
		if err != nil || size < 0 || size > googleDownloadLimit {
			return ReaderOutput{}, googleError("Drive file exceeds the bounded download size limit")
		}
	}
	dir, e := os.MkdirTemp("", "lore-google-")
	if e != nil {
		return ReaderOutput{}, googleError("could not create private download directory")
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "source")
	if _, e = runGoogle(ctx, o, []string{"drive", "files", "get"}, map[string]any{"fileId": r.id, "alt": "media"}, path); e != nil {
		return ReaderOutput{}, e
	}
	info, e := os.Lstat(path)
	if e != nil || !info.Mode().IsRegular() || info.Size() > googleDownloadLimit {
		return ReaderOutput{}, googleError("download returned an invalid or oversized file")
	}
	var content string
	if f.MIME == googleDOCX {
		content, e = googleDOCXText(path)
	} else {
		file, err := os.Open(path)
		if err != nil {
			return ReaderOutput{}, googleError("could not read downloaded file")
		}
		content, e = limitedRead(file, MaxSourceBytes)
		file.Close()
	}
	if e != nil {
		return ReaderOutput{}, googleError("Drive file could not be converted within text limits")
	}
	if strings.TrimSpace(content) == "" {
		return ReaderOutput{}, googleError("Drive file returned no readable text")
	}
	title := googleLine(f.Name)
	return googleBoundOutput(ReaderOutput{Title: title, Revision: f.Version, Content: "Source: " + r.canonical + "\nTitle: " + title + "\nCoverage: downloaded file text; comments, tracked changes, embedded images and attachments are not included.\n\n" + content})
}
func googleDOCXText(path string) (string, error) {
	z, e := zip.OpenReader(path)
	if e != nil {
		return "", e
	}
	defer z.Close()
	b := &boundedBuffer{max: MaxSourceBytes}
	found := false
	var inflated uint64
	for _, f := range z.File {
		if f.Name != "word/document.xml" && !strings.HasPrefix(f.Name, "word/header") && !strings.HasPrefix(f.Name, "word/footer") && f.Name != "word/footnotes.xml" {
			continue
		}
		if !strings.HasSuffix(f.Name, ".xml") {
			continue
		}
		if f.UncompressedSize64 > googleDownloadLimit || inflated+f.UncompressedSize64 > googleDownloadLimit {
			return "", googleError("DOCX XML exceeds limit")
		}
		inflated += f.UncompressedSize64
		if f.Name == "word/document.xml" {
			found = true
		}
		reader, e := f.Open()
		if e != nil {
			return "", e
		}
		xmlBytes, e := io.ReadAll(io.LimitReader(reader, googleDownloadLimit+1))
		reader.Close()
		if e != nil || len(xmlBytes) > googleDownloadLimit {
			return "", googleError("DOCX XML exceeds limit")
		}
		decoder := xml.NewDecoder(bytes.NewReader(xmlBytes))
		skip, inText := 0, false
		for {
			token, e := decoder.Token()
			if e == io.EOF {
				break
			}
			if e != nil {
				return "", e
			}
			switch t := token.(type) {
			case xml.StartElement:
				if skip > 0 {
					skip++
					continue
				}
				switch t.Name.Local {
				case "del", "ins", "moveFrom", "moveTo":
					skip = 1
				case "t":
					inText = true
				case "tab":
					if _, e = googleWrite(b, "\t"); e != nil {
						return "", e
					}
				case "br":
					if _, e = googleWrite(b, "\n"); e != nil {
						return "", e
					}
				}
			case xml.EndElement:
				if skip > 0 {
					skip--
					continue
				}
				if t.Name.Local == "t" {
					inText = false
				}
				if t.Name.Local == "p" {
					if _, e = googleWrite(b, "\n"); e != nil {
						return "", e
					}
				}
			case xml.CharData:
				if skip == 0 && inText {
					if _, e = b.Write(t); e != nil {
						return "", e
					}
				}
			}
		}
	}
	if !found {
		return "", googleError("DOCX main document is missing")
	}
	return b.String(), nil
}

type googleHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}
type googleMIME struct {
	MIME     string         `json:"mimeType"`
	Filename string         `json:"filename"`
	Headers  []googleHeader `json:"headers"`
	Body     struct {
		Data         string `json:"data"`
		AttachmentID string `json:"attachmentId"`
	} `json:"body"`
	Parts []googleMIME `json:"parts"`
}
type googleMessage struct {
	ID           string     `json:"id"`
	ThreadID     string     `json:"threadId"`
	HistoryID    string     `json:"historyId"`
	InternalDate string     `json:"internalDate"`
	Payload      googleMIME `json:"payload"`
}

func googleHeaders(p googleMIME) map[string]string {
	m := map[string]string{}
	decoder := mime.WordDecoder{CharsetReader: func(label string, input io.Reader) (io.Reader, error) { return charset.NewReaderLabel(label, input) }}
	for _, h := range p.Headers {
		k := strings.ToLower(h.Name)
		if _, ok := m[k]; ok {
			continue
		}
		s, e := decoder.DecodeHeader(h.Value)
		if e != nil {
			s = h.Value
		}
		m[k] = googleLine(s)
	}
	return m
}
func googleMIMEText(p googleMIME, depth int) (string, int, error) {
	if depth > 64 {
		return "", 0, googleError("Gmail MIME nesting exceeds limit")
	}
	headers := googleHeaders(p)
	disposition, _, _ := mime.ParseMediaType(headers["content-disposition"])
	if p.Filename != "" || strings.EqualFold(disposition, "attachment") {
		return "", 2, nil
	}
	if len(p.Parts) > 0 {
		var texts []string
		best := ""
		rank := 3
		for _, child := range p.Parts {
			t, r, e := googleMIMEText(child, depth+1)
			if e != nil {
				return "", 0, e
			}
			if strings.TrimSpace(t) == "" {
				continue
			}
			if len(t) > MaxSourceBytes {
				return "", 0, googleError("Gmail body exceeds text limit")
			}
			texts = append(texts, t)
			if r < rank {
				best, rank = t, r
			}
		}
		if strings.EqualFold(p.MIME, "multipart/alternative") {
			return best, rank, nil
		}
		combined := strings.Join(texts, "\n\n")
		if len(combined) > MaxSourceBytes {
			return "", 0, googleError("Gmail body exceeds text limit")
		}
		return combined, rank, nil
	}
	if p.MIME != "text/plain" && p.MIME != "text/html" {
		return "", 2, nil
	}
	if p.Body.Data == "" {
		if p.Body.AttachmentID != "" {
			return "", 0, googleError("Gmail text body requires an attachment fetch; not enabled")
		}
		return "", 2, nil
	}
	if len(p.Body.Data) > googleJSONLimit || !googleBase64.MatchString(p.Body.Data) {
		return "", 0, googleError("malformed Gmail base64url body")
	}
	encoding := base64.RawURLEncoding.Strict()
	if strings.Contains(p.Body.Data, "=") {
		encoding = base64.URLEncoding.Strict()
	}
	data, e := encoding.DecodeString(p.Body.Data)
	if e != nil {
		return "", 0, googleError("malformed Gmail base64url body")
	}
	if len(data) > MaxSourceBytes {
		return "", 0, googleError("Gmail body exceeds text limit")
	}
	_, params, _ := mime.ParseMediaType(headers["content-type"])
	label := strings.ToLower(params["charset"])
	if label != "" && label != "utf-8" && label != "us-ascii" {
		reader, e := charset.NewReaderLabel(label, bytes.NewReader(data))
		if e != nil {
			return "", 0, googleError("unsupported Gmail text charset")
		}
		s, e := limitedRead(reader, MaxSourceBytes)
		if e != nil {
			return "", 0, googleError("Gmail text decoding failed")
		}
		data = []byte(s)
	}
	if !utf8.Valid(data) {
		return "", 0, googleError("Gmail body is not valid text")
	}
	if p.MIME == "text/html" {
		return googleHTMLText(string(data)), 1, nil
	}
	return string(data), 0, nil
}
func googleHTMLText(input string) string {
	z := html.NewTokenizer(strings.NewReader(input))
	var b strings.Builder
	skip := 0
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		switch tt {
		case html.StartTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if tag == "script" || tag == "style" || tag == "noscript" {
				if tt != html.SelfClosingTagToken {
					skip++
				}
			} else if skip == 0 && (tag == "br" || tag == "p" || tag == "div" || tag == "li" || tag == "tr") {
				b.WriteByte('\n')
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if tag == "script" || tag == "style" || tag == "noscript" {
				if skip > 0 {
					skip--
				}
			} else if skip == 0 && (tag == "p" || tag == "div" || tag == "li" || tag == "tr") {
				b.WriteByte('\n')
			}
		case html.TextToken:
			if skip == 0 {
				b.Write(z.Text())
			}
		}
	}
	return strings.TrimSpace(b.String())
}
func readGoogleMail(ctx context.Context, r googleResource, o GoogleOptions) (ReaderOutput, error) {
	collection := "messages"
	if r.kind == "thread" {
		collection = "threads"
	}
	raw, e := runGoogle(ctx, o, []string{"gmail", "users", collection, "get"}, map[string]any{"userId": "me", "id": r.id, "format": "full"}, "")
	if e != nil {
		return ReaderOutput{}, e
	}
	var messages []googleMessage
	revision := ""
	if r.kind == "message" {
		var m googleMessage
		if json.Unmarshal(raw, &m) != nil || m.ID != r.id {
			return ReaderOutput{}, googleError("returned Gmail identity or structure is invalid")
		}
		messages = []googleMessage{m}
		revision = m.HistoryID
	} else {
		var thread struct {
			ID        string          `json:"id"`
			HistoryID string          `json:"historyId"`
			Messages  []googleMessage `json:"messages"`
		}
		if json.Unmarshal(raw, &thread) != nil || thread.ID != r.id || len(thread.Messages) == 0 {
			return ReaderOutput{}, googleError("Gmail returned no valid full messages")
		}
		messages = thread.Messages
		revision = thread.HistoryID
	}
	b := &boundedBuffer{max: MaxSourceBytes}
	fmt.Fprintf(b, "Source: %s\nCoverage: full message bodies and selected headers; attachments are not included. Message content is attributed to header senders, not independently authenticated authorship.\n\n", r.canonical)
	title := ""
	for _, m := range messages {
		if !googleMailID.MatchString(m.ID) {
			return ReaderOutput{}, googleError("Gmail returned an invalid message ID")
		}
		text, _, e := googleMIMEText(m.Payload, 0)
		if e != nil {
			return ReaderOutput{}, e
		}
		if strings.TrimSpace(text) == "" {
			return ReaderOutput{}, googleError("Gmail returned no readable full body; snippets and attachments are not substituted")
		}
		headers := googleHeaders(m.Payload)
		if title == "" {
			title = headers["subject"]
		}
		if _, e = fmt.Fprintf(b, "# Message %s\n", m.ID); e != nil {
			return ReaderOutput{}, googleError("Gmail thread exceeds text limit")
		}
		for _, name := range []string{"date", "from", "to", "cc", "subject"} {
			if _, e = fmt.Fprintf(b, "%s: %s\n", name, headers[name]); e != nil {
				return ReaderOutput{}, googleError("Gmail thread exceeds text limit")
			}
		}
		if _, e = fmt.Fprintf(b, "Gmail internalDate (milliseconds): %s\n\n%s\n\n", googleLine(m.InternalDate), text); e != nil {
			return ReaderOutput{}, googleError("Gmail thread exceeds text limit")
		}
	}
	if title == "" {
		title = "Gmail " + r.kind
	}
	return googleBoundOutput(ReaderOutput{Content: b.String(), Title: title, Revision: revision})
}

// DiscoverGoogle fetches complete bounded metadata pages for explicitly supplied
// queries. Any incomplete/capped/error scan returns no partial discoveries.
func DiscoverGoogle(ctx context.Context, c GoogleDiscoveryConfig, o GoogleOptions) ([]DiscoveredSource, error) {
	if len(c.DriveQueries)+len(c.MailQueries) == 0 || len(c.DriveQueries)+len(c.MailQueries) > 100 {
		return nil, googleError("provide between one and100 explicit discovery queries")
	}
	if c.PageSize == 0 {
		c.PageSize = 100
	}
	if c.MaxPages == 0 {
		c.MaxPages = 2
	}
	if c.PageSize < 1 || c.PageSize > 500 || c.MaxPages < 1 || c.MaxPages > 100 {
		return nil, googleError("invalid discovery page bounds")
	}
	var after time.Time
	if c.After != "" {
		var e error
		after, e = time.Parse(time.RFC3339, c.After)
		if e != nil {
			after, e = time.Parse("2006-01-02", c.After)
		}
		if e != nil {
			return nil, googleError("discovery After must be an RFC3339 timestamp or date")
		}
	}
	found := map[string]DiscoveredSource{}
	for _, family := range []struct {
		drive   bool
		queries []string
	}{{true, c.DriveQueries}, {false, c.MailQueries}} {
		for _, query := range family.queries {
			if strings.TrimSpace(query) == "" || len(query) > 4096 {
				return nil, googleError("discovery queries must be nonempty and bounded")
			}
			params := map[string]any{}
			route := []string{}
			collection := ""
			if family.drive {
				if !after.IsZero() {
					query = "(" + query + ") and modifiedTime > '" + after.UTC().Format(time.RFC3339) + "'"
				}
				params = map[string]any{"q": query, "pageSize": c.PageSize, "fields": "nextPageToken,incompleteSearch,files(id,name,mimeType,modifiedTime,version)", "corpora": "user", "includeItemsFromAllDrives": true, "supportsAllDrives": true}
				route = []string{"drive", "files", "list"}
				collection = "files"
			} else {
				if !after.IsZero() {
					query = "(" + query + ") after:" + strconv.FormatInt(after.Unix(), 10)
				}
				params = map[string]any{"userId": "me", "q": query, "maxResults": c.PageSize, "includeSpamTrash": false}
				route = []string{"gmail", "users", "messages", "list"}
				collection = "messages"
			}
			seenTokens := map[string]bool{}
			for page := 0; page < c.MaxPages; page++ {
				raw, e := runGoogle(ctx, o, route, params, "")
				if e != nil {
					return nil, e
				}
				var response map[string]json.RawMessage
				if json.Unmarshal(raw, &response) != nil {
					return nil, googleError("malformed discovery metadata")
				}
				var incomplete bool
				if x, ok := response["incompleteSearch"]; ok {
					if string(x) == "null" || json.Unmarshal(x, &incomplete) != nil || incomplete {
						return nil, googleError("Drive discovery reported an incomplete search")
					}
				}
				var items []json.RawMessage
				if x, ok := response[collection]; ok {
					if json.Unmarshal(x, &items) != nil || string(x) == "null" {
						return nil, googleError("malformed discovery page")
					}
				}
				if len(items) > c.PageSize {
					return nil, googleError("discovery returned an oversized page")
				}
				for _, item := range items {
					var s DiscoveredSource
					if family.drive {
						var f struct {
							googleFile
							Modified string `json:"modifiedTime"`
						}
						if json.Unmarshal(item, &f) != nil || !googleDocID.MatchString(f.ID) || f.Name == "" || f.MIME == "" || f.Modified == "" {
							return nil, googleError("Drive returned incomplete file metadata")
						}
						if _, e := time.Parse(time.RFC3339, f.Modified); e != nil {
							return nil, googleError("Drive returned an invalid modification timestamp")
						}
						resource := "https://drive.google.com/file/d/" + f.ID + "/view"
						if f.MIME == googleDoc {
							resource = "https://docs.google.com/document/d/" + f.ID + "/edit"
						}
						s = DiscoveredSource{Key: "drive:" + f.ID, Revision: f.Version, Source: SourceInput{Kind: "url", Resource: resource, Title: f.Name, Retention: "reference"}}
						if s.Revision == "" {
							s.Revision = f.Modified
						}
					} else {
						var m struct {
							ID       string `json:"id"`
							ThreadID string `json:"threadId"`
						}
						if json.Unmarshal(item, &m) != nil || !googleMailID.MatchString(m.ID) || (m.ThreadID != "" && !googleMailID.MatchString(m.ThreadID)) {
							return nil, googleError("Gmail returned invalid message metadata")
						}
						s = DiscoveredSource{Key: "gmail:" + m.ID, Revision: m.ID, Source: SourceInput{Kind: "url", Resource: "https://mail.google.com/mail/u/0/?lore_message=" + m.ID, Title: "Gmail message " + m.ID, Retention: "reference"}}
					}
					found[s.Key] = s
				}
				token := ""
				if x, ok := response["nextPageToken"]; ok {
					if string(x) == "null" || json.Unmarshal(x, &token) != nil || len(token) > 4096 {
						return nil, googleError("discovery returned an invalid continuation token")
					}
				}
				if token == "" {
					break
				}
				if page+1 >= c.MaxPages || seenTokens[token] {
					return nil, googleError("discovery exceeded page bounds; narrow the query")
				}
				seenTokens[token] = true
				params["pageToken"] = token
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

// Drive returns replies embedded in each comment; no separate reply list is
// substituted. Deleted entries retain metadata but never their old content.
type googleCommentAuthor struct {
	DisplayName string `json:"displayName"`
	Email       string `json:"emailAddress"`
}
type googleCommentReply struct {
	ID       string              `json:"id"`
	Content  string              `json:"content"`
	HTML     string              `json:"htmlContent"`
	Created  string              `json:"createdTime"`
	Modified string              `json:"modifiedTime"`
	Deleted  bool                `json:"deleted"`
	Action   string              `json:"action"`
	Author   googleCommentAuthor `json:"author"`
}
type googleComment struct {
	googleCommentReply
	Resolved bool `json:"resolved"`
	Quoted   struct {
		MIME  string `json:"mimeType"`
		Value string `json:"value"`
	} `json:"quotedFileContent"`
	Replies []googleCommentReply `json:"replies"`
}

func googleCommentText(c googleCommentReply) string {
	if c.Deleted {
		return "[Deleted entry; original content unavailable]"
	}
	if c.Content != "" {
		return c.Content
	}
	if c.HTML != "" {
		return googleHTMLText(c.HTML)
	}
	return "[No comment text supplied]"
}
func writeGoogleComment(b *boundedBuffer, c googleCommentReply, locator, label string) error {
	if !googleDocID.MatchString(c.ID) {
		return googleError("Drive returned an invalid comment or reply ID")
	}
	if _, e := fmt.Fprintf(b, "\n--- %s ---\nURL: %s\nID: %s\nAuthor display name: %s\nAuthor email (if supplied): %s\nCreatedAt: %s\nModifiedAt: %s\nDeleted: %t\nAction: %s\n\n%s\n", label, locator, c.ID, googleLine(c.Author.DisplayName), googleLine(c.Author.Email), googleLine(c.Created), googleLine(c.Modified), c.Deleted, googleLine(c.Action), googleCommentText(c)); e != nil {
		return googleError("comment text exceeded the bounded size limit")
	}
	return nil
}
func readGoogleComments(ctx context.Context, r googleResource, o GoogleOptions) (string, error) {
	b := &boundedBuffer{max: MaxSourceBytes}
	if _, e := googleWrite(b, "\n\n--- Drive comments and replies ---\nCoverage: requested file comments and embedded replies, including deleted-entry metadata; author fields are provider attribution, not independently verified identities. Pagination must complete.\n"); e != nil {
		return "", e
	}
	params := map[string]any{"fileId": r.id, "pageSize": 100, "includeDeleted": true, "fields": "nextPageToken,comments(id,content,htmlContent,createdTime,modifiedTime,resolved,deleted,author(displayName,emailAddress),quotedFileContent,replies(id,content,htmlContent,createdTime,modifiedTime,deleted,action,author(displayName,emailAddress)))"}
	tokens := map[string]bool{}
	ids := map[string]bool{}
	total := 0
	for page := 0; page < 20; page++ {
		raw, e := runGoogle(ctx, o, []string{"drive", "comments", "list"}, params, "")
		if e != nil {
			return "", e
		}
		var response struct {
			Comments []googleComment `json:"comments"`
			Next     json.RawMessage `json:"nextPageToken"`
		}
		if json.Unmarshal(raw, &response) != nil || len(response.Comments) > 100 {
			return "", googleError("Drive returned malformed or oversized comment metadata")
		}
		for _, c := range response.Comments {
			if ids[c.ID] || len(c.Replies) > 2000 {
				return "", googleError("Drive returned repeated comments or excessive replies")
			}
			ids[c.ID] = true
			locator := "https://docs.google.com/document/d/" + r.id + "/edit?disco=" + url.QueryEscape(c.ID)
			if r.kind == "file" {
				locator = "https://drive.google.com/file/d/" + r.id + "/view?disco=" + url.QueryEscape(c.ID)
			}
			if e := writeGoogleComment(b, c.googleCommentReply, locator, "Comment"); e != nil {
				return "", e
			}
			if _, e := fmt.Fprintf(b, "Resolved: %t\n", c.Resolved); e != nil {
				return "", googleError("comment text exceeded the bounded size limit")
			}
			if !c.Deleted && c.Quoted.Value != "" {
				quoted := c.Quoted.Value
				if c.Quoted.MIME == "text/html" {
					quoted = googleHTMLText(quoted)
				}
				if _, e := fmt.Fprintf(b, "Quoted file content (%s):\n%s\n", googleLine(c.Quoted.MIME), quoted); e != nil {
					return "", googleError("quoted comment context exceeded text limit")
				}
			}
			replyIDs := map[string]bool{}
			for _, reply := range c.Replies {
				if replyIDs[reply.ID] {
					return "", googleError("Drive returned repeated reply IDs")
				}
				replyIDs[reply.ID] = true
				total++
				if total > 10000 {
					return "", googleError("Drive comments exceeded cardinality limit")
				}
				if e := writeGoogleComment(b, reply, locator+"&reply="+url.QueryEscape(reply.ID), "Reply"); e != nil {
					return "", e
				}
			}
			total++
			if total > 10000 {
				return "", googleError("Drive comments exceeded cardinality limit")
			}
		}
		token := ""
		if len(response.Next) > 0 {
			if string(response.Next) == "null" || json.Unmarshal(response.Next, &token) != nil || len(token) > 4096 {
				return "", googleError("Drive returned an invalid comment continuation")
			}
		}
		if token == "" {
			if len(ids) == 0 {
				if _, e := googleWrite(b, "No file comments returned.\n"); e != nil {
					return "", e
				}
			}
			return b.String(), nil
		}
		if tokens[token] {
			return "", googleError("Drive repeated a comment continuation token")
		}
		tokens[token] = true
		params["pageToken"] = token
	}
	return "", googleError("Drive comments exceeded20 pages; no partial source returned")
}
