package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

// shellBuiltins are commands that no folder in PATH holds, and a few programs
// so well known that nobody should make another one of that name.
var shellBuiltins = strings.Fields(`alias bg bind break builtin case cd clear cls command compgen complete continue copy date declare del dir
dirs echo eval exec exit export false fc fg for function get-content getopts hash help history if jobs kill let local logout md mkdir
move mv popd printf pushd pwd rd read readonly ren return rm rmdir select set shift shopt sleep source sudo suspend test time times trap true type
typeset ulimit umask unalias unset until wait where which while
awk bash bat brew bun cargo cat chmod chown cmake code cp curl cut deno df diff docker du emacs env fd ffmpeg fish find fzf gcc gh git go
grep gzip head htop java jq kubectl less ln ls lt make man nano nc node npm npx nvim open perl php pip pnpm ps python python3 rg rsync ruby
rustc scp sed sh sort ssh tail tar tee tmux top touch tr uniq uv vi vim watch wc wget winget xargs yarn zip zsh`)

// The hooks name the program by its full path: if lt disappears, the shell
// reports a missing file instead of calling the hook again without end.
var conjureHooks = map[string]string{
	"bash": `command_not_found_handle() { %s conjure missing "$@"; }
`,
	"zsh": `command_not_found_handler() { %s conjure missing "$@"; }
`,
	"fish": `function fish_command_not_found
    %s conjure missing $argv
end
`,
	// PowerShell asks for every name it cannot find, also inside of scripts and
	// again as get-<name>. Only what the user typed may lead to a question.
	"powershell": `$ExecutionContext.InvokeCommand.CommandNotFoundAction = {
    param($name, $found)
    if ($found.CommandOrigin -ne 'Runspace' -or $name -cnotmatch '^[a-z0-9][a-z0-9_-]{0,39}$' -or $name -like 'get-*') { return }
    $lt = %s
    if (-not (Test-Path -LiteralPath $lt)) { return }
    $found.CommandScriptBlock = {
        if ($MyInvocation.ExpectingInput) { $input | & $lt conjure missing $name @args }
        else { & $lt conjure missing $name @args }
    }.GetNewClosure()
    $found.StopSearch = $true
}
`,
}

func runConjureHook(_ *cobra.Command, args []string) error {
	hook, ok := conjureHooks[args[0]]
	if !ok {
		return fmt.Errorf("no hook for %q: use bash, zsh, fish or powershell", args[0])
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	switch args[0] {
	case "powershell":
		exe = "'" + strings.ReplaceAll(exe, "'", "''") + "'"
	case "fish":
		exe = "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(exe) + "'"
	default:
		// Git Bash takes a Windows path with forward slashes.
		exe = "'" + strings.ReplaceAll(strings.ReplaceAll(exe, `\`, "/"), "'", `'\''`) + "'"
	}
	fmt.Printf(hook, exe)
	return nil
}
