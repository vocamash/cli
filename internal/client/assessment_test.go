package client

import (
	"net/http"
	"strings"
	"testing"
)

func TestInteractiveAssessment(t *testing.T) {
	step := 0
	seen := map[string]bool{}
	c, out, diag := harness(t, func(r *http.Request) (*http.Response, error) {
		args := readObject(t, r)
		if r.Header.Get("X-Vocamash-Assessment") != "interactive" {
			t.Fatal("no interactive header")
		}
		key, _ := args["idempotency_key"].(string)
		if key == "" || seen[key] {
			t.Fatal("assessment reused key")
		}
		seen[key] = true
		step++
		if step == 1 {
			if r.URL.Path != agentAPI+"/tools/start_assessment" || len(args) != 1 {
				t.Fatal("wrong assessment start")
			}
			return reply(200, `{"mode":"formal","session_id":"s","question":{"question_id":"q1","surface":"example","form":"yn"}}`)
		}
		if r.URL.Path != agentAPI+"/tools/submit_assessment_answer" || args["session_id"] != "s" {
			t.Fatal("wrong assessment answer request")
		}
		switch step {
		case 2:
			if args["known"] != false || args["choice_id"] != nil || args["question_id"] != "q1" {
				t.Fatalf("incorrect answer %#v", args)
			}
			return reply(200, `{"mode":"formal","session_id":"s","question":{"question_id":"q2","surface":"example2","form":"mcq","choices":[{"choice_id":"option_1","text":"one"},{"choice_id":"option_2","text":"two"}]}}`)
		case 3:
			if args["choice_id"] != "option_2" || args["known"] != nil || args["question_id"] != "q2" {
				t.Fatalf("incorrect answer %#v", args)
			}
			return reply(200, `{"mode":"formal","session_id":"s","question":{"question_id":"q3","surface":"example3","form":"mcq","unknown_choice_id":"__unknown__","choices":[{"choice_id":"option_1","text":"one"}]}}`)
		}
		if args["choice_id"] != "__unknown__" || args["known"] != nil || args["question_id"] != "q3" {
			t.Fatalf("incorrect answer %#v", args)
		}
		return reply(200, `{"mode":"formal","session_id":"s","completed":true,"question":null,"estimate":{"size":1000}}`)
	})
	c.terminal = true
	c.in = strings.NewReader("maybe\nn\n0\n2\n0\n")
	execute(t, c, "assess", "--json")
	if step != 4 || !strings.Contains(out.String(), `"completed":true`) || strings.Contains(out.String(), "example") || !strings.Contains(diag.String(), "I don't know") {
		t.Fatal("interactive sequence incomplete")
	}
}

func TestResumeAndPause(t *testing.T) {
	c, out, _ := harness(t, func(r *http.Request) (*http.Response, error) {
		args := readObject(t, r)
		if r.Header.Get("X-Vocamash-Assessment") != "interactive" || r.URL.Path != agentAPI+"/tools/get_assessment_question" || args["session_id"] != "s" || len(args) != 1 {
			t.Fatal("wrong resume request")
		}
		return reply(200, `{"mode":"formal","session_id":"s","question":{"question_id":"q2","surface":"example2","form":"yn"}}`)
	})
	c.terminal = true
	c.in = strings.NewReader("q\n")
	execute(t, c, "assess", "--resume", "s", "--json")
	if !strings.Contains(out.String(), `"paused":true`) {
		t.Fatal("pause not recorded locally")
	}
	t.Setenv("VCM_TOKEN", "vcm_pat_secret")
	if err := c.run(t.Context(), []string{"assess"}); err == nil {
		t.Fatal("accepted personal token for formal assessment")
	}
}
