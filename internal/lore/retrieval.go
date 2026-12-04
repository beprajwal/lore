package lore

import (
	"math"
	"regexp"
	"sort"
	"strings"
)

var retrievalWords = regexp.MustCompile(`[\pL\pN_]+`)
var retrievalIDs = regexp.MustCompile(`[\pL\pN_-]+`)
var retrievalStop = func() map[string]bool {
	m := map[string]bool{}
	for _, word := range strings.Fields("a an the and or but for from to of in on at by with as is are was were be been being do does did have has had this that these those it its we our you your they their why what which who when where how should can could would will please about source title coverage") {
		m[word] = true
	}
	return m
}()

func retrievalTerms(text string, stop bool) map[string]bool {
	result := map[string]bool{}
	for _, term := range retrievalWords.FindAllString(strings.ToLower(text), -1) {
		if stop && retrievalStop[term] {
			continue
		}
		result[term] = true
	}
	return result
}

type rankedKnowledge struct {
	record KnowledgeRecord
	score  float64
}

func knowledgeLifecyclePriority(r KnowledgeRecord) int {
	if r.DecisionState == "accepted" {
		return 0
	}
	if r.Kind == "constraint" || r.Kind == "fact" {
		return 1
	}
	if r.DecisionState == "proposed" {
		return 3
	}
	if r.DecisionState == "superseded" || r.DecisionState == "revoked" {
		return 4
	}
	return 2
}

// RankKnowledge uses whole words and corpus rarity, never ingestion order or
// substring matches. It is a rebuildable view over the authoritative Markdown.
func RankKnowledge(records []KnowledgeRecord, query string) []KnowledgeRecord {
	terms := retrievalTerms(query, true)
	ids := map[string]bool{}
	for _, id := range retrievalIDs.FindAllString(strings.ToLower(query), -1) {
		ids[id] = true
	}
	fields := make([][]map[string]bool, len(records))
	df := map[string]int{}
	for i, r := range records {
		evidence := strings.Builder{}
		for _, item := range r.Evidence {
			evidence.WriteString(item.Quote)
			evidence.WriteByte(' ')
		}
		for _, source := range r.AdditionalSources {
			for _, item := range source.Evidence {
				evidence.WriteString(item.Quote)
				evidence.WriteByte(' ')
			}
		}
		fields[i] = []map[string]bool{retrievalTerms(r.Title, false), retrievalTerms(r.Scope, false), retrievalTerms(r.Body, false), retrievalTerms(r.Project, false), retrievalTerms(evidence.String(), false), retrievalTerms(r.Source.Title, false)}
		seen := map[string]bool{}
		for _, field := range fields[i] {
			for term := range field {
				seen[term] = true
			}
		}
		for term := range seen {
			df[term]++
		}
	}
	ranked := []rankedKnowledge{}
	weights := []float64{8, 6, 3, 2, 1, 1}
	for i, r := range records {
		score := 0.0
		for j, field := range fields[i] {
			for term := range field {
				if terms[term] {
					score += weights[j] * (1 + math.Log(float64(len(records)+1)/float64(df[term]+1)))
				}
			}
		}
		if ids[strings.ToLower(r.ID)] && r.ID != "" {
			score += 100
		}
		if len(terms) > 0 && score == 0 {
			continue
		}
		ranked = append(ranked, rankedKnowledge{r, score})
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		a, b := ranked[i], ranked[j]
		if a.score != b.score {
			return a.score > b.score
		}
		pa, pb := knowledgeLifecyclePriority(a.record), knowledgeLifecyclePriority(b.record)
		if pa != pb {
			return pa < pb
		}
		return a.record.ID < b.record.ID
	})
	result := make([]KnowledgeRecord, 0, len(ranked))
	for _, item := range ranked {
		result = append(result, item.record)
	}
	return result
}

// SelectReconciliationCandidates always includes a changed source's prior claims
// before text-ranked cross-source matches, so removed claims remain reviewable.
func SelectReconciliationCandidates(records []KnowledgeRecord, project string, source ResolvedSource, limit int) []KnowledgeRecord {
	if limit <= 0 {
		return []KnowledgeRecord{}
	}
	eligible := []KnowledgeRecord{}
	sameSource := []KnowledgeRecord{}
	for _, r := range records {
		if r.Project != project {
			continue
		}
		eligible = append(eligible, r)
		same := r.Source.Kind == source.Kind && r.Source.Resource == source.Resource
		for _, a := range r.AdditionalSources {
			same = same || (a.Source.Kind == source.Kind && a.Source.Resource == source.Resource)
		}
		if same {
			sameSource = append(sameSource, r)
		}
	}
	// Preserve deterministic lifecycle ordering for same-source claims even when
	// their old words disappeared completely from the new revision.
	ordered := RankKnowledge(sameSource, "")
	ordered = append(ordered, RankKnowledge(eligible, source.Title+" "+source.Content)...)
	selected := []KnowledgeRecord{}
	seen := map[string]bool{}
	for _, r := range ordered {
		if seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		selected = append(selected, r)
		if len(selected) == limit {
			break
		}
	}
	return selected
}
