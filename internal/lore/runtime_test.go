package lore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func runtimeText(s string) *string { return &s }
func runtimeEmpty() *[]RecordDraft { records := []RecordDraft{}; return &records }
func runtimeOpen(t *testing.T, home string) *Runtime {
	t.Helper()
	r, err := NewRuntime(home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	return r
}
func runtimeWrite(t *testing.T, path string, value any) {
	t.Helper()
	body, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
}
func runtimeConfig(t *testing.T, home, mode string) {
	t.Helper()
	runtimeWrite(t, filepath.Join(home, "config.json"), LoreConfig{Extractor: runtimeCommand(t, mode)})
}
func runtimeCommand(t *testing.T, args ...string) []string {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return append([]string{binary, "-test.run=^TestRuntimeCommandHelper$", "--"}, args...)
}
func runtimeJobs(t *testing.T, r *Runtime) []CaptureJob {
	t.Helper()
	jobs, err := r.Jobs()
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}
func runtimeProcess(t *testing.T, r *Runtime) {
	t.Helper()
	if _, err := r.ProcessOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
}
func runtimeEnqueue(t *testing.T, r *Runtime, req CaptureRequest) CaptureJob {
	t.Helper()
	job, err := r.Enqueue(req)
	if err != nil {
		t.Fatal(err)
	}
	return job
}

// The test executable acts as a real configured argv reader/extractor, without a shell.
func TestRuntimeCommandHelper(t *testing.T) {
	index := -1
	for i, arg := range os.Args {
		if arg == "--" {
			index = i
			break
		}
	}
	if index < 0 {
		return
	}
	args := os.Args[index+1:]
	if len(args) == 0 {
		os.Exit(2)
	}
	if args[0] == "reader" {
		body, err := os.ReadFile(args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		json.NewEncoder(os.Stdout).Encode(map[string]string{"content": string(body)})
		os.Exit(0)
	}
	var input struct {
		Source ResolvedSource `json:"source"`
	}
	if err := json.NewDecoder(os.Stdin).Decode(&input); err != nil {
		os.Exit(2)
	}
	quote := input.Source.Content
	title := quote
	switch args[0] {
	case "wait":
		time.Sleep(10 * time.Second)
	case "invalid":
		quote = "unsupported quote"
	case "delayed":
		time.Sleep(75 * time.Millisecond)
		title = fmt.Sprint(time.Now().UnixNano())
	case "fail":
		os.Exit(66)
	case "obstacle":
		os.WriteFile(args[1], []byte("temporary obstacle"), 0600)
	}
	json.NewEncoder(os.Stdout).Encode([]RecordDraft{{Kind: "fact", Title: title, Body: input.Source.Content, Evidence: []Evidence{{Quote: quote}}}})
	os.Exit(0)
}
func TestRuntimeDurableDedupAndSourceOnly(t *testing.T) {
	home := t.TempDir()
	r, err := NewRuntime(home)
	if err != nil {
		t.Fatal(err)
	}
	req := CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "note", Resource: "note:durable", Content: runtimeText("owned original")}, Records: runtimeEmpty()}
	job := runtimeEnqueue(t, r, req)
	if duplicate := runtimeEnqueue(t, r, req); job.ID != duplicate.ID {
		t.Fatal("duplicate enqueue changed identity")
	}
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
	r = runtimeOpen(t, home)
	runtimeProcess(t, r)
	jobs := runtimeJobs(t, r)
	if len(jobs) != 1 || jobs[0].State != "done" || jobs[0].Request.Records == nil || len(*jobs[0].Request.Records) != 0 {
		t.Fatalf("source-only lost explicit []: %+v", jobs)
	}
}
func TestRuntimeSemanticRetryRetainsBodyAndReextracts(t *testing.T) {
	home := t.TempDir()
	r := runtimeOpen(t, home)
	runtimeConfig(t, home, "invalid")
	req := CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "url", Resource: "http://127.0.0.1:1/offline", Content: runtimeText("actual support")}}
	job := runtimeEnqueue(t, r, req)
	runtimeProcess(t, r)
	failed := runtimeJobs(t, r)[0]
	if failed.State != "failed" || failed.Request.Source.Content == nil || failed.Request.Records != nil {
		t.Fatalf("failed inference lost original or retained invalid checkpoint: %+v", failed)
	}
	runtimeConfig(t, home, "valid")
	if _, err := r.Retry(job.ID); err != nil {
		t.Fatal(err)
	}
	runtimeProcess(t, r)
	done := runtimeJobs(t, r)[0]
	if done.State != "done" || done.Request.Source.Content != nil {
		t.Fatalf("retry failed or retained reference body: %+v", done)
	}
}
func TestRuntimeRevisionClaimsSerializeWorkers(t *testing.T) {
	home := t.TempDir()
	runtimeConfig(t, home, "delayed")
	a, b := runtimeOpen(t, home), runtimeOpen(t, home)
	req := CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "note", Resource: "note:shared", Content: runtimeText("one claim"), Title: "delivery one"}}
	runtimeEnqueue(t, a, req)
	req.Source.Title = "delivery two"
	runtimeEnqueue(t, b, req)
	errors := make(chan error, 2)
	for _, r := range []*Runtime{a, b} {
		go func() { _, err := r.ProcessOnce(context.Background()); errors <- err }()
	}
	for range 2 {
		if err := <-errors; err != nil {
			t.Fatal(err)
		}
	}
	store := NewKnowledgeStore(home)
	records, err := store.List("demo")
	if err != nil {
		t.Fatal(err)
	}
	jobs := runtimeJobs(t, a)
	if len(records) != 1 || len(jobs) != 2 || jobs[0].State != "done" || jobs[1].State != "done" || strings.Join(jobs[0].RecordIDs, ",") != strings.Join(jobs[1].RecordIDs, ",") {
		t.Fatalf("duplicate revision published: %d records, %+v", len(records), jobs)
	}
}
func TestRuntimeMutableRetryAndRecapture(t *testing.T) {
	home := t.TempDir()
	body := filepath.Join(home, "body")
	os.WriteFile(body, []byte("version A"), 0600)
	r := runtimeOpen(t, home)
	runtimeConfig(t, home, "invalid")
	req := CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "session", Resource: "session:mutable", Reader: runtimeCommand(t, "reader", body)}}
	job := runtimeEnqueue(t, r, req)
	runtimeProcess(t, r)
	os.WriteFile(body, []byte("version B"), 0600)
	runtimeConfig(t, home, "valid")
	if _, err := r.Retry(job.ID); err != nil {
		t.Fatal(err)
	}
	runtimeProcess(t, r)
	bIDs := runtimeJobs(t, r)[0].RecordIDs
	os.WriteFile(body, []byte("version A"), 0600)
	recapture := runtimeEnqueue(t, r, req)
	if recapture.ID == job.ID {
		t.Fatal("manual recapture reused completed observation")
	}
	runtimeProcess(t, r)
	jobs := runtimeJobs(t, r)
	if strings.Join(bIDs, ",") == strings.Join(jobs[1].RecordIDs, ",") {
		t.Fatal("A resolved to B records")
	}
	runtimeEnqueue(t, r, req)
	runtimeProcess(t, r)
	records, err := NewKnowledgeStore(home).List("demo")
	if err != nil || len(records) != 2 {
		t.Fatalf("unchanged recapture duplicated records: %+v %v", records, err)
	}
}
func TestRuntimeIOFailurePreservesCheckpoint(t *testing.T) {
	home := t.TempDir()
	r := runtimeOpen(t, home)
	obstacle := filepath.Join(home, "demo", "facts")
	runtimeWrite(t, filepath.Join(home, "config.json"), LoreConfig{Extractor: runtimeCommand(t, "obstacle", obstacle)})
	job := runtimeEnqueue(t, r, CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "note", Resource: "note:io", Content: runtimeText("checkpointed")}})
	runtimeProcess(t, r)
	failed := runtimeJobs(t, r)[0]
	if failed.State != "failed" || failed.Request.Records == nil {
		t.Fatalf("IO failure discarded checkpoint %+v", failed)
	}
	os.Remove(obstacle)
	runtimeConfig(t, home, "fail")
	r.Retry(job.ID)
	runtimeProcess(t, r)
	if done := runtimeJobs(t, r)[0]; done.State != "done" {
		t.Fatalf("checkpoint reran extractor: %+v", done)
	}
}
func TestRuntimeDeadWorkerRecoveryHonorsRetryCeilingAndLivePID(t *testing.T) {
	home := t.TempDir()
	r := runtimeOpen(t, home)
	runtimeWrite(t, filepath.Join(home, "config.json"), LoreConfig{MaxAttempts: 1})
	makeJob := func(resource string) CaptureJob {
		return runtimeEnqueue(t, r, CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "note", Resource: resource, Content: runtimeText(resource)}, Records: runtimeEmpty()})
	}
	live, dead, exhausted := makeJob("live"), makeJob("dead"), makeJob("exhausted")
	for _, value := range []struct {
		job           CaptureJob
		pid, attempts int
	}{{live, os.Getpid(), 0}, {dead, 2147483647, 0}, {exhausted, 2147483647, 1}} {
		if _, err := r.db.Exec("UPDATE capture_jobs SET state='processing',owner_pid=?,attempts=?,lease_until=0 WHERE id=?", value.pid, value.attempts, value.job.ID); err != nil {
			t.Fatal(err)
		}
	}
	runtimeProcess(t, r)
	states := map[string]string{}
	for _, job := range runtimeJobs(t, r) {
		states[job.ID] = job.State
	}
	if states[live.ID] != "processing" || states[dead.ID] != "done" || states[exhausted.ID] != "failed" {
		t.Fatalf("unsafe recovery: %+v", states)
	}
}
func TestRuntimeDeadRevisionOwnerReusesCheckpoint(t *testing.T) {
	home := t.TempDir()
	r := runtimeOpen(t, home)
	req := CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "note", Resource: "recovered", Content: runtimeText("durable extraction")}}
	runtimeEnqueue(t, r, req)
	source, err := ResolveSource(context.Background(), req.Source, LoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	key, err := runtimeRevisionKey(req, source, true)
	if err != nil {
		t.Fatal(err)
	}
	drafts := []RecordDraft{{Kind: "fact", Title: "Original extraction", Body: "durable extraction", Evidence: []Evidence{{Quote: "durable extraction"}}}}
	body, _ := runtimeJSON(drafts)
	if _, err = r.db.Exec("INSERT INTO revision_work(fingerprint,owner,owner_pid,records) VALUES(?,?,?,?)", key, "dead-owner", 2147483647, body); err != nil {
		t.Fatal(err)
	}
	runtimeProcess(t, r)
	job := runtimeJobs(t, r)[0]
	if job.State != "done" || job.Request.Records == nil || (*job.Request.Records)[0].Title != "Original extraction" {
		t.Fatalf("recovered work reran extraction: %+v", job)
	}
}
func TestRuntimeWatchesPersistCheckpointsAndAvailability(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "watched")
	os.WriteFile(path, []byte("one"), 0600)
	runtimeWrite(t, filepath.Join(home, "config.json"), LoreConfig{Extractor: runtimeCommand(t, "valid"), Watches: []WatchConfig{{ID: "w", Workspace: "demo", Source: SourceInput{Kind: "file", Resource: path}}}})
	r, err := NewRuntime(home)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	runtimeProcess(t, r)
	r.Close()
	r = runtimeOpen(t, home)
	if err = r.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(runtimeJobs(t, r)) != 1 {
		t.Fatal("restart enqueued unchanged watch")
	}
	os.WriteFile(path, []byte("two"), 0600)
	if err = r.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	runtimeProcess(t, r)
	if len(runtimeJobs(t, r)) != 2 {
		t.Fatal("changed watch did not enqueue")
	}
	os.Remove(path)
	if err = r.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	status, err := r.Status()
	if err != nil || len(status.Watches) != 1 || status.Watches[0].Availability != "unavailable" {
		t.Fatalf("watch loss invisible: %+v %v", status, err)
	}
	records, err := NewKnowledgeStore(home).List("demo")
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range records {
		if record.Source.Availability != "unavailable" {
			t.Fatal("source loss not reflected in citations")
		}
	}
}
func TestRuntimeDirectoryWatch(t *testing.T) {
	home := t.TempDir()
	inbox := filepath.Join(t.TempDir(), "inbox")
	if err := os.Mkdir(inbox, 0700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	os.WriteFile(outside, []byte("outside"), 0600)
	os.WriteFile(filepath.Join(inbox, "a.md"), []byte("alpha"), 0600)
	os.WriteFile(filepath.Join(inbox, "b.md"), []byte("beta"), 0600)
	os.WriteFile(filepath.Join(inbox, ".hidden"), []byte("hidden"), 0600)
	os.Mkdir(filepath.Join(inbox, "sub"), 0700)
	os.WriteFile(filepath.Join(inbox, "sub", "c.md"), []byte("nested"), 0600)
	os.Symlink(outside, filepath.Join(inbox, "link.md"))
	missing := filepath.Join(t.TempDir(), "missing")
	file := filepath.Join(t.TempDir(), "single")
	os.WriteFile(file, []byte("single"), 0600)
	runtimeWrite(t, filepath.Join(home, "config.json"), LoreConfig{Extractor: runtimeCommand(t, "valid"), Watches: []WatchConfig{
		{ID: "gone", Workspace: "demo", Source: SourceInput{Kind: "directory", Resource: missing}},
		{ID: "inbox", Workspace: "demo", Source: SourceInput{Kind: "directory", Resource: inbox}},
		{ID: "single", Workspace: "demo", Source: SourceInput{Kind: "file", Resource: file}},
	}})
	r := runtimeOpen(t, home)
	poll := func() {
		t.Helper()
		if err := r.Poll(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	poll()
	if got := runtimeQueued(t, r); len(got) != 3 || got["a.md"] != 1 || got["b.md"] != 1 || got["single"] != 1 {
		t.Fatalf("unexpected queued resources: %v", got)
	}
	poll()
	if n := len(runtimeJobs(t, r)); n != 3 {
		t.Fatalf("unchanged files re-queued: %d", n)
	}
	os.WriteFile(filepath.Join(inbox, "a.md"), []byte("alpha two"), 0600)
	poll()
	if got := runtimeQueued(t, r); got["a.md"] != 2 || got["b.md"] != 1 || got["single"] != 1 || len(got) != 3 {
		t.Fatalf("edited file not queued as new revision: %v", got)
	}
	status, err := r.Status()
	if err != nil {
		t.Fatal(err)
	}
	availability := map[string]string{}
	for _, w := range status.Watches {
		availability[w.ID] = w.Availability
	}
	if availability["gone"] != "unavailable" || availability["inbox"] != "available" || availability["single"] != "available" {
		t.Fatalf("unexpected availability: %v", availability)
	}
}

func TestRuntimeDirectoryWatchBoundsQueuePerPass(t *testing.T) {
	home := t.TempDir()
	inbox := t.TempDir()
	total := maxDirectoryQueuePerPass + 5
	for i := 0; i < total; i++ {
		os.WriteFile(filepath.Join(inbox, fmt.Sprintf("f%03d.md", i)), []byte(fmt.Sprint("content ", i)), 0600)
	}
	runtimeWrite(t, filepath.Join(home, "config.json"), LoreConfig{Extractor: runtimeCommand(t, "valid"), Watches: []WatchConfig{{ID: "inbox", Workspace: "demo", Source: SourceInput{Kind: "directory", Resource: inbox}}}})
	r := runtimeOpen(t, home)
	if err := r.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(runtimeJobs(t, r)); n != maxDirectoryQueuePerPass {
		t.Fatalf("first pass queued %d", n)
	}
	if err := r.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := len(runtimeJobs(t, r)); n != total {
		t.Fatalf("overflow not picked up: %d", n)
	}
}

func TestRuntimeExplicitNilSliceMeansSourceOnly(t *testing.T) {
	home := t.TempDir()
	r := runtimeOpen(t, home)
	var drafts []RecordDraft
	runtimeEnqueue(t, r, CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "note", Resource: "nil-empty", Content: runtimeText("original")}, Records: &drafts})
	runtimeProcess(t, r)
	job := runtimeJobs(t, r)[0]
	if job.State != "done" || job.Request.Records == nil {
		t.Fatalf("explicit empty pointer became automatic extraction %+v", job)
	}
}
func TestRuntimeConfigurationRejectsInvalidData(t *testing.T) {
	home := t.TempDir()
	r := runtimeOpen(t, home)
	for _, value := range []string{`{"pollIntervalMs":"fast"}`, `{"maxAttempts":0}`, `{"watches":"all"}`, `{"watches":[{"id":"same","workspace":"demo","source":{"kind":"note","resource":"a"}},{"id":"same","workspace":"demo","source":{"kind":"note","resource":"b"}}]}`} {
		os.WriteFile(filepath.Join(home, "config.json"), []byte(value), 0600)
		if _, err := r.Status(); err == nil {
			t.Fatalf("invalid config accepted: %s", value)
		}
	}
	if _, err := r.Enqueue(CaptureRequest{Workspace: "operations", Source: SourceInput{Kind: "note", Resource: "a"}}); err == nil {
		t.Fatal("reserved workspace accepted")
	}
}
func TestRuntimeCancellationReleasesClaimsWithoutLosingInput(t *testing.T) {
	home := t.TempDir()
	r := runtimeOpen(t, home)
	runtimeConfig(t, home, "wait")
	runtimeEnqueue(t, r, CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "url", Resource: "http://127.0.0.1:1/offline", Content: runtimeText("cancelled original")}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan error, 1)
	go func() { _, err := r.ProcessOnce(ctx); finished <- err }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		var count int
		r.db.QueryRow("SELECT COUNT(*) FROM revision_work WHERE owner IS NOT NULL").Scan(&count)
		if count > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("worker did not claim revision")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("cancellation was hidden")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled worker did not stop")
	}
	job := runtimeJobs(t, r)[0]
	if job.State != "failed" || job.Request.Source.Content == nil {
		t.Fatalf("cancellation lost state/input %+v", job)
	}
	var owners int
	r.db.QueryRow("SELECT COUNT(*) FROM revision_work WHERE owner IS NOT NULL").Scan(&owners)
	if owners != 0 {
		t.Fatal("cancelled worker retained revision claim")
	}
}
func TestRuntimeCancellationWhileWaitingForKnowledgeLock(t *testing.T) {
	home := t.TempDir()
	r := runtimeOpen(t, home)
	store := NewKnowledgeStore(home)
	if err := store.Init("demo"); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(filepath.Join(home, "operations", "knowledge", "demo", "publication.lock"), os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	runtimeEnqueue(t, r, CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "note", Resource: "cancel-lock", Content: runtimeText("retained input")}, Records: runtimeEmpty()})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	finished := make(chan error, 1)
	go func() { _, err := r.ProcessOnce(ctx); finished <- err }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		var count int
		r.db.QueryRow("SELECT COUNT(*) FROM revision_work WHERE owner IS NOT NULL").Scan(&count)
		if count > 0 {
			break
		}
		if time.Now().After(deadline) {
			syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
			cancel()
			<-finished
			t.Fatal("worker did not claim revision")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	stopped := false
	select {
	case err := <-finished:
		stopped = true
		if !errors.Is(err, context.Canceled) {
			t.Errorf("cancellation was hidden: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
	}
	syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	if !stopped {
		<-finished
		t.Error("cancellation waited for the knowledge lock")
	}
	job := runtimeJobs(t, r)[0]
	if job.State != "failed" || job.Request.Source.Content == nil {
		t.Errorf("cancelled worker published or lost input: %+v", job)
	}
	records, err := store.List("demo")
	if err != nil || len(records) != 0 {
		t.Errorf("cancelled worker published records: %+v %v", records, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(home, "demo", "originals")); len(entries) > 0 {
		t.Error("cancelled worker retained a source after cancellation")
	}
}

func TestRuntimeStructuredEvidenceAllowsNepaliCharacters(t *testing.T) {
	home := t.TempDir()
	runtime := runtimeOpen(t, home)
	quote := strings.Repeat("क", 1000)
	drafts := []RecordDraft{{Kind: "fact", Title: "Nepali evidence", Body: "An exact Nepali quote.", Evidence: []Evidence{{Quote: quote}}}}
	job, err := runtime.Enqueue(CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "note", Resource: "note:nepali", Content: &quote}, Records: &drafts})
	if err != nil {
		t.Fatalf("valid 1000-character evidence was rejected: %v", err)
	}
	runtimeProcess(t, runtime)
	stored := runtimeJobs(t, runtime)[0]
	if stored.ID != job.ID || stored.State != "done" {
		t.Fatalf("valid evidence failed publication: %+v", stored)
	}
	records, err := NewKnowledgeStore(home).List("demo")
	if err != nil || len(records) != 1 || records[0].Evidence[0].Quote != quote {
		t.Fatalf("evidence did not survive: %+v %v", records, err)
	}
}

func TestQueuedSourceFailureAndRecoveryUpdateAvailability(t *testing.T) {
	home := t.TempDir()
	resource := "https://EXAMPLE.test:443/source#old-locator"
	body := "Original evidence."
	input := SourceInput{Kind: "url", Resource: resource, Content: &body}
	source, err := ResolveSource(context.Background(), input, LoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	drafts := []RecordDraft{{ID: "availability-fact", Kind: "fact", Title: "Evidence", Body: body, Evidence: []Evidence{{Quote: body}}}}
	store := NewKnowledgeStore(home)
	if _, err = store.Publish(CaptureRequest{Workspace: "demo", Source: input, Records: &drafts}, source); err != nil {
		t.Fatal(err)
	}
	reader := filepath.Join(t.TempDir(), "reader")
	if err = os.WriteFile(reader, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	r, err := NewRuntime(home)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	none := []RecordDraft{}
	job, err := r.Enqueue(CaptureRequest{Workspace: "demo", Source: SourceInput{Kind: "url", Resource: resource, Reader: []string{reader}}, Records: &none})
	if err != nil {
		t.Fatal(err)
	}
	completed, err := r.ProcessOnce(context.Background())
	if err != nil || len(completed) != 1 || completed[0].State != "failed" {
		t.Fatalf("%+v %v", completed, err)
	}
	records, err := store.List("demo")
	if err != nil || len(records) != 1 || records[0].Source.Availability != "unavailable" {
		t.Fatalf("latest failed source check remained available: %+v %v", records, err)
	}
	inspection, err := InspectSource(context.Background(), home, "demo", records[0].ID, false)
	if err != nil || inspection.Sources[0].Source.Availability != "unavailable" {
		t.Fatalf("retained source availability: %+v %v", inspection, err)
	}
	if err = os.WriteFile(reader, []byte("#!/bin/sh\nprintf '%s' '{\"content\":\"Original evidence.\"}'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Retry(job.ID); err != nil {
		t.Fatal(err)
	}
	completed, err = r.ProcessOnce(context.Background())
	if err != nil || len(completed) != 1 || completed[0].State != "done" {
		t.Fatalf("recovery %+v %v", completed, err)
	}
	records, err = store.List("demo")
	if err != nil || records[0].Source.Availability != "available" {
		t.Fatalf("source recovery not reflected: %+v %v", records, err)
	}
}
