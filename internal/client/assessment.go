package client

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
)

type question struct {
	ID      string `json:"question_id"`
	Form    string `json:"form"`
	Surface string `json:"surface"`
	Prompt  string `json:"prompt"`
	Unknown string `json:"unknown_choice_id"`
	Choices []struct {
		ID   string `json:"choice_id"`
		Text string `json:"text"`
	} `json:"choices"`
}

type session struct {
	ID        string          `json:"session_id"`
	Mode      string          `json:"mode"`
	Completed bool            `json:"completed"`
	Question  *question       `json:"question"`
	Estimate  json.RawMessage `json:"estimate"`
}

func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return ' '
	}, s)
}

func (q *question) ask(input *bufio.Scanner, out io.Writer) (object, error) {
	if q == nil || q.ID == "" || q.Surface == "" {
		return nil, errors.New("missing assessment question")
	}
	fmt.Fprintln(out, "\n"+printable(q.Surface))
	if q.Prompt != "" {
		fmt.Fprintln(out, printable(q.Prompt))
	}
	var prompt string
	switch q.Form {
	case "yn":
		prompt = "Do you know this word? [y/n/q] "
	case "mcq":
		if len(q.Choices) == 0 {
			return nil, errors.New("missing answer choices")
		}
		for i, ch := range q.Choices {
			fmt.Fprintf(out, "  %d. %s\n", i+1, printable(ch.Text))
		}
		if q.Unknown == "__unknown__" {
			fmt.Fprintln(out, "  0. I don't know")
		}
		prompt = "Choose a number (q to pause) "
	default:
		return nil, errors.New("unsupported question type")
	}
	for {
		fmt.Fprint(out, prompt)
		if !input.Scan() {
			return nil, input.Err()
		}
		value := strings.ToLower(strings.TrimSpace(input.Text()))
		if value == "q" || value == "quit" {
			return nil, nil
		}
		if q.Form == "yn" {
			switch value {
			case "yes", "y":
				return object{"known": true}, nil
			case "no", "n":
				return object{"known": false}, nil
			}
		} else if n, err := strconv.Atoi(value); err == nil {
			if n == 0 && q.Unknown == "__unknown__" {
				return object{"choice_id": q.Unknown}, nil
			}
			if n > 0 && n <= len(q.Choices) {
				return object{"choice_id": q.Choices[n-1].ID}, nil
			}
		}
		fmt.Fprintln(out, "Enter one of the options above.")
	}
}

// Only this direct terminal interaction requests a formal assessment. General
// tool calls, including calls made by agents, stay in assisted mode.
func (c *command) assess(ctx context.Context, resume string) error {
	if !c.terminal {
		return errors.New("vcm assess requires an interactive terminal")
	}
	token, _, err := credential()
	if err != nil {
		return err
	}
	if strings.HasPrefix(token, "vcm_pat_") {
		return errors.New("formal assessment requires vcm auth login; unset VCM_TOKEN first")
	}
	input := bufio.NewScanner(c.in)
	name, args := "start_assessment", object{}
	if resume != "" {
		name, args = "get_assessment_question", object{"session_id": resume}
	}
	fmt.Fprintln(c.errOut, "Answer without help. Type q to pause. Run vcm assess again to continue.")
	for {
		data, err := c.invoke(ctx, token, name, args, "", true)
		if err != nil {
			return err
		}
		var s session
		if json.Unmarshal(data, &s) != nil || s.ID == "" || resume != "" && s.ID != resume {
			return errors.New("invalid assessment session")
		}
		if s.Mode != "formal" {
			return errors.New("formal assessment requires a CLI device login")
		}
		if s.Completed {
			return c.print(data)
		}
		resume = s.ID
		answer, err := s.Question.ask(input, c.errOut)
		if err != nil {
			return err
		}
		if answer == nil {
			return c.print(object{"session_id": s.ID, "completed": false, "paused": true})
		}
		answer["session_id"], answer["question_id"] = s.ID, s.Question.ID
		name, args = "submit_assessment_answer", answer
	}
}
