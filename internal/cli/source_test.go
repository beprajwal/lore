package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/beprajwal/lore/internal/lore"
)

func TestSourceCommandRetainedOnlyAndExplicitFetch(t *testing.T) {
	home := t.TempDir()
	body := "A quoted excerpt.\nPRIVATE remainder."
	input := lore.SourceInput{Kind: "note", Resource: "local-source", Content: &body, Retention: "original"}
	source, err := lore.ResolveSource(context.Background(), input, lore.LoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	drafts := []lore.RecordDraft{{ID: "sample", Kind: "fact", Title: "Sample", Body: "A quoted excerpt.", Evidence: []lore.Evidence{{Quote: "A quoted excerpt."}}}}
	if _, err = lore.NewKnowledgeStore(home).Publish(lore.CaptureRequest{Workspace: "demo", Source: input, Records: &drafts}, source); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err = SourceCommand(context.Background(), home, []string{"sample", "--workspace", "demo"}, strings.NewReader(""), &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "PRIVATE remainder") || !strings.Contains(out.String(), "A quoted excerpt.") || !strings.Contains(out.String(), "--fetch") {
		t.Fatal(out.String())
	}
	out.Reset()
	if err = SourceCommand(context.Background(), home, []string{"--workspace", "demo", "sample", "--fetch", "--json"}, strings.NewReader(""), &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	var inspection lore.SourceInspection
	if err = json.Unmarshal(out.Bytes(), &inspection); err != nil || inspection.Content == nil || *inspection.Content != body {
		t.Fatalf("%+v %v", inspection, err)
	}
	if err = SourceCommand(context.Background(), home, []string{"sample"}, strings.NewReader(""), io.Discard, io.Discard); err == nil {
		t.Fatal("missing workspace accepted")
	}
}
