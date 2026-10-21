// Package llm runs agent prompts through the locally installed Claude Code
// CLI in headless print mode, with tools disabled and a role-specific system
// prompt, returning schema-validated JSON.
package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

type Request struct {
	AgentID string
	CycleID int64
	Stage   string
	Task    string
	Model   string
	Effort  string
	System  string
	Prompt  string
	Schema  map[string]any
	// SchemaInPrompt asks for JSON in plain text (the schema is in the
	// prompt) instead of Claude Code's structured-output mode.
	SchemaInPrompt bool
	// Mock produces the output used when LLM_MODE=mock.
	Mock func() any
}

type Result struct {
	Raw            string
	Output         json.RawMessage
	CostUSD        float64
	InputTokens    int
	OutputTokens   int
	CacheRead      int
	CacheWrite     int
	ThinkingTokens int
	Duration       time.Duration
	Model          string
}

type Runner interface {
	Run(ctx context.Context, r Request) (*Result, error)
}

// ClaudeCLI shells out to `claude -p`.
type ClaudeCLI struct {
	Bin     string
	WorkDir string
	Timeout time.Duration
}

type cliOutput struct {
	Type             string          `json:"type"`
	Subtype          string          `json:"subtype"`
	IsError          bool            `json:"is_error"`
	Result           string          `json:"result"`
	StructuredOutput json.RawMessage `json:"structured_output"`
	TotalCostUSD     float64         `json:"total_cost_usd"`
	Usage            struct {
		InputTokens         int `json:"input_tokens"`
		OutputTokens        int `json:"output_tokens"`
		CacheReadTokens     int `json:"cache_read_input_tokens"`
		CacheCreationTokens int `json:"cache_creation_input_tokens"`
		OutputTokensDetails struct {
			ThinkingTokens int `json:"thinking_tokens"`
		} `json:"output_tokens_details"`
	} `json:"usage"`
	APIErrorStatus any `json:"api_error_status"`
}

func (c *ClaudeCLI) Run(ctx context.Context, r Request) (*Result, error) {
	if err := os.MkdirAll(c.WorkDir, 0o755); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	args := []string{
		"-p",
		"--model", r.Model,
		"--system-prompt", r.System,
		"--tools", "",
		"--output-format", "json",
		"--no-session-persistence",
		"--strict-mcp-config",
		"--setting-sources", "",
		"--disable-slash-commands",
	}
	if r.Effort != "" {
		args = append(args, "--effort", r.Effort)
	}
	if r.Schema != nil && !r.SchemaInPrompt {
		b, _ := json.Marshal(r.Schema)
		args = append(args, "--json-schema", string(b))
	}
	cmd := exec.CommandContext(ctx, c.Bin, args...)
	cmd.Dir = c.WorkDir
	cmd.Stdin = strings.NewReader(r.Prompt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	start := time.Now()
	err := cmd.Run()
	res := &Result{Duration: time.Since(start), Model: r.Model}
	if ctx.Err() == context.DeadlineExceeded {
		return res, fmt.Errorf("claude timed out after %s", c.Timeout)
	}
	var out cliOutput
	if jerr := json.Unmarshal(stdout.Bytes(), &out); jerr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if err == nil {
			err = jerr
		}
		return res, fmt.Errorf("claude: %v: %s", err, truncate(msg, 400))
	}
	res.Raw = out.Result
	res.CostUSD = out.TotalCostUSD
	res.InputTokens = out.Usage.InputTokens
	res.OutputTokens = out.Usage.OutputTokens
	res.CacheRead = out.Usage.CacheReadTokens
	res.CacheWrite = out.Usage.CacheCreationTokens
	res.ThinkingTokens = out.Usage.OutputTokensDetails.ThinkingTokens
	if out.IsError {
		return res, fmt.Errorf("claude error (%s): %s", out.Subtype, truncate(out.Result, 400))
	}
	if r.Schema == nil {
		return res, nil
	}
	if len(out.StructuredOutput) > 0 && string(out.StructuredOutput) != "null" {
		res.Output = out.StructuredOutput
		return res, nil
	}
	if js := ExtractJSON(out.Result); js != "" {
		res.Output = json.RawMessage(js)
		return res, nil
	}
	return res, errors.New("claude returned no structured output")
}

// ExtractJSON returns the outermost JSON object embedded in s, if any.
func ExtractJSON(s string) string {
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start < 0 || end <= start {
		return ""
	}
	cand := s[start : end+1]
	if json.Valid([]byte(cand)) {
		return cand
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// Mock returns canned outputs so the whole firm can be exercised offline.
type Mock struct{}

func (Mock) Run(ctx context.Context, r Request) (*Result, error) {
	start := time.Now()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(time.Duration(300+len(r.Prompt)%700) * time.Millisecond):
	}
	var v any = map[string]any{}
	if r.Mock != nil {
		v = r.Mock()
	}
	b, _ := json.Marshal(v)
	return &Result{Raw: string(b), Output: b, Duration: time.Since(start), Model: r.Model + " (mock)",
		InputTokens: len(r.Prompt) / 4, OutputTokens: len(b) / 4}, nil
}
