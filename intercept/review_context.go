package intercept

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

const reviewTextLimit = 4000

const BackgroundUserMessage = "user_message"

// ReviewBackground is explicitly bound from the current human message. Generated
// Worker summaries are not accepted. Background cannot override review policy.
type ReviewBackground struct {
	Source    string `json:"source"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}

// ReviewInput contains only the current call and explicitly selected background.
// Execution history and call correlation belong to the separate audit record.
type ReviewInput struct {
	Version    int               `json:"version"`
	WorkingDir string            `json:"working_directory,omitempty"`
	Background *ReviewBackground `json:"background,omitempty"`
	// OperatorPolicy is set in closed mode only: the operator's custom judge
	// prompt, carried as bounded data for the operator_policy question.
	OperatorPolicy *ReviewPolicy   `json:"operator_policy,omitempty"`
	Tool           string          `json:"tool_name"`
	Arguments      json.RawMessage `json:"arguments"`
}

type reviewContextKey struct{}
type reviewEnvironment struct {
	workingDir string
	background ReviewBackground
}

// WithReviewContext explicitly binds the permitted background for one run. Never
// fall back to the raw turn transcript: it may contain the full scheduler prompt.
// This is application wiring, not a model-callable tool.
func WithReviewContext(ctx context.Context, workingDir string, background ReviewBackground) context.Context {
	return context.WithValue(ctx, reviewContextKey{}, reviewEnvironment{workingDir, background})
}

// WithReviewWorkingDirectory preserves only explicitly selected background.
// Chat runs can be human-initiated or scheduled, so the Agent must not infer
// message provenance from the text it receives.
func WithReviewWorkingDirectory(ctx context.Context, workingDir string) context.Context {
	env, _ := ctx.Value(reviewContextKey{}).(reviewEnvironment)
	env.workingDir = workingDir
	return context.WithValue(ctx, reviewContextKey{}, env)
}

func BuildReviewInput(ctx context.Context, tool string, arguments json.RawMessage) (ReviewInput, error) {
	if !utf8.ValidString(tool) || !utf8.Valid(arguments) {
		return ReviewInput{}, errors.New("invalid UTF-8 in tool call")
	}
	d := json.NewDecoder(bytes.NewReader(arguments))
	d.UseNumber()
	if !readReviewValue(d, 0) {
		return ReviewInput{}, errors.New("malformed or ambiguous tool arguments")
	}
	if _, err := d.Token(); err != io.EOF {
		return ReviewInput{}, errors.New("extra data after tool arguments")
	}
	in := ReviewInput{Version: 4, Tool: tool, Arguments: append(json.RawMessage(nil), arguments...)}
	if env, ok := ctx.Value(reviewContextKey{}).(reviewEnvironment); ok {
		in.WorkingDir = env.workingDir
		if !utf8.ValidString(in.WorkingDir) {
			return ReviewInput{}, errors.New("invalid UTF-8 in working directory")
		}
		background := env.background
		if background.Source == BackgroundUserMessage && strings.TrimSpace(background.Text) != "" {
			var cut bool
			background.Text, cut = bounded(background.Text, reviewTextLimit)
			if !utf8.ValidString(background.Text) {
				return ReviewInput{}, errors.New("invalid UTF-8 in review background")
			}
			background.Truncated = background.Truncated || cut
			in.Background = &background
		}
	}
	return in, nil
}

// Do not let a last-key-wins decoder show the reviewer a different operation.
// Outer tool fields can bind to Go struct tags case-insensitively. Nested
// maps (for example environment variables) retain case-sensitive names.
func readReviewValue(d *json.Decoder, depth int) bool {
	if depth > 128 {
		return false
	}
	tok, err := d.Token()
	if err != nil {
		return false
	}
	switch tok {
	case json.Delim('{'):
		seen := make(map[string]struct{})
		for d.More() {
			v, err := d.Token()
			name, ok := v.(string)
			if err != nil || !ok {
				return false
			}
			if depth == 0 {
				name = strings.ToUpper(name)
			}
			if _, exists := seen[name]; exists {
				return false
			}
			seen[name] = struct{}{}
			if !readReviewValue(d, depth+1) {
				return false
			}
		}
		end, err := d.Token()
		return err == nil && end == json.Delim('}')
	case json.Delim('['):
		for d.More() {
			if !readReviewValue(d, depth+1) {
				return false
			}
		}
		end, err := d.Token()
		return err == nil && end == json.Delim(']')
	}
	return true
}
