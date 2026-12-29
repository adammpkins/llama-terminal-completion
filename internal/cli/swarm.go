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
	"github.com/adammpkins/llama-terminal-completion/internal/checkpoint"
	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/gitsafe"
	"github.com/adammpkins/llama-terminal-completion/internal/hooks"
	"github.com/adammpkins/llama-terminal-completion/internal/models"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
	"github.com/adammpkins/llama-terminal-completion/internal/swarm"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
	"github.com/adammpkins/llama-terminal-completion/internal/worktree"
)

type swarmOptions struct {
	models  []string
	judge   string
	noJudge bool
	edit    bool
	check   string
	json    bool
	yes     bool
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
output. The comparison goes to standard error.

With --edit (experimental) every model changes files in a git worktree of its
own instead. It has no shell there. --check runs a command in each worktree,
and a result that fails it cannot win. You see the winner's changes and decide
whether they are applied to your folder.`,
	Example: `  lt swarm "how does the scheduler decide who goes first?"
  lt swarm --models fast,smart --judge smart "find the bug in the retry loop"
  lt swarm --no-judge "summarize the TODO comments"
  lt swarm --edit --check "go test ./..." "fix the failing test"`,
	Args: cobra.MinimumNArgs(1),
	RunE: runSwarm,
}

func init() {
	f := swarmCmd.Flags()
	f.StringSliceVar(&swarmOpts.models, "models", nil, "models to ask, by their names in the config; a name given twice is asked twice (default: all)")
	f.StringVar(&swarmOpts.judge, "judge", "", "model that picks the best answer (default: the default model)")
	f.BoolVar(&swarmOpts.noJudge, "no-judge", false, "print every answer instead of picking one")
	f.BoolVar(&swarmOpts.edit, "edit", false, "let every model change files in its own git worktree (experimental)")
	f.StringVar(&swarmOpts.check, "check", "", "with --edit: command that a result must pass to win")
	f.BoolVar(&swarmOpts.json, "json", false, "print one JSON object; with --edit it applies nothing unless --yes is given")
	f.BoolVarP(&swarmOpts.yes, "yes", "y", false, "with --edit: apply the winner's changes without asking")
	rootCmd.AddCommand(swarmCmd)
}

// userCacheDirFunc finds the user's cache folder; tests replace it.
var userCacheDirFunc = os.UserCacheDir

// swarmEntry is one model's attempt.
type swarmEntry struct {
	target  models.Target
	outcome swarm.Outcome
	tree    *worktree.Tree // with --edit
	keep    bool           // leave the worktree and its branch behind
	text    string         // the answer, or the diff with --edit
	err     error
	check   string // "", "passed" or how it failed
	score   int    // -1 without one
	tokens  int
}

// swarmReport is the --json output.
type swarmReport struct {
	Task       string           `json:"task"`
	Winner     string           `json:"winner"`
	Reason     string           `json:"reason"`
	Applied    bool             `json:"applied"`
	Candidates []swarmCandidate `json:"candidates"`
}

type swarmCandidate struct {
	Name     string `json:"name"`
	Model    string `json:"model"`
	Text     string `json:"text"`
	Error    string `json:"error,omitempty"`
	Score    int    `json:"score"` // -1 without one
	Check    string `json:"check,omitempty"`
	Branch   string `json:"branch,omitempty"` // only when it was kept
	Tokens   int    `json:"tokens"`
	WaitedMs int64  `json:"waited_ms"`
	TookMs   int64  `json:"took_ms"`
}

// swarmRun is one lt swarm.
type swarmRun struct {
	opts     swarmOptions
	task     string
	dir      string // the user's folder, or the top of the repository with --edit
	registry *models.Registry
	hooks    *hooks.Set
	entries  []*swarmEntry
	out, log io.Writer
}

func runSwarm(cmd *cobra.Command, args []string) error {
	opts := swarmOpts
	if opts.check != "" && !opts.edit {
		return errors.New("--check needs --edit")
	}
	if opts.noJudge && (opts.edit || opts.judge != "") {
		return errors.New("--no-judge does not go together with --edit or --judge")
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
	if opts.edit {
		defer r.removeTrees()
		if err := r.createTrees(ctx); err != nil {
			return err
		}
	}

	r.ask(ctx)
	if opts.edit && ctx.Err() == nil {
		r.collectEdits(ctx)
	}
	if ctx.Err() != nil {
		return errors.New("interrupted")
	}
	if opts.noJudge {
		return r.finish(-1, "", false, nil)
	}
	verdict, err := r.judge(ctx, judge)
	if ctx.Err() != nil {
		return errors.New("interrupted")
	}
	if err != nil {
		// The work is done and paid for: show it instead of throwing it away.
		for _, e := range r.entries {
			e.keep = e.tree != nil && e.err == nil
		}
		return r.finish(-1, "", false, fmt.Errorf("the judge failed: %w", err))
	}
	for i, e := range r.entries {
		e.score = verdict.Scores[i]
	}
	if verdict.Winner < 0 {
		return r.finish(-1, "", false, fmt.Errorf("no model gave a usable answer: %s", verdict.Reason))
	}
	applied := false
	if opts.edit {
		applied, err = r.apply(ctx, r.entries[verdict.Winner])
	}
	return r.finish(verdict.Winner, verdict.Reason, applied, err)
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

// createTrees gives every entry a worktree of the user's last commit.
func (r *swarmRun) createTrees(ctx context.Context) error {
	if !gitInsideWorkTree(ctx, r.dir) {
		return errors.New("--edit needs a git repository")
	}
	dirty, err := worktree.Dirty(ctx, r.dir)
	if err != nil {
		return err
	}
	if dirty {
		return errors.New("--edit starts from the last commit, and this folder has uncommitted changes: commit or stash them first")
	}
	// Differences name files from the top of the repository.
	r.dir = repoTop(ctx, r.dir)
	parent, err := worktreeParent(r.dir)
	if err != nil {
		return err
	}
	stamp := time.Now().Format("20060102-150405")
	for i, e := range r.entries {
		if e.tree, err = worktree.Create(ctx, r.dir, parent, fmt.Sprintf("swarm-%s-%d", stamp, i+1)); err != nil {
			return err
		}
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

// removeTrees cleans up, also after an interrupt.
func (r *swarmRun) removeTrees() {
	for _, e := range r.entries {
		if e.tree == nil {
			continue
		}
		if e.keep {
			r.logf("Kept: %s in %s\n", e.tree.Branch, e.tree.Dir)
			continue
		}
		if err := e.tree.Remove(context.Background(), true); err != nil {
			r.logf("Could not remove the worktree %s: %v\n", e.tree.Dir, err)
		}
	}
}

// ask runs the task on every model.
func (r *swarmRun) ask(ctx context.Context) {
	var mapMu sync.Mutex // one repository map at a time is enough work
	jobs := make([]swarm.Job, len(r.entries))
	for i, e := range r.entries {
		jobs[i] = swarm.Job{Target: e.target, Run: func(ctx context.Context) (string, error) {
			rt := &agentRuntime{dir: r.dir, hookSet: r.hooks, window: e.target.ContextWindow}
			if e.tree != nil {
				rt.dir = e.tree.Dir
			}
			rt.client = client.NewClient(e.target.BaseURL, e.target.APIKey, e.target.Model)
			if rt.window == 0 {
				rt.window = rt.client.DiscoverContextWindow(ctx)
			}
			rt.full = tools.DefaultRegistry(&tools.Workspace{Root: rt.dir, Shell: cfg.Shell}, nil)
			if e.tree != nil {
				rt.full = rt.full.Without("run_command")
			} else {
				rt.full = rt.full.ReadOnly()
			}
			a := rt.newAgent()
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

// collectEdits commits what every model changed, checks it, and makes the
// difference the text to judge.
func (r *swarmRun) collectEdits(ctx context.Context) {
	for _, e := range r.entries {
		if e.err != nil {
			continue
		}
		e.text = ""
		_, changed, err := e.tree.Commit(ctx, "lt swarm: "+oneLine(r.task, 60))
		if err == nil && !changed {
			err = errors.New("made no changes")
		}
		if err == nil {
			e.text, err = e.tree.Diff(ctx)
		}
		if err != nil {
			e.err = err
			continue
		}
		if r.opts.check == "" {
			continue
		}
		r.logf("%s: checking\n", e.target.Name)
		e.check = "passed"
		if out, err := shellrun.RunCaptureIn(ctx, e.tree.Dir, r.opts.check, cfg.Shell); err != nil {
			e.check = "failed: " + err.Error()
			r.logf("%s: check failed\n%s\n", e.target.Name, strings.TrimSpace(lastBytes(out, 2000)))
		}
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
		cs[i] = swarm.Candidate{Name: e.target.Name, Text: e.text, Err: e.err, CheckRan: e.check != "", CheckOK: e.check == "passed"}
	}
	return swarm.Judge(ctx, ask, r.task, cs, budget)
}

// apply shows the winner's changes and brings them into the user's folder
// once the user agrees. What is not applied stays on its branch.
func (r *swarmRun) apply(ctx context.Context, winner *swarmEntry) (bool, error) {
	winner.keep = true
	if !r.opts.json {
		_, _ = fmt.Fprintln(r.out, shellrun.Visible(strings.TrimSpace(winner.text)))
	}
	if !r.opts.yes {
		if r.opts.json || stdinStatFunc() {
			return false, nil
		}
		if ok, err := shellrun.Confirm("Apply these changes to your folder? [y/N]: ", stdinForConfirm, r.log); err != nil || !ok {
			return false, err
		}
	}
	mgr := checkpoint.NewManager(r.dir, "")
	if _, err := mgr.Capture(); err != nil {
		return false, fmt.Errorf("taking a checkpoint: %w", err)
	}
	_ = mgr.Prune(checkpoint.MaxRetention)
	filters, err := gitsafe.FilterArgs(ctx, r.dir)
	if err != nil {
		return false, fmt.Errorf("read the git filters: %w", err)
	}
	// Not --3way: that one leaves conflict markers behind when it fails.
	cmd := gitsafe.Command(ctx, r.dir, append(filters, "apply")...)
	cmd.Stdin = strings.NewReader(winner.text)
	if out, err := cmd.CombinedOutput(); err != nil {
		return false, fmt.Errorf("the changes no longer fit your folder, which is as it was; they are kept on the branch %s: %w\n%s", winner.tree.Branch, err, strings.TrimSpace(string(out)))
	}
	winner.keep = false
	return true, nil
}

// finish prints the results and returns err, or an error of its own when
// there is nothing to show.
func (r *swarmRun) finish(winner int, reason string, applied bool, err error) error {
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
		report := swarmReport{Task: r.task, Winner: name, Reason: reason, Applied: applied}
		for _, e := range r.entries {
			c := swarmCandidate{
				Name: e.target.Name, Model: e.target.Model, Text: e.text, Score: e.score, Check: e.check, Tokens: e.tokens,
				WaitedMs: e.outcome.Waited.Milliseconds(), TookMs: e.outcome.Took.Milliseconds(),
			}
			if e.err != nil {
				c.Error = e.err.Error()
			}
			if e.keep {
				c.Branch = e.tree.Branch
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
	case winner >= 0 && !r.opts.edit:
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
	if r.opts.edit && winner >= 0 {
		if applied {
			r.logf("Applied. `lt undo` takes it back.\n")
		} else if err == nil {
			r.logf("Not applied. To take the changes later: git merge %s\n", r.entries[winner].tree.Branch)
		}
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
		switch {
		case e.err != nil:
			result = oneLine(e.err.Error(), 100)
		case e.check != "":
			result = "check " + oneLine(e.check, 100)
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
