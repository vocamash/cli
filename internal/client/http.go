package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	origin   = "https://vocamash.com"
	agentAPI = "/api/agent/v1"
	maxBody  = 8 << 20
)

func httpClient() *http.Client {
	return &http.Client{
		Timeout: 3 * time.Minute,
		// A bearer token and uploaded materials are only for the official origin.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type apiError struct {
	status     int
	code       string
	required   []string
	retryAfter time.Duration
}

// Retry-After is either a delay in seconds or an HTTP date. Even if the
// server's clock is behind ours, avoid a tight retry loop.
func retryDelay(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
		return max(time.Second, time.Duration(seconds)*time.Second)
	}
	if when, err := http.ParseTime(value); err == nil {
		return max(time.Second, when.Sub(now))
	}
	return 0
}

func (e *apiError) Error() string {
	if e.code == "invalid_upload_token" {
		return "upload credential expired or invalid, check the job status"
	}
	if e.status == http.StatusUnauthorized {
		return "authorization expired or invalid; run vcm auth login or update VCM_TOKEN"
	}
	msg := fmt.Sprintf("Vocamash returned HTTP %d (%s)", e.status, e.code)
	if len(e.required) > 0 {
		msg += ". Required scopes: " + strings.Join(e.required, " ")
	}
	return msg
}

var scopeName = regexp.MustCompile(`^[a-z]{1,24}:(read|write|analyze)$`)
var identifier = regexp.MustCompile(`^[a-z][a-z0-9_]{0,95}$`)

func readBounded(r io.Reader, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("size exceeds %d bytes", max)
	}
	return data, nil
}

func (c *command) request(ctx context.Context, method, path, token, contentType string, body []byte, interactive bool) (json.RawMessage, error) {
	if len(body) > maxBody {
		return nil, errors.New("encoded request exceeds 8 MiB")
	}
	req, err := http.NewRequestWithContext(ctx, method, origin+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "vcm/"+c.version)
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if interactive {
		req.Header.Set("X-Vocamash-Assessment", "interactive")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := readBounded(resp.Body, 32<<20)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || method == http.MethodPut && resp.StatusCode != http.StatusAccepted {
		// Never echo a raw response body or login material in diagnostics.
		var failure struct {
			Code     string
			Required []string
			Error    string
			Detail   struct{ Code string }
		}
		_ = json.Unmarshal(data, &failure)
		code := "request_failed"
		for _, candidate := range []string{failure.Code, failure.Error, failure.Detail.Code} {
			if identifier.MatchString(candidate) && !strings.HasPrefix(candidate, "vcm_") {
				code = candidate
				break
			}
		}
		problem := &apiError{status: resp.StatusCode, code: code}
		if resp.StatusCode == http.StatusTooManyRequests {
			problem.retryAfter = retryDelay(resp.Header.Get("Retry-After"), time.Now())
		}
		if code == "insufficient_scope" {
			for _, scope := range failure.Required {
				if scopeName.MatchString(scope) {
					problem.required = append(problem.required, scope)
				}
			}
		}
		return nil, problem
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 || data[0] != '{' || !json.Valid(data) {
		return nil, errors.New("invalid JSON response from Vocamash")
	}
	return data, nil
}

// These tools change persisted state or claim a review. Supplying a key on
// the command line also supports future tools before this client is upgraded.
func needsKey(name string) bool {
	switch name {
	case "capture_vocabulary", "record_encounters", "archive_vocabulary",
		"save_study_plan", "save_time_zone", "get_review_queue", "submit_review",
		"undo_review", "record_learning_observation", "start_assessment",
		"resume_assessment", "pause_assessment", "abandon_assessment",
		"submit_assessment_answer", "analyze_content", "create_content_upload", "analyze_media",
		"update_vocabulary", "transfer_plan_words", "release_review", "record_practice", "reset_review":
		return true
	}
	return false
}

func operationKey() (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(random[:]), nil
}

func (c *command) invoke(ctx context.Context, token, name string, args object, key string, interactive bool) (json.RawMessage, error) {
	if !identifier.MatchString(name) {
		return nil, errors.New("invalid tool name")
	}
	supplied, ok := args["idempotency_key"]
	if ok && key != "" && supplied != key {
		return nil, errors.New("conflicting idempotency keys")
	}
	generated := false
	if !ok && key == "" && needsKey(name) {
		var err error
		key, err = operationKey()
		if err != nil {
			return nil, err
		}
		generated = true
	}
	if key != "" {
		args["idempotency_key"] = key
	}
	if value, ok := args["idempotency_key"]; ok {
		k, _ := value.(string)
		if strings.TrimSpace(k) == "" || utf8.RuneCountInString(k) > 128 || strings.ContainsRune(k, 0) {
			return nil, errors.New("an idempotency key must be 1 to 128 characters")
		}
	}
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(args); err != nil {
		return nil, err
	}
	data, err := c.request(ctx, http.MethodPost, agentAPI+"/tools/"+name, token, "application/json", body.Bytes(), interactive)
	if err != nil && generated && !interactive {
		fmt.Fprintf(c.errOut, "To retry this exact request, use --idempotency-key %s\n", key)
	}
	return data, err
}
