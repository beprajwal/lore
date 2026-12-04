package lore

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The child process implements only the gws read protocol using synthetic data.
func TestGoogleProcessHelper(t *testing.T) {
	if os.Getenv("LORE_GOOGLE_HELPER") != "1" {
		return
	}
	var fixtures map[string]json.RawMessage
	b, _ := os.ReadFile(os.Getenv("LORE_GOOGLE_FIXTURE"))
	_ = json.Unmarshal(b, &fixtures)
	args := os.Args
	for len(args) > 0 && args[0] != "--" {
		args = args[1:]
	}
	args = args[1:]
	pos := 0
	for pos < len(args) && args[pos] != "--params" {
		pos++
	}
	route := strings.Join(args[:pos], " ")
	var params map[string]any
	_ = json.Unmarshal([]byte(args[pos+1]), &params)
	if p, ok := params["pageToken"].(string); ok {
		route += ":" + p
	}
	if params["alt"] == "media" {
		route += ":media"
	}
	if errlog := os.Getenv("LORE_GOOGLE_CALLS"); errlog != "" {
		f, _ := os.OpenFile(errlog, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		fmt.Fprintln(f, string(mustGoogleJSON(params)))
		f.Close()
	}
	if raw, ok := fixtures["ERROR"]; ok {
		fmt.Fprintln(os.Stderr, string(raw))
		os.Exit(1)
	}
	if raw, ok := fixtures[route]; ok {
		if params["alt"] == "media" {
			var data string
			_ = json.Unmarshal(raw, &data)
			decoded, _ := base64.StdEncoding.DecodeString(data)
			for i, a := range args {
				if a == "--output" {
					_ = os.WriteFile(args[i+1], decoded, 0600)
					os.Exit(0)
				}
			}
		}
		fmt.Print(string(raw))
		os.Exit(0)
	}
	fmt.Fprintln(os.Stderr, "unexpected route "+route)
	os.Exit(1)
}
func mustGoogleJSON(x any) []byte {
	b, e := json.Marshal(x)
	if e != nil {
		panic(e)
	}
	return b
}
func googleFixture(t *testing.T, data map[string]any) GoogleOptions {
	t.Helper()
	dir := t.TempDir()
	fixture := filepath.Join(dir, "fixture.json")
	if e := os.WriteFile(fixture, mustGoogleJSON(data), 0600); e != nil {
		t.Fatal(e)
	}
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	bin := filepath.Join(dir, "gws")
	script := "#!/bin/sh\nexec '" + strings.ReplaceAll(exe, "'", "'\\''") + "' -test.run='^TestGoogleProcessHelper$' -- \"$@\"\n"
	if e = os.WriteFile(bin, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("LORE_GOOGLE_HELPER", "1")
	t.Setenv("LORE_GOOGLE_FIXTURE", fixture)
	return GoogleOptions{Binary: bin, Timeout: 3 * time.Second}
}
func googleText(text string) map[string]any {
	return map[string]any{"paragraph": map[string]any{"elements": []any{map[string]any{"textRun": map[string]any{"content": text}}}}}
}
func TestGoogleDocsNestedContent(t *testing.T) {
	body := map[string]any{"content": []any{googleText("Body\n"), map[string]any{"table": map[string]any{"tableRows": []any{map[string]any{"tableCells": []any{map[string]any{"content": []any{googleText("Cell\n")}}}}}}}}}
	doc := map[string]any{"documentId": "doc1", "title": "Synthetic document", "revisionId": "r1", "tabs": []any{map[string]any{"documentTab": map[string]any{"body": body, "headers": map[string]any{"h": map[string]any{"content": []any{googleText("Header\n")}}}, "footnotes": map[string]any{"f": map[string]any{"content": []any{googleText("Footnote\n")}}}}, "childTabs": []any{map[string]any{"documentTab": map[string]any{"body": map[string]any{"content": []any{googleText("Nested\n")}}}}}}}}
	opt := googleFixture(t, map[string]any{"docs documents get": doc})
	out, e := GoogleReader(context.Background(), SourceInput{Resource: "https://docs.google.com/document/d/doc1/edit"}, opt)
	if e != nil {
		t.Fatal(e)
	}
	for _, want := range []string{"Body", "Cell", "Nested", "Header", "Footnote", "comments"} {
		if !strings.Contains(out.Content, want) {
			t.Errorf("missing %q: %s", want, out.Content)
		}
	}
	if out.Revision != "r1" {
		t.Fatal(out.Revision)
	}
}
func TestGoogleDocsTabsOnlyFails(t *testing.T) {
	opt := googleFixture(t, map[string]any{"docs documents get": map[string]any{"documentId": "doc1", "tabs": []any{map[string]any{"tabProperties": map[string]any{"title": "A tab title is not body evidence"}}}}})
	_, e := GoogleReader(context.Background(), SourceInput{Resource: "https://docs.google.com/document/d/doc1/edit"}, opt)
	if e == nil {
		t.Fatal("tab title substituted for missing body")
	}
}
func gmailPart(mime, body string) map[string]any {
	return map[string]any{"mimeType": mime, "body": map[string]any{"data": base64.RawURLEncoding.EncodeToString([]byte(body))}}
}
func googleMail(id string, payload any) map[string]any {
	return map[string]any{"id": id, "threadId": "bb", "historyId": "42", "internalDate": "12345", "payload": payload}
}
func TestGoogleMailAlternativeAndStableQueryIdentity(t *testing.T) {
	part := map[string]any{"mimeType": "multipart/alternative", "headers": []any{map[string]any{"name": "Subject", "value": "=?UTF-8?B?U3ludGhldGlj?="}}, "parts": []any{gmailPart("text/html", "<p>HTML fallback</p>"), gmailPart("text/plain", "Plain evidence")}}
	opt := googleFixture(t, map[string]any{"gmail users messages get": googleMail("aa", part)})
	out, e := GoogleReader(context.Background(), SourceInput{Resource: "https://mail.google.com/mail/u/0/?lore_message=aa"}, opt)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(out.Content, "Plain evidence") || strings.Contains(out.Content, "HTML fallback") || out.Title != "Synthetic" || !strings.Contains(out.Content, "attachments") {
		t.Fatal(out)
	}
	for _, url := range []string{"https://mail.google.com/mail/u/0/#all/aa", "https://mail.google.com/mail/u/0/?lore_message=aa&lore_thread=bb", "https://docs.google.com.evil/document/d/doc1/edit", "https://user:secret@docs.google.com/document/d/doc1/edit"} {
		if _, e := GoogleReader(context.Background(), SourceInput{Resource: url}, opt); e == nil {
			t.Errorf("accepted %s", url)
		}
	}
}
func TestGoogleMalformedMailFails(t *testing.T) {
	for _, part := range []any{map[string]any{"mimeType": "text/plain", "body": map[string]any{"data": "%%%"}}, map[string]any{"mimeType": "text/plain", "body": map[string]any{"attachmentId": "bodyid"}}, map[string]any{"mimeType": "image/png", "body": map[string]any{"data": "aGk"}}} {
		t.Run(fmt.Sprint(part), func(t *testing.T) {
			opt := googleFixture(t, map[string]any{"gmail users messages get": googleMail("aa", part)})
			if _, e := GoogleReader(context.Background(), SourceInput{Resource: "https://mail.google.com/?lore_message=aa"}, opt); e == nil {
				t.Fatal("unreadable MIME succeeded")
			}
		})
	}
}
func TestGoogleThreadIncludesFullMessages(t *testing.T) {
	opt := googleFixture(t, map[string]any{"gmail users threads get": map[string]any{"id": "bb", "messages": []any{googleMail("aa", gmailPart("text/plain", "First body")), googleMail("cc", gmailPart("text/plain", "Second body"))}}})
	out, e := GoogleReader(context.Background(), SourceInput{Resource: "https://mail.google.com/?lore_thread=bb"}, opt)
	if e != nil || !strings.Contains(out.Content, "First body") || !strings.Contains(out.Content, "Second body") {
		t.Fatal(out, e)
	}
}
func TestGoogleSourceBodyLimit(t *testing.T) {
	opt := googleFixture(t, map[string]any{"docs documents get": map[string]any{"documentId": "doc1", "body": map[string]any{"content": []any{googleText(strings.Repeat("x", MaxSourceBytes+1))}}}})
	if _, e := GoogleReader(context.Background(), SourceInput{Resource: "https://docs.google.com/document/d/doc1/edit"}, opt); e == nil {
		t.Fatal("oversized body succeeded")
	}
}
func TestGoogleProviderErrorSanitized(t *testing.T) {
	opt := googleFixture(t, map[string]any{"ERROR": "Authorization Bearer secret-access-token private-email@example.test"})
	_, e := GoogleReader(context.Background(), SourceInput{Resource: "https://docs.google.com/document/d/doc1/edit"}, opt)
	if e == nil || strings.Contains(e.Error(), "secret") || strings.Contains(e.Error(), "example.test") {
		t.Fatal(e)
	}
}
func TestGoogleDriveDOCX(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, _ := z.Create("word/document.xml")
	fmt.Fprint(w, `<w:document xmlns:w="urn:word"><w:body><w:p><w:r><w:t>Document evidence</w:t></w:r></w:p><w:tbl><w:tr><w:tc><w:p><w:r><w:t>Table evidence</w:t></w:r></w:p></w:tc></w:tr></w:tbl></w:body></w:document>`)
	z.Close()
	opt := googleFixture(t, map[string]any{"drive files get": base64.StdEncoding.EncodeToString(b.Bytes())})
	// The helper selects metadata by a dedicated fixture route when fields is supplied.
	fixtures := map[string]any{"drive files get": map[string]any{"id": "file1", "name": "Fixture.docx", "mimeType": "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "version": "7", "size": fmt.Sprint(b.Len())}, "drive files get:media": base64.StdEncoding.EncodeToString(b.Bytes())}
	os.WriteFile(os.Getenv("LORE_GOOGLE_FIXTURE"), mustGoogleJSON(fixtures), 0600)
	out, e := GoogleReader(context.Background(), SourceInput{Resource: "https://drive.google.com/file/d/file1/view"}, opt)
	if e != nil || !strings.Contains(out.Content, "Document evidence") || !strings.Contains(out.Content, "Table evidence") {
		t.Fatal(out, e)
	}
}
func TestGoogleDiscoveryDedupAndNoBodies(t *testing.T) {
	f := map[string]any{"id": "doc1", "name": "Document", "mimeType": "application/vnd.google-apps.document", "modifiedTime": "2026-06-03T01:00:00Z", "version": "5"}
	opt := googleFixture(t, map[string]any{"drive files list": map[string]any{"files": []any{f}}, "gmail users messages list": map[string]any{"messages": []any{map[string]any{"id": "aa", "threadId": "bb"}}}})
	got, e := DiscoverGoogle(context.Background(), GoogleDiscoveryConfig{DriveQueries: []string{"name contains 'example'", "name contains 'second'"}, MailQueries: []string{"subject:example"}}, opt)
	if e != nil || len(got) != 2 {
		t.Fatal(got, e)
	}
	for _, s := range got {
		if s.Source.Content != nil || s.Source.Retention != "reference" {
			t.Fatal(s)
		}
	}
}
func TestGoogleDiscoveryRejectsPartialScan(t *testing.T) {
	for _, response := range []any{map[string]any{"files": []any{}, "nextPageToken": "more"}, map[string]any{"files": []any{}, "incompleteSearch": true}} {
		t.Run(fmt.Sprint(response), func(t *testing.T) {
			opt := googleFixture(t, map[string]any{"drive files list": response})
			got, e := DiscoverGoogle(context.Background(), GoogleDiscoveryConfig{DriveQueries: []string{"name contains 'example'"}, MaxPages: 1}, opt)
			if e == nil || len(got) != 0 {
				t.Fatal(got, e)
			}
		})
	}
}
func TestGoogleDiscoveryRequiresExplicitScope(t *testing.T) {
	if _, e := DiscoverGoogle(context.Background(), GoogleDiscoveryConfig{}, GoogleOptions{}); e == nil {
		t.Fatal("implicit broad discovery")
	}
}

func TestGoogleRejectsInvalidBase64Padding(t *testing.T) {
	part := map[string]any{"mimeType": "text/plain", "body": map[string]any{"data": "YQ="}}
	opt := googleFixture(t, map[string]any{"gmail users messages get": googleMail("aa", part)})
	if _, e := GoogleReader(context.Background(), SourceInput{Resource: "https://mail.google.com/?lore_message=aa"}, opt); e == nil {
		t.Fatal("invalid MIME base64 padding accepted")
	}
}
func TestGoogleRejectsNullContinuation(t *testing.T) {
	opt := googleFixture(t, map[string]any{"drive files list": map[string]any{"files": []any{}, "nextPageToken": nil}})
	if _, e := DiscoverGoogle(context.Background(), GoogleDiscoveryConfig{DriveQueries: []string{"name contains 'x'"}}, opt); e == nil {
		t.Fatal("null continuation accepted as complete scan")
	}
}
func TestGoogleDiscoveryFollowsPagesAndAfter(t *testing.T) {
	opt := googleFixture(t, map[string]any{"drive files list": map[string]any{"files": []any{}, "nextPageToken": "page2"}, "drive files list:page2": map[string]any{"files": []any{map[string]any{"id": "doc2", "name": "Second page", "mimeType": "application/vnd.google-apps.document", "modifiedTime": "2026-06-03T01:00:00Z"}}}, "gmail users messages list": map[string]any{"messages": []any{map[string]any{"id": "aa"}}}})
	log := filepath.Join(t.TempDir(), "calls")
	t.Setenv("LORE_GOOGLE_CALLS", log)
	got, e := DiscoverGoogle(context.Background(), GoogleDiscoveryConfig{DriveQueries: []string{"fullText contains 'schema'"}, MailQueries: []string{"subject:schema"}, After: "2026-06-01", MaxPages: 2}, opt)
	if e != nil || len(got) != 2 {
		t.Fatal(got, e)
	}
	data, _ := os.ReadFile(log)
	calls := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(calls) != 3 {
		t.Fatal(string(data))
	}
	var drive, mail map[string]any
	json.Unmarshal([]byte(calls[0]), &drive)
	json.Unmarshal([]byte(calls[2]), &mail)
	if drive["orderBy"] != nil || !strings.Contains(drive["q"].(string), "modifiedTime > '2026-06-01T00:00:00Z'") || !strings.Contains(mail["q"].(string), "after:1780272000") {
		t.Fatal(string(data))
	}
}
func TestGoogleDrivePlainTextAndUnsupportedBinary(t *testing.T) {
	for _, kind := range []string{"text/plain", "application/pdf"} {
		t.Run(kind, func(t *testing.T) {
			opt := googleFixture(t, map[string]any{"drive files get": map[string]any{"id": "file1", "name": "File", "mimeType": kind, "version": "4", "size": "10"}, "drive files get:media": base64.StdEncoding.EncodeToString([]byte("Plain text"))})
			out, e := GoogleReader(context.Background(), SourceInput{Resource: "https://drive.google.com/open?id=file1"}, opt)
			if kind == "text/plain" {
				if e != nil || !strings.Contains(out.Content, "Plain text") {
					t.Fatal(out, e)
				}
			} else if e == nil {
				t.Fatal("unsupported binary succeeded")
			}
		})
	}
}
func TestGoogleMailHTMLCharset(t *testing.T) {
	p := gmailPart("text/html", "<script>private script</script><p>Caf\xe9 &amp; evidence</p>")
	p["headers"] = []any{map[string]any{"name": "Content-Type", "value": "text/html; charset=iso-8859-1"}}
	opt := googleFixture(t, map[string]any{"gmail users messages get": googleMail("aa", p)})
	out, e := GoogleReader(context.Background(), SourceInput{Resource: "https://mail.google.com/?lore_message=aa"}, opt)
	if e != nil || !strings.Contains(out.Content, "Café & evidence") || strings.Contains(out.Content, "private script") {
		t.Fatal(out, e)
	}
}

func TestGoogleReaderCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, e := GoogleReader(ctx, SourceInput{Resource: "https://docs.google.com/document/d/doc1/edit"}, GoogleOptions{Binary: "does-not-exist"})
	if e == nil || !strings.Contains(e.Error(), "interrupted") {
		t.Fatal(e)
	}
}
func TestGoogleDriveDeclaredSizeCap(t *testing.T) {
	opt := googleFixture(t, map[string]any{"drive files get": map[string]any{"id": "file1", "name": "Large", "mimeType": "text/plain", "size": "999999999"}})
	if _, e := GoogleReader(context.Background(), SourceInput{Resource: "https://drive.google.com/file/d/file1/view"}, opt); e == nil {
		t.Fatal("oversized download accepted")
	}
}
func TestGoogleDocumentIdentityMismatch(t *testing.T) {
	opt := googleFixture(t, map[string]any{"docs documents get": map[string]any{"documentId": "other", "body": map[string]any{"content": []any{googleText("Wrong identity")}}}})
	if _, e := GoogleReader(context.Background(), SourceInput{Resource: "https://docs.google.com/document/d/doc1/edit"}, opt); e == nil {
		t.Fatal("identity mismatch accepted")
	}
}
func TestGoogleBodyAttachmentIsNeverSnippet(t *testing.T) {
	m := googleMail("aa", map[string]any{"mimeType": "text/plain", "body": map[string]any{"attachmentId": "body-file"}})
	m["snippet"] = "A tempting but incomplete snippet"
	opt := googleFixture(t, map[string]any{"gmail users messages get": m})
	if _, e := GoogleReader(context.Background(), SourceInput{Resource: "https://mail.google.com/?lore_message=aa"}, opt); e == nil {
		t.Fatal("snippet replaced the full body")
	}
}

func TestGoogleDOCXTextStopsAtBodyLimit(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, _ := z.Create("word/document.xml")
	fmt.Fprint(w, `<document/>`)
	for i := 0; i < 2; i++ {
		w, _ := z.Create(fmt.Sprintf("word/header%d.xml", i))
		fmt.Fprint(w, `<document>`+strings.Repeat("<p/>", MaxSourceBytes/2+1)+`</document>`)
	}
	z.Close()
	path := filepath.Join(t.TempDir(), "body.docx")
	os.WriteFile(path, b.Bytes(), 0600)
	if _, e := googleDOCXText(path); e == nil {
		t.Fatal("DOCX conversion exceeded the text bound")
	}
}

func TestGoogleDOCXAggregateInflationLimit(t *testing.T) {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, _ := z.Create("word/document.xml")
	fmt.Fprint(w, `<document><p><t>Small output</t></p></document>`)
	for i := 0; i < 4; i++ {
		w, _ := z.Create(fmt.Sprintf("word/header%d.xml", i))
		fmt.Fprint(w, `<document>`+strings.Repeat(" ", googleDownloadLimit/4)+`</document>`)
	}
	z.Close()
	path := filepath.Join(t.TempDir(), "inflated.docx")
	os.WriteFile(path, b.Bytes(), 0600)
	if _, e := googleDOCXText(path); e == nil {
		t.Fatal("aggregate DOCX inflation exceeded the bound")
	}
}

func TestGoogleRequestedCommentsAndRepliesTwoPages(t *testing.T) {
	doc := map[string]any{"documentId": "doc1", "revisionId": "same-document-revision", "body": map[string]any{"content": []any{googleText("Original document text")}}}
	comment := map[string]any{"id": "comment1", "content": "Please change the schema plan", "createdTime": "2026-06-03T00:00:00Z", "modifiedTime": "2026-06-04T00:00:00Z", "author": map[string]any{"displayName": "Reviewer", "emailAddress": "reviewer@example.test"}, "quotedFileContent": map[string]any{"mimeType": "text/plain", "value": "Original quoted context"}, "replies": []any{map[string]any{"id": "reply1", "content": "Updated the proposal", "action": "resolve", "createdTime": "2026-06-04T01:00:00Z", "author": map[string]any{"displayName": "Author"}}}}
	opt := googleFixture(t, map[string]any{"docs documents get": doc, "drive comments list": map[string]any{"comments": []any{comment}, "nextPageToken": "second"}, "drive comments list:second": map[string]any{"comments": []any{map[string]any{"id": "deleted1", "deleted": true, "content": "Deleted secret must never be retained"}}}})
	opt.IncludeComments = true
	out, e := GoogleReader(context.Background(), SourceInput{Resource: "https://docs.google.com/document/d/doc1/edit"}, opt)
	if e != nil {
		t.Fatal(e)
	}
	for _, want := range []string{"Original document text", "Please change the schema plan", "Updated the proposal", "Reviewer", "reviewer@example.test", "2026-06-04T01:00:00Z", "Original quoted context", "disco=comment1", "reply=reply1", "Deleted: true"} {
		if !strings.Contains(out.Content, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(out.Content, "Deleted secret") || strings.Contains(out.Content, "comments, suggestions") {
		t.Fatal(out.Content)
	}
}
func TestGoogleRequestedCommentsFailWithoutPartialBody(t *testing.T) {
	doc := map[string]any{"documentId": "doc1", "body": map[string]any{"content": []any{googleText("Do not publish partial source")}}}
	for _, response := range []any{map[string]any{"error": "Bearer synthetic-secret"}, map[string]any{"comments": "malformed"}, map[string]any{"comments": make([]any, 101)}, map[string]any{"comments": []any{}, "nextPageToken": "never-available"}} {
		t.Run(fmt.Sprint(response), func(t *testing.T) {
			opt := googleFixture(t, map[string]any{"docs documents get": doc, "drive comments list": response})
			opt.IncludeComments = true
			out, e := GoogleReader(context.Background(), SourceInput{Resource: "https://docs.google.com/document/d/doc1/edit"}, opt)
			if e == nil || out.Content != "" || strings.Contains(e.Error(), "Do not publish") || strings.Contains(e.Error(), "synthetic-secret") {
				t.Fatal(out, e)
			}
		})
	}
}
func TestGoogleRequestedCommentPageCap(t *testing.T) {
	f := map[string]any{"docs documents get": map[string]any{"documentId": "doc1", "body": map[string]any{"content": []any{googleText("Body")}}}}
	for i := 0; i < 20; i++ {
		key := "drive comments list"
		if i > 0 {
			key += fmt.Sprint(":page", i)
		}
		f[key] = map[string]any{"comments": []any{}, "nextPageToken": fmt.Sprint("page", i+1)}
	}
	opt := googleFixture(t, f)
	opt.IncludeComments = true
	out, e := GoogleReader(context.Background(), SourceInput{Resource: "https://docs.google.com/document/d/doc1/edit"}, opt)
	if e == nil || out.Content != "" {
		t.Fatal(out, e)
	}
}
