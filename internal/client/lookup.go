package client

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const lookupUsage = `vcm lookup WORD... [options] [--json]
vcm lookup - [options] [--json]

Look up 1 to 32 English words or expressions. Quote multiword expressions.
Use - to read terms from stdin, one per line. The default detail is standard.

  --detail LEVEL         identity (metadata), brief (2 senses), standard (3),
                         detailed (8) or full (25 per page)
  --context TEXT|-       A sentence of up to 1024 characters. Use - for private input.
  --rank-by ORDER        relevance or dictionary
  --pos LIST             e.g. verb,noun
  --kind LIST            word,phrase,phrasal_verb,idiom
  --transitivity LIST    e.g. transitive,intransitive
  --fields LIST          Replace the preset fields with a comma-separated list of
                         definition,gloss,examples,pronunciations,grammar,usage,
                         patterns,collocations,relations,expression,forms,revision,
                         references
  --sense-ids LIST       Expand selected sense IDs for a single term
  --sense-limit N        1 to 100 per term
  --example-limit N      0 to 10 per sense
  --cursor TOKEN         Use next_cursor with the same single-term query

Use vcm call lookup_words - --json for a JSON batch with different contexts.
`

// Keep the defaults on the server, including when reading terms from stdin.
func (c *command) lookupOptions(args object, opts options) error {
	if opts["detail"] == "identity" {
		for _, flag := range []string{"fields", "context", "rank-by", "sense-limit", "example-limit", "cursor"} {
			if opts[flag] != "" {
				return fmt.Errorf("--detail identity returns metadata only, omit --%s", flag)
			}
		}
	}
	for flag, value := range opts {
		key := strings.ReplaceAll(flag, "-", "_")
		switch flag {
		case "detail":
			switch value {
			case "identity", "brief", "standard", "detailed", "full":
				args[key] = value
			default:
				return errors.New("--detail must be identity, brief, standard, detailed or full")
			}
		case "context":
			data, err := c.input(value, 4096+2) // Up to four UTF-8 bytes per character plus CRLF.
			if err != nil {
				return fmt.Errorf("--context: %w", err)
			}
			text := strings.TrimSpace(string(data))
			if text == "" || utf8.RuneCountInString(text) > 1024 || strings.ContainsRune(text, 0) {
				return errors.New("--context must be 1 to 1024 characters")
			}
			args[key] = text
		case "rank-by":
			if value != "relevance" && value != "dictionary" {
				return errors.New("--rank-by must be relevance or dictionary")
			}
			args[key] = value
		case "fields", "sense-ids", "pos", "kind", "transitivity":
			list := strings.Split(value, ",")
			for i, item := range list {
				list[i] = strings.TrimSpace(item)
				if list[i] == "" {
					return fmt.Errorf("--%s requires a comma-separated list without empty items", flag)
				}
			}
			args[key] = list
		case "sense-limit", "example-limit":
			minimum, maximum := 1, 100
			if flag == "example-limit" {
				minimum, maximum = 0, 10
			}
			n, err := strconv.Atoi(value)
			if err != nil || n < minimum || n > maximum {
				return fmt.Errorf("--%s must be an integer from %d to %d", flag, minimum, maximum)
			}
			args[key] = n
		case "cursor":
			args[key] = value
		default:
			return fmt.Errorf("unexpected option --%s", flag)
		}
	}
	return nil
}
