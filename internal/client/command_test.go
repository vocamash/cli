package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vocamash/cli/skills/vocamash"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func reply(status int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
}

func harness(t *testing.T, handler transport) (*command, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "APPDATA", "XDG_CONFIG_HOME"} {
		t.Setenv(name, dir)
	}
	t.Setenv("VCM_TOKEN", "vcm_cli_sample")
	t.Setenv("VCM_BASE_URL", "https://unrelated.invalid")
	var out, diagnostics bytes.Buffer
	client := httpClient()
	client.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.URL.Host != "vocamash.com" || r.URL.User != nil {
			t.Fatal("request outside official origin")
		}
		if handler == nil {
			t.Fatalf("unexpected network access to %s", r.URL.Path)
		}
		return handler(r)
	})
	return &command{version: "test", in: strings.NewReader(""), out: &out, errOut: &diagnostics, http: client,
		sleep: func(context.Context, time.Duration) error { return nil }}, &out, &diagnostics
}

func execute(t *testing.T, c *command, args ...string) {
	t.Helper()
	if err := c.run(t.Context(), args); err != nil {
		t.Fatalf("vcm %v: %v", args, err)
	}
}

func readObject(t *testing.T, r *http.Request) object {
	t.Helper()
	var data object
	if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&data) != nil {
		t.Fatalf("invalid request to %s", r.URL.Path)
	}
	return data
}

func TestDeviceLoginStatusLogout(t *testing.T) {
	var polls, waits int
	c, out, diag := harness(t, func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.Path, "/api/cli/") && r.Header.Get("Authorization") != "" {
			t.Fatal("device requests must be unauthenticated")
		}
		switch r.URL.Path {
		case "/api/cli/login":
			if len(readObject(t, r)) != 0 {
				t.Fatal("expected empty object")
			}
			return reply(200, `{"user_code":"CODE1234","device_code":"private_device_secret","verification_url":"https://vocamash.com/connect?request=test","interval":3,"expires_in":600}`)
		case "/api/cli/poll":
			if r.Method != "POST" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || r.FormValue("device_code") != "private_device_secret" {
				t.Fatal("invalid device poll")
			}
			polls++
			if polls == 1 {
				return reply(400, `{"error":"authorization_pending"}`)
			}
			return reply(200, `{"access_token":"vcm_cli_secret","expires_in":1000}`)
		case agentAPI + "/me":
			if r.Header.Get("Authorization") != "Bearer vcm_cli_secret" {
				t.Fatal("did not load local token")
			}
			if r.Method == "GET" {
				return reply(200, `{"id":"abc","kind":"cli","scopes":["dictionary:read"],"access_token":"vcm_cli_secret"}`)
			}
			if r.Method == "DELETE" {
				return reply(200, `{"revoked":true}`)
			}
		}
		t.Fatal("unexpected login request")
		return nil, nil
	})
	t.Setenv("VCM_TOKEN", "")
	c.sleep = func(ctx context.Context, d time.Duration) error {
		if _, ok := ctx.Deadline(); !ok || d != 3*time.Second {
			t.Fatal("device expiry or interval ignored")
		}
		waits++
		return nil
	}
	execute(t, c, "auth", "login", "--json")
	if waits != 2 || polls != 2 || !strings.Contains(diag.String(), "CODE1234") || !strings.Contains(diag.String(), "https://vocamash.com/connect?request=test") {
		t.Fatal("device flow incomplete")
	}
	path, err := tokenPath()
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(path); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0600 {
		t.Fatal("credential file not private")
	}
	execute(t, c, "auth", "status")
	execute(t, c, "auth", "logout")
	if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("expected local credential removal")
	}
	if strings.Contains(diag.String()+out.String(), "secret") {
		t.Fatal("device or bearer token disclosed")
	}
}

func TestAuthIsolation(t *testing.T) {
	c, _, diag := harness(t, func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/cli/login" {
			return reply(200, `{"user_code":"CODE1234","device_code":"hidden","verification_url":"https://vocamash.com.example.com/connect?request=test","interval":3,"expires_in":600}`)
		}
		if r.Header.Get("Authorization") != "Bearer vcm_cli_sample" || r.Method != "DELETE" {
			t.Fatal("wrong token revoked")
		}
		return reply(200, `{"revoked":true}`)
	})
	if err := saveToken("vcm_cli_local"); err != nil {
		t.Fatal(err)
	}
	execute(t, c, "auth", "logout")
	t.Setenv("VCM_TOKEN", "")
	token, path, err := credential()
	if err != nil || token != "vcm_cli_local" {
		t.Fatal("environment logout altered a different credential")
	}
	if err = c.run(t.Context(), []string{"auth", "login"}); err == nil || strings.Contains(diag.String(), "example.com") {
		t.Fatal("untrusted device origin accepted")
	}
	if runtime.GOOS != "windows" {
		if err = os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
		if _, _, err = credential(); err == nil {
			t.Fatal("accepted public token file")
		}
		if err = os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err = os.Symlink(path+".other", path); err != nil {
			t.Fatal(err)
		}
		if _, _, err = credential(); err == nil {
			t.Fatal("accepted credential symlink")
		}
	}
}

func TestRedirectsAndTools(t *testing.T) {
	calls := 0
	c, out, diag := harness(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || r.URL.Path != agentAPI+"/tools" || r.Header.Get("Authorization") != "Bearer vcm_cli_sample" {
			t.Fatal("invalid tools request")
		}
		if calls == 1 {
			return reply(200, `{"tools":[]}`)
		}
		resp, _ := reply(307, "vcm_cli_sample")
		resp.Header.Set("Location", "https://sub.vocamash.com/leak")
		return resp, nil
	})
	execute(t, c, "--json", "tools")
	if out.String() != "{\"tools\":[]}\n" {
		t.Fatal("not compact JSON")
	}
	err := c.run(t.Context(), []string{"tools"})
	if err == nil || calls != 2 || strings.Contains(err.Error()+diag.String(), "vcm_cli_sample") {
		t.Fatal("redirect or error leaked credential")
	}
}

func TestToolAliases(t *testing.T) {
	for _, test := range []struct {
		argv              []string
		input, name, want string
		write             bool
	}{
		{[]string{"context", "--json", "--available-minutes=10"}, "", "get_learning_context", `{"available_minutes":10}`, false},
		{[]string{"progress", "--days", "30"}, "", "get_learning_progress", `{"days":30}`, false},
		{[]string{"memory", "list", "--category", "goal"}, "", "get_learning_memory", `{"category":"goal"}`, false},
		{[]string{"plan", "list", "--limit", "4"}, "", "get_study_plan", `{"limit":4}`, false},
		{[]string{"lookup", "-"}, " catch up \n\napply\r\n", "lookup_words", `{"words":["catch up","apply"]}`, false},
		{[]string{"lookup", "run", "--detail", "brief", "--pos", "verb", "--kind", "word, phrasal_verb", "--transitivity", "transitive", "--rank-by", "relevance", "--context", "-"}, "She runs a shop.\n", "lookup_words", `{"words":["run"],"detail":"brief","pos":["verb"],"kind":["word","phrasal_verb"],"transitivity":["transitive"],"rank_by":"relevance","context":"She runs a shop."}`, false},
		{[]string{"lookup", "-", "--detail=identity"}, "bank\ntake off\n", "lookup_words", `{"words":["bank","take off"],"detail":"identity"}`, false},
		{[]string{"lookup", "bank", "--detail", "detailed", "--sense-ids", "20cb5930-d395-4a71-8169-aa886df62327", "--fields", "definition, examples,grammar,forms", "--example-limit", "0"}, "", "lookup_words", `{"words":["bank"],"detail":"detailed","sense_ids":["20cb5930-d395-4a71-8169-aa886df62327"],"fields":["definition","examples","grammar","forms"],"example_limit":0}`, false},
		{[]string{"lookup", "--rank-by=dictionary", "set", "--detail", "full", "--sense-limit", "100", "--cursor", "AAAAAzAxMjM0NTY3ODlhYmNkZWY"}, "", "lookup_words", `{"words":["set"],"detail":"full","rank_by":"dictionary","sense_limit":100,"cursor":"AAAAAzAxMjM0NTY3ODlhYmNkZWY"}`, false},
		{[]string{"vocab", "add", "apply", "catch up", "--no-schedule"}, "", "capture_vocabulary", `{"words":["apply","catch up"],"schedule":false}`, true},
		{[]string{"vocab", "profile", "word"}, "", "get_word_profile", `{"word":"word"}`, false},
		{[]string{"vocab", "list", "--status", "saved", "--offset", "4"}, "", "search_vocabulary", `{"status":"saved","offset":4}`, false},
		{[]string{"review", "due", "--limit", "5", "--take-over", "--due-only"}, "", "get_review_queue", `{"limit":5,"take_over":true,"due_only":true}`, true},
		{[]string{"review", "submit", "id", "hard", "--state-version", "7", "--assistance", "hint"}, "", "submit_review", `{"attempt_id":"id","rating":"hard","rating_source":"learner_explicit","state_version":7,"assistance":"hint"}`, true},
		{[]string{"review", "undo", "id"}, "", "undo_review", `{"review_id":"id"}`, true},
		{[]string{"lens", "text", "-"}, "hello", "analyze_text", `{"text":"hello"}`, false},
		{[]string{"lens", "analyze", "-", "--format", "vtt", "--title", "source"}, "WEBVTT", "analyze_content", `{"format":"vtt","title":"source","text":"WEBVTT"}`, true},
		{[]string{"lens", "sources", "--query", "Alice"}, "", "search_content_sources", `{"query":"Alice"}`, false},
		{[]string{"lens", "candidates", "id"}, "", "get_learning_candidates", `{"source_id":"id"}`, false},
		{[]string{"lens", "report", "id"}, "", "get_analysis", `{"source_id":"id"}`, false},
		{[]string{"call", "get_vocabulary_estimate"}, "", "get_vocabulary_estimate", `{}`, false},
		{[]string{"call", "save_time_zone", "-"}, `{"time_zone":"Asia/Shanghai"}`, "save_time_zone", `{"time_zone":"Asia/Shanghai"}`, true},
		{[]string{"call", "start_assessment"}, "", "start_assessment", `{}`, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			called := false
			c, out, _ := harness(t, func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != agentAPI+"/tools/"+test.name || r.Header.Get("Authorization") != "Bearer vcm_cli_sample" || r.Header.Get("X-Vocamash-Assessment") != "" {
					t.Fatalf("wrong request: %s", r.URL.Path)
				}
				args := readObject(t, r)
				key, _ := args["idempotency_key"].(string)
				if (key != "") != test.write {
					t.Fatalf("incorrect idempotency key for %s", test.name)
				}
				delete(args, "idempotency_key")
				var want object
				if json.Unmarshal([]byte(test.want), &want) != nil || !reflect.DeepEqual(args, want) {
					t.Fatalf("got %v, expected %s", args, test.want)
				}
				called = true
				return reply(200, `{"ok":true}`)
			})
			c.in = strings.NewReader(test.input)
			execute(t, c, test.argv...)
			if !called || !json.Valid(out.Bytes()) {
				t.Fatal("expected JSON output")
			}
		})
	}
}

func TestRetryUsesSameKey(t *testing.T) {
	var key string
	c, _, diag := harness(t, func(r *http.Request) (*http.Response, error) {
		sent, _ := readObject(t, r)["idempotency_key"].(string)
		if key == "" {
			key = sent
			return reply(503, `{"code":"operation_failed"}`)
		}
		if sent != key {
			t.Fatal("idempotency key changed")
		}
		return reply(200, "{}")
	})
	if err := c.run(t.Context(), []string{"review", "due"}); err == nil || key == "" || !strings.Contains(diag.String(), "--idempotency-key "+key) {
		t.Fatal("retry key unavailable")
	}
	execute(t, c, "review", "due", "--idempotency-key", key)
	execute(t, c, "call", "get_review_queue", `{"idempotency_key":"`+key+`"}`)
}

func TestInvalidInputMakesNoRequest(t *testing.T) {
	c, _, _ := harness(t, nil)
	for _, args := range [][]string{
		{"call", "../../me"}, {"call", "bad?key=x"}, {"call", "lookup_words", "[]"}, {"call", "lookup_words", "{}{}"},
		{"call", "archive_vocabulary", `{"idempotency_key":"first"}`, "--idempotency-key", "other"},
		{"context", "--bogus", "1"}, {"review", "due", "--limit", "x"}, {"lookup"}, {"assess"},
		{"lens", "analyze", "https://example.org/file.mp4"},
		{"lookup", "go", "--detail", "verbose"}, {"lookup", "go", "--rank-by", "guess"},
		{"lookup", "go", "--sense-limit", "0"}, {"lookup", "go", "--sense-limit", "101"},
		{"lookup", "go", "--example-limit", "-1"}, {"lookup", "go", "--example-limit", "3.5"},
		{"lookup", "go", "--example-limit", "11"}, {"lookup", "go", "--fields", "definition,,grammar"},
		{"lookup", "go", "--detail", "identity", "--fields", "examples"},
		{"lookup", "go", "--detail", "identity", "--sense-limit", "1"},
		{"lookup", "go", "--detail", "identity", "--context", "go home"},
		{"lookup", "go", "up", "--cursor", "next"}, {"lookup", "go", "up", "--sense-ids", "id"},
		{"lookup", "go", "--context", strings.Repeat("海", 1025)}, {"lookup", "go", "--context", "-"},
		{"lookup", "go", "--sense-offset", "2"}, {"lookup", "go", "--include-examples", "false"},
	} {
		if err := c.run(t.Context(), args); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	c.in = bytes.NewReader(make([]byte, (5<<20)+1))
	if err := c.run(t.Context(), []string{"lens", "analyze", "-", "--format", "docx"}); err == nil {
		t.Fatal("accepted oversized document")
	}
}

func TestSkillAndFiles(t *testing.T) {
	c, _, _ := harness(t, nil)
	root := t.TempDir()
	args := []string{"skill", "install", "--dir", root}
	execute(t, c, args...)
	execute(t, c, args...)
	path := filepath.Join(root, "vocamash", "SKILL.md")
	if data, err := os.ReadFile(path); err != nil || !bytes.Equal(data, vocamash.Skill) {
		t.Fatal("missing skill")
	}
	if err := os.WriteFile(path, []byte("local edit"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := c.run(t.Context(), args); err == nil {
		t.Fatal("overwrote local skill")
	}
	execute(t, c, append(args, "--force")...)
	execute(t, c, "skill", "install")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(home, ".agents", "skills", "vocamash", "SKILL.md")); err != nil || !bytes.Equal(data, vocamash.Skill) {
		t.Fatal("default skill install failed")
	}
	for _, ext := range []string{"srt", "vtt", "txt", "transcript", "epub", "docx"} {
		file := filepath.Join(root, "video."+strings.ToUpper(ext))
		if err := os.WriteFile(file, []byte("content"), 0600); err != nil {
			t.Fatal(err)
		}
		args, err := c.source(file, "", "")
		if err != nil || args["title"] != filepath.Base(file) || args["format"] != ext {
			t.Fatal("wrong file metadata")
		}
		if ext == "epub" || ext == "docx" {
			if args["data_base64"] != "Y29udGVudA==" || args["text"] != nil {
				t.Fatal("expected base64 document")
			}
		} else if args["text"] != "content" || args["data_base64"] != nil {
			t.Fatal("expected plain text")
		}
	}
}

func TestLookupContexts(t *testing.T) {
	const input = `{"queries":[{"id":"a","word":"bank","context":"river bank"},{"id":"b","word":"bank","context":"bank account"}],"detail":"brief"}`
	const output = `{"items":[{"id":"a","selection":{"status":"matched"}},{"id":"b","selection":{"status":"ambiguous"}}]}`
	c, out, diag := harness(t, func(r *http.Request) (*http.Response, error) {
		var want object
		if r.URL.Path != agentAPI+"/tools/lookup_words" || r.URL.RawQuery != "" || json.Unmarshal([]byte(input), &want) != nil || !reflect.DeepEqual(readObject(t, r), want) {
			t.Fatal("batch was changed")
		}
		return reply(200, output)
	})
	c.in = strings.NewReader(input)
	execute(t, c, "call", "lookup_words", "-", "--json")
	if out.String() != output+"\n" || diag.Len() != 0 {
		t.Fatal("unexpected output or diagnostics")
	}
}

func TestLookupInputAndHelp(t *testing.T) {
	c, out, diag := harness(t, nil)
	execute(t, c, "lookup", "--help")
	for _, flag := range []string{"--detail", "--fields", "--context", "--sense-ids", "--cursor"} {
		if !strings.Contains(out.String(), flag) {
			t.Errorf("missing %s", flag)
		}
	}
	const private = "private context"
	in := strings.NewReader(private)
	c.in = in
	err := c.run(t.Context(), []string{"lookup", "-", "--context", "-"})
	if err == nil || in.Len() != len(private) || strings.Contains(err.Error()+diag.String(), private) {
		t.Fatal("conflicting stdin sources must fail before reading")
	}
}
