package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var errJobEnded = errors.New("start a new upload with a fresh key")

var jobID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type analysisJob struct {
	ID          string `json:"job_id"`
	Status      string `json:"status"`
	Source      string `json:"source_id"`
	UploadURL   string `json:"upload_url"`
	UploadToken string `json:"upload_token"`
	Code        string `json:"error_code"`
}

func (c *command) analyze(ctx context.Context, path string, opts options, key string) error {
	args, data, err := c.source(path, opts["format"], opts["title"])
	if err != nil {
		return err
	}
	token, _, err := credential()
	if err != nil {
		return err
	}
	if data == nil {
		result, err := c.invoke(ctx, token, "analyze_content", args, key, false)
		if err != nil {
			return err
		}
		return c.print(result)
	}
	result, err := c.invoke(ctx, token, "create_content_upload", args, key, false)
	if err != nil {
		return err
	}
	var job analysisJob
	if json.Unmarshal(result, &job) != nil || !jobID.MatchString(job.ID) {
		return errors.New("invalid analysis job")
	}
	if err := c.finishUpload(ctx, token, job, data); err != nil {
		fmt.Fprintf(c.errOut, "Inspect with vcm lens job %s\n", job.ID)
		if key == "" && !errors.Is(err, errJobEnded) {
			fmt.Fprintf(c.errOut, "To resume this upload, repeat the same command and input with --idempotency-key %s\n", args["idempotency_key"])
		}
		return err
	}
	return nil
}

func (c *command) finishUpload(ctx context.Context, token string, job analysisJob, data []byte) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	path := agentAPI + "/content-uploads/" + job.ID
	current := job
	attempts := 0
	var putErr error
	for {
		switch current.Status {
		case "pending_upload":
			// Never send bytes or a token to a URL supplied by a response.
			if job.UploadURL != origin+path || job.UploadToken == "" || job.UploadToken == token || strings.ContainsAny(job.UploadToken, " \t\n\r") {
				return errors.New("invalid upload destination or credential")
			}
			if attempts >= 2 {
				if putErr != nil {
					return putErr
				}
				return errors.New("upload not yet acknowledged")
			}
			attempts++
			_, putErr = c.request(ctx, http.MethodPut, path, job.UploadToken, "application/octet-stream", data, false)
			var failure *apiError
			if errors.As(putErr, &failure) && failure.status < 500 {
				return putErr
			}
			// A lost PUT acknowledgement can represent a successful write.
			// Check the current job before retrying the same bytes.
		case "queued", "processing":
		case "completed":
			if !jobID.MatchString(current.Source) {
				return errors.New("invalid source ID")
			}
			return c.print(object{"job_id": job.ID, "status": "completed", "source_id": current.Source})
		case "failed", "expired":
			code := current.Status
			if identifier.MatchString(current.Code) && !strings.HasPrefix(current.Code, "vcm_") {
				code = current.Code
			}
			return fmt.Errorf("analysis %s (%s), %w", current.Status, code, errJobEnded)
		default:
			return errors.New("invalid analysis job status")
		}
		if err := c.sleep(ctx, 3*time.Second); err != nil {
			return err
		}
		result, err := c.invoke(ctx, token, "get_content_analysis_job", object{"job_id": job.ID}, "", false)
		if err != nil {
			return err
		}
		current = analysisJob{}
		if json.Unmarshal(result, &current) != nil || current.ID != job.ID {
			return errors.New("invalid analysis status")
		}
	}
}
