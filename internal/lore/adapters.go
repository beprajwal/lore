package lore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"
)

type ReaderOutput struct {
	Content  string `json:"content"`
	Title    string `json:"title,omitempty"`
	Revision string `json:"revision,omitempty"`
}

func ReadHarnessSession(ctx context.Context, resource string, argv []string) (ReaderOutput, error) {
	prefix := "harness://session/"
	if len(resource) <= len(prefix) || resource[:len(prefix)] != prefix || !regexp.MustCompile(`^[A-Za-z0-9_.:-]+$`).MatchString(resource[len(prefix):]) {
		return ReaderOutput{}, errors.New("expected harness://session/<session-id>")
	}
	id := resource[len(prefix):]
	if len(argv) == 0 {
		binary := os.Getenv("UNIFIED_LOG_BIN")
		if binary == "" {
			home := os.Getenv("HARNESS_HOME")
			if home == "" {
				userHome, err := os.UserHomeDir()
				if err != nil {
					return ReaderOutput{}, err
				}
				home = filepath.Join(userHome, "harness")
			}
			binary = filepath.Join(home, "bin", "unified-log")
		}
		argv = []string{binary}
	}
	for _, arg := range argv {
		if arg == "" {
			return ReaderOutput{}, errors.New("invalid Harness executable argv")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	args := append(append([]string{}, argv[1:]...), "load-session", "--session", id)
	cmd := exec.CommandContext(ctx, argv[0], args...)
	cmd.WaitDelay = time.Second
	stdout := &boundedBuffer{max: MaxSourceBytes}
	stderr := &boundedBuffer{max: 16384}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ReaderOutput{}, ctx.Err()
		}
		return ReaderOutput{}, fmt.Errorf("Harness reader failed: %w", err)
	}
	if stdout.Len() == 0 {
		return ReaderOutput{}, errors.New("Harness reader returned empty session")
	}
	content := stdout.String()
	return ReaderOutput{Content: content, Title: "Harness session " + id, Revision: Hash(content)}, nil
}

type OllamaOptions struct {
	Model   string
	URL     string
	Timeout time.Duration
	Client  *http.Client
}

func ollamaSchema() map[string]any {
	stringField := func() map[string]any { return map[string]any{"type": "string"} }
	list := func() map[string]any { return map[string]any{"type": "array", "items": stringField()} }
	properties := map[string]any{"kind": map[string]any{"type": "string", "enum": []string{"decision", "fact", "constraint", "question", "action", "event"}}, "title": stringField(), "body": stringField(), "decisionState": map[string]any{"type": "string", "enum": []string{"proposed", "accepted", "revoked"}}, "evidence": map[string]any{"type": "array", "minItems": 1, "items": map[string]any{"type": "object", "required": []string{"quote"}, "properties": map[string]any{"quote": stringField(), "locator": stringField()}}}}
	for _, name := range []string{"decisionMaker", "acceptanceEvidence", "scope", "effectiveAt"} {
		properties[name] = stringField()
	}
	for _, name := range []string{"supersedes", "revokes", "supports", "conflictsWith"} {
		properties[name] = list()
	}
	properties["supports"].(map[string]any)["maxItems"] = 1
	return map[string]any{"type": "object", "required": []string{"records"}, "additionalProperties": false, "properties": map[string]any{"records": map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"kind", "title", "body", "evidence"}, "additionalProperties": false, "properties": properties}}}}
}
func ExtractWithOllama(ctx context.Context, input map[string]any, options OllamaOptions) (map[string]any, error) {
	if options.Model == "" {
		return nil, errors.New("set LORE_OLLAMA_MODEL to a model already installed in Ollama")
	}
	source, ok := input["source"].(map[string]any)
	if !ok {
		return nil, errors.New("extractor input requires source.content")
	}
	if _, ok = source["content"].(string); !ok {
		return nil, errors.New("extractor input requires source.content")
	}
	base := options.URL
	if base == "" {
		base = "http://localhost:11434"
	}
	endpoint, err := url.Parse(base)
	if err != nil || endpoint.Host == "" || (endpoint.Scheme != "http" && endpoint.Scheme != "https") {
		return nil, errors.New("Ollama URL must use HTTP or HTTPS")
	}
	endpoint.Path = "/api/chat"
	endpoint.RawQuery = ""
	endpoint.Fragment = ""
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	payload, _ := json.Marshal(input)
	data, err := json.Marshal(map[string]any{"model": options.Model, "stream": false, "format": ollamaSchema(), "options": map[string]any{"temperature": 0}, "messages": []map[string]string{{"role": "system", "content": extractionInstructions + " Return {\"records\":[]} when no durable claim is supported."}, {"role": "user", "content": string(payload)}}})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	client := options.Client
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("Ollama extraction failed: HTTP %d", response.StatusCode)
	}
	body, err := limitedRead(response.Body, MaxSourceBytes)
	if err != nil {
		return nil, err
	}
	var result struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err = json.Unmarshal([]byte(body), &result); err != nil {
		return nil, err
	}
	var records map[string]any
	if err = json.Unmarshal([]byte(result.Message.Content), &records); err != nil {
		return nil, fmt.Errorf("invalid Ollama JSON: %w", err)
	}
	if _, ok := records["records"].([]any); !ok {
		return nil, errors.New("Ollama response must contain a records array")
	}
	return records, nil
}
