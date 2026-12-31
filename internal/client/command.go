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
	"strings"
	"time"
)

const usage = `vcm  ·  Vocamash language learning data for people and agents

  vcm auth login | status | logout
  vcm skill install [--dir SKILLS_ROOT] [--force]
  vcm tools
  vcm call TOOL [JSON|-]
  vcm lookup WORD... | - [--detail LEVEL] [--context TEXT|-] [--fields LIST]
  vcm context [--goal TEXT] [--available-minutes N] [--include-weaknesses true|false]
  vcm progress [--days N] [--end-date YYYY-MM-DD] [--word WORD] [--plan-id ID] [--rating RATING] [--skill SKILL]
  vcm timezone IANA_ZONE
  vcm memory list [--category CATEGORY] [--word WORD]
  vcm memory observe CATEGORY TEXT|- [--word WORD] [--review-id ID] [--sense-id ID] [--skill SKILL]

  vcm vocab add WORD... [--no-schedule] [--plan-id ID] [--source-id ID] [--sense-id ID]
  vcm vocab encounter WORD... [--source-kind KIND] [--source-id ID] [--start-ms N] [--end-ms N]
  vcm vocab list | count | stats [filters]
  vcm vocab profile WORD
  vcm vocab archive | restore WORD...
  vcm vocab remove | pause | resume (WORD... | --entry-ids LIST)
  vcm vocab update (WORD... | --entry-ids LIST) [--note TEXT|- | --clear-note] [--tags LIST | --clear-tags]
                           [--starred true|false] [--paused true|false]
  vcm vocab import - [--no-schedule] [--plan-id ID] [--source-id ID]
  vcm vocab export [filters] [--json]

  vcm plan list [--plan-id ID] [--query TEXT]
  vcm plan words ID [filters]
  vcm plan preview [--word-count N] [daily limits]
  vcm plan create NAME [--kind study|collection] [--add-words LIST] [daily limits]
  vcm plan update ID --version N [--name NAME] [daily limits] [--add-words LIST] [--remove-words LIST]
  vcm plan add | remove ID WORD... --version N
  vcm plan copy | move ID TARGET_ID WORD... --version N --target-version N
  vcm plan archive | restore | clear | delete ID --version N

  vcm review due [--limit N] [--plan-id ID] [--due-only] [--take-over]
                 [--words LIST] [--exclude-words LIST] [--allow-early]
  vcm review preview WORD
  vcm review submit ATTEMPT_ID RATING [--assistance KIND] [--state-version N]
                    [--skill SKILL] [--sense-id ID] [--elapsed-ms N] [--error-types LIST]
  vcm review undo REVIEW_ID
  vcm review skip | release ATTEMPT_ID
  vcm review practice WORD RATING [--skill SKILL] [--assistance KIND] [--elapsed-ms N]
  vcm review reset (WORD | --entry-id ID) --state-version N --confirm
  vcm review history | stats [same filters as progress]
  vcm review forecast [--days N] [--plan-id ID]

  vcm lens analyze FILE|- [--format txt|epub|docx|srt|vtt|transcript] [--title TEXT]
                    [--playback-url YOUTUBE_URL]
  vcm lens analyze AUDIO_OR_VIDEO [--whisper-model FILE] [--title TEXT]
  vcm lens text TEXT|-
  vcm lens job JOB_ID
  vcm lens sources [--query TEXT]
  vcm lens report SOURCE_ID
  vcm lens candidates SOURCE_ID
  vcm assess [--resume SESSION_ID]
  vcm assess history [--limit N] [--offset N]
  vcm assess result SESSION_ID

Pass --json for compact JSON. List commands support --limit N and --offset N.
Vocabulary filters: --query TEXT --status STATUS --plan-id ID --source-id ID
  --words LIST --entry-ids LIST --include-archived true|false --mastery LEVEL
  --tag TAG --starred true|false --saved-from/--saved-until/--reviewed-from/--reviewed-until RFC3339
  list/plan words/export also support --sort-by FIELD --order asc|desc --fields LIST
  and --include-dictionary (up to 32 terms per page).
Daily limits: --daily-minutes N --daily-new N --daily-reviews N
LIST is comma-separated. Use - for WORD... to read one term per line, or a JSON object for call.
Import reads lines or JSON words from stdin in batches of 200. Export writes all matching
words one per line, or a JSON object with --json. Import restores headings only.
Use --no-schedule alone or with a collection. A study plan always schedules new members.
RATING is the learner's explicit again, hard, good or easy. Practice leaves FSRS unchanged.
Accumulate all skipped words for this session and pass the full set on each queue call.
Use --exclude-words - to read one heading per line, including headings with commas.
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
		if flag == "version" && len(parts) > 0 && parts[0] == "plan" {
			flag = "plan-version"
		}
		if _, ok := opts[flag]; ok {
			return nil, nil, fmt.Errorf("duplicate option --%s", flag)
		}
		switch flag {
		case "json", "help", "version", "force", "no-schedule", "take-over", "due-only", "include-dictionary", "allow-early", "confirm", "clear-note", "clear-tags":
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
		if len(parts) > 1 && (parts[1] == "history" || parts[1] == "result") {
			break
		}
		if len(parts) != 1 || opts.only("resume") != nil {
			return errors.New("usage: vcm assess [--resume SESSION_ID]")
		}
		return c.assess(ctx, opts["resume"])
	}
	key := opts["idempotency-key"]
	delete(opts, "idempotency-key")
	if len(parts) >= 2 && parts[0] == "vocab" && (parts[1] == "import" || parts[1] == "export") {
		return c.bulk(ctx, parts, opts, key)
	}
	if len(parts) >= 2 && parts[0] == "lens" && parts[1] == "analyze" {
		if len(parts) != 3 || opts.only("format", "title", "playback-url", "whisper-model") != nil {
			return errors.New("usage: vcm lens analyze FILE|- [--format FORMAT] [--title TITLE] [--playback-url YOUTUBE_URL] [--whisper-model FILE]")
		}
		return c.analyze(ctx, parts[2], opts, key)
	}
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
	case "vocab", "plan", "review", "memory", "lens", "assess":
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
	case "lookup":
		if len(params) == 1 && params[0] == "-" && opts["context"] == "-" {
			return "", nil, errors.New("stdin can supply either terms or context, use vcm call lookup_words - for both")
		}
		words, err := c.terms(params, 32)
		if err != nil {
			return "", nil, err
		}
		if len(words) != 1 && (opts["cursor"] != "" || opts["sense-ids"] != "") {
			return "", nil, errors.New("--cursor and --sense-ids require a single term")
		}
		args["words"] = words
		if err := c.lookupOptions(args, opts); err != nil {
			return "", nil, err
		}
		return "lookup_words", args, nil
	case "context":
		name, allowed = "get_learning_context", []string{"available-minutes", "goal", "include-weaknesses"}
	case "progress", "review history", "review stats":
		name, allowed = "get_learning_progress", append(page, "days", "end-date", "word", "plan-id", "skill", "rating")
		if action == "review stats" && opts["limit"] == "" {
			args["limit"] = 1
		}
	case "timezone":
		name, count = "save_time_zone", 1
		if len(params) == count {
			args["time_zone"] = params[0]
		}
	case "memory observe":
		name, count, allowed = "record_learning_observation", 2, []string{"word", "sense-id", "review-id", "skill"}
		if len(params) == count {
			data, err := c.input(params[1], 2002)
			if err != nil {
				return "", nil, err
			}
			args["category"], args["content"] = params[0], strings.TrimSpace(string(data))
		}
	case "memory list":
		name, allowed = "get_learning_memory", append(page, "category", "word")
	case "vocab list", "vocab count", "vocab stats", "plan words":
		return vocabularyQuery(action, params, opts)
	case "vocab profile", "review preview", "review reset":
		name, count = "get_word_profile", 1
		if action == "review preview" {
			name = "preview_review"
		}
		if action == "review reset" {
			name, allowed = "reset_review", []string{"confirm", "state-version", "entry-id"}
			if opts["entry-id"] != "" {
				count = 0
			}
			if opts["confirm"] == "" || opts["state-version"] == "" {
				return "", nil, errors.New("reset requires --confirm and --state-version N")
			}
		}
		if len(params) == 1 {
			args["word"] = params[0]
		}
	case "vocab add", "vocab encounter", "vocab archive", "vocab restore", "vocab remove", "vocab pause", "vocab resume", "vocab update":
		return c.editVocabulary(action, params, opts)
	case "plan list":
		name, allowed = "get_study_plan", append(page, "plan-id", "query")
	case "plan create", "plan preview", "plan update", "plan add", "plan remove", "plan copy", "plan move", "plan archive", "plan restore", "plan clear", "plan delete":
		return c.editPlan(action, params, opts)
	case "review forecast":
		name, allowed = "get_review_forecast", []string{"days", "plan-id"}
	case "review skip", "review release":
		name, count = "release_review", 1
		if len(params) == count {
			args["attempt_id"], args["skip"] = params[0], action == "review skip"
		}
	case "review practice":
		name, count, allowed = "record_practice", 2, []string{"skill", "assistance", "elapsed-ms"}
		if len(params) == count {
			args["word"], args["rating"] = params[0], params[1]
		}
	case "review due":
		if opts["exclude-words"] == "-" {
			words, err := c.words()
			if err != nil {
				return "", nil, err
			}
			if len(words) == 0 {
				return "", nil, errors.New("expected skipped words on stdin")
			}
			args["exclude_words"] = words
			delete(opts, "exclude-words")
		}
		if opts["allow-early"] != "" && (opts["words"] == "" || opts["due-only"] != "") {
			return "", nil, errors.New("use --allow-early with --words LIST and omit --due-only")
		}
		name, allowed = "get_review_queue", []string{"limit", "plan-id", "take-over", "due-only", "words", "exclude-words", "allow-early"}
	case "review submit":
		name, count, allowed = "submit_review", 2, []string{"assistance", "state-version", "skill", "sense-id", "elapsed-ms", "error-types"}
		if len(params) == count {
			args["attempt_id"], args["rating"], args["rating_source"] = params[0], params[1], "learner_explicit"
		}
	case "review undo":
		name, count = "undo_review", 1
		if len(params) == count {
			args["review_id"] = params[0]
		}
	case "assess history":
		name, allowed = "get_vocabulary_estimate", page
	case "assess result":
		name, count = "get_assessment_result", 1
		if len(params) == count {
			args["session_id"] = params[0]
		}
	case "lens job":
		name, count = "get_content_analysis_job", 1
		if len(params) == count {
			args["job_id"] = params[0]
		}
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
	return withOptions(name, args, opts, allowed...)
}
