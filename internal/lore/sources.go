package lore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/idna"
)

const MaxSourceBytes = 2 * 1024 * 1024

func Hash(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

type boundedBuffer struct {
	bytes.Buffer
	max int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.max {
		return 0, fmt.Errorf("output exceeds %d byte limit", b.max)
	}
	return b.Buffer.Write(p)
}

// RunJSONCommand executes only the configured argv; source text is never shell code.
func RunJSONCommand(ctx context.Context, argv []string, input any, timeout time.Duration, output any) error {
	if len(argv) == 0 {
		return errors.New("reader/extractor needs a nonempty argv array")
	}
	for _, a := range argv {
		if a == "" {
			return errors.New("reader/extractor argv contains an empty argument")
		}
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	data, err := json.Marshal(input)
	if err != nil {
		return err
	}
	if len(data) > 8*MaxSourceBytes {
		return errors.New("command input exceeds size limit")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = bytes.NewReader(data)
	cmd.WaitDelay = time.Second
	stdout := &boundedBuffer{max: MaxSourceBytes}
	stderr := &boundedBuffer{max: 16384}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err = cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("reader/extractor interrupted: %w", ctx.Err())
		}
		return fmt.Errorf("reader/extractor failed: %w: %.1000s", err, stderr.String())
	}
	if err = json.Unmarshal(stdout.Bytes(), output); err != nil {
		return fmt.Errorf("reader/extractor must return one JSON value: %w", err)
	}
	return nil
}
func limitedRead(reader io.Reader, limit int) (string, error) {
	data, err := io.ReadAll(io.LimitReader(reader, int64(limit)+1))
	if err != nil {
		return "", err
	}
	if len(data) > limit {
		return "", fmt.Errorf("source exceeds %d byte limit", limit)
	}
	if !utf8.Valid(data) {
		return "", errors.New("source is not UTF-8 text; configure a text reader")
	}
	return string(data), nil
}
func canonicalURL(resource string) (string, error) {
	u, err := url.Parse(resource)
	if err != nil {
		return "", err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", errors.New("source URL must use HTTP(S) without embedded credentials")
	}
	u.Scheme = strings.ToLower(u.Scheme)
	host := u.Hostname()
	if net.ParseIP(host) == nil {
		host, err = idna.Lookup.ToASCII(host)
		if err != nil {
			return "", fmt.Errorf("invalid source hostname: %w", err)
		}
	}
	port := u.Port()
	u.Host = strings.ToLower(host)
	if strings.Contains(u.Host, ":") {
		u.Host = "[" + u.Host + "]"
	}
	if port != "" && !(u.Scheme == "http" && port == "80") && !(u.Scheme == "https" && port == "443") {
		u.Host += ":" + port
	}
	u.Fragment = ""
	// Normalize dot segments without decoding escaped slashes or collapsing
	// repeated slashes; both are significant parts of a source identity.
	parts := strings.Split(u.EscapedPath(), "/")
	clean := []string{}
	for i, part := range parts {
		dot := strings.ReplaceAll(strings.ToLower(part), "%2e", ".")
		switch dot {
		case ".", "..":
			if dot == ".." && len(clean) > 1 {
				clean = clean[:len(clean)-1]
			}
			if i == len(parts)-1 {
				clean = append(clean, "")
			}
		default:
			clean = append(clean, part)
		}
	}
	escaped := strings.Join(clean, "/")
	if escaped == "" {
		escaped = "/"
	}
	u.Path, err = url.PathUnescape(escaped)
	if err != nil {
		return "", err
	}
	u.RawPath = escaped
	return u.String(), nil
}
func ResolveSource(ctx context.Context, input SourceInput, config LoreConfig) (ResolvedSource, error) {
	if !validSourceKind(input.Kind) || strings.TrimSpace(input.Resource) == "" {
		return ResolvedSource{}, errors.New("source kind and resource are required")
	}
	if input.Retention != "" && input.Retention != "reference" && input.Retention != "original" {
		return ResolvedSource{}, errors.New("invalid source retention")
	}
	if input.Kind != "note" && input.Retention == "original" {
		return ResolvedSource{}, errors.New("only brain-owned notes may retain an original")
	}
	resource := input.Resource
	var err error
	if input.Kind == "url" {
		resource, err = canonicalURL(resource)
		if err != nil {
			return ResolvedSource{}, err
		}
	}
	title := input.Title
	providerRevision := ""
	content := ""
	if len(input.Reader) > 0 {
		request := input
		request.Content = nil
		var output map[string]json.RawMessage
		if err = RunJSONCommand(ctx, input.Reader, request, config.CommandTimeout(), &output); err != nil {
			return ResolvedSource{}, err
		}
		raw, ok := output["content"]
		if !ok || json.Unmarshal(raw, &content) != nil || string(raw) == "null" {
			return ResolvedSource{}, errors.New("source reader must return JSON {content,title?,revision?}")
		}
		if raw = output["title"]; raw != nil && title == "" {
			if err = json.Unmarshal(raw, &title); err != nil {
				return ResolvedSource{}, errors.New("source reader title must be a string")
			}
		}
		if raw = output["revision"]; raw != nil {
			if err = json.Unmarshal(raw, &providerRevision); err != nil {
				return ResolvedSource{}, errors.New("source reader revision must be a string")
			}
		}
	} else if input.Kind == "url" && input.Content == nil && inspectionProvider(resource) != "" {
		request := input
		request.Resource = resource
		output, e := autoReadProvider(ctx, request, config)
		if e != nil {
			return ResolvedSource{}, e
		}
		content = output.Content
		if title == "" {
			title = output.Title
		}
		providerRevision = output.Revision
	} else if input.Content != nil {
		content = *input.Content
	} else if input.Kind == "file" || input.Kind == "session" {
		resource, err = filepath.Abs(resource)
		if err == nil {
			resource, err = filepath.EvalSymlinks(resource)
		}
		if err != nil {
			return ResolvedSource{}, err
		}
		file, e := os.Open(resource)
		if e != nil {
			return ResolvedSource{}, e
		}
		defer file.Close()
		info, e := file.Stat()
		if e != nil {
			return ResolvedSource{}, e
		}
		if !info.Mode().IsRegular() {
			return ResolvedSource{}, errors.New("source must be a regular file")
		}
		content, err = limitedRead(file, MaxSourceBytes)
		if err != nil {
			return ResolvedSource{}, err
		}
	} else if input.Kind == "url" {
		request, e := http.NewRequestWithContext(ctx, http.MethodGet, resource, nil)
		if e != nil {
			return ResolvedSource{}, e
		}
		client := &http.Client{Timeout: config.CommandTimeout()}
		response, e := client.Do(request)
		if e != nil {
			return ResolvedSource{}, e
		}
		defer response.Body.Close()
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			return ResolvedSource{}, fmt.Errorf("source unavailable: HTTP %d", response.StatusCode)
		}
		content, err = limitedRead(response.Body, MaxSourceBytes)
		if err != nil {
			return ResolvedSource{}, err
		}
		providerRevision = response.Header.Get("ETag")
	} else {
		return ResolvedSource{}, errors.New("note content is required")
	}
	if len(content) > MaxSourceBytes || !utf8.ValidString(content) {
		return ResolvedSource{}, errors.New("source exceeds size limit or is not UTF-8")
	}
	if (input.Kind == "file" || input.Kind == "session") && len(input.Reader) == 0 {
		if path, e := filepath.Abs(resource); e == nil {
			if real, e := filepath.EvalSymlinks(path); e == nil {
				resource = real
			} else if input.Content != nil {
				resource = path
			}
		}
	}
	if title == "" {
		title = resource
	}
	retention := input.Retention
	if retention == "" {
		retention = "reference"
		if input.Kind == "note" {
			retention = "original"
		}
	}
	return ResolvedSource{ID: "src_" + Hash(input.Kind + ":" + resource)[:24], Kind: input.Kind, Resource: resource, Title: title, Content: content, Revision: Hash(content), ProviderRevision: providerRevision, ObservedAt: time.Now().UTC().Format(time.RFC3339Nano), OccurredAt: input.OccurredAt, Retention: retention}, nil
}
func validSourceKind(kind string) bool {
	return kind == "note" || kind == "file" || kind == "url" || kind == "session"
}
