package client

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

const testJob = "41c64783-2bfc-447d-bab8-06fed98db678"
const testPath = agentAPI + "/content-uploads/" + testJob

func TestAnalyzeFile(t *testing.T) {
	for _, format := range []string{"epub", "docx", "srt", "txt", "vtt", "transcript"} {
		t.Run(format, func(t *testing.T) {
			source := "PK\x00content"
			if format != "epub" && format != "docx" {
				source = "\ufeff" + strings.Repeat("a", 20001)
			}
			var calls, puts, polls int
			c, out, diag := harness(t, func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Path == testPath {
					puts++
					body, err := io.ReadAll(r.Body)
					if err != nil || string(body) != source || r.Method != "PUT" || r.Header.Get("Content-Type") != "application/octet-stream" || r.Header.Get("Authorization") != "Bearer file-secret" {
						t.Fatal("wrong raw upload")
					}
					if puts == 1 {
						return nil, io.ErrUnexpectedEOF
					}
					return reply(202, `{"accepted":true,"job_id":"`+testJob+`"}`)
				}
				if r.Header.Get("Authorization") != "Bearer vcm_cli_sample" {
					t.Fatal("wrong agent credential")
				}
				args := readObject(t, r)
				switch r.URL.Path {
				case agentAPI + "/tools/create_content_upload":
					if calls != 1 || args["title"] != "stdin" || args["format"] != format || args["size_bytes"] != float64(len(source)) || args["sha256"] != fmt.Sprintf("%x", sha256.Sum256([]byte(source))) || args["idempotency_key"] == nil || len(args) != 5 {
						t.Fatal("incorrect upload metadata")
					}
					return reply(200, `{"status":"pending_upload","job_id":"`+testJob+`","upload_url":"`+origin+testPath+`","upload_token":"file-secret"}`)
				case agentAPI + "/tools/get_content_analysis_job":
					polls++
					if args["job_id"] != testJob || len(args) != 1 || polls > 4 {
						t.Fatal("unexpected poll")
					}
					switch polls {
					case 1:
						if format == "epub" {
							return reply(200, `{"status":"pending_upload","job_id":"`+testJob+`"}`)
						}
						fallthrough
					case 2:
						return reply(200, `{"status":"queued","job_id":"`+testJob+`"}`)
					case 3:
						return reply(200, `{"status":"processing","job_id":"`+testJob+`"}`)
					}
					return reply(200, `{"status":"completed","job_id":"`+testJob+`","source_id":"`+testJob+`","upload_token":"file-secret"}`)
				}
				t.Fatal("unknown request")
				return nil, nil
			})
			c.in = strings.NewReader(source)
			execute(t, c, "lens", "analyze", "-", "--format", format, "--json")
			if format == "epub" && puts != 2 || format != "epub" && puts != 1 || polls != 4 {
				t.Fatal("incorrect PUT retry after checking status")
			}
			if !json.Valid(out.Bytes()) || !strings.Contains(out.String(), `"source_id":"`+testJob+`"`) || strings.Contains(out.String()+diag.String(), "secret") {
				t.Fatal("missing result or leaked credential")
			}
		})
	}
}

func TestUploadRejectsUnsafeURLAndExpiredJobs(t *testing.T) {
	for _, tc := range []struct{ status, url string }{
		{"pending_upload", "https://other.invalid" + testPath},
		{"pending_upload", origin + testPath + "?leak=file-secret"},
		{"pending_upload", origin + agentAPI + "/me"},
		{"expired", ""}, {"failed", ""},
	} {
		c, out, diag := harness(t, func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != agentAPI+"/tools/create_content_upload" || readObject(t, r)["idempotency_key"] != "repeat" {
				t.Fatal("unexpected upload or key")
			}
			return reply(200, `{"status":"`+tc.status+`","job_id":"`+testJob+`","upload_url":"`+tc.url+`","upload_token":"file-secret","error_code":"vcm_cli_sample"}`)
		})
		c.in = strings.NewReader("file")
		err := c.run(t.Context(), []string{"lens", "analyze", "-", "--format", "epub", "--idempotency-key", "repeat"})
		if err == nil || strings.Contains(diag.String()+out.String()+err.Error(), "file-secret") || strings.Contains(err.Error(), "vcm_cli_sample") || !strings.Contains(diag.String(), testJob) {
			t.Fatal("unsafe upload diagnostics")
		}
		if tc.status != "pending_upload" && !errors.Is(err, errJobEnded) {
			t.Fatal("incorrect status handling")
		}
	}
}

func TestRequiredScopes(t *testing.T) {
	c, _, diag := harness(t, func(r *http.Request) (*http.Response, error) {
		return reply(403, `{"code":"insufficient_scope","required":["plans:write","study:write","vcm_cli_sample","bad\ntext"]}`)
	})
	err := c.run(t.Context(), []string{"vocab", "add", "bank"})
	if err == nil || !strings.Contains(err.Error(), "plans:write study:write") || strings.Contains(err.Error()+diag.String(), "vcm_cli_sample") || strings.Contains(err.Error(), "bad") {
		t.Fatal("required scopes missing or unsafe")
	}
}
