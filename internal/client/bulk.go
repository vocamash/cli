package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

func (c *command) bulk(ctx context.Context, parts []string, opts options, key string) error {
	if parts[1] == "export" {
		if key != "" {
			return errors.New("export is read-only, omit --idempotency-key")
		}
		_, args, err := vocabularyQuery("vocab export", parts[2:], opts)
		if err != nil {
			return err
		}
		if !c.compact && (args["fields"] != nil || args["include_dictionary"] != nil) {
			return errors.New("use --json to export fields or dictionary data")
		}
		token, _, err := credential()
		if err != nil {
			return err
		}
		return c.exportWords(ctx, token, args)
	}
	if len(parts) != 3 || parts[2] != "-" {
		return errors.New("usage: vcm vocab import - [--no-schedule] [--plan-id ID] [--source-id ID]")
	}
	_, args, err := withOptions("capture_vocabulary", object{}, opts, "no-schedule", "plan-id", "source-id")
	if err != nil {
		return err
	}
	input, err := c.input("-", maxBody)
	if err != nil {
		return err
	}
	words, err := importWords(input)
	if err != nil {
		return err
	}
	token, _, err := credential()
	if err != nil {
		return err
	}
	generated := key == ""
	if generated {
		key, err = operationKey()
		if err != nil {
			return err
		}
	}
	if utf8.RuneCountInString(key) > 128 {
		return errors.New("an idempotency key must be 1 to 128 characters")
	}
	if err := c.importBatches(ctx, token, args, key, words); err != nil {
		if generated {
			fmt.Fprintf(c.errOut, "Retry the exact command and original input with --idempotency-key %s\n", key)
		}
		return err
	}
	return nil
}

// Parse and validate the entire input before sending the first batch. JSON
// exports can contain learner state, but importing only copies the headings.
func importWords(data []byte) ([]string, error) {
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
	var words []string
	if len(data) > 0 && (data[0] == '[' || data[0] == '{') {
		var value any
		if err := json.Unmarshal(data, &value); err != nil {
			return nil, errors.New("invalid vocabulary JSON")
		}
		if export, ok := value.(object); ok {
			value = export["words"]
		}
		rows, ok := value.([]any)
		if !ok {
			return nil, errors.New("expected an array or an object with a words array")
		}
		for _, row := range rows {
			if item, ok := row.(object); ok {
				row = item["word"]
			}
			word, ok := row.(string)
			if !ok || strings.TrimSpace(word) == "" {
				return nil, errors.New("expected a nonempty word in every row")
			}
			words = append(words, strings.TrimSpace(word))
		}
	} else {
		for _, line := range strings.Split(string(data), "\n") {
			if word := strings.TrimSpace(line); word != "" {
				words = append(words, word)
			}
		}
	}
	if len(words) == 0 {
		return nil, errors.New("no words to import")
	}
	seen := map[string]bool{}
	unique := words[:0]
	for i, word := range words {
		if utf8.RuneCountInString(word) > 128 || strings.ContainsAny(word, "\r\n\x00") {
			return nil, fmt.Errorf("invalid word in row %d", i+1)
		}
		if !seen[word] {
			seen[word] = true
			unique = append(unique, word)
		}
	}
	return unique, nil
}

// Retry only the current page or batch. The caller advances the offset or
// rotates the batch key only after a successful response.
func (c *command) invokeBulk(ctx context.Context, token, name string, args object, key string) (json.RawMessage, error) {
	const maxRetries = 3
	for retries := 0; ; retries++ {
		data, err := c.invoke(ctx, token, name, args, key, false)
		var problem *apiError
		if retries >= maxRetries || !errors.As(err, &problem) || problem.retryAfter <= 0 || problem.retryAfter > time.Minute {
			return data, err
		}
		if err := c.sleep(ctx, problem.retryAfter); err != nil {
			return nil, err
		}
	}
}

func (c *command) importBatches(ctx context.Context, token string, args object, key string, words []string) error {
	accepted := 0
	rejected := []json.RawMessage{}
	for batch := range slices.Chunk(words, 200) {
		// A stable key per position lets an interrupted import safely replay
		// already committed batches on the same connection.
		position := accepted + len(rejected)
		batchKey := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("vcm-import:%d:%s", position, key))))
		args["words"], args["idempotency_key"] = batch, batchKey
		data, err := c.invokeBulk(ctx, token, "capture_vocabulary", args, batchKey)
		if err != nil {
			return fmt.Errorf("import interrupted after %d confirmed rows (%d accepted, %d rejected): %w", position, accepted, len(rejected), err)
		}
		var result struct {
			Results []json.RawMessage `json:"results"`
		}
		if json.Unmarshal(data, &result) != nil || len(result.Results) != len(batch) {
			return errors.New("invalid capture response, check import status before retrying")
		}
		for _, row := range result.Results {
			var item struct {
				Accepted *bool `json:"accepted"`
			}
			if json.Unmarshal(row, &item) != nil || item.Accepted == nil {
				return errors.New("invalid capture result")
			}
			if *item.Accepted {
				accepted++
			} else {
				rejected = append(rejected, row)
			}
		}
	}
	return c.print(object{"total": len(words), "accepted": accepted, "rejected": len(rejected), "rejections": rejected})
}

func (c *command) exportWords(ctx context.Context, token string, args object) error {
	args["limit"] = 200
	if args["include_dictionary"] == true {
		args["limit"] = 32
	}
	if args["sort_by"] == nil {
		args["sort_by"] = "word"
		if args["order"] == nil {
			args["order"] = "asc"
		}
	}
	if !c.compact {
		args["fields"] = []string{"word"}
	} else if fields, ok := args["fields"].([]string); ok && !slices.Contains(fields, "word") {
		args["fields"] = append(fields, "word")
	}
	seen := map[string]bool{}
	total := -1
	for {
		offset := len(seen)
		args["offset"] = offset
		data, err := c.invokeBulk(ctx, token, "search_vocabulary", args, "")
		if err != nil {
			return fmt.Errorf("incomplete export after %d rows: %w", offset, err)
		}
		var page struct {
			Total *int              `json:"total"`
			Words []json.RawMessage `json:"words"`
		}
		if json.Unmarshal(data, &page) != nil || page.Total == nil || *page.Total < 0 {
			return errors.New("invalid vocabulary page")
		}
		if total < 0 {
			total = *page.Total
			if c.compact {
				if _, err := fmt.Fprintf(c.out, `{"total":%d,"words":[`, total); err != nil {
					return err
				}
			}
		}
		if *page.Total != total || offset+len(page.Words) > total || len(page.Words) == 0 && offset < total {
			return errors.New("vocabulary changed or pagination stalled, discard the incomplete export and retry")
		}
		for _, row := range page.Words {
			var item struct {
				Word string `json:"word"`
			}
			if json.Unmarshal(row, &item) != nil || item.Word == "" || strings.ContainsAny(item.Word, "\r\n\x00") || seen[item.Word] {
				return errors.New("invalid or repeated vocabulary row, discard the incomplete export and retry")
			}
			if c.compact {
				if len(seen) > 0 {
					if _, err := io.WriteString(c.out, ","); err != nil {
						return err
					}
				}
				if _, err := c.out.Write(row); err != nil {
					return err
				}
			} else if _, err := fmt.Fprintln(c.out, item.Word); err != nil {
				return err
			}
			seen[item.Word] = true
		}
		if len(seen) == total {
			break
		}
	}
	if c.compact {
		_, err := io.WriteString(c.out, "]}\n")
		return err
	}
	return nil
}
