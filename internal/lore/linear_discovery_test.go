package lore

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func linearDiscoveryFixture(t *testing.T, mode string) LinearOptions {
	t.Helper()
	p := filepath.Join(t.TempDir(), "linear")
	script := `#!/usr/bin/env python3
import json,sys,re
mode='` + mode + `'
a=sys.argv[1:]
assert a[:3]==['api','--workspace','demo'] and a[3]=='--variables-json'
v=json.loads(a[4]);q=sys.stdin.read();op=re.search(r'query\s+(\w+)',q).group(1)
assert 'body' not in q and 'description' not in q and 'mutation' not in q
viewer={'id':'user-1','organization':{'id':'org-1','urlKey':'demo'}}
if mode=='wrong-account':viewer['id']='other'
d={'viewer':viewer}
def conn(nodes=[],cursor=None):return {'nodes':nodes,'pageInfo':{'hasNextPage':cursor is not None,'endCursor':cursor}}
old='2026-03-01T00:00:00Z';new='2026-09-01T00:00:00Z'
c={'id':'comment-1','updatedAt':new if mode=='edited-comment' or mode=='archived-child' and 'comments(first:$first,includeArchived:true)' in q else old}
u={'id':'update-1','updatedAt':old,'comments':conn([{'id':'uc-1','updatedAt':new if mode=='edited-update-comment' else old}])}
p={'id':'project-1','slugId':'abc123def456','name':'Synthetic project','url':'https://linear.app/demo/project/synthetic-abc123def456','updatedAt':old,'archivedAt':None,'comments':conn(),'history':conn(),'projectUpdates':conn([u])}
if mode=='wrong-slug-id':p['slugId']='000000000000'
if mode=='renamed':p['url']='https://linear.app/demo/project/renamed-abc123def456';p['name']='Renamed project'
i={'id':'issue-1','url':'https://linear.app/demo/issue/ENG-1/synthetic','updatedAt':old,'archivedAt':None,'comments':conn([c],'x'*4097 if mode=='huge-cursor' else 'next' if mode in ['child-page','loop','cap'] else None),'history':conn()}
if mode=='renamed':i['url']='https://linear.app/demo/issue/ENG-1/renamed-title'
if op=='LoreLinearDiscoverProject':d['project']=p
elif op=='LoreLinearDiscoverIssues':d['project']={'id':'project-1','issues':conn([{**i,'id':'issue-'+str(n)} for n in range(3)] if mode=='oversize-page' else [i])}
elif op=='LoreLinearDiscoverIssueComments':
 cursor='next' if mode in ['loop','cap'] else None
 d['issue']={'id':'other' if mode=='wrong-parent' else 'issue-1','comments':conn([{'id':'comment-2','updatedAt':new}],cursor)}
else:sys.exit(9)
if mode=='wrong-parent':d.get('project',{})['id']='other'
if mode=='missing-page-info':d.get('project',{}).get('issues',{}).pop('pageInfo',None)
result={'data':d}
if mode=='partial':result['errors']=[{'message':'PRIVATE PROVIDER DIAGNOSTIC'}]
print(json.dumps(result))
`
	if err := os.WriteFile(p, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return LinearOptions{Binary: p, Workspace: "demo", OrganizationID: "org-1", UserID: "user-1", Timeout: time.Second * 10, MaxPages: 5, PageSize: 2}
}
func TestDiscoverLinearChildMetadataChangesRevision(t *testing.T) {
	cfg := LinearDiscoveryConfig{Projects: []string{"project-1"}}
	base, err := DiscoverLinear(context.Background(), cfg, linearDiscoveryFixture(t, "ok"))
	if err != nil {
		t.Fatal(err)
	}
	if len(base) != 2 || base[0].Source.Content != nil || base[1].Source.Content != nil {
		t.Fatalf("expected two body-free sources, got %d", len(base))
	}
	revisions := map[string]string{}
	for _, s := range base {
		revisions[s.Key] = s.Revision
		if s.Source.Retention != "reference" {
			t.Fatal("wrong retention")
		}
	}
	for _, mode := range []string{"edited-comment", "edited-update-comment", "child-page", "archived-child"} {
		got, err := DiscoverLinear(context.Background(), cfg, linearDiscoveryFixture(t, mode))
		if err != nil {
			t.Fatal(err)
		}
		changed := false
		for _, s := range got {
			changed = changed || s.Revision != revisions[s.Key]
		}
		if !changed {
			t.Fatalf("%s did not invalidate revision", mode)
		}
	}
}
func TestDiscoverLinearSinceIncludesNewChildOnOldParent(t *testing.T) {
	cfg := LinearDiscoveryConfig{Projects: []string{"project-1"}, Since: "2026-08-01T00:00:00Z"}
	got, err := DiscoverLinear(context.Background(), cfg, linearDiscoveryFixture(t, "edited-comment"))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range got {
		found = found || strings.Contains(s.Source.Resource, "/issue/")
	}
	if !found {
		t.Fatal("new child on old parent omitted")
	}
}
func TestDiscoverLinearRejectsIncompleteOrUnbound(t *testing.T) {
	for _, mode := range []string{"loop", "cap", "partial", "wrong-account", "wrong-parent", "missing-page-info", "oversize-page", "huge-cursor", "wrong-slug-id"} {
		t.Run(mode, func(t *testing.T) {
			o := linearDiscoveryFixture(t, mode)
			if mode == "cap" {
				o.MaxPages = 1
			}
			_, err := DiscoverLinear(context.Background(), LinearDiscoveryConfig{Projects: []string{"project-1"}}, o)
			if err == nil || strings.Contains(err.Error(), "PRIVATE") {
				t.Fatalf("unsafe incomplete result: %v", err)
			}
		})
	}
	o := linearDiscoveryFixture(t, "ok")
	for _, cfg := range []LinearDiscoveryConfig{{}, {Projects: []string{"https://linear.app/other/project/x"}}, {Projects: []string{"project-1"}, Since: "yesterday"}} {
		if _, err := DiscoverLinear(context.Background(), cfg, o); err == nil {
			t.Fatal("invalid selected scope accepted")
		}
	}
}

func TestDiscoverLinearRenamePreservesSourceResource(t *testing.T) {
	cfg := LinearDiscoveryConfig{Projects: []string{"project-1"}}
	before, err := DiscoverLinear(context.Background(), cfg, linearDiscoveryFixture(t, "ok"))
	if err != nil {
		t.Fatal(err)
	}
	after, err := DiscoverLinear(context.Background(), cfg, linearDiscoveryFixture(t, "renamed"))
	if err != nil {
		t.Fatal(err)
	}
	prior := map[string]string{}
	for _, s := range before {
		prior[s.Key] = s.Source.Resource
	}
	for _, s := range after {
		if prior[s.Key] != s.Source.Resource {
			t.Fatalf("rename split source identity: %s -> %s", prior[s.Key], s.Source.Resource)
		}
	}
	// An original human-readable project URL remains bound by its stable suffix
	// after the provider renames the project.
	urlConfig := LinearDiscoveryConfig{Projects: []string{"https://linear.app/demo/project/synthetic-abc123def456/overview"}}
	if _, err := DiscoverLinear(context.Background(), urlConfig, linearDiscoveryFixture(t, "renamed")); err != nil {
		t.Fatalf("selected URL rename broke stable binding: %v", err)
	}
	expected := map[string]bool{"https://linear.app/demo/project/abc123def456": true, "https://linear.app/demo/issue/ENG-1": true}
	for _, s := range before {
		if !expected[s.Source.Resource] {
			t.Fatalf("resource is not stable: %s", s.Source.Resource)
		}
	}
}
