package lore

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func linearTestOptions(t *testing.T, mode string) LinearOptions {
	t.Helper()
	p := filepath.Join(t.TempDir(), "linear")
	script := `#!/usr/bin/env python3
import sys,json,re
mode=` + "'" + mode + "'" + `
args=sys.argv[1:]
if args[:3]!=['api','--workspace','demo'] or args[3]!='--variables-json':sys.exit(7)
v=json.loads(args[4]);q=sys.stdin.read()
if 'mutation' in q or 'viewer' not in q:sys.exit(8)
op=re.search(r'query\s+(\w+)',q).group(1)
viewer={'id':'user-1','organization':{'id':'org-1','urlKey':'demo'}}
if mode=='wrong-user':viewer['id']='other'
if mode=='late-identity' and op=='LoreLinearIssueComments':viewer['id']='other'
if mode=='cli-error':sys.stderr.write('PRIVATE CLI TOKEN');sys.exit(1)
if mode=='wrong-org':viewer['organization']['id']='other'
if mode=='wrong-workspace':viewer['organization']['urlKey']='other'
data={'viewer':viewer}
empty={'nodes':[],'pageInfo':{'hasNextPage':False,'endCursor':None}}
issue={'id':'issue-1','identifier':'ENG-1','title':'Synthetic issue','url':'https://linear.app/demo/issue/ENG-1/synthetic','description':'Synthetic description.','createdAt':'2026-06-01T10:00:00Z','updatedAt':'2026-07-01T10:00:00Z','creator':{'id':'author-1','name':'Synthetic Author'},'state':{'id':'state-1','name':'In Progress','type':'started'}}
project={'id':'project-1','name':'Synthetic project','slugId':'abc123def456','url':'https://linear.app/demo/project/synthetic-abc123def456/overview','description':'Synthetic project description.','content':'Synthetic full content.','createdAt':'2026-06-01T10:00:00Z','updatedAt':'2026-07-01T10:00:00Z','creator':{'id':'author-1','name':'Synthetic Author'},'status':{'id':'status-1','name':'Planned','type':'planned'}}
comment={'id':'comment-1','body':'Synthetic exact comment.','quotedText':'Synthetic passage being discussed.','parentId':'root-comment','createdAt':'2026-06-02T10:00:00Z','updatedAt':'2026-06-02T10:00:00Z','url':issue['url']+'#comment-1','user':{'id':'author-1','name':'Synthetic Author'}}
if mode=='offscope-comment':comment['url']='https://linear.app/other/issue/ENG-1/synthetic'
def connection(nodes,cursor=None):return {'nodes':nodes,'pageInfo':{'hasNextPage':cursor is not None,'endCursor':cursor}}
if mode=='large-body':issue['description']='x'*(2*1024*1024+1)
if op=='LoreLinearIssue':data['issue']=issue
elif op=='LoreLinearIssueComments':
 data['issue']={'id':'issue-1','comments':connection([comment],'next') if not v.get('after') else connection([{**comment,'id':'comment-2','body':'Synthetic second page.'}])}
 if mode=='stalled':data['issue']['comments']['pageInfo']={'hasNextPage':True,'endCursor':'next'}
elif op=='LoreLinearIssueHistory':data['issue']={'id':'issue-1','history':connection([{'id':'history-1','createdAt':'2026-06-03T10:00:00Z','updatedAt':'2026-06-03T10:00:00Z','actor':{'id':'author-1','name':'Synthetic Author'},'fromState':{'id':'old','name':'Todo'},'toState':{'id':'new','name':'Done'},'fromTitle':None,'toTitle':None,'updatedDescription':False}])}
elif op=='LoreLinearProject':data['project']=project
elif op=='LoreLinearProjectComments':data['project']={'id':'project-1','comments':empty}
elif op=='LoreLinearProjectHistory':data['project']={'id':'project-1','history':connection([{'id':'project-history-1','createdAt':'2026-06-04T10:00:00Z','updatedAt':'2026-06-04T10:00:00Z','entries':{'status':{'from':'Planned','to':'Started'}}}])}
elif op=='LoreLinearProjectUpdates':data['project']={'id':'project-1','projectUpdates':connection([{'id':'update-1','body':'Synthetic authored update.','createdAt':'2026-06-05T10:00:00Z','updatedAt':'2026-06-05T10:00:00Z','url':'https://linear.app/demo/project/synthetic-abc123def456/updates/update-1','user':{'id':'author-1','name':'Synthetic Author'},'health':'onTrack','commentCount':1}])}
elif op=='LoreLinearUpdateComments':data['projectUpdate']={'id':'update-1','project':{'id':'project-1'},'comments':connection([{**comment,'body':'Synthetic update discussion.'}])}
else:sys.exit(9)
if mode=='renamed-project':project['url']='https://linear.app/demo/project/new-title-abc123def456/overview'
if mode=='wrong-project-slug':project['slugId']='000000000000'
if mode=='wrong-entity' and op=='LoreLinearIssueComments':data['issue']['id']='other'
if mode=='oversize':sys.stdout.write('x'*(17*1024*1024));sys.exit(0)
result={'data':data}
if mode=='partial':result['errors']=[{'message':'PRIVATE PROVIDER DIAGNOSTIC'}]
print(json.dumps(result))
`
	if err := os.WriteFile(p, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return LinearOptions{Binary: p, Workspace: "demo", OrganizationID: "org-1", UserID: "user-1", Timeout: 10 * time.Second, PageSize: 1, MaxPages: 5}
}
func TestReadLinearIssueFullEvidence(t *testing.T) {
	out, err := ReadLinear(context.Background(), SourceInput{Kind: "url", Resource: "https://linear.app/demo/issue/ENG-1/synthetic"}, linearTestOptions(t, "ok"))
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"Synthetic description.", "Synthetic exact comment.", "Synthetic passage being discussed.", "root-comment", "Synthetic second page.", "Synthetic Author", "2026-06-03T10:00:00Z", "Todo", "Done", "coverage"} {
		if !strings.Contains(out.Content, part) {
			t.Fatalf("missing evidence %s", part)
		}
	}
	if out.Revision == "" || out.Title == "" {
		t.Fatal("missing revision/title")
	}
}
func TestReadLinearProjectUpdatesAndDiscussion(t *testing.T) {
	out, err := ReadLinear(context.Background(), SourceInput{Kind: "url", Resource: "https://linear.app/demo/project/synthetic-abc123def456/overview"}, linearTestOptions(t, "ok"))
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"Synthetic full content.", "Synthetic authored update.", "Synthetic update discussion.", "project-history-1"} {
		if !strings.Contains(out.Content, part) {
			t.Fatalf("missing project evidence %s", part)
		}
	}
}
func TestReadLinearFailsClosed(t *testing.T) {
	for _, mode := range []string{"wrong-user", "wrong-org", "wrong-workspace", "late-identity", "partial", "wrong-entity", "offscope-comment", "stalled", "oversize", "large-body", "cli-error"} {
		t.Run(mode, func(t *testing.T) {
			_, err := ReadLinear(context.Background(), SourceInput{Kind: "url", Resource: "https://linear.app/demo/issue/ENG-1/synthetic"}, linearTestOptions(t, mode))
			if err == nil || strings.Contains(err.Error(), "PRIVATE") {
				t.Fatalf("unsafe provider response accepted/leaked: %v", err)
			}
		})
	}
}
func TestReadLinearURLScopeAndRequiredIdentity(t *testing.T) {
	options := linearTestOptions(t, "ok")
	for _, raw := range []string{"https://linear.app/other/issue/ENG-1/x", "https://linear.app/demo/settings", "https://user:secret@linear.app/demo/issue/ENG-1/x", "https://linear.app.evil/demo/issue/ENG-1/x", "https://linear.app/demo/issue/ENG-1/x?query=1"} {
		if _, err := ReadLinear(context.Background(), SourceInput{Kind: "url", Resource: raw}, options); err == nil {
			t.Fatal("unsupported or cross-workspace URL accepted")
		}
	}
	options.UserID = ""
	if _, err := ReadLinear(context.Background(), SourceInput{Kind: "url", Resource: "https://linear.app/demo/issue/ENG-1/x"}, options); err == nil {
		t.Fatal("unbound account accepted")
	}
}

func TestReadLinearProjectStableAliases(t *testing.T) {
	for _, route := range []string{"abc123def456", "old-title-abc123def456", "new-title-abc123def456/overview"} {
		t.Run(route, func(t *testing.T) {
			resource, err := parseLinearResource("https://linear.app/demo/project/"+route, LinearOptions{Workspace: "demo"})
			if err != nil || resource.id != "abc123def456" || resource.canonical != "https://linear.app/demo/project/abc123def456" {
				t.Fatalf("mutable alias identity: %+v %v", resource, err)
			}
			if _, err := ReadLinear(context.Background(), SourceInput{Kind: "url", Resource: "https://linear.app/demo/project/" + route}, linearTestOptions(t, "renamed-project")); err != nil {
				t.Fatalf("stable project route rejected after rename: %v", err)
			}
		})
	}
	id := "12345678-1234-1234-1234-abcdef123456"
	resource, err := parseLinearResource("https://linear.app/demo/project/"+id, LinearOptions{Workspace: "demo"})
	if err != nil || resource.id != id {
		t.Fatalf("UUID route truncated: %+v %v", resource, err)
	}
	if _, err := ReadLinear(context.Background(), SourceInput{Kind: "url", Resource: "https://linear.app/demo/project/abc123def456"}, linearTestOptions(t, "wrong-project-slug")); err == nil {
		t.Fatal("different returned project slug accepted")
	}
}
