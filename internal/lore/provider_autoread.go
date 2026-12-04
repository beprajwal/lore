package lore

import (
	"context"
	"encoding/json"
	"errors"
)

// autoProviderAccess considers every connector because ResolveSource deliberately
// has no workspace argument. URL-specific repository/Slack workspace restrictions
// can narrow candidates. Distinct access configurations require an explicit reader
// rather than selecting an account based on connector order.
func autoProviderAccess(provider, resource string, config LoreConfig) (ProviderAccess, error) {
	var selected ProviderAccess
	selectedKey := ""
	for _, connector := range config.Connectors {
		if !inspectConnectorMatches(connector, provider, connector.Workspace, connector.Project, resource) {
			continue
		}
		access, err := ParseProviderAccess(connector.ReaderOptions)
		if err != nil {
			return selected, err
		}
		encoded, err := json.Marshal(access)
		if err != nil {
			return selected, err
		}
		key := string(encoded)
		if selectedKey != "" && selectedKey != key {
			return ProviderAccess{}, errors.New("multiple provider access configurations match this source; configure an explicit reader")
		}
		selected = access
		selectedKey = key
	}
	return selected, nil
}

// autoReadProvider is reached only for recognized hosted providers with no
// explicit content or reader. Provider parsers reject unsupported paths and
// authentication failures stay errors; neither falls back to website HTML.
func autoReadProvider(ctx context.Context, input SourceInput, config LoreConfig) (ReaderOutput, error) {
	provider := inspectionProvider(input.Resource)
	if provider == "" {
		return ReaderOutput{}, errors.New("source has no native provider")
	}
	access, err := autoProviderAccess(provider, input.Resource, config)
	if err != nil {
		return ReaderOutput{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, config.CommandTimeout())
	defer cancel()
	return ReadProvider(ctx, provider, input, access)
}
