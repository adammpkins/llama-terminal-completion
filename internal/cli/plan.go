package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/adammpkins/llama-terminal-completion/internal/plans"
	"github.com/spf13/cobra"
)

// ---------------------------------------------------------------------------
// lt plan command
// ---------------------------------------------------------------------------

var planCmd = &cobra.Command{
	Use:   "plan",
	Short: "List and show saved work plans",
	Long: `List and show the work plans saved by 'lt agent --plan'. A plan is the
model's answer to a task in read-only mode: what to change, which files, in
which order, and how to verify it. Plans are stored in your user config
folder, never in the project.

Examples:
  lt plan               # List saved plans, newest first
  lt plan list          # Same as above
  lt plan show last     # Print the most recent plan's body
  lt plan show 20261227-101500-add-a-flag
  lt agent --from-plan last   # Carry a saved plan out`,
	RunE: runPlanList,
}

var planListCmd = &cobra.Command{
	Use:   "list",
	Short: "List saved plans, newest first",
	Args:  cobra.NoArgs,
	RunE:  runPlanList,
}

var planShowCmd = &cobra.Command{
	Use:   "show <name|last>",
	Short: "Print one plan's body, so it can be piped",
	Args:  cobra.ExactArgs(1),
	RunE:  runPlanShow,
}

func init() {
	planCmd.AddCommand(planListCmd, planShowCmd)
	rootCmd.AddCommand(planCmd)
}

// planRunPrompt is what /plan run sends: the plan is already in the
// conversation.
const planRunPrompt = "The plan is approved. Carry it out."

// savePlan stores the answer of a planning turn and returns the line that
// tells the user how to use it.
func savePlan(task, body string) (string, error) {
	cwd, _ := os.Getwd() // only used to warn later; a plan without it is fine
	p, err := plans.Save(plans.Plan{Task: task, CWD: cwd, Model: cfg.Model, Body: body})
	if err != nil {
		return "", fmt.Errorf("the plan was not saved: %w", err)
	}
	return fmt.Sprintf("Plan saved as %s. Run it with: lt agent --from-plan %s", p.Name, p.Name), nil
}

// planTurnNotice saves the answer of a planning turn in a chat and returns what
// to tell the user, and whether there is a plan for /plan run.
func planTurnNotice(task, body string) (string, bool) {
	if strings.TrimSpace(body) == "" {
		return "The model gave no plan. Ask again, or leave with /plan off.", false
	}
	notice, err := savePlan(task, body)
	if err != nil {
		notice = "Warning: " + err.Error()
	}
	return notice + "\nOr continue here with /plan run", true
}

// runPlanList prints every saved plan, newest first: name, date, and the
// first line of the task it was written for.
func runPlanList(cmd *cobra.Command, _ []string) error {
	all, err := plans.List()
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	if len(all) == 0 {
		_, _ = fmt.Fprintln(w, "No saved plans. Create one with: lt agent --plan \"task\"")
		return nil
	}
	for _, p := range all {
		task := p.Task
		if i := strings.IndexByte(task, '\n'); i >= 0 {
			task = task[:i]
		}
		_, _ = fmt.Fprintf(w, "%s  %s  %s\n", p.Name, p.Created.Local().Format("2006-01-02 15:04"), task)
	}
	return nil
}

// runPlanShow prints one plan's body and nothing else, so it can be piped
// into another tool or pasted into a chat.
func runPlanShow(cmd *cobra.Command, args []string) error {
	p, err := plans.Load(args[0])
	if err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	_, _ = fmt.Fprint(w, p.Body)
	if !strings.HasSuffix(p.Body, "\n") {
		_, _ = fmt.Fprintln(w)
	}
	return nil
}
