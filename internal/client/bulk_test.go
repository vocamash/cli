package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

func limitedReply(status int, delay string) (*http.Response, error) {
	resp, err := reply(status, `{"code":"rate_limited"}`)
	if delay != "" {
		resp.Header.Set("Retry-After", delay)
	}
	return resp, err
}

func TestBulkRateLimit(t *testing.T) {
	for _, action := range []string{"export", "import"} {
		t.Run(action, func(t *testing.T) {
			var limited object
			calls, waits := 0, 0
			c, out, diag := harness(t, func(r *http.Request) (*http.Response, error) {
				args := readObject(t, r)
				calls++
				if action == "export" && calls == 1 {
					return reply(200, `{"total":2,"words":[{"word":"alpha"}]}`)
				}
				if limited == nil {
					limited = args
					return limitedReply(429, "7")
				}
				if !reflect.DeepEqual(limited, args) || waits != 1 {
					t.Fatal("retry changed the request or did not wait")
				}
				if action == "export" {
					if args["offset"] != 1.0 || args["limit"] != 32.0 {
						t.Fatal("incorrect dictionary page")
					}
					return reply(200, `{"total":2,"words":[{"word":"beta"}]}`)
				}
				if args["idempotency_key"] == nil {
					t.Fatal("missing import key")
				}
				return reply(200, `{"results":[{"word":"beta","accepted":true}]}`)
			})
			c.sleep = func(_ context.Context, d time.Duration) error {
				if d != 7*time.Second {
					t.Fatal("ignored Retry-After")
				}
				waits++
				return nil
			}
			if action == "export" {
				execute(t, c, "vocab", "export", "--json", "--include-dictionary")
				words, err := importWords(out.Bytes())
				if calls != 3 || err != nil || !reflect.DeepEqual(words, []string{"alpha", "beta"}) {
					t.Fatal("export resumed with missing or duplicate rows")
				}
			} else {
				c.in = strings.NewReader("beta")
				execute(t, c, "vocab", "import", "-", "--json")
				if calls != 2 || !strings.Contains(out.String(), `"accepted":1`) || diag.Len() != 0 {
					t.Fatal("import did not complete cleanly")
				}
			}
		})
	}
}

func TestBulkRetryStops(t *testing.T) {
	for _, tc := range []struct {
		status  int
		delay   string
		retries int
	}{{429, "60", 3}, {429, "61", 0}, {429, "", 0}, {429, "-1", 0}, {503, "2", 0}} {
		calls, waits := 0, 0
		c, _, _ := harness(t, func(r *http.Request) (*http.Response, error) {
			calls++
			if calls > tc.retries+1 {
				t.Fatalf("unexpected retry for %+v", tc)
			}
			return limitedReply(tc.status, tc.delay)
		})
		c.sleep = func(context.Context, time.Duration) error {
			waits++
			return nil
		}
		err := c.run(t.Context(), []string{"vocab", "export"})
		var problem *apiError
		if !errors.As(err, &problem) || problem.status != tc.status || calls != tc.retries+1 || waits != tc.retries {
			t.Fatalf("unexpected retry result for %+v: %v", tc, err)
		}
	}
}

func TestBulkRetryCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	c, _, diag := harness(t, func(r *http.Request) (*http.Response, error) {
		calls++
		return limitedReply(429, "10")
	})
	c.sleep = func(ctx context.Context, d time.Duration) error {
		cancel()
		return wait(ctx, d)
	}
	c.in = strings.NewReader("beta")
	err := c.run(ctx, []string{"vocab", "import", "-"})
	if calls != 1 || !errors.Is(err, context.Canceled) || !strings.Contains(diag.String(), "--idempotency-key") {
		t.Fatal("cancellation should stop the import with a recovery key")
	}
}

func TestRetryDelay(t *testing.T) {
	now := time.Date(2026, 12, 31, 2, 0, 0, 0, time.UTC)
	for value, want := range map[string]time.Duration{
		"0":                    time.Second,
		"18446744073709551616": 0,
		now.Add(15 * time.Second).Format(http.TimeFormat): 15 * time.Second,
	} {
		if got := retryDelay(value, now); got != want {
			t.Errorf("retryDelay(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestBulkImportRetry(t *testing.T) {
	var source strings.Builder
	for i := 0; i < 201; i++ {
		fmt.Fprintf(&source, "term%d\n", i)
	}
	source.WriteString("term0\n")
	var keys []string
	c, out, diag := harness(t, func(r *http.Request) (*http.Response, error) {
		args := readObject(t, r)
		words := args["words"].([]any)
		if r.URL.Path != agentAPI+"/tools/capture_vocabulary" || args["schedule"] != false || len(keys)%2 == 0 && len(words) != 200 || len(keys)%2 == 1 && len(words) != 1 {
			t.Fatal("unexpected capture batch")
		}
		keys = append(keys, args["idempotency_key"].(string))
		if len(keys) == 2 {
			return reply(503, `{"code":"operation_failed"}`)
		}
		results := []object{}
		for _, w := range words {
			results = append(results, object{"word": w, "accepted": w != "term200"})
		}
		data, _ := json.Marshal(object{"results": results})
		return reply(200, string(data))
	})
	c.in = strings.NewReader(source.String())
	args := []string{"vocab", "import", "-", "--no-schedule", "--json"}
	if err := c.run(t.Context(), args); err == nil || !strings.Contains(err.Error(), "200 confirmed rows") {
		t.Fatal("missing interrupted import details")
	}
	_, key, ok := strings.Cut(diag.String(), "--idempotency-key ")
	if !ok {
		t.Fatal("missing import retry key")
	}
	c.in = strings.NewReader(source.String())
	execute(t, c, append(args, "--idempotency-key", strings.TrimSpace(key))...)
	if len(keys) != 4 || keys[0] == keys[1] || keys[0] != keys[2] || keys[1] != keys[3] {
		t.Fatal("unstable retry keys")
	}
	if !json.Valid(out.Bytes()) || !strings.Contains(out.String(), `"accepted":200`) || !strings.Contains(out.String(), `"rejected":1`) || !strings.Contains(out.String(), `"word":"term200"`) {
		t.Fatal("missing aggregate capture results")
	}
}

func TestBulkExportAndReadBack(t *testing.T) {
	for _, compact := range []bool{false, true} {
		calls := 0
		c, out, _ := harness(t, func(r *http.Request) (*http.Response, error) {
			args := readObject(t, r)
			if r.URL.Path != agentAPI+"/tools/search_vocabulary" || args["plan_id"] != "id" || args["offset"] != float64(calls) || args["sort_by"] != "word" || args["order"] != "desc" || calls > 1 {
				t.Fatal("export lost its pagination or filters")
			}
			if compact && (args["limit"] != 32.0 || args["include_dictionary"] != true) || !compact && (args["limit"] != 200.0 || !reflect.DeepEqual(args["fields"], []any{"word"})) {
				t.Fatal("wrong page size or projection")
			}
			calls++
			if calls == 1 {
				return reply(200, `{"total":2,"words":[{"word":"catch up","mastery":"stable"}]}`)
			}
			return reply(200, `{"total":2,"words":[{"word":"bank"}]}`)
		})
		args := []string{"vocab", "export", "--plan-id", "id", "--order", "desc"}
		if compact {
			args = append(args, "--json", "--include-dictionary", "--fields", "mastery")
		}
		execute(t, c, args...)
		if compact && (!json.Valid(out.Bytes()) || !strings.Contains(out.String(), "stable")) || !compact && out.String() != "catch up\nbank\n" {
			t.Fatal("unexpected export")
		}
		words, err := importWords(out.Bytes())
		if err != nil || !reflect.DeepEqual(words, []string{"catch up", "bank"}) {
			t.Fatal("could not read vocabulary headings back")
		}
	}
}

func TestBulkRejectsMalformedInputAndDrift(t *testing.T) {
	c, _, _ := harness(t, nil)
	for _, data := range []string{"", `["bank",42]`, `{"words":[{"note":"test"}]}`, `["bank",""]`, "test\n" + strings.Repeat("a", 129)} {
		c.in = strings.NewReader(data)
		if err := c.run(t.Context(), []string{"vocab", "import", "-"}); err == nil {
			t.Fatal("malformed import accepted")
		}
	}
	c, _, _ = harness(t, func(r *http.Request) (*http.Response, error) {
		return reply(200, `{"total":2,"words":[{"word":"bank"}]}`)
	})
	if err := c.run(t.Context(), []string{"vocab", "export"}); err == nil || !strings.Contains(err.Error(), "incomplete export") {
		t.Fatal("repeated page accepted")
	}
}
