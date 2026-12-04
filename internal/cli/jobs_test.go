package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestJobsInspectAndPaginateWithoutSourceBodies(t *testing.T) {
	home := t.TempDir()
	ids := []string{}
	for _, resource := range []string{"one", "two", "three"} {
		input := `{"workspace":"demo","source":{"kind":"note","resource":"` + resource + `","content":"PRIVATE_BODY"},"records":[]}`
		code, out, errout := invoke(t, home, []string{"capture", "--stdin"}, input)
		if code != 0 {
			t.Fatal(errout)
		}
		var receipt struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(out), &receipt); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, receipt.ID)
	}
	code, out, errout := invoke(t, home, []string{"jobs", "--limit", "2", "--state", "pending"}, "")
	if code != 0 {
		t.Fatal(errout)
	}
	var first struct {
		Jobs []struct {
			ID string `json:"id"`
		} `json:"jobs"`
		Next string `json:"next"`
	}
	if err := json.Unmarshal([]byte(out), &first); err != nil {
		t.Fatal(err)
	}
	if len(first.Jobs) != 2 || first.Next == "" || strings.Contains(out, "PRIVATE_BODY") {
		t.Fatal(out)
	}
	code, out, errout = invoke(t, home, []string{"jobs", "--limit", "2", "--after", first.Next}, "")
	if code != 0 {
		t.Fatal(errout)
	}
	var second struct {
		Jobs []struct {
			ID string `json:"id"`
		} `json:"jobs"`
		Next string `json:"next"`
	}
	json.Unmarshal([]byte(out), &second)
	if len(second.Jobs) != 1 || second.Next != "" || second.Jobs[0].ID == first.Jobs[0].ID || second.Jobs[0].ID == first.Jobs[1].ID {
		t.Fatal(out)
	}
	code, out, errout = invoke(t, home, []string{"jobs", ids[0]}, "")
	if code != 0 || strings.Contains(out, "PRIVATE_BODY") || !strings.Contains(out, ids[0]) {
		t.Fatalf("%s %s", out, errout)
	}
	for _, args := range [][]string{{"jobs", "missing"}, {"jobs", "--limit", "-1"}, {"jobs", "--state", "invalid"}, {"jobs", "--after", "missing"}} {
		if code, _, _ := invoke(t, home, args, ""); code == 0 {
			t.Fatal("invalid jobs query accepted", args)
		}
	}
}

func TestRebuildCLIUsesCanonicalKnowledge(t *testing.T) {
	home := t.TempDir()
	if code, _, stderr := invoke(t, home, []string{"init", "--workspace", "demo"}, ""); code != 0 {
		t.Fatal(stderr)
	}
	code, out, stderr := invoke(t, home, []string{"rebuild", "--workspace", "demo"}, "")
	if code != 0 || !strings.Contains(out, "relations.md") {
		t.Fatal(out, stderr)
	}
}
