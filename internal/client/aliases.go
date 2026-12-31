package client

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

func (c *command) terms(params []string, max int) ([]string, error) {
	if len(params) == 1 && params[0] == "-" {
		words, err := c.words()
		if err != nil {
			return nil, err
		}
		params = words
	}
	if len(params) == 0 || len(params) > max {
		return nil, fmt.Errorf("expected 1 to %d terms", max)
	}
	return params, nil
}

func withOptions(name string, args object, opts options, allowed ...string) (string, object, error) {
	if err := opts.only(allowed...); err != nil {
		return "", nil, err
	}
	for flag, value := range opts {
		key := strings.ReplaceAll(flag, "-", "_")
		switch flag {
		case "limit", "offset", "days", "available-minutes", "state-version", "elapsed-ms", "word-count", "daily-minutes", "daily-new", "daily-reviews", "plan-version", "target-version", "start-ms", "end-ms":
			n, err := strconv.Atoi(value)
			if err != nil {
				return "", nil, fmt.Errorf("--%s must be an integer", flag)
			}
			if flag == "plan-version" {
				key = "version"
			}
			args[key] = n
		case "take-over", "due-only", "allow-early", "include-dictionary", "confirm":
			args[key] = true
		case "starred", "paused", "include-archived", "include-weaknesses":
			if value != "true" && value != "false" {
				return "", nil, fmt.Errorf("--%s expects true or false", flag)
			}
			args[key] = value == "true"
		case "words", "entry-ids", "fields", "add-words", "remove-words", "exclude-words", "tags", "error-types":
			list := strings.Split(value, ",")
			for i, s := range list {
				list[i] = strings.TrimSpace(s)
				if list[i] == "" {
					return "", nil, fmt.Errorf("--%s expects a comma-separated list without empty items", flag)
				}
			}
			args[key] = list
		case "no-schedule":
			args["schedule"] = false
		case "clear-tags":
			args["tags"] = []string{}
		case "clear-note":
			args["note"] = ""
		default:
			args[key] = value
		}
	}
	return name, args, nil
}

func vocabularyQuery(action string, params []string, opts options) (string, object, error) {
	name, args := "search_vocabulary", object{}
	allowed := []string{"query", "status", "source-id", "words", "entry-ids", "include-archived", "mastery", "tag", "starred", "saved-from", "saved-until", "reviewed-from", "reviewed-until"}
	if action == "plan words" {
		if len(params) != 1 {
			return "", nil, errors.New("usage: vcm plan words ID [filters]")
		}
		args["plan_id"] = params[0]
	} else {
		if len(params) != 0 {
			return "", nil, fmt.Errorf("unexpected arguments to %s", action)
		}
		allowed = append(allowed, "plan-id")
	}
	switch action {
	case "vocab count":
		args["count_only"] = true
	case "vocab stats":
		name = "get_vocabulary_stats"
	default:
		allowed = append(allowed, "fields", "include-dictionary", "sort-by", "order")
		if action != "vocab export" {
			allowed = append(allowed, "limit", "offset")
		}
	}
	return withOptions(name, args, opts, allowed...)
}

func (c *command) editVocabulary(action string, params []string, opts options) (string, object, error) {
	if len(params) == 1 && params[0] == "-" && opts["note"] == "-" {
		return "", nil, errors.New("stdin can supply either words or a note")
	}
	name, args := "update_vocabulary", object{}
	var allowed []string
	switch action {
	case "vocab add", "vocab encounter":
		name = "record_encounters"
		allowed = []string{"source-kind", "source-id", "sense-id", "start-ms", "end-ms"}
		if action == "vocab add" {
			name = "capture_vocabulary"
			allowed = append(allowed, "no-schedule", "plan-id")
		}
	case "vocab archive", "vocab restore":
		name = "archive_vocabulary"
		args["archived"] = action == "vocab archive"
	case "vocab remove":
		args["remove"] = true
	case "vocab pause", "vocab resume":
		args["paused"] = action == "vocab pause"
	case "vocab update":
		if len(opts) == 0 || len(opts) == 1 && opts["entry-ids"] != "" {
			return "", nil, errors.New("provide at least one change")
		}
		if opts["note"] != "" && opts["clear-note"] != "" || opts["tags"] != "" && opts["clear-tags"] != "" {
			return "", nil, errors.New("avoid conflicting clear options")
		}
		allowed = []string{"note", "tags", "starred", "paused", "clear-note", "clear-tags"}
		if opts["note"] == "-" {
			data, err := c.input("-", 64<<10)
			if err != nil {
				return "", nil, err
			}
			opts["note"] = strings.TrimSpace(string(data))
			if opts["note"] == "" {
				return "", nil, errors.New("empty note, use --clear-note to remove it")
			}
		}
	}
	if name == "update_vocabulary" && opts["entry-ids"] != "" {
		if len(params) != 0 {
			return "", nil, errors.New("provide either words or --entry-ids, not both")
		}
		allowed = append(allowed, "entry-ids")
	} else {
		words, err := c.terms(params, 200)
		if err != nil {
			return "", nil, err
		}
		args["words"] = words
	}
	return withOptions(name, args, opts, allowed...)
}

func (c *command) editPlan(action string, params []string, opts options) (string, object, error) {
	name, args := "save_study_plan", object{}
	limits := []string{"daily-minutes", "daily-new", "daily-reviews"}
	if action == "plan preview" {
		if len(params) != 0 {
			return "", nil, errors.New("usage: vcm plan preview [--word-count N] [daily limits]")
		}
		return withOptions("preview_study_plan", args, opts, append(limits, "word-count")...)
	}
	if action == "plan create" {
		if len(params) != 1 {
			return "", nil, errors.New("usage: vcm plan create NAME [options]")
		}
		args["name"] = params[0]
		return withOptions(name, args, opts, append(limits, "kind", "add-words", "time-zone")...)
	}
	if len(params) == 0 || opts["plan-version"] == "" {
		return "", nil, errors.New("plan changes require ID and --version N from vcm plan list")
	}
	args["plan_id"] = params[0]
	params = params[1:]
	allowed := []string{"plan-version"}
	switch action {
	case "plan add", "plan remove", "plan copy", "plan move":
		key := "add_words"
		if action == "plan remove" {
			key = "remove_words"
		}
		if action == "plan copy" || action == "plan move" {
			if len(params) < 2 || opts["target-version"] == "" {
				return "", nil, errors.New("supply TARGET_ID WORD... and --target-version N")
			}
			name, key = "transfer_plan_words", "words"
			args["target_plan_id"], args["move"] = params[0], action == "plan move"
			params = params[1:]
			allowed = append(allowed, "target-version")
		}
		words, err := c.terms(params, 200)
		if err != nil {
			return "", nil, err
		}
		args[key] = words
		params = nil
	case "plan update":
		if len(opts) == 1 {
			return "", nil, errors.New("specify a change to the plan")
		}
		allowed = append(allowed, limits...)
		allowed = append(allowed, "name", "time-zone", "add-words", "remove-words")
	case "plan archive", "plan restore":
		args["archived"] = action == "plan archive"
	case "plan clear":
		args["clear"] = true
	case "plan delete":
		args["delete"] = true
	}
	if len(params) != 0 {
		return "", nil, fmt.Errorf("unexpected arguments to %s", action)
	}
	return withOptions(name, args, opts, allowed...)
}
