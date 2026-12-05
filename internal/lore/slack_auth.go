package lore

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type SlackLoginOptions struct {
	ClientID, WorkspaceURL, CredentialFile, RedirectURL string
	Scopes                                              []string
	OnAuthorize                                         func(string) error
}
type SlackAuthStatus struct {
	Connected    bool     `json:"connected"`
	ClientID     string   `json:"clientID"`
	UserID       string   `json:"userID"`
	TeamID       string   `json:"teamID"`
	WorkspaceURL string   `json:"workspaceURL"`
	Scopes       []string `json:"scopes"`
	ExpiresAt    string   `json:"expiresAt,omitempty"`
	Refreshable  bool     `json:"refreshable"`
}
type slackCredential struct {
	Version           int      `json:"version"`
	ClientID          string   `json:"clientID"`
	UserID            string   `json:"userID"`
	TeamID            string   `json:"teamID"`
	WorkspaceURL      string   `json:"workspaceURL"`
	Scopes            []string `json:"scopes"`
	AccessToken       string   `json:"accessToken"`
	RefreshToken      string   `json:"refreshToken,omitempty"`
	ExpiresAt         string   `json:"expiresAt,omitempty"`
	PendingValidation bool     `json:"pendingValidation,omitempty"`
}
type slackOAuthEndpoints struct{ Authorize, Access, AuthTest string }

var slackAuthEndpoints = slackOAuthEndpoints{Authorize: "https://slack.com/oauth/v2/authorize", Access: "https://slack.com/api/oauth.v2.access", AuthTest: "https://slack.com/api/auth.test"}

var slackOAuthClientID = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)
var slackOAuthID = regexp.MustCompile(`^[A-Z][A-Z0-9]+$`)
var slackReadScopes = map[string]bool{"channels:read": true, "channels:history": true, "groups:read": true, "groups:history": true}

// SlackLogin authorizes a public PKCE client. It requests user channel access
// only and verifies the returned user and workspace before committing secrets.
func SlackLogin(parent context.Context, options SlackLoginOptions) (SlackAuthStatus, error) {
	if !slackOAuthClientID.MatchString(options.ClientID) {
		return SlackAuthStatus{}, errors.New("Slack client ID must have numeric application ID format")
	}
	workspace, err := slackWorkspace(options.WorkspaceURL)
	if err != nil {
		return SlackAuthStatus{}, err
	}
	scopes := options.Scopes
	if len(scopes) == 0 {
		scopes = []string{"channels:read", "channels:history", "groups:read", "groups:history"}
	}
	scopes, err = validateSlackScopes(scopes)
	if err != nil {
		return SlackAuthStatus{}, err
	}
	if err = checkSlackCredentialPath(options.CredentialFile, true); err != nil {
		return SlackAuthStatus{}, err
	}
	redirect := options.RedirectURL
	if redirect == "" {
		redirect = "http://localhost:8765/slack/callback"
	}
	callback, err := slackCallbackURL(redirect)
	if err != nil {
		return SlackAuthStatus{}, err
	}
	if options.OnAuthorize == nil {
		return SlackAuthStatus{}, errors.New("Slack authorization requires an OnAuthorize handler")
	}
	state, err := slackRandomSecret()
	if err != nil {
		return SlackAuthStatus{}, err
	}
	verifier, err := slackRandomSecret()
	if err != nil {
		return SlackAuthStatus{}, err
	}
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])
	authorize, err := url.Parse(slackAuthEndpoints.Authorize)
	if err != nil {
		return SlackAuthStatus{}, errors.New("invalid Slack authorization endpoint")
	}
	query := authorize.Query()
	query.Set("client_id", options.ClientID)
	query.Set("scope", "")
	query.Set("user_scope", strings.Join(scopes, ","))
	query.Set("redirect_uri", redirect)
	query.Set("state", state)
	query.Set("code_challenge", challenge)
	query.Set("code_challenge_method", "S256")
	authorize.RawQuery = query.Encode()
	listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", callback.Port()))
	if err != nil {
		return SlackAuthStatus{}, errors.New("cannot listen on Slack localhost callback port")
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	defer cancel()
	type result struct {
		code string
		err  error
	}
	completed := make(chan result, 1)
	var once sync.Once
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'")
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "GET required", 405)
			return
		}
		if !strings.EqualFold(r.Host, callback.Host) || r.URL.EscapedPath() != callback.EscapedPath() {
			http.NotFound(w, r)
			return
		}
		q, e := url.ParseQuery(r.URL.RawQuery)
		if e != nil || len(r.URL.RawQuery) > 8192 || len(q["state"]) != 1 || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 {
			http.Error(w, "Invalid authorization state", 400)
			return
		}
		if len(q["error"]) == 1 {
			once.Do(func() { completed <- result{err: errors.New("Slack authorization was declined")} })
			fmt.Fprint(w, "Slack authorization was declined. Return to the terminal.")
			return
		}
		if len(q["code"]) != 1 || q.Get("code") == "" || len(q.Get("code")) > 4096 {
			http.Error(w, "Missing authorization code", 400)
			return
		}
		accepted := false
		once.Do(func() { completed <- result{code: q.Get("code")}; accepted = true })
		if !accepted {
			http.Error(w, "Authorization already received", 409)
			return
		}
		fmt.Fprint(w, "Slack authorization received. Return to the terminal.")
	})
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 5 * time.Second, MaxHeaderBytes: 8192}
	defer server.Close()
	serveErrors := make(chan error, 1)
	go func() { serveErrors <- server.Serve(listener) }()
	if err = options.OnAuthorize(authorize.String()); err != nil {
		return SlackAuthStatus{}, errors.New("could not open Slack authorization URL")
	}
	var auth result
	select {
	case <-ctx.Done():
		return SlackAuthStatus{}, fmt.Errorf("Slack authorization did not complete: %w", ctx.Err())
	case <-serveErrors:
		return SlackAuthStatus{}, errors.New("Slack callback listener stopped")
	case auth = <-completed:
	}
	if auth.err != nil {
		return SlackAuthStatus{}, auth.err
	}
	response, err := slackOAuthRequest(ctx, url.Values{"client_id": {options.ClientID}, "code": {auth.code}, "code_verifier": {verifier}, "redirect_uri": {redirect}, "grant_type": {"authorization_code"}})
	if err != nil {
		return SlackAuthStatus{}, err
	}
	if response.AccessToken != "" || response.TokenType == "bot" || response.AuthedUser.TokenType != "user" || response.AuthedUser.ID == "" {
		return SlackAuthStatus{}, errors.New("Slack authorization must return only a user token")
	}
	token := response.AuthedUser
	granted, err := validateSlackGrantedScopes(strings.Split(token.Scope, ","))
	if err != nil {
		return SlackAuthStatus{}, err
	}
	for _, scope := range scopes {
		if !containsSlackScope(granted, scope) {
			return SlackAuthStatus{}, errors.New("Slack did not grant all requested channel scopes")
		}
	}
	credential := slackCredential{Version: 1, ClientID: options.ClientID, UserID: token.ID, TeamID: response.Team.ID, WorkspaceURL: workspace, Scopes: granted, AccessToken: token.AccessToken, RefreshToken: token.RefreshToken}
	credential.ExpiresAt, err = slackExpiry(token.ExpiresIn)
	if err != nil {
		return SlackAuthStatus{}, err
	}
	if err = validateSlackIdentity(ctx, credential); err != nil {
		return SlackAuthStatus{}, err
	}
	err = withSlackCredentialLock(ctx, options.CredentialFile, func() error {
		// Durable source descriptors bind to this credential path. Reauthorizing
		// may rotate secrets, but must never silently select another account.
		if _, err := os.Lstat(options.CredentialFile); err == nil {
			previous, err := readSlackCredential(options.CredentialFile)
			if err != nil {
				return err
			}
			if previous.TeamID != credential.TeamID || previous.UserID != credential.UserID || previous.WorkspaceURL != credential.WorkspaceURL {
				return errors.New("Slack credential account cannot change; use a separate credential file")
			}
		} else if !os.IsNotExist(err) {
			return errors.New("cannot inspect existing Slack credential")
		}
		return writeSlackCredential(options.CredentialFile, credential)
	})
	if err != nil {
		return SlackAuthStatus{}, err
	}
	return slackCredentialStatus(credential), nil
}

func slackCallbackURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Hostname() != "localhost" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "/slack/callback" || u.RawPath != "" {
		return nil, errors.New("Slack redirect must be http://localhost:PORT/slack/callback")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.New("Slack callback requires a fixed localhost port")
	}
	return u, nil
}
func slackRandomSecret() (string, error) {
	body := make([]byte, 32)
	if _, err := rand.Read(body); err != nil {
		return "", errors.New("cannot generate Slack authorization secret")
	}
	return base64.RawURLEncoding.EncodeToString(body), nil
}
func containsSlackScope(scopes []string, scope string) bool {
	for _, s := range scopes {
		if s == scope {
			return true
		}
	}
	return false
}
func validateSlackScopes(scopes []string) ([]string, error) {
	result := []string{}
	for _, scope := range scopes {
		if !slackReadScopes[scope] {
			return nil, errors.New("Slack authorization permits only public/private channel read and history scopes")
		}
		if !containsSlackScope(result, scope) {
			result = append(result, scope)
		}
	}
	if len(result) == 0 {
		return nil, errors.New("Slack authorization requires channel scopes")
	}
	sort.Strings(result)
	return result, nil
}

// Slack may include identify implicitly in a user-token grant, including on
// refresh. It is authentication metadata, never an additional requested scope.
// All other granted scopes must remain channel reads, with at least one present.
func validateSlackGrantedScopes(scopes []string) ([]string, error) {
	channelScopes := []string{}
	identity := false
	for _, scope := range scopes {
		if scope == "identify" {
			identity = true
		} else {
			channelScopes = append(channelScopes, scope)
		}
	}
	granted, err := validateSlackScopes(channelScopes)
	if err != nil {
		return nil, err
	}
	if identity {
		granted = append(granted, "identify")
		sort.Strings(granted)
	}
	return granted, nil
}
func slackExpiry(seconds int64) (string, error) {
	if seconds < 0 || seconds > 366*24*3600 {
		return "", errors.New("invalid Slack access token expiry")
	}
	if seconds == 0 {
		return "", nil
	}
	return time.Now().UTC().Add(time.Duration(seconds) * time.Second).Format(time.RFC3339), nil
}

type slackOAuthToken struct {
	ID           string `json:"id"`
	TokenType    string `json:"token_type"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
	ExpiresIn    int64  `json:"expires_in"`
}
type slackOAuthResponse struct {
	OK bool `json:"ok"`
	slackOAuthToken
	AuthedUser slackOAuthToken `json:"authed_user"`
	Team       struct {
		ID string `json:"id"`
	} `json:"team"`
}

func slackAuthHTTP(ctx context.Context, endpoint string, form url.Values, token string, out any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return errors.New("cannot construct Slack authentication request")
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("Slack authentication redirects are not allowed")
	}}
	response, err := client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("Slack authentication network request failed")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("Slack authentication returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 65537))
	if err != nil || len(body) > 65536 {
		return errors.New("Slack authentication response exceeds bounds or is unreadable")
	}
	if json.Unmarshal(body, out) != nil {
		return errors.New("Slack authentication returned invalid JSON")
	}
	return nil
}
func slackOAuthRequest(ctx context.Context, form url.Values) (slackOAuthResponse, error) {
	var out slackOAuthResponse
	if err := slackAuthHTTP(ctx, slackAuthEndpoints.Access, form, "", &out); err != nil {
		return out, err
	}
	if !out.OK {
		return out, errors.New("Slack OAuth token exchange failed; authorize again if refresh credentials expired")
	}
	return out, nil
}
func validateSlackIdentity(ctx context.Context, credential slackCredential) error {
	if credential.AccessToken == "" || !slackOAuthID.MatchString(credential.UserID) || !slackOAuthID.MatchString(credential.TeamID) {
		return errors.New("Slack returned incomplete user identity")
	}
	var result struct {
		OK     bool   `json:"ok"`
		URL    string `json:"url"`
		UserID string `json:"user_id"`
		TeamID string `json:"team_id"`
		BotID  string `json:"bot_id"`
	}
	if err := slackAuthHTTP(ctx, slackAuthEndpoints.AuthTest, url.Values{}, credential.AccessToken, &result); err != nil {
		return err
	}
	workspace, err := slackWorkspace(result.URL)
	if !result.OK || result.BotID != "" || err != nil || workspace != credential.WorkspaceURL || result.TeamID != credential.TeamID || result.UserID != credential.UserID {
		return errors.New("Slack token identity does not match the requested workspace and user")
	}
	return nil
}

// SlackCredentialToken serializes rotating refreshes across processes. A new
// refresh token is durably committed before the access token reaches any reader.
func SlackCredentialToken(ctx context.Context, path, expectedWorkspace string) (string, error) {
	workspace, err := slackWorkspace(expectedWorkspace)
	if err != nil {
		return "", err
	}
	token := ""
	err = withSlackCredentialLock(ctx, path, func() error {
		credential, err := readSlackCredential(path)
		if err != nil {
			return err
		}
		if credential.WorkspaceURL != workspace {
			return errors.New("Slack credential belongs to a different workspace")
		}
		if credential.PendingValidation {
			if err := validateSlackIdentity(ctx, credential); err != nil {
				return err
			}
			credential.PendingValidation = false
			if err := writeSlackCredential(path, credential); err != nil {
				return err
			}
		}
		if credential.ExpiresAt == "" {
			token = credential.AccessToken
			return nil
		}
		expiry, _ := time.Parse(time.RFC3339, credential.ExpiresAt)
		if time.Until(expiry) > 60*time.Second {
			token = credential.AccessToken
			return nil
		}
		if credential.RefreshToken == "" {
			return errors.New("Slack access token expired; authorize again")
		}
		response, err := slackOAuthRequest(ctx, url.Values{"client_id": {credential.ClientID}, "grant_type": {"refresh_token"}, "refresh_token": {credential.RefreshToken}})
		if err != nil {
			return err
		}
		next := response.slackOAuthToken
		if response.AuthedUser.AccessToken != "" {
			next = response.AuthedUser
		}
		if next.TokenType != "user" || next.AccessToken == "" || next.RefreshToken == "" || next.ExpiresIn <= 0 {
			return errors.New("Slack refresh did not return rotating user credentials")
		}
		if next.ID != "" && next.ID != credential.UserID || response.Team.ID != "" && response.Team.ID != credential.TeamID {
			return errors.New("Slack refresh returned a different identity")
		}
		if next.Scope != "" {
			credential.Scopes, err = validateSlackGrantedScopes(strings.Split(next.Scope, ","))
			if err != nil {
				return err
			}
		}
		credential.AccessToken = next.AccessToken
		credential.RefreshToken = next.RefreshToken
		credential.ExpiresAt, err = slackExpiry(next.ExpiresIn)
		if err != nil {
			return err
		}
		// Slack invalidates the old refresh token during rotation. Persist its
		// replacement before any further network operation can fail. Readers
		// cannot expose this access token until identity validation completes.
		credential.PendingValidation = true
		if err = writeSlackCredential(path, credential); err != nil {
			return err
		}
		if err = validateSlackIdentity(ctx, credential); err != nil {
			return err
		}
		credential.PendingValidation = false
		if err = writeSlackCredential(path, credential); err != nil {
			return err
		}
		token = credential.AccessToken
		return nil
	})
	return token, err
}

// InspectSlackCredential returns only non-secret metadata, without networking.
func InspectSlackCredential(path string) (SlackAuthStatus, error) {
	credential, err := readSlackCredential(path)
	if err != nil {
		return SlackAuthStatus{}, err
	}
	return slackCredentialStatus(credential), nil
}
func slackCredentialStatus(c slackCredential) SlackAuthStatus {
	connected := true
	if c.ExpiresAt != "" {
		expiry, _ := time.Parse(time.RFC3339, c.ExpiresAt)
		connected = time.Now().Before(expiry) || c.RefreshToken != ""
	}
	return SlackAuthStatus{Connected: connected && !c.PendingValidation, ClientID: c.ClientID, UserID: c.UserID, TeamID: c.TeamID, WorkspaceURL: c.WorkspaceURL, Scopes: append([]string{}, c.Scopes...), ExpiresAt: c.ExpiresAt, Refreshable: c.RefreshToken != ""}
}

func checkSlackCredentialPath(path string, create bool) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("Slack credential file requires a clean absolute path")
	}
	parts := strings.Split(strings.TrimPrefix(path, string(filepath.Separator)), string(filepath.Separator))
	current := string(filepath.Separator)
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		last := i == len(parts)-1
		if os.IsNotExist(err) {
			if !create {
				return errors.New("Slack credential file does not exist")
			}
			if last {
				return nil
			}
			if err = os.Mkdir(current, 0700); err != nil && !os.IsExist(err) {
				return errors.New("cannot create private Slack credential directory")
			}
			info, err = os.Lstat(current)
		}
		if err != nil {
			return errors.New("cannot inspect Slack credential path")
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("Slack credential path must not contain symlinks")
		}
		if last {
			if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
				return errors.New("Slack credential file must be a private regular file")
			}
		} else if !info.IsDir() {
			return errors.New("Slack credential parent is not a directory")
		}
		if i == len(parts)-2 && info.Mode().Perm()&0077 != 0 {
			return errors.New("Slack credential directory must have mode 0700")
		}
	}
	return nil
}
func readSlackCredential(path string) (slackCredential, error) {
	var credential slackCredential
	if err := checkSlackCredentialPath(path, false); err != nil {
		return credential, err
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return credential, errors.New("cannot open Slack credential file")
	}
	file := os.NewFile(uintptr(fd), path)
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, 65537))
	if err != nil || len(body) > 65536 {
		return credential, errors.New("Slack credential file exceeds bounds or is unreadable")
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&credential) != nil {
		return credential, errors.New("invalid Slack credential file")
	}
	var trailing any
	if decoder.Decode(&trailing) != io.EOF {
		return credential, errors.New("invalid Slack credential file")
	}
	if credential.Version != 1 || !slackOAuthClientID.MatchString(credential.ClientID) || !slackOAuthID.MatchString(credential.TeamID) || !slackOAuthID.MatchString(credential.UserID) || credential.AccessToken == "" {
		return credential, errors.New("incomplete Slack credential file")
	}
	workspace, err := slackWorkspace(credential.WorkspaceURL)
	if err != nil || workspace != credential.WorkspaceURL {
		return credential, errors.New("invalid Slack credential workspace")
	}
	if _, err = validateSlackGrantedScopes(credential.Scopes); err != nil {
		return credential, err
	}
	if credential.ExpiresAt != "" {
		if _, err = time.Parse(time.RFC3339, credential.ExpiresAt); err != nil {
			return credential, errors.New("invalid Slack credential expiry")
		}
	}
	return credential, nil
}
func writeSlackCredential(path string, credential slackCredential) error {
	if err := checkSlackCredentialPath(path, true); err != nil {
		return err
	}
	body, err := json.MarshalIndent(credential, "", "  ")
	if err != nil {
		return errors.New("cannot encode Slack credential")
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".slack-credential-*")
	if err != nil {
		return errors.New("cannot stage Slack credential")
	}
	name := file.Name()
	defer os.Remove(name)
	if err = file.Chmod(0600); err == nil {
		_, err = file.Write(append(body, '\n'))
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return errors.New("cannot persist Slack credential")
	}
	if err = checkSlackCredentialPath(path, true); err != nil {
		return err
	}
	if err = os.Rename(name, path); err != nil {
		return errors.New("cannot replace Slack credential")
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return errors.New("cannot synchronize Slack credential directory")
	}
	defer dir.Close()
	if err = dir.Sync(); err != nil {
		return errors.New("cannot synchronize Slack credential directory")
	}
	return nil
}
func withSlackCredentialLock(ctx context.Context, path string, fn func() error) error {
	if err := checkSlackCredentialPath(path, true); err != nil {
		return err
	}
	lockPath := path + ".lock"
	fd, err := syscall.Open(lockPath, syscall.O_CREAT|syscall.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return errors.New("cannot open Slack credential lock")
	}
	lock := os.NewFile(uintptr(fd), lockPath)
	defer lock.Close()
	info, err := lock.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		return errors.New("Slack credential lock must be private and regular")
	}
	for {
		err = syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EAGAIN {
			return errors.New("cannot acquire Slack credential lock")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
	defer syscall.Flock(fd, syscall.LOCK_UN)
	if err = ctx.Err(); err != nil {
		return err
	}
	return fn()
}
