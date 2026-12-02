package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type config struct {
	URL           string `json:"SUPABASE_URL"`
	Key           string `json:"SUPABASE_ANON_KEY"`
	CaptureSecret string `json:"CAPTURE_SECRET"`
}

type session struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	UserID       string `json:"user_id"`
	ExpiresAt    int64  `json:"expires_at"`
}

type client struct {
	config
	dir     string
	http    *http.Client
	mu      sync.Mutex
	session session
	weather weatherStore
}

func readJSON(path string, out any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func newClient(dir string) (*client, error) {
	var cfg config
	if err := readJSON(filepath.Join(dir, "config.json"), &cfg); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read config.json: %w", err)
	}
	if value := os.Getenv("LAKE_SUPABASE_URL"); value != "" {
		cfg.URL = value
	}
	if value := os.Getenv("LAKE_SUPABASE_ANON_KEY"); value != "" {
		cfg.Key = value
	}
	if value := os.Getenv("LAKE_CAPTURE_SECRET"); value != "" {
		cfg.CaptureSecret = value
	}
	cfg.CaptureSecret = strings.TrimSpace(cfg.CaptureSecret)
	cfg.URL = strings.TrimRight(strings.TrimSpace(cfg.URL), "/")
	cfg.Key = strings.TrimSpace(cfg.Key)
	endpoint, err := url.Parse(cfg.URL)
	if err != nil || endpoint.Hostname() == "" || endpoint.User != nil || endpoint.RawQuery != "" || endpoint.Fragment != "" ||
		(endpoint.Scheme != "https" && !(endpoint.Scheme == "http" && (endpoint.Hostname() == "localhost" || endpoint.Hostname() == "127.0.0.1" || endpoint.Hostname() == "::1"))) {
		return nil, errors.New("set SUPABASE_URL to an HTTPS endpoint or a local HTTP endpoint")
	}
	if !publicKey(cfg.Key) {
		return nil, errors.New("set SUPABASE_ANON_KEY to a Supabase anon or publishable key")
	}
	return &client{config: cfg, dir: dir, http: &http.Client{
		Timeout:       20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func publicKey(key string) bool {
	if strings.HasPrefix(key, "sb_publishable_") && len(key) > len("sb_publishable_") {
		return true
	}
	parts := strings.Split(key, ".")
	if len(parts) != 3 {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	var claims struct {
		Role string `json:"role"`
	}
	return json.Unmarshal(payload, &claims) == nil && claims.Role == "anon"
}

func (c *client) saveSession(s session) error {
	if err := os.MkdirAll(c.dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(c.dir, ".session-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	writeErr := json.NewEncoder(file).Encode(s)
	closeErr := file.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return err
	}
	return os.Rename(file.Name(), filepath.Join(c.dir, "session.json"))
}

func (c *client) authenticate(grant string, body map[string]string, userID string) (session, error) {
	var reply struct {
		session
		ExpiresIn int64 `json:"expires_in"`
		User      struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	_, err := c.request(http.MethodPost, "/auth/v1/token?grant_type="+grant, "", "", body, &reply)
	if err != nil {
		return session{}, err
	}
	s := reply.session
	if s.UserID == "" {
		s.UserID = reply.User.ID
	}
	if s.UserID == "" {
		s.UserID = userID
	}
	if s.ExpiresAt == 0 && reply.ExpiresIn > 0 {
		s.ExpiresAt = time.Now().Unix() + reply.ExpiresIn
	}
	if s.AccessToken == "" || s.RefreshToken == "" || s.UserID == "" || s.ExpiresAt <= time.Now().Unix() {
		return session{}, errors.New("Supabase returned an incomplete session")
	}
	return s, c.saveSession(s)
}

func (c *client) token(rejected string) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session.AccessToken != rejected && c.session.AccessToken != "" && c.session.ExpiresAt > time.Now().Unix()+15 {
		return c.session.AccessToken, nil
	}
	// Pick up rotated credentials saved by another lake process.
	var saved session
	if readJSON(filepath.Join(c.dir, "session.json"), &saved) == nil && saved.UserID == c.session.UserID &&
		saved.AccessToken != rejected && saved.AccessToken != "" && saved.ExpiresAt > time.Now().Unix()+15 {
		c.session = saved
		return saved.AccessToken, nil
	}
	if c.session.RefreshToken == "" {
		return "", errors.New("run lake login first")
	}
	next, err := c.authenticate("refresh_token", map[string]string{"refresh_token": c.session.RefreshToken}, c.session.UserID)
	if err != nil {
		return "", fmt.Errorf("refresh session: %w", err)
	}
	c.session = next
	return next.AccessToken, nil
}

func (c *client) request(method, path, token, prefer string, body, out any, headers ...http.Header) (http.Header, error) {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, c.URL+path, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("apikey", c.Key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if strings.HasPrefix(path, "/rest/v1/") {
		req.Header.Set("Accept-Profile", "core")
		req.Header.Set("Content-Profile", "core")
	}
	if prefer != "" {
		req.Header.Set("Prefer", prefer)
	}
	for _, extra := range headers {
		for name, values := range extra {
			req.Header.Del(name)
			for _, value := range values {
				req.Header.Add(name, value)
			}
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		var problem struct {
			Message     string `json:"message"`
			Description string `json:"error_description"`
			Msg         string `json:"msg"`
			Error       string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 16384)).Decode(&problem)
		message := problem.Message
		if message == "" {
			message = problem.Description
		}
		if message == "" {
			message = problem.Msg
		}
		if message == "" {
			message = problem.Error
		}
		return resp.Header, &apiError{resp.StatusCode, message}
	}
	if out != nil {
		return resp.Header, json.NewDecoder(resp.Body).Decode(out)
	}
	_, err = io.Copy(io.Discard, resp.Body)
	return resp.Header, err
}

type apiError struct {
	status  int
	message string
}

func (e *apiError) Error() string {
	if e.message == "" {
		return fmt.Sprintf("Supabase HTTP %d", e.status)
	}
	return fmt.Sprintf("Supabase HTTP %d: %s", e.status, e.message)
}

func (c *client) rest(method, table string, query url.Values, prefer string, body, out any) (http.Header, error) {
	token, err := c.token("")
	if err != nil {
		return nil, err
	}
	var profile http.Header
	if schema, name, ok := strings.Cut(table, "."); ok {
		table = name
		profile = http.Header{"Accept-Profile": {schema}, "Content-Profile": {schema}}
	}
	path := "/rest/v1/" + table + "?" + query.Encode()
	headers, err := c.request(method, path, token, prefer, body, out, profile)
	var problem *apiError
	if errors.As(err, &problem) && problem.status == http.StatusUnauthorized {
		token, err = c.token(token)
		if err != nil {
			return nil, err
		}
		return c.request(method, path, token, prefer, body, out, profile)
	}
	return headers, err
}

func listRows[T any](c *client, table, columns, order string, filters url.Values) ([]T, error) {
	return listRowsWithSoftDelete[T](c, table, columns, order, filters, true)
}

func listRowsWithSoftDelete[T any](c *client, table, columns, order string, filters url.Values, softDelete bool) ([]T, error) {
	if filters == nil {
		filters = url.Values{}
	}
	filters.Set("select", columns)
	filters.Set("order", order)
	if softDelete {
		filters.Set("deleted_at", "is.null")
	} else {
		filters.Del("deleted_at")
	}
	filters.Set("limit", "500")
	var rows []T
	for {
		filters.Set("offset", strconv.Itoa(len(rows)))
		var page []T
		header, err := c.rest(http.MethodGet, table, filters, "", nil, &page)
		if err != nil {
			return nil, err
		}
		rows = append(rows, page...)
		if len(page) == 0 || (len(page) < 500 && header.Get("Content-Range") == "") {
			return rows, nil
		}
		_, total, _ := strings.Cut(header.Get("Content-Range"), "/")
		if count, err := strconv.Atoi(total); err == nil && len(rows) >= count {
			return rows, nil
		}
	}
}

func (c *client) change(table, id string, body map[string]any) error {
	method := http.MethodPost
	query := url.Values{}
	if id != "" {
		method = http.MethodPatch
		query.Set("id", "eq."+id)
		query.Set("deleted_at", "is.null")
	}
	headers, err := c.rest(method, table, query, "return=minimal,count=exact", body, nil)
	if err != nil {
		return err
	}
	if _, total, _ := strings.Cut(headers.Get("Content-Range"), "/"); total == "0" {
		return errors.New("no row changed")
	}
	return nil
}
