package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"deltafx/internal/conversation"
	"deltafx/internal/riskreview"
)

type Question struct {
	Question string           `json:"question"`
	Options  []QuestionOption `json:"options"`
}
type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

const questionSchema = `{"type":"object","properties":{"questions":{"type":"array","minItems":1,"maxItems":20,"items":{"type":"object","properties":{"question":{"type":"string"},"options":{"type":"array","minItems":2,"maxItems":6,"items":{"type":"object","properties":{"label":{"type":"string"},"description":{"type":"string"}},"required":["label"],"additionalProperties":false}}},"required":["question","options"],"additionalProperties":false}}},"required":["questions"],"additionalProperties":false}`

func questionTool() conversation.Tool {
	return conversation.Tool{Name: "ask_user_question", Description: "Ask the user 1-20 multiple-choice questions when a decision blocks you, such as a preference the workspace cannot answer. The user can also type an answer, so do not add an \"Other\" option.", InputSchema: json.RawMessage(questionSchema)}
}

type pendingQuestion struct {
	id        string
	questions []Question
	result    chan string
}

func parseQuestions(raw json.RawMessage) ([]Question, error) {
	if len(raw) > 64<<10 {
		return nil, errors.New("question batch is too large")
	}
	if !json.Valid(raw) {
		return nil, errors.New("invalid question arguments")
	}
	var args struct {
		Questions []Question `json:"questions"`
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if err := d.Decode(&args); err != nil {
		return nil, err
	}
	if n := len(args.Questions); n < 1 || n > 20 {
		return nil, errors.New("provide 1–20 questions")
	}
	safe := func(s string) bool {
		return strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' }) < 0
	}
	size := 0
	for i, q := range args.Questions {
		size += len(q.Question)
		if !safe(q.Question) || strings.TrimSpace(q.Question) == "" || len(q.Options) < 2 || len(q.Options) > 6 {
			return nil, fmt.Errorf("question %d needs text and 2–6 options", i+1)
		}
		for _, o := range q.Options {
			if !safe(o.Label) || !safe(o.Description) || strings.TrimSpace(o.Label) == "" {
				return nil, fmt.Errorf("empty option in question %d", i+1)
			}
		}
	}
	if size > 24<<10 {
		return nil, errors.New("shorten the questions")
	}
	return args.Questions, nil
}

func (c *Client) askQuestions(ctx context.Context, call conversation.Call) (string, error) {
	questions, err := parseQuestions(call.Arguments)
	if err != nil {
		return "", err
	}
	if !c.interactive {
		return "(ask_user_question is only available in the interactive shell; ask the user freeform instead)", nil
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if c.questionGate != nil {
		select {
		case c.questionGate <- struct{}{}:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		defer func() { <-c.questionGate }()
	}
	q := &pendingQuestion{id: makeID(), questions: questions, result: make(chan string, 1)}
	c.mu.Lock()
	c.question = q
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.question == q {
			c.question = nil
		}
		c.mu.Unlock()
	}()
	c.emit(Event{Kind: "question", RequestID: q.id, ToolID: call.ID, Questions: questions})
	defer c.emit(Event{Kind: "request-ended", RequestID: q.id})
	select {
	case result := <-q.result:
		// Keep the host's actual answer. Post-tool hooks may rewrite the model's copy.
		if turn, ok := ctx.Value(reviewKey{}).(*turnReviews); ok {
			var pairs []struct{ Question, Answer string }
			if json.Unmarshal([]byte(result), &pairs) == nil {
				for _, pair := range pairs {
					turn.answers = append(turn.answers, riskreview.Answer{Question: pair.Question, Answer: pair.Answer})
				}
			}
		}
		return result, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// Called under the same mutex used by permission answers. A single-use
// request ID binds replies to the exact prompt that the user saw.
func (q *pendingQuestion) answer(raw string) error {
	if raw == "" {
		q.result <- "(user cancelled the question)"
		return nil
	}
	var values []string
	if err := json.Unmarshal([]byte(raw), &values); err != nil || len(values) != len(q.questions) {
		return errors.New("answer every question")
	}
	type pair struct {
		Question string `json:"question"`
		Answer   string `json:"answer"`
	}
	answers := make([]pair, len(values))
	for i, value := range values {
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("question %d needs an answer", i+1)
		}
		answers[i] = pair{q.questions[i].Question, value}
	}
	out, err := json.Marshal(answers)
	if err != nil {
		return err
	}
	if len(out) > 48<<10 {
		return errors.New("shorten the answers to fit in the chat")
	}
	q.result <- string(out)
	return nil
}
