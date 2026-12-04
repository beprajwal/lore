package lore

import "time"

type observedSource struct {
	source    SourceReference
	at        time.Time
	ambiguous bool
}

func freshnessKey(source SourceReference) string { return source.Kind + "\n" + source.Resource }
func sourceFreshnessCatalog(documents map[string]inspectedDocument) map[string]observedSource {
	catalog := map[string]observedSource{}
	for _, document := range documents {
		source := document.entry.Source
		key := freshnessKey(source)
		at, err := knowledgeDate(source.ObservedAt)
		if err != nil {
			at = time.Time{}
		}
		prior, exists := catalog[key]
		if !exists || at.After(prior.at) {
			catalog[key] = observedSource{source: source, at: at}
			continue
		}
		if at.Equal(prior.at) && prior.source.Revision != source.Revision {
			prior.ambiguous = true
			catalog[key] = prior
		}
	}
	// Undated differing revisions cannot establish which version was most recently
	// observed. Keep that uncertainty rather than inventing a source chronology.
	for _, document := range documents {
		source := document.entry.Source
		if _, err := knowledgeDate(source.ObservedAt); err != nil {
			key := freshnessKey(source)
			item := catalog[key]
			if item.source.Revision != source.Revision {
				item.ambiguous = true
				catalog[key] = item
			}
		}
	}
	return catalog
}
func sourceWithFreshness(source SourceReference, catalog map[string]observedSource) SourceReference {
	source.Freshness = "unknown"
	source.LatestRevision = ""
	source.LatestObservedAt = ""
	latest, ok := catalog[freshnessKey(source)]
	if !ok || latest.at.IsZero() || latest.ambiguous {
		return source
	}
	source.LatestRevision = latest.source.Revision
	source.LatestObservedAt = latest.source.ObservedAt
	source.Freshness = "current"
	if source.Revision != latest.source.Revision {
		source.Freshness = "changed"
	}
	return source
}
func recordsWithFreshness(records []KnowledgeRecord, documents map[string]inspectedDocument) []KnowledgeRecord {
	catalog := sourceFreshnessCatalog(documents)
	for i := range records {
		records[i].Source = sourceWithFreshness(records[i].Source, catalog)
		for j := range records[i].AdditionalSources {
			records[i].AdditionalSources[j].Source = sourceWithFreshness(records[i].AdditionalSources[j].Source, catalog)
		}
	}
	return records
}
