// Package client implements vcm, the command-line client for Vocamash.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

const usage = `vcm  ·  Vocamash language learning data for people and agents

  vcm auth login | status | logout
  vcm skill install [--dir SKILLS_ROOT] [--force]
  vcm tools
  vcm call TOOL [JSON|-]
  vcm lookup WORD... | - [--detail LEVEL] [--context TEXT|-] [--fields LIST]
  vcm context [--goal TEXT] [--available-minutes N]
  vcm progress [--days N]
  vcm memory list [--category CATEGORY] [--word WORD]
  vcm vocab add WORD... [--no-schedule] [--plan-id ID] [--source-id ID]
  vcm vocab list [--query TEXT] [--status STATUS] [--plan-id ID] [--source-id ID]
  vcm vocab profile WORD
  vcm plan list [--plan-id ID]
  vcm review due [--limit N] [--plan-id ID] [--due-only] [--take-over]
  vcm review submit ATTEMPT_ID again|hard|good|easy [--assistance KIND] [--state-version N]
  vcm review undo REVIEW_ID
  vcm lens analyze FILE|- [--format txt|epub|docx|srt|vtt|transcript] [--title TEXT]
  vcm lens text TEXT|-
  vcm lens sources [--query TEXT]
  vcm lens report SOURCE_ID
  vcm lens candidates SOURCE_ID
  vcm assess [--resume SESSION_ID]

Pass --json for compact JSON. List commands support --limit N and --offset N.
Use - to read one term per line for lookup or vocab add, or a JSON object for call.
Run vcm lookup --help for detail levels, filters and pagination.
Writes generate a unique key. Retry with the same --idempotency-key KEY and arguments.
Set VCM_TOKEN for a token scoped in the console. Use auth login for interactive tests.
`

type object = map[string]any

type command struct {
	version     string
	in          io.Reader
	out, errOut io.Writer
	http        *http.Client
	sleep       func(context.Context, time.Duration) error
	terminal    bool
	compact     bool
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func Run(ctx context.Context, argv []string, version string) error {
	c := command{version: version, in: os.Stdin, out: os.Stdout, errOut: os.Stderr, http: httpClient(), sleep: wait,
		terminal: isTerminal(os.Stdin) && isTerminal(os.Stderr)}
	return c.run(ctx, argv)
}

func (c *command) print(v any) error {
	enc := json.NewEncoder(c.out)
	enc.SetEscapeHTML(false)
	if !c.compact {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(v)
}

type options map[string]string

// Accept options anywhere, including after a filename. A bare -- ends option
// processing for filenames and expressions that begin with a dash.
func parse(argv []string) ([]string, options, error) {
	var parts []string
	opts := options{}
	for len(argv) > 0 {
		arg := argv[0]
		argv = argv[1:]
		if arg == "--" {
			parts = append(parts, argv...)
			break
		}
		if arg == "-h" {
			arg = "--help"
		}
		if arg == "-v" {
			arg = "--version"
		}
		if !strings.HasPrefix(arg, "--") {
			parts = append(parts, arg)
			continue
		}
		flag, value, hasValue := strings.Cut(arg[2:], "=")
		if _, ok := opts[flag]; ok {
			return nil, nil, fmt.Errorf("duplicate option --%s", flag)
		}
		switch flag {
		case "json", "help", "version", "force", "no-schedule", "take-over", "due-only":
			if hasValue {
				return nil, nil, fmt.Errorf("--%s takes no value", flag)
			}
			value = "true"
		default:
			if !hasValue {
				if len(argv) == 0 || strings.HasPrefix(argv[0], "--") {
					return nil, nil, fmt.Errorf("missing value for --%s", flag)
				}
				value, argv = argv[0], argv[1:]
			}
			if strings.TrimSpace(value) == "" {
				return nil, nil, fmt.Errorf("empty value for --%s", flag)
			}
		}
		opts[flag] = value
	}
	return parts, opts, nil
}

func (opts options) only(allowed ...string) error {
	for key := range opts {
		if !slices.Contains(allowed, key) {
			return fmt.Errorf("unexpected option --%s", key)
		}
	}
	return nil
}

func (c *command) run(ctx context.Context, argv []string) error {
	parts, opts, err := parse(argv)
	if err != nil {
		return err
	}
	c.compact = opts["json"] != ""
	delete(opts, "json")
	if opts["help"] != "" || len(parts) > 0 && parts[0] == "help" || len(parts) == 0 && len(opts) == 0 {
		if len(parts) > 0 && parts[0] == "lookup" || slices.Equal(parts, []string{"help", "lookup"}) {
			_, err = io.WriteString(c.out, lookupUsage)
			return err
		}
		_, err = io.WriteString(c.out, usage)
		return err
	}
	if opts["version"] != "" || len(parts) == 1 && parts[0] == "version" {
		if c.compact {
			return c.print(object{"version": c.version})
		}
		_, err = fmt.Fprintln(c.out, "vcm", c.version)
		return err
	}
	if len(parts) == 0 {
		return errors.New("expected a command; see vcm --help")
	}
	switch parts[0] {
	case "auth":
		if len(parts) != 2 || len(opts) != 0 {
			return errors.New("usage: vcm auth login|status|logout")
		}
		return c.auth(ctx, parts[1])
	case "skill":
		if len(parts) != 2 || parts[1] != "install" || opts.only("dir", "force") != nil {
			return errors.New("usage: vcm skill install [--dir SKILLS_ROOT] [--force]")
		}
		return c.install(opts["dir"], opts["force"] != "")
	case "tools":
		if len(parts) != 1 || len(opts) != 0 {
			return errors.New("usage: vcm tools")
		}
		token, _, err := credential()
		if err != nil {
			return err
		}
		result, err := c.request(ctx, http.MethodGet, agentAPI+"/tools", token, "", nil, false)
		if err != nil {
			return err
		}
		return c.print(result)
	case "assess":
		if len(parts) != 1 || opts.only("resume") != nil {
			return errors.New("usage: vcm assess [--resume SESSION_ID]")
		}
		return c.assess(ctx, opts["resume"])
	}
	key := opts["idempotency-key"]
	delete(opts, "idempotency-key")
	name, args, err := c.tool(parts, opts)
	if err != nil {
		return err
	}
	token, _, err := credential()
	if err != nil {
		return err
	}
	result, err := c.invoke(ctx, token, name, args, key, false)
	if err != nil {
		return err
	}
	return c.print(result)
}

func (c *command) tool(parts []string, opts options) (string, object, error) {
	action := parts[0]
	params := parts[1:]
	switch action {
	case "vocab", "plan", "review", "memory", "lens":
		if len(params) == 0 {
			return "", nil, fmt.Errorf("expected a %s subcommand; see vcm --help", action)
		}
		action += " " + params[0]
		params = params[1:]
	}
	var name string
	args := object{}
	count := 0
	allowed := []string{}
	page := []string{"limit", "offset"}
	switch action {
	case "call":
		if len(params) < 1 || len(params) > 2 || len(opts) != 0 {
			return "", nil, errors.New("usage: vcm call TOOL [JSON|-]")
		}
		if len(params) == 2 {
			data, err := c.input(params[1], maxBody)
			if err != nil {
				return "", nil, err
			}
			if !json.Valid(data) {
				return "", nil, errors.New("expected one JSON object")
			}
			d := json.NewDecoder(strings.NewReader(string(data)))
			d.UseNumber()
			if err := d.Decode(&args); err != nil || args == nil {
				return "", nil, errors.New("tool arguments must be a JSON object")
			}
		}
		return params[0], args, nil
	case "lookup", "vocab add":
		max := 32
		name = "lookup_words"
		if action == "vocab add" {
			name, max = "capture_vocabulary", 200
			allowed = []string{"no-schedule", "plan-id", "source-id"}
		}
		if len(params) == 1 && params[0] == "-" {
			if action == "lookup" && opts["context"] == "-" {
				return "", nil, errors.New("stdin can supply either terms or context, use vcm call lookup_words - for both")
			}
			words, err := c.words()
			if err != nil {
				return "", nil, err
			}
			params = words
		}
		if len(params) == 0 || len(params) > max {
			return "", nil, fmt.Errorf("%s expects 1 to %d terms", action, max)
		}
		count = len(params)
		args["words"] = params
		if action == "lookup" {
			if count != 1 && (opts["cursor"] != "" || opts["sense-ids"] != "") {
				return "", nil, errors.New("--cursor and --sense-ids require a single term")
			}
			if err := c.lookupOptions(args, opts); err != nil {
				return "", nil, err
			}
			return name, args, nil
		}
	case "context":
		name, allowed = "get_learning_context", []string{"available-minutes", "goal"}
	case "progress":
		name, allowed = "get_learning_progress", append(page, "days")
	case "memory list":
		name, allowed = "get_learning_memory", append(page, "category", "word")
	case "vocab list":
		name, allowed = "search_vocabulary", append(page, "status", "query", "plan-id", "source-id")
	case "vocab profile":
		name, count = "get_word_profile", 1
		if len(params) == count {
			args["word"] = params[0]
		}
	case "plan list":
		name, allowed = "get_study_plan", append(page, "plan-id")
	case "review due":
		name, allowed = "get_review_queue", []string{"limit", "plan-id", "take-over", "due-only"}
	case "review submit":
		name, count, allowed = "submit_review", 2, []string{"assistance", "state-version", "skill", "sense-id", "elapsed-ms"}
		if len(params) == count {
			args["attempt_id"], args["rating"], args["rating_source"] = params[0], params[1], "learner_explicit"
		}
	case "review undo":
		name, count = "undo_review", 1
		if len(params) == count {
			args["review_id"] = params[0]
		}
	case "lens analyze":
		if len(params) != 1 || opts.only("format", "title") != nil {
			return "", nil, errors.New("usage: vcm lens analyze FILE|- [--format FORMAT] [--title TITLE]")
		}
		upload, err := c.source(params[0], opts["format"], opts["title"])
		return "analyze_content", upload, err
	case "lens text":
		name, count, allowed = "analyze_text", 1, page
		if len(params) == count {
			text, err := c.input(params[0], 80000)
			if err != nil {
				return "", nil, err
			}
			args["text"] = string(text)
		}
	case "lens sources":
		name, allowed = "search_content_sources", append(page, "query")
	case "lens report", "lens candidates":
		name, count, allowed = "get_analysis", 1, page
		if action == "lens candidates" {
			name = "get_learning_candidates"
		}
		if len(params) == count {
			args["source_id"] = params[0]
		}
	default:
		return "", nil, errors.New("unknown command; see vcm --help")
	}
	if len(params) != count {
		return "", nil, fmt.Errorf("unexpected number of arguments for %s; see vcm --help", action)
	}
	if err := opts.only(allowed...); err != nil {
		return "", nil, err
	}
	for flag, value := range opts {
		key := strings.ReplaceAll(flag, "-", "_")
		switch flag {
		case "limit", "offset", "days", "available-minutes", "state-version", "elapsed-ms":
			n, err := strconv.Atoi(value)
			if err != nil {
				return "", nil, fmt.Errorf("--%s must be an integer", flag)
			}
			args[key] = n
		case "take-over", "due-only":
			args[key] = true
		case "no-schedule":
			args["schedule"] = false
		default:
			args[key] = value
		}
	}
	return name, args, nil
}
