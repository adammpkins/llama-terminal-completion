package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/hooks"
	"github.com/adammpkins/llama-terminal-completion/internal/models"
	"github.com/adammpkins/llama-terminal-completion/internal/swarm"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

type swarmOptions struct {
	models  []string
	judge   string
	noJudge bool
	json    bool
}

var swarmOpts swarmOptions

var swarmCmd = &cobra.Command{
	Use:   "swarm <task>",
	Short: "Give one task to several models and keep the best answer",
	Long: `Give the same task to several of your models at once and compare the results.
Models that do not fit on the graphics card together wait for each other (see
"models" and "gpus" in the config).

Every model works read-only in the current folder. A judge, the default model
unless --judge names another, picks the best answer, which goes to standard
output. The comparison goes to standard error.`,
	Example: `  lt swarm "how does the scheduler decide who goes first?"
  lt swarm --models fast,smart --judge smart "find the bug in the retry loop"
  lt swarm --no-judge "summarize the TODO comments"`,
	Args: cobra.MinimumNArgs(1),
	RunE: runSwarm,
}

func init() {
	f := swarmCmd.Flags()
	f.StringSliceVar(&swarmOpts.models, "models", nil, "models to ask, by their names in the config; a name given twice is asked twice (default: all)")
	f.StringVar(&swarmOpts.judge, "judge", "", "model that picks the best answer (default: the default model)")
	f.BoolVar(&swarmOpts.noJudge, "no-judge", false, "print every answer instead of picking one")
	f.BoolVar(&swarmOpts.json, "json", false, "print one JSON object")
	rootCmd.AddCommand(swarmCmd)
}

// userCacheDirFunc finds the user's cache folder; tests replace it.
var userCacheDirFunc = os.UserCacheDir

// swarmEntry is one model's attempt.
type swarmEntry struct {
	target  models.Target
	outcome swarm.Outcome
	text    string // the answer
	err     error
	score   int // -1 without one
	tokens  int
}

// swarmReport is the --json output.
type swarmReport struct {
	Task       string           `json:"task"`
	Winner     string           `json:"winner"`
	Reason     string           `json:"reason"`
	Candidates []swarmCandidate `json:"candidates"`
}

type swarmCandidate struct {
	Name     string `json:"name"`
	Model    string `json:"model"`
	Text     string `json:"text"`
	Error    string `json:"error,omitempty"`
	Score    int    `json:"score"` // -1 without one
	Tokens   int    `json:"tokens"`
	WaitedMs int64  `json:"waited_ms"`
	TookMs   int64  `json:"took_ms"`
}

// swarmRun is one lt swarm.
type swarmRun struct {
	opts     swarmOptions
	task     string
	dir      string // the user's folder
	registry *models.Registry
	hooks    *hooks.Set
	entries  []*swarmEntry
	out, log io.Writer
}

func runSwarm(cmd *cobra.Command, args []string) error {
	opts := swarmOpts
	if opts.noJudge && opts.judge != "" {
		return errors.New("--no-judge does not go together with --judge")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	r := &swarmRun{opts: opts, task: strings.Join(args, " "), out: cmd.OutOrStdout(), log: cmd.ErrOrStderr()}
	var err error
	if r.dir, err = os.Getwd(); err != nil {
		return err
	}
	if r.registry, err = models.New(cfg, os.Getenv); err != nil {
		return fmt.Errorf("models in the config: %w", err)
	}
	judge, err := r.registry.Get(opts.judge)
	if err != nil {
		return err
	}
	if r.hooks, err = hooks.Load(hooks.DefaultPath()); err != nil {
		return fmt.Errorf("loading hooks: %w", err)
	}
	if err := r.pickModels(); err != nil {
		return err
	}

	r.ask(ctx)
	if ctx.Err() != nil {
		return errors.New("interrupted")
	}
	if opts.noJudge {
		return r.finish(-1, "", nil)
	}
	verdict, err := r.judge(ctx, judge)
	if ctx.Err() != nil {
		return errors.New("interrupted")
	}
	if err != nil {
		// The work is done and paid for: show it instead of throwing it away.
		return r.finish(-1, "", fmt.Errorf("the judge failed: %w", err))
	}
	for i, e := range r.entries {
		e.score = verdict.Scores[i]
	}
	if verdict.Winner < 0 {
		return r.finish(-1, "", fmt.Errorf("no model gave a usable answer: %s", verdict.Reason))
	}
	return r.finish(verdict.Winner, verdict.Reason, nil)
}

// pickModels turns --models into the entries of the run.
func (r *swarmRun) pickModels() error {
	names := r.opts.models
	if len(names) == 0 {
		all := r.registry.Names()
		if names = all[1:]; len(names) < 2 {
			names = all
		}
	}
	total, seen := map[string]int{}, map[string]int{}
	for _, name := range names {
		t, err := r.registry.Get(strings.TrimSpace(name))
		if err != nil {
			return err
		}
		total[t.Name]++
		r.entries = append(r.entries, &swarmEntry{target: t, score: -1})
	}
	for _, e := range r.entries {
		if name := e.target.Name; total[name] > 1 {
			seen[name]++
			e.target.Name = fmt.Sprintf("%s#%d", name, seen[name])
		}
	}
	if len(r.entries) < 2 {
		r.logf("Only one model is asked. Declare more under \"models\" in the config, or name one twice with --models.\n")
	}
	return nil
}

// worktreeParent returns the folder for lt's own worktrees of a repository.
func worktreeParent(repo string) (string, error) {
	cache, err := userCacheDirFunc()
	if err != nil {
		return "", err
	}
	parent := filepath.Join(cache, "lt", "worktrees", filepath.Base(repo))
	return parent, os.MkdirAll(parent, 0o700)
}

// ask runs the task on every model.
func (r *swarmRun) ask(ctx context.Context) {
	var mapMu sync.Mutex // one repository map at a time is enough work
	jobs := make([]swarm.Job, len(r.entries))
	for i, e := range r.entries {
		jobs[i] = swarm.Job{Target: e.target, Run: func(ctx context.Context) (string, error) {
			rt := &agentRuntime{dir: r.dir, hookSet: r.hooks, window: e.target.ContextWindow}
			rt.client = client.NewClient(e.target.BaseURL, e.target.APIKey, e.target.Model)
			if rt.window == 0 {
				rt.window = rt.client.DiscoverContextWindow(ctx)
			}
			rt.full = roleTools(tools.DefaultRegistry(&tools.Workspace{Root: rt.dir, Shell: cfg.Shell}, nil).ReadOnly())
			a := rt.newAgent()
			a.MaxIterations = agent.SubagentMaxIterations
			a.Registry = a.Registry.Without("delegate_task", "remember")
			audit := auditLogger()
			a.Audit = func(entry agent.AuditEntry) {
				entry.Agent = "swarm:" + e.target.Name
				audit(entry)
			}
			mapMu.Lock()
			task := rt.withProjectContext(ctx, []client.ChatMessage{{Role: "user", Content: r.task}})[0].Content
			mapMu.Unlock()
			text, err := a.Run(ctx, task)
			e.tokens = a.Metrics.TotalTokens
			return text, err
		}}
	}
	outcomes := swarm.RunAll(ctx, gpuScheduler(cfg), jobs, func(name, state string) {
		r.logf("%s: %s\n", name, state)
	})
	for i, e := range r.entries {
		e.outcome, e.text, e.err = outcomes[i], outcomes[i].Text, outcomes[i].Err
	}
}

func (r *swarmRun) judge(ctx context.Context, t models.Target) (swarm.Verdict, error) {
	c := client.NewClient(t.BaseURL, t.APIKey, t.Model)
	window := t.ContextWindow
	if window == 0 {
		window = c.DiscoverContextWindow(ctx)
	}
	// Half the window at three bytes a token leaves room for the verdict.
	budget := 24 << 10
	if window > 0 {
		budget = min(window/2*3, 256<<10)
	}
	ask := func(ctx context.Context, system, user string) (string, error) {
		for {
			limit := answerTokens(window)
			resp, err := c.ChatCompletionWithOptions(
				[]client.ChatMessage{{Role: "system", Content: system}, {Role: "user", Content: user}},
				client.CompletionOptions{MaxTokens: limit, Context: ctx})
			if err != nil {
				return "", err
			}
			if len(resp.Choices) == 0 {
				return "", errors.New("empty answer")
			}
			// Ollama tells the window only of a model that is loaded, which the
			// judge is by now. A judge that thinks needs the larger limit.
			if resp.Choices[0].FinishReason == "length" && window == 0 {
				if window = c.DiscoverContextWindow(ctx); answerTokens(window) > limit {
					continue
				}
			}
			return resp.Choices[0].Message.Content, nil
		}
	}
	cs := make([]swarm.Candidate, len(r.entries))
	for i, e := range r.entries {
		cs[i] = swarm.Candidate{Name: e.target.Name, Text: e.text, Err: e.err}
	}
	return swarm.Judge(ctx, ask, r.task, cs, budget)
}

// finish prints the results and returns err, or an error of its own when
// there is nothing to show.
func (r *swarmRun) finish(winner int, reason string, err error) error {
	usable := false
	for _, e := range r.entries {
		usable = usable || e.err == nil && strings.TrimSpace(e.text) != ""
	}
	if !usable && err == nil {
		err = errors.New("no model gave a usable answer")
	}
	name := ""
	if winner >= 0 {
		name = r.entries[winner].target.Name
	}
	if r.opts.json {
		report := swarmReport{Task: r.task, Winner: name, Reason: reason}
		for _, e := range r.entries {
			c := swarmCandidate{
				Name: e.target.Name, Model: e.target.Model, Text: e.text, Score: e.score, Tokens: e.tokens,
				WaitedMs: e.outcome.Waited.Milliseconds(), TookMs: e.outcome.Took.Milliseconds(),
			}
			if e.err != nil {
				c.Error = e.err.Error()
			}
			report.Candidates = append(report.Candidates, c)
		}
		enc := json.NewEncoder(r.out)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if jerr := enc.Encode(report); jerr != nil {
			return jerr
		}
		return err
	}

	switch {
	case winner >= 0:
		_, _ = fmt.Fprintln(r.out, strings.TrimSpace(r.entries[winner].text))
	case winner < 0:
		for _, e := range r.entries {
			if e.err == nil {
				_, _ = fmt.Fprintf(r.out, "== %s ==\n%s\n\n", e.target.Name, strings.TrimSpace(e.text))
			}
		}
	}
	r.table()
	if winner >= 0 {
		r.logf("Best: %s. %s\n", name, reason)
	}
	return err
}

// table prints one line per model.
func (r *swarmRun) table() {
	w := tabwriter.NewWriter(r.log, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(w, "\nmodel\ttime\twaited\ttokens\tscore\tresult")
	for _, e := range r.entries {
		score, result := "-", "ok"
		if e.score >= 0 {
			score = strconv.Itoa(e.score)
		}
		if e.err != nil {
			result = oneLine(e.err.Error(), 100)
		}
		_, _ = fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%s\t%s\n", e.target.Name,
			e.outcome.Took.Round(100*time.Millisecond), e.outcome.Waited.Round(100*time.Millisecond), e.tokens, score, result)
	}
	_ = w.Flush()
}

func (r *swarmRun) logf(format string, args ...any) {
	_, _ = fmt.Fprintf(r.log, format, args...)
}

// oneLine puts s on one line of at most n characters.
func oneLine(s string, n int) string {
	runes := []rune(strings.Join(strings.Fields(s), " "))
	if len(runes) > n {
		return string(runes[:n-1]) + "…"
	}
	return string(runes)
}
