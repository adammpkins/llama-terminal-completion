package conjure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"unicode"

	"github.com/adammpkins/llama-terminal-completion/internal/client"
)

// Needs is what a command may look at besides its arguments and standard input.
// The user approves it once, before any code is written. The code never names a
// folder or a program: it asks for number 1 of what is written here.
type Needs struct {
	Folders  []Folder  `yaml:"folders,omitempty" json:"folders"`
	Programs []Program `yaml:"programs,omitempty" json:"programs"`
}

// Folder is a place whose files a command may list and perhaps read.
type Folder struct {
	// Folder is a full path, a path that starts with ~, or "." for the folder
	// in which the command runs.
	Folder string `yaml:"folder" json:"folder"`
	// Files are patterns for paths in that folder. * is part of one name, **
	// any number of folders. Neither finds hidden names.
	Files []string `yaml:"files" json:"files"`
	// Read allows the text of the files too, not only names, sizes and dates.
	Read bool   `yaml:"read,omitempty" json:"read"`
	Why  string `yaml:"why,omitempty" json:"why"`
}

// Program is one command line that a command may have run, word for word.
type Program struct {
	Run []string `yaml:"run" json:"run"`
	Why string   `yaml:"why,omitempty" json:"why"`
}

const (
	maxNeeds    = 3 // folders, and programs
	maxPatterns = 6
)

// Empty reports whether the command needs nothing but text.
func (n Needs) Empty() bool { return len(n.Folders)+len(n.Programs) == 0 }

// String is a short form for the model.
func (n Needs) String() string {
	var parts []string
	for _, f := range n.Folders {
		parts = append(parts, strings.Join(f.Files, ", ")+" in "+f.Folder)
	}
	for _, p := range n.Programs {
		parts = append(parts, strings.Join(p.Run, " "))
	}
	return strings.Join(parts, "; ")
}

// Same reports whether two needs allow the same. The reasons do not count.
func (n Needs) Same(o Needs) bool {
	return slices.EqualFunc(n.Folders, o.Folders, func(a, b Folder) bool {
		return a.Folder == b.Folder && a.Read == b.Read && slices.Equal(a.Files, b.Files)
	}) && slices.EqualFunc(n.Programs, o.Programs, func(a, b Program) bool { return slices.Equal(a.Run, b.Run) })
}

// Check refuses what no command may have, whatever the user would say to it.
// It holds for shared recipes too, and looks at nothing on the computer.
func (n Needs) Check() error {
	if len(n.Folders) > maxNeeds || len(n.Programs) > maxNeeds {
		return fmt.Errorf("a command may use at most %d folders and %d programs", maxNeeds, maxNeeds)
	}
	for _, f := range n.Folders {
		if err := f.check(); err != nil {
			return err
		}
	}
	for _, p := range n.Programs {
		if err := p.check(); err != nil {
			return err
		}
	}
	return nil
}

// maxShownText is the longest pattern or reason. Longer ones could push the
// rest of the question off the screen.
const maxShownText = 120

// blanks are letters by name and nothing to see.
const blanks = "\u2800\u3164\u115f\u1160\uffa0"

func plainLine(s string) bool {
	return !strings.ContainsFunc(s, func(r rune) bool { return !unicode.IsPrint(r) || strings.ContainsRune(blanks, r) })
}

var drive = regexp.MustCompile(`^[A-Za-z]:/`)

func (f Folder) check() error {
	bad := func(why string) error { return fmt.Errorf("the folder %q cannot be used: %s", f.Folder, why) }
	p := strings.ReplaceAll(f.Folder, `\`, "/")
	switch {
	case !plainLine(f.Folder) || !plainLine(f.Why):
		return bad("it has special characters in it")
	case len(f.Folder) > 2*maxShownText || len(f.Why) > maxShownText:
		return bad("the folder or the reason is too long to be read before a yes")
	case strings.HasPrefix(p, "//"):
		// Even a look whether it exists would send the user's name to a server.
		return bad("it is on another computer")
	case p != "." && p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, "/") && !drive.MatchString(p):
		return bad(`write a full path, a path that starts with ~/, or "." for the folder in which the command runs`)
	case slices.Contains(strings.Split(p, "/"), ".."):
		return bad("no .. in it")
	case strings.Contains(drive.ReplaceAllString(p, ""), ":"):
		return bad("no : in it")
	case isPrivate(p):
		return bad("passwords and keys are kept there")
	case len(f.Files) == 0 || len(f.Files) > maxPatterns:
		return bad(fmt.Sprintf(`"files" needs 1 to %d patterns, such as "*.txt"`, maxPatterns))
	}
	top := p == "~" || strings.Trim(drive.ReplaceAllString(p, ""), "/") == "" && p != "."
	for _, g := range f.Files {
		parts := strings.Split(g, "/")
		switch _, err := path.Match(g, "x"); {
		case err != nil || g == "" || !plainLine(g) || len(g) > maxShownText:
			return bad(fmt.Sprintf("%q is no pattern", g))
		case strings.ContainsAny(g, `\:`) || strings.HasPrefix(g, "/") || slices.Contains(parts, "..") || slices.Contains(parts, ".") || slices.Contains(parts, ""):
			return bad(fmt.Sprintf("the pattern %q must be a path inside the folder, with / between the parts", g))
		case isPrivate(g):
			return bad(fmt.Sprintf("%q is a place for passwords and keys", g))
		case top && slices.Contains(parts, "**"):
			return bad("** in it would be the whole disk or everything the user has; name a folder further in")
		}
	}
	return nil
}

// Names of folders and files that hold passwords, keys or logins. A command
// never sees them, not even their names.
var (
	privateFolders = strings.Fields(".ssh .gnupg .aws .azure .kube .docker .password-store .git .hg .svn .config/gcloud .config/gh .config/rclone .gem .m2 keychains microsoft/credentials microsoft/protect microsoft/vault rclone")
	privateFiles   = regexp.MustCompile(`(?i)^(\.env.*|\.netrc|_netrc|\.npmrc|\.pypirc|\.pgpass|\.htpasswd|\.git-credentials|\.[a-z]*_history|consolehost_history\.txt|id_(rsa|dsa|ecdsa|ed25519).*|.*\.(pem|key|pfx|p12|ppk|kdbx?|keystore|jks|ovpn|keychain(-db)?)|credentials?(\..*)?|secrets?(\..*)?|login data.*|web data.*|cookies(\.sqlite|\.binarycookies)?(-.*)?|logins\.json|key[34]\.db|signons\.sqlite|local state|ntuser\..*|wallet\.dat)$`)
)

// isPrivate reports whether a path leads to such a place.
func isPrivate(p string) bool {
	p = strings.ToLower(strings.ReplaceAll(p, `\`, "/"))
	parts := strings.Split(p, "/")
	for i := range parts {
		parts[i] = strings.TrimRight(parts[i], ". ") // Windows drops them
		if parts[i] != "" && privateFiles.MatchString(parts[i]) {
			return true
		}
	}
	all := "/" + strings.Join(parts, "/") + "/"
	if strings.Contains(all, "/github cli/") {
		return true
	}
	return slices.ContainsFunc(privateFolders, func(f string) bool { return strings.Contains(all, "/"+f+"/") })
}

// matches reports whether a path below a folder fits one of the patterns. With
// start, the path is a folder on the way to something that may fit.
func (f Folder) matches(rel string, start bool) bool {
	return slices.ContainsFunc(f.Files, func(g string) bool {
		return matchParts(strings.Split(strings.ToLower(g), "/"), strings.Split(strings.ToLower(rel), "/"), start)
	})
}

func matchParts(pattern, parts []string, start bool) bool {
	if len(parts) == 0 {
		return start && len(pattern) > 0 || len(pattern) == 0
	}
	if len(pattern) == 0 {
		return false
	}
	hidden := strings.HasPrefix(parts[0], ".")
	if pattern[0] == "**" {
		return matchParts(pattern[1:], parts, start) || !hidden && matchParts(pattern, parts[1:], start)
	}
	if hidden && !strings.HasPrefix(pattern[0], ".") {
		return false
	}
	ok, err := path.Match(pattern[0], parts[0])
	return err == nil && ok && matchParts(pattern[1:], parts[1:], start)
}

// Programs that would undo the point of an approval: what they do is not what
// their command line shows, or it does more than look.
var (
	runsCode = strings.Fields(`sh bash dash ash ksh zsh fish csh tcsh nu elvish xonsh cmd command powershell pwsh powershell_ise wsl busybox toybox
python python2 python3 pythonw py pypy pypy3 node nodejs deno bun tsx ruby irb perl php lua luajit tclsh wish osascript java javaw jshell scala groovy julia r rscript ghci swift
awk gawk mawk nawk sed ed ex vi vim nvim emacs nano less more man make gmake cmake ninja just gdb lldb wscript cscript mshta rundll32 regsvr32 installutil msbuild forfiles hh
env xargs parallel sudo doas su runas gsudo pkexec nohup setsid time timeout nice ionice watch start open xdg-open explorer script expect screen tmux strace ltrace chroot unshare nsenter flock find fd rg ack ag entr eval exec lt sqlite3 psql mysql sqlcmd ssh-agent bcdedit wmic coreutils
stdbuf conhost openconsole wt pcalua scriptrunner taskset chrt setarch linux32 linux64 prlimit systemd-run systemd-inhibit dbus-run-session runuser caffeinate arch xcrun unbuffer catchsegv ld.so ld-linux cmstp msdt control xwizard dnx
dotnet vagrant mvn gradle gradlew ant rake mix sbt task mage meson bazel tox nox pytest fastlane gcc g++ cc c++ clang clang++ rustc zig tcc go-run dart elixir erl escript racket sbcl guile ocaml raku ipython jupyter hg svn
view rview rvim vimdiff editor sensible-editor pager sensible-pager run-parts run-mailcap`)
	webPrograms = strings.Fields(`curl wget wget2 aria2c http https httpie xh ssh scp sftp ftp tftp telnet nc ncat netcat socat rsync rclone gh glab hub aws az gcloud kubectl helm terraform ansible heroku vercel netlify firebase
ping ping6 tracert traceroute nslookup dig host whois nmap openssl certutil bitsadmin npm npx pnpm yarn pip pip3 pipx uv uvx poetry conda gem bundle composer cargo rustup winget choco scoop snap flatpak apt apt-get aptitude dnf yum pacman zypper apk port
lynx w3m links yt-dlp youtube-dl mail sendmail msg ollama claude codex gemini
finger certreq winrs nmcli`)
	changesThings = strings.Fields(`rm rmdir del erase rd mv move ren rename cp copy xcopy robocopy ln mklink dd mkfs fdisk parted diskpart format kill pkill killall taskkill tskill shutdown reboot halt poweroff logoff chmod chown chgrp chattr attrib icacls takeown cacls setx
tee truncate shred touch mkdir md install patch msiexec crontab at useradd userdel usermod passwd mount umount swapoff sysctl modprobe insmod rmmod iptables ufw netsh vssadmin wevtutil defaults diskutil csrutil spctl pmset gsettings dconf fsutil sfc dism chkdsk ffmpeg magick convert reg regedit net net1 cipher tar zip unzip 7z gzip gunzip clip pbcopy xclip xsel wl-copy
expand makecab print replace esentutl extrac32 powercfg bcdboot ifconfig route dmesg nvidia-settings`)
	// Programs that can do either are allowed for these first words only.
	looksOnly = map[string][]string{
		"git":        strings.Fields("log status diff show ls-files ls-tree rev-parse rev-list describe shortlog for-each-ref branch tag remote stash worktree"),
		"docker":     strings.Fields("ps images stats top port version"),
		"podman":     strings.Fields("ps images stats top port version"),
		"systemctl":  strings.Fields("status show list-units list-unit-files list-timers list-sockets is-active is-enabled is-failed"),
		"journalctl": {""}, "launchctl": {"list", "print"}, "sc": {"query", "queryex", "qc"},
		"schtasks": {"/query"}, "brew": {"list"}, "go": {"version", "env"}, "adb": {"devices"},
		"ip":          strings.Fields("addr address link route neigh a r"),
		"timedatectl": {"status", "show", "list-timezones"}, "hostnamectl": {"status"}, "loginctl": {"list-sessions", "list-users"},
	}
	doing = strings.Fields("install uninstall remove delete update upgrade start stop restart kill set add push pull exec execute run eval write create enable disable output")
	// looks are programs that are known to only look, whatever follows them,
	// with the rules of checkLooks. A recipe from someone else can name only
	// these and the ones in looksOnly.
	looks = strings.Fields(`tasklist systeminfo driverquery getmac ipconfig quser vol whoami
ps df uptime free lsblk lscpu lsusb lspci lsmod lsof ss netstat who w last id groups uname nproc getconf locale vm_stat ioreg sw_vers system_profiler date hostname nvidia-smi which`)
	// Windows drops a dot at the end of a name, so none is allowed there.
	programWord = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._+-]{0,62}[A-Za-z0-9_+-])?$`)
	versioned   = regexp.MustCompile(`[-.]?\d+(\.\d+)*$`)
	anAddress   = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]+://|^\\\\|^//`)
)

// programBase is the name that decides what a program may do: "python3.12" is
// python and "GIT.EXE" is git.
func programBase(name string) string {
	name = strings.ToLower(name)
	for _, end := range []string{".exe", ".com", ".cmd", ".bat"} {
		name = strings.TrimSuffix(name, end)
	}
	return name
}

// forbidden says why no command may run a program of this name.
func forbidden(name string) string {
	is := func(list []string) bool {
		return slices.Contains(list, name) || slices.Contains(list, versioned.ReplaceAllString(name, ""))
	}
	switch {
	case is(runsCode) || strings.HasPrefix(name, "ld-linux"):
		return "it can run any code or program, so a yes to it would be a yes to anything"
	case is(webPrograms):
		return "it can use the network, which commands may not"
	case is(changesThings):
		return "it can change the computer, and commands may only look"
	}
	return ""
}

// Known reports whether lt knows that the program only looks.
func (p Program) Known() bool {
	name := programBase(p.Run[0])
	_, some := looksOnly[name]
	return some || slices.Contains(looks, name)
}

func (p Program) check() error {
	if len(p.Run) == 0 {
		return errors.New(`"run" is empty`)
	}
	line := strings.Join(p.Run, " ")
	bad := func(why string) error { return fmt.Errorf("the program `%s` cannot be used: %s", line, why) }
	name := programBase(p.Run[0])
	if !programWord.MatchString(p.Run[0]) {
		return bad(`the first word of "run" must be the plain name of a program`)
	}
	if len(p.Run) > 24 || len(line) > 1000 {
		return bad("the line is too long to be read before a yes")
	}
	for _, a := range append(p.Run, p.Why) {
		if !plainLine(a) {
			return bad("it has special characters in it")
		}
		if anAddress.MatchString(a) {
			return bad("commands have no way to the network")
		}
		if isPrivate(a) {
			return bad("passwords and keys are kept there")
		}
	}
	if len(p.Why) > maxShownText {
		return bad("the reason is too long to be read before a yes")
	}
	if why := forbidden(name); why != "" {
		return bad(why)
	}
	if words, ok := looksOnly[name]; ok && words[0] != "" {
		if len(p.Run) < 2 || !slices.Contains(words, p.Run[1]) {
			return bad("only these uses of it just look: " + strings.Join(words, ", "))
		}
	} else if !ok {
		for _, a := range p.Run[1:] {
			if w, _, _ := strings.Cut(strings.ToLower(strings.TrimLeft(a, "-/")), "="); slices.Contains(doing, w) {
				return bad(fmt.Sprintf("%q sounds like more than a look", a))
			}
		}
	}
	if err := checkLooks(name, p.Run[1:]); err != nil {
		return bad(err.Error())
	}
	return nil
}

// checkLooks holds the rules for single programs whose options can do more than
// look.
func checkLooks(name string, args []string) error {
	option := func(a string) string { a, _, _ = strings.Cut(a, "="); return a }
	some := func(why string, options ...string) error {
		for _, a := range args {
			if o := option(a); shortens(o, options...) {
				return fmt.Errorf("%s %s", o, why)
			}
		}
		return nil
	}
	switch name {
	case "tasklist", "systeminfo", "driverquery", "getmac", "schtasks", "quser":
		for _, a := range args {
			o, _, _ := strings.Cut(strings.ToLower(a), ":")
			if o = "/" + strings.TrimLeft(o, "-/"); strings.HasPrefix("/server", o) && len(o) > 1 || o == "/u" || o == "/p" {
				return fmt.Errorf("%s asks another computer", a)
			}
		}
	case "ipconfig":
		if len(args) > 1 || len(args) == 1 && !slices.Contains([]string{"/all", "/displaydns"}, strings.ToLower(args[0])) {
			return errors.New("only /all or /displaydns may follow it")
		}
	case "nvidia-smi":
		for _, a := range args {
			if !strings.HasPrefix(a, "--query-") && !strings.HasPrefix(a, "--format=") && a != "-L" {
				return errors.New("only -L, --query-... and --format=... may follow it")
			}
		}
	case "date":
		if slices.ContainsFunc(args, func(a string) bool { return !strings.HasPrefix(a, "+") && a != "-u" && !strings.EqualFold(a, "/t") }) {
			return errors.New("it can set the clock")
		}
	case "hostname":
		if len(args) > 0 {
			return errors.New("it can set the name of the computer")
		}
	case "du":
		for _, a := range args {
			if strings.HasPrefix(a, "--f") || strings.HasPrefix(a, "--e") || strings.HasPrefix(a, "-X") {
				return fmt.Errorf("%s reads another file", a)
			}
		}
	case "where":
		if slices.ContainsFunc(args, func(a string) bool { return strings.EqualFold(strings.TrimLeft(a, "-/"), "r") }) {
			return errors.New("it would search whole folders")
		}
	case "ps":
		for i, a := range args {
			value := i > 0 && strings.HasPrefix(args[i-1], "-") && strings.HasSuffix(strings.ToLower(args[i-1]), "o")
			if !value && !strings.HasPrefix(a, "-") && strings.Contains(a, "e") || !strings.HasPrefix(a, "--") && strings.HasPrefix(a, "-") && strings.Contains(a, "E") {
				return fmt.Errorf("%s shows the variables of other programs, which can hold keys", a)
			}
		}
	case "sort", "uniq":
		return errors.New("the code can do that itself")
	case "ss":
		for _, a := range args {
			if shortens(option(a), "--kill", "--diag", "--filter") || !strings.HasPrefix(a, "--") && strings.HasPrefix(a, "-") && strings.ContainsAny(a, "KDF") {
				return errors.New("it can close connections and write files")
			}
		}
	case "systemctl", "loginctl", "hostnamectl", "timedatectl":
		for _, a := range args {
			if !strings.HasPrefix(a, "--") && strings.HasPrefix(a, "-") && strings.ContainsAny(a, "HM") {
				return fmt.Errorf("%s asks another computer", a)
			}
		}
		return some("asks another computer", "--host", "--machine")
	case "journalctl":
		for _, a := range args {
			if o := option(a); strings.HasPrefix(o, "--vac") || strings.HasPrefix(o, "--ro") || strings.HasPrefix(o, "--fl") || strings.HasPrefix(o, "--sy") || strings.HasPrefix(o, "--rel") || strings.HasPrefix(o, "--sm") || strings.HasPrefix(o, "--set") || strings.HasPrefix(o, "--up") || strings.HasPrefix(o, "--cu") {
				return fmt.Errorf("%s changes the journal", o)
			}
		}
	case "go":
		if slices.ContainsFunc(args, func(a string) bool { return slices.Contains([]string{"-w", "-u", "--w", "--u"}, option(a)) }) {
			return errors.New("it would change settings")
		}
	case "ip":
		for _, a := range args[1:] {
			if !slices.Contains([]string{"show", "list", "ls"}, a) {
				return errors.New(`only "show" is allowed after that`)
			}
		}
	case "git":
		return checkGit(args)
	}
	return nil
}

// shortens reports whether o is one of the options, or a shortened form of one,
// such as --outp for --output.
func shortens(o string, options ...string) bool {
	return len(o) > 2 && slices.ContainsFunc(options, func(full string) bool { return strings.HasPrefix(full, o) })
}

// gitOptions are the options that git may get, with any command. Many others
// start a program that the repository names (-v, --help, --textconv), write
// files or look at other folders.
var (
	gitOptions = strings.Fields(`-- --oneline --all --graph --stat --numstat --shortstat --name-only --name-status --no-merges --merges --reverse --first-parent
--no-color --no-renames --cached --staged --date --format --pretty --since --until --after --before --author --committer --grep --max-count --skip --branches --tags --remotes
--decorate --no-decorate --abbrev-commit --abbrev --diff-filter --follow --patch --no-patch --exclude --unified --left-right --topo-order --date-order --author-date-order --no-walk
--porcelain --short --branch --untracked-files --ignored --others --modified --deleted --stage --exclude-standard --count --sort --verify --show-toplevel
--abbrev-ref --is-inside-work-tree --long --always --summary --numbered --email --merged --no-merged --contains --points-at --show-current --list --verbose
-p -i -s -w -z -b -n -o -d -r -t -l -a -e -sn -sne -ns -sb -M -C`)
	gitCount = regexp.MustCompile(`^-(n|U)?\d+$`)
)

func checkGit(args []string) error {
	for _, a := range args[1:] {
		o, _, _ := strings.Cut(a, "=")
		if strings.HasPrefix(a, "-") {
			known := slices.Contains(gitOptions, o) || gitCount.MatchString(a)
			switch o {
			case "-v", "-vv", "--verbose": // these only say more there, and start programs elsewhere
				known = args[0] == "branch" || args[0] == "remote"
			case "-c": // --cached there, a merge with the programs of the folder elsewhere
				known = args[0] == "ls-files"
			}
			if !known {
				return fmt.Errorf("%s is no option that is known to only look", o)
			}
			continue
		}
		p := strings.ReplaceAll(a, `\`, "/")
		if filepath.IsAbs(a) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") || drive.MatchString(p) || strings.EqualFold(p, "nul") || slices.Contains(strings.Split(p, "/"), "..") {
			return fmt.Errorf("%s leads out of the repository", a)
		}
		if isPrivate(strings.ReplaceAll(p, ":", "/")) {
			return fmt.Errorf("%s is a place for passwords and keys", a)
		}
	}
	rest := args[1:]
	only := func(options ...string) error {
		listed := slices.Contains(rest, "--list") || slices.Contains(rest, "-l")
		for _, a := range rest {
			o, _, joined := strings.Cut(a, "=")
			if (o == "--format" || o == "--sort") && !joined {
				return fmt.Errorf("write %s=... as one word", o) // else it swallows --list
			}
			if !slices.Contains(options, o) && (strings.HasPrefix(a, "-") || !listed) {
				return fmt.Errorf("git %s with %q could change something; use only: %s", args[0], a, strings.Join(options, " "))
			}
		}
		return nil
	}
	switch args[0] {
	case "branch":
		return only("--list", "-l", "--all", "-a", "--remotes", "-r", "-v", "-vv", "--verbose", "--format", "--sort", "--show-current", "--merged", "--no-merged", "--no-color")
	case "tag":
		return only("--list", "-l", "--format", "--sort", "--merged", "--no-merged", "--no-color")
	case "remote":
		return only("-v", "--verbose")
	case "stash", "worktree":
		if len(rest) == 0 || rest[0] != "list" {
			return fmt.Errorf("only git %s list just looks", args[0])
		}
		if slices.ContainsFunc(rest[1:], func(a string) bool {
			return a != "--porcelain" && !strings.HasPrefix(a, "--format=") && !strings.HasPrefix(a, "--date=")
		}) {
			return fmt.Errorf("only --format, --date or --porcelain may follow git %s list", args[0])
		}
	}
	return nil
}

var (
	homeFunc = os.UserHomeDir
	aVar     = regexp.MustCompile(`^(?:%([A-Za-z_()0-9]+)%|\$env:([A-Za-z_()0-9]+)|\$\{?([A-Za-z_0-9]+)\}?)`)
)

// WithoutHome writes ~ for the user's home, which has their name in it.
func WithoutHome(s string) string {
	home, err := homeFunc()
	if err != nil || len(home) < 2 {
		return s
	}
	how := "(?i)"
	if runtime.GOOS == "linux" {
		how = ""
	}
	parts := strings.FieldsFunc(home, func(r rune) bool { return r == '/' || r == '\\' })
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}
	start := ""
	if strings.HasPrefix(home, "/") {
		start = "/"
	}
	return regexp.MustCompile(how+start+strings.Join(parts, `[/\\]+`)).ReplaceAllString(s, "~")
}

func tidyWhy(s string) string { return cutText(strings.Join(strings.Fields(s), " "), maxShownText-4) }

// tidy brings what a model wrote into the form that a recipe has. The user's
// home becomes ~, so that no recipe tells their name.
func (n *Needs) tidy() {
	home, _ := homeFunc()
	home = strings.TrimRight(strings.ReplaceAll(home, `\`, "/"), "/")
	for i := range n.Folders {
		f := &n.Folders[i]
		p := strings.TrimSpace(f.Folder)
		if m := aVar.FindStringSubmatch(p); m != nil {
			if v := os.Getenv(m[1] + m[2] + m[3]); v != "" {
				p = v + p[len(m[0]):]
			}
		}
		if p != "" && !strings.HasPrefix(p, `\\`) {
			p = path.Clean(strings.ReplaceAll(p, `\`, "/"))
		}
		f.Files = slices.Clone(f.Files)
		for j, g := range f.Files {
			f.Files[j] = strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(g), `\`, "/"), "./")
		}
		if p != "." && filepath.IsLocal(p) && !strings.HasPrefix(p, "~") && !strings.ContainsAny(p, "%$:") {
			for j, g := range f.Files { // a folder in the current one
				f.Files[j] = p + "/" + g
			}
			p = "."
		}
		same := strings.HasPrefix
		if runtime.GOOS == "windows" {
			same = func(s, start string) bool { return len(s) >= len(start) && strings.EqualFold(s[:len(start)], start) }
		}
		if home != "" && same(p+"/", home+"/") {
			p = "~" + p[len(home):]
		}
		f.Folder, f.Why = p, tidyWhy(f.Why)
	}
	for i := range n.Programs {
		p := &n.Programs[i]
		p.Why = tidyWhy(p.Why)
		if len(p.Run) == 1 { // the whole line as one text
			p.Run = strings.Fields(p.Run[0])
		}
		if len(p.Run) > 0 {
			p.Run = slices.Clone(p.Run)
			p.Run[0] = strings.TrimSuffix(p.Run[0], ".exe")
		}
	}
}

// api describes for the model how the code gets at what it needs.
func (n Needs) api() string {
	if n.Empty() {
		return ""
	}
	var b strings.Builder
	b.WriteString("The user lets this command look at the following, and at nothing else:\n")
	for i, f := range n.Folders {
		text := "Their text cannot be read."
		if f.Read {
			text = "read(f.path) returns the text of one."
		}
		_, _ = fmt.Fprintf(&b, "- listFiles(%d) returns the files %s in the folder %s: an array, sorted by path, of objects f with f.path, f.name (without folders), f.folder (the folders between, such as \"a/b\", or \"\"), f.size (bytes) and f.modified (such as \"2026-01-31T10:00:00Z\"). %s\n",
			i+1, quote(f.Files), quote(f.Folder), text)
	}
	for i, p := range n.Programs {
		_, _ = fmt.Fprintf(&b, "- programOutput(%d) returns the text that `%s` prints. It throws an Error when the program fails.\n", i+1, strings.Join(p.Run, " "))
	}
	b.WriteString("Never write those paths or program names into a result or an error yourself.\n")
	return b.String()
}

// usesPrompt tells the model how to make up what the command finds.
func (n Needs) usesPrompt() string {
	if n.Empty() {
		return ""
	}
	s := ` Leave "stdin" out.`
	if len(n.Folders) > 0 {
		s += ` Also "found": the made-up files that listFiles() finds in this use, an array of objects with "in" (the number in listFiles(...)), "name" (path inside the folder, with /, that fits the patterns)`
		if slices.ContainsFunc(n.Folders, func(f Folder) bool { return f.Read }) {
			s += `, "text" (its whole text)`
		}
		s += ` and, where they matter, "size" and "modified".`
	}
	s += ` Make them up as the real program that writes them would: complete, not broken, and with plain values.`
	if len(n.Programs) > 0 {
		s += fmt.Sprintf(` Also "outputs": an array with the made-up text that each of the %d programs prints, in the format that it really has.`, len(n.Programs))
	}
	return s
}

// checkUses returns the uses that fit the needs. If strict, one that does not is
// an error, so that the model can correct it.
func (n Needs) checkUses(uses []Example, strict bool) ([]Example, error) {
	var good []Example
	var last error
	for _, e := range uses {
		if len(n.Folders) == 1 {
			e.Found = slices.Clone(e.Found)
			for i := range e.Found {
				e.Found[i].In = 0 // there is no other, whatever the model counts from
			}
		}
		if err := n.checkReach(e); err != nil {
			if last = err; strict {
				return nil, err
			}
			continue
		}
		good = append(good, e)
	}
	if len(good) == 0 {
		return nil, last
	}
	return good, nil
}

// lookers names programs of this system for the model, which else says that it
// needs a shell for what one of them prints.
func lookers() string {
	switch runtime.GOOS {
	case "windows":
		return "tasklist /FO CSV /NH (running programs and their memory), systeminfo /FO CSV, driverquery /FO CSV, ipconfig /all, netstat -ano, git"
	case "darwin":
		return "ps -axo pid,rss,pcpu,comm (running programs, their memory and processor use), df -k, vm_stat, system_profiler, sw_vers, git"
	}
	return "ps -eo pid,rss,pcpu,comm (running programs, their memory and processor use), df -k, free -b, lsblk, uptime, ss -tln, git"
}

// Look asks what a command has to look at. There tells the model about a need
// that this computer does not have. cannot says why there is no way.
func (b Builder) Look(ctx context.Context, name, wish string, there func(*Needs) error) (n Needs, cannot string, err error) {
	system := map[string]string{"windows": "Windows", "darwin": "macOS"}[runtime.GOOS]
	if system == "" {
		system = "Linux"
	}
	messages := []client.ChatMessage{{Role: "user", Content: fmt.Sprintf(`A user wants a small terminal command named %q. In their words:
%s

It runs on %s and only looks and prints. It cannot find anything by itself: say what it has to look at, and the user is asked to allow exactly that. Ask for as little as possible, but for all of it: the command cannot follow a path that it reads in a file, so name the files that hold the wanted information itself, not an index that leads to them. Programs often keep one small file for each thing they have.

Answer with one JSON code block, an object with:
- "folders": at most %d objects with "folder" (a full path, a path that starts with ~/ for the user's home, or "." when it is about the folder in which they run the command), "files" (array of patterns for the paths inside it, such as "*.txt"; "*/*.txt" is one folder further in and "**/*.txt" any number; hidden files are found only by a pattern that starts with a dot), "read" (true when the text of the files is needed, false when names, sizes and dates are enough) and "why" (a few plain words for the user).
- "programs": at most %d objects with "run" (array: the plain name of a program that is there on every %s or that their words name, then its arguments, exactly as they are run every time) and "why". Only programs that look and print, never a shell or an interpreter, nothing that uses the network or changes anything. Such programs are, for example: %s. Prefer output that is easy to read for code, such as CSV. When files are enough, "programs" is empty.
- "cannot": "". Only when none of this can do the job, say why in one sentence.`, name, wish, system, maxNeeds, maxNeeds, system, lookers())}}
	if b.Names != "" {
		messages[0].Content += "\n\nThe user lets you see which files are there now. These are names only, one for each kind of file in each folder. Choose from these:\n" + WithoutHome(b.Names)
	}
	var last error
	for try := range 4 {
		answer, err := b.Ask(ctx, messages)
		if err != nil {
			return Needs{}, "", err
		}
		var p struct {
			Needs
			Cannot string `json:"cannot"`
		}
		text := codeBlock(answer)
		if i, j := strings.Index(text, "{"), strings.LastIndex(text, "}"); 0 <= i && i < j {
			text = text[i : j+1]
		}
		if last = json.Unmarshal([]byte(text), &p); last == nil {
			p.tidy()
			switch last = p.Check(); {
			case p.Empty() && strings.TrimSpace(p.Cannot) != "" && try == 0:
				// Models give up over places that the user can simply name.
				last = errors.New("the usual place is enough, because the user can choose other folders when they are asked. Name it, or say \"cannot\" again only if no file or program on the computer has the information")
			case p.Empty() && strings.TrimSpace(p.Cannot) != "":
				return Needs{}, strings.TrimSpace(p.Cannot), nil
			case p.Empty():
				last = errors.New(`"folders" and "programs" are both empty`)
			case last == nil:
				if last = there(&p.Needs); last == nil {
					return p.Needs, "", nil
				}
				n = p.Needs
			}
		}
		messages = append(messages, client.ChatMessage{Role: "assistant", Content: answer},
			client.ChatMessage{Role: "user", Content: "That did not work: " + WithoutHome(last.Error()) + ". Answer with the one JSON code block only."})
	}
	if !n.Empty() { // the user may know the right folder
		return n, "", nil
	}
	return Needs{}, "", fmt.Errorf("the model could not say what the command has to look at: %w", last)
}
