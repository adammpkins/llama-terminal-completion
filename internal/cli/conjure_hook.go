package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"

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
// reports it instead of calling the hook again without end. LT stands for that
// path and STORE for the folder of the conjured commands.
//
// A "command not found" handler that was there before is called for what lt has
// nothing to say about: lt says so with exit code 125 (LT_CONJURE_EARLIER).
var conjureHooks = map[string]string{
	"bash": `if declare -F command_not_found_handle >/dev/null 2>&1; then
    __lt_old=$(declare -f command_not_found_handle)
    case $__lt_old in
        *'conjure missing'*) ;;
        *) eval "__lt_earlier${__lt_old#command_not_found_handle}" ;;
    esac
    unset __lt_old
fi
command_not_found_handle() {
    local s=127
    if [ -x LT ]; then
        LT_CONJURE_EARLIER=$(declare -F __lt_earlier) LT conjure missing "$@"
        s=$?
        [ $s -ne 125 ] && return $s
    fi
    declare -F __lt_earlier >/dev/null && { __lt_earlier "$@"; return; }
    printf '%s: command not found (lt is no longer where it was)\n' "$1" >&2
    return 127
}
`,
	"zsh": `if (( $+functions[command_not_found_handler] )) && [[ $functions[command_not_found_handler] != *'conjure missing'* ]]; then
    functions[__lt_earlier]=$functions[command_not_found_handler]
fi
command_not_found_handler() {
    local s=127
    if [ -x LT ]; then
        LT_CONJURE_EARLIER=${functions[__lt_earlier]:+1} LT conjure missing "$@"
        s=$?
        [ $s -ne 125 ] && return $s
    fi
    (( $+functions[__lt_earlier] )) && { __lt_earlier "$@"; return; }
    printf '%s: command not found (lt is no longer where it was)\n' "$1" >&2
    return 127
}
`,
	// fish gives its handler neither the pipes nor the redirections of the
	// command and sets the status to 127 whatever it does. So every conjured
	// command is a function of its own, and the handler only makes new ones.
	"fish": `function __lt_sync --on-event fish_prompt
    for f in STORE/*/code.js
        set -l n (string split / -- $f)[-2]
        functions -q -- $n; and continue
        function $n --inherit-variable n
            if test -x LT
                LT conjure run $n $argv
            else
                printf '%s: command not found (lt is no longer where it was)\n' $n >&2
                return 127
            end
        end
    end
end
__lt_sync
if functions -q fish_command_not_found; and not functions fish_command_not_found | string match -q '*conjure missing*'
    functions -q __lt_earlier; or functions -c fish_command_not_found __lt_earlier
end
function fish_command_not_found
    # Ask only about a command that stands alone on a typed line.
    set -l ask
    set -l typed (status current-commandline)
    set -l start '^\s*'(string escape --style=regex -- $argv[1])'(\s[^|<>(]*)?$'
    if not status is-interactive; or not string match -qr -- $start "$typed"
        set ask 0
    end
    set -l earlier
    functions -q __lt_earlier; and set earlier 1
    if test -x LT
        LT_CONJURE_NOASK=$ask LT_CONJURE_EARLIER=$earlier LT conjure missing $argv
        set -l s $status
        __lt_sync
        test $s -ne 125; and return $s
    end
    if test -n "$earlier"
        __lt_earlier $argv
    else
        printf '%s: command not found (lt is no longer where it was)\n' $argv[1] >&2
    end
end
`,
	// PowerShell asks for every name it cannot find, also inside of scripts and
	// again as get-<name>. A conjured command runs wherever it is named, also in
	// ForEach-Object; only what the user typed may lead to a question. The
	// arguments travel in the environment, because PowerShell changes quotes,
	// empty arguments and -a:b on the way to a program.
	"powershell": `$ExecutionContext.InvokeCommand.CommandNotFoundAction = {
    param($name, $found)
    if ($name -cnotmatch '^[a-z0-9][a-z0-9_-]{0,39}$' -or $name -like 'get-*') { return }
    if ($found.CommandOrigin -ne 'Runspace' -and -not (Test-Path -LiteralPath (Join-Path STORE "$name/code.js"))) { return }
    $lt = LT
    if (-not (Test-Path -LiteralPath $lt)) { return }
    $found.CommandScriptBlock = {
        $list = New-Object System.Collections.Generic.List[string]
        $colon = $false
        foreach ($a in $args) {
            if ($null -eq $a) { continue }
            # [string] keeps a number as it was typed: 007 and 1.50.
            $texts = if ($a -is [System.Collections.IList]) { foreach ($v in $a) { [string]$v } } else { [string]$a }
            foreach ($text in $texts) {
                if ($colon) { $list[$list.Count - 1] += $text } else { $list.Add($text) }
                $colon = $null -ne $a.psobject.Properties['<CommandParameterName>'] -and $text.EndsWith(':')
            }
        }
        # UTF-8 both ways, and back to what it was afterwards. Windows PowerShell
        # takes the encoding of a pipe from the global variable only.
        $utf8 = New-Object System.Text.UTF8Encoding $false
        $before = [Console]::OutputEncoding
        $piped = $global:OutputEncoding
        try {
            $global:OutputEncoding = $utf8
            try { [Console]::OutputEncoding = $utf8 } catch {}
            if ($list.Count) { $env:LT_CONJURE_ARGS = [Convert]::ToBase64String($utf8.GetBytes(($list -join [string][char]0) + [char]0)) }
            if ($MyInvocation.ExpectingInput) { $input | & $lt conjure missing $name }
            else { & $lt conjure missing $name }
        } finally {
            Remove-Item Env:LT_CONJURE_ARGS -ErrorAction SilentlyContinue
            $global:OutputEncoding = $piped
            try { [Console]::OutputEncoding = $before } catch {}
        }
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
	store := conjureStore().Dir
	switch args[0] {
	case "powershell":
		exe, store = powershellString(exe), powershellString(store)
	case "fish":
		exe, store = fishString(exe), fishString(filepath.ToSlash(store))
	default:
		// Git Bash takes a Windows path with forward slashes.
		exe = shString(filepath.ToSlash(exe))
	}
	fmt.Print(strings.NewReplacer("LT conjure", exe+" conjure", "-x LT", "-x "+exe, "$lt = LT\n", "$lt = "+exe+"\n", "STORE", store).Replace(hook))
	return nil
}

func shString(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func fishString(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// powershellString writes s in ASCII only. Windows PowerShell reads the output
// of a program in an old code page, which would break a path such as
// C:\Users\José, and it takes several typographic characters for quotes.
func powershellString(s string) string {
	var b strings.Builder
	b.WriteString("'")
	for _, u := range utf16.Encode([]rune(s)) {
		switch {
		case u == '\'':
			b.WriteString("''")
		case u >= 0x20 && u < 0x7f:
			b.WriteByte(byte(u))
		default:
			fmt.Fprintf(&b, "'+[char]0x%04X+'", u)
		}
	}
	b.WriteString("'")
	if strings.Contains(b.String(), "[char]") {
		return "(" + b.String() + ")"
	}
	return b.String()
}
