package cli

import (
	"bufio"
	"encoding/json"
	"github.com/adammpkins/llama-terminal-completion/internal/config"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/spf13/pflag"

	"github.com/adammpkins/llama-terminal-completion/internal/agent"
	"github.com/adammpkins/llama-terminal-completion/internal/client"
	"github.com/adammpkins/llama-terminal-completion/internal/rituals"
	"github.com/adammpkins/llama-terminal-completion/internal/roles"
	"github.com/adammpkins/llama-terminal-completion/internal/shellrun"
	"github.com/adammpkins/llama-terminal-completion/internal/tools"
)

// ltRun runs a whole command line in this process and returns its standard
// output. The flags it sets are put back afterwards.
func ltRun(t *testing.T, args ...string) (string, error) {
	t.Helper()
	t.Setenv("LT_BASE_URL", cfg.BaseURL)
	t.Setenv("LT_STREAM", "false") // as the scripted server answers
	file, err := os.Create(filepath.Join(t.TempDir(), "out"))
	if err != nil {
		t.Fatal(err)
	}
	stdout, role := os.Stdout, activeRole
	os.Stdout = file
	rootCmd.SetOut(file)
	rootCmd.SetErr(io.Discard)
	rootCmd.SetArgs(args)
	ran, err := rootCmd.ExecuteC()
	os.Stdout = stdout
	rootCmd.SetOut(nil)
	rootCmd.SetErr(nil)
	rootCmd.SetArgs(nil)
	ran.Flags().Visit(func(f *pflag.Flag) {
		if list, ok := f.Value.(pflag.SliceValue); ok {
			_ = list.Replace(nil)
		} else {
			_ = f.Value.Set(f.DefValue)
		}
		f.Changed = false
	})
	activeRole = role
	_ = config.UseFile("", false)
	_ = file.Close()
	out, rerr := os.ReadFile(file.Name())
	if rerr != nil {
		t.Fatal(rerr)
	}
	return string(out), err
}

// pipe makes text the piped standard input of ask and fix.
func pipe(t *testing.T, text string) {
	t.Helper()
	stdinForQuestion, stdinForError = strings.NewReader(text), strings.NewReader(text)
	t.Cleanup(func() { stdinForQuestion, stdinForError = nil, nil })
}

func has(t *testing.T, what, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("%s lacks %q:\n%s", what, want, text)
		}
	}
}

func hasNot(t *testing.T, what, text string, unwanted ...string) {
	t.Helper()
	for _, s := range unwanted {
		if strings.Contains(text, s) {
			t.Errorf("%s contains %q:\n%s", what, s, text)
		}
	}
}

func TestArgumentAndPipedInputAreBothSent(t *testing.T) {
	bodies, _ := agentSandbox(t, answer("a"), answer("b"))
	pipe(t, "LOG-LINE\n")
	if err := runAsk(askCmd, []string{"what is wrong?"}); err != nil {
		t.Fatal(err)
	}
	if err := runFix(fixCmd, []string{"it broke"}); err != nil {
		t.Fatal(err)
	}
	has(t, "ask", (*bodies)[0], `what is wrong?\n\nLOG-LINE`)
	has(t, "fix", (*bodies)[1], `it broke\n\nLOG-LINE`)
}

func TestOnlyTypedTextExpandsReferences(t *testing.T) {
	const secret = "TOP-SECRET-CONTENT"
	piped := "see @secret.txt here"
	for name, run := range map[string]func() error{
		"ask":                   func() error { return runAsk(askCmd, nil) },
		"ask with an argument":  func() error { return runAsk(askCmd, []string{"explain"}) },
		"agent":                 func() error { return runAgent(agentCmd, nil) },
		"agent chat, line mode": func() error { return runAgenticChat(bufio.NewReader(strings.NewReader(piped+"\n")), io.Discard) },
	} {
		t.Run(name, func(t *testing.T) {
			bodies, _ := agentSandbox(t, answer("ok"))
			put(t, "secret.txt", secret)
			pipe(t, piped)
			isPipe := stdinStatFunc
			stdinStatFunc = func() bool { return true }
			t.Cleanup(func() { stdinStatFunc = isPipe })
			if err := run(); err != nil {
				t.Fatal(err)
			}
			has(t, "request", (*bodies)[0], piped)
			hasNot(t, "request", (*bodies)[0], secret)
		})
	}

	t.Run("typed text still does", func(t *testing.T) {
		bodies, _ := agentSandbox(t, answer("ok"), answer("ok"))
		put(t, "secret.txt", secret)
		if err := runAsk(askCmd, []string{"see @secret.txt"}); err != nil {
			t.Fatal(err)
		}
		if err := runAgent(agentCmd, []string{"see @secret.txt"}); err != nil {
			t.Fatal(err)
		}
		has(t, "ask", (*bodies)[0], secret)
		has(t, "agent", (*bodies)[1], secret)
	})
}

func TestConfigFlagNamesTheFile(t *testing.T) {
	_, configDir := agentSandbox(t)
	put(t, filepath.Join(configDir, "config.yaml"), "model: from-default\n")
	put(t, "other.conf", "model: from-flag\n")
	if out, err := ltRun(t, "config", "show"); err != nil || !strings.Contains(out, "from-default") {
		t.Errorf("without --config: %s, %v", out, err)
	}
	out, err := ltRun(t, "--config", "other.conf", "config", "show")
	if err != nil {
		t.Fatal(err)
	}
	has(t, "config show", out, "from-flag")
	abs, _ := filepath.Abs("other.conf")
	if out, err := ltRun(t, "--config", "other.conf", "config", "path"); err != nil || strings.TrimSpace(out) != abs {
		t.Errorf("config path = %q, %v, want %q", out, err, abs)
	}
	if _, err := ltRun(t, "--config", "missing.yaml", "config", "show"); err == nil || !strings.Contains(err.Error(), "missing.yaml") {
		t.Errorf("a file that does not exist: err = %v", err)
	}
	if _, err := ltRun(t, "--config", "new.yaml", "config", "init"); err != nil {
		t.Errorf("config init of a new file: %v", err)
	}
	if _, err := os.Stat("new.yaml"); err != nil {
		t.Errorf("config init did not write the named file: %v", err)
	}
	// The flag of one run must not stay for the next.
	if out, _ := ltRun(t, "config", "show"); !strings.Contains(out, "from-default") {
		t.Errorf("after the runs with --config: %s", out)
	}
}

func TestUndoReachesSessionRuns(t *testing.T) {
	for _, session := range []string{"work", "my work"} {
		for _, repo := range []bool{false, true} {
			agentSandbox(t, writes("a.txt", "changed"), answer("ok"))
			if repo {
				swarmRepo(t)
			}
			put(t, "a.txt", "before")
			if _, err := ltRun(t, "agent", "--yes", "--session", session, "change a.txt"); err != nil {
				t.Fatal(err)
			}
			fileIs(t, "a.txt", "changed")
			out, err := ltRun(t, "undo")
			if err != nil {
				t.Fatal(err)
			}
			has(t, "lt undo", out, "--session")
			if out, err := ltRun(t, "undo", "--session", session); err != nil || !strings.Contains(out, "turn 1") {
				t.Errorf("lt undo --session %q (repository: %v) = %s, %v", session, repo, out, err)
			}
			if out, err := ltRun(t, "undo", "restore", "last", "--session", session); err != nil {
				t.Errorf("restore = %s, %v", out, err)
			}
			fileIs(t, "a.txt", "before")
		}
	}
}

func TestAgentTUICommandsStayLocal(t *testing.T) {
	agentSandbox(t)
	ws := &tools.Workspace{Root: t.TempDir()}
	ag := &agent.Agent{Client: client.NewClient(cfg.BaseURL, "", "m"), Registry: tools.DefaultRegistry(ws, nil)}
	m := agentChatModel{
		ag: ag, rt: &agentRuntime{full: ag.Registry, readOnly: ag.Registry.ReadOnly()}, events: make(chan tea.Msg, 256),
		messages: []client.ChatMessage{{Role: "system", Content: "sys"}, {Role: "user", Content: "old"}, {Role: "assistant", Content: "older"}},
		entries:  []*entry{{kind: entryRaw, text: "OLD-BLOCK"}}, havePlan: true, mapReady: true, todos: []todoRow{{content: "x"}},
		textarea: textarea.New(),
	}
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	enter := func(text string) {
		t.Helper()
		m = next.(agentChatModel)
		m.textarea.SetValue(text)
		next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		m = next.(agentChatModel)
		if m.running {
			t.Fatalf("%s started a turn", text)
		}
		if m.textarea.Value() != "" {
			t.Errorf("%s stays in the input", text)
		}
	}
	enter("/tools")
	has(t, "/tools", m.transcriptText(), "edit_file", "read_file")
	enter("/help")
	has(t, "/help", m.transcriptText(), "/clear", "/undo", "/plan")
	enter("/clear")
	if len(m.messages) != 1 || m.messages[0].Role != "system" {
		t.Errorf("messages after /clear = %+v", m.messages)
	}
	if m.havePlan || m.mapReady || len(m.todos) != 0 {
		t.Errorf("/clear kept the plan (%v), the map (%v) or the tasks (%v)", m.havePlan, m.mapReady, m.todos)
	}
	hasNot(t, "transcript after /clear", m.transcriptText(), "OLD-BLOCK")
}

func TestSaveShowsUpInHistory(t *testing.T) {
	agentSandbox(t, answer("Hi."), answer("Bye."))
	in := "UNIQUE-QUESTION\n/save\nmore\n/save\nexit\n"
	if err := runChatWithReader(bufio.NewReader(strings.NewReader(in)), io.Discard); err != nil {
		t.Fatal(err)
	}
	out, err := ltRun(t, "history", "list")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out, "UNIQUE-QUESTION"); n != 1 {
		t.Errorf("the chat is listed %d times, want once:\n%s", n, out)
	}
	all, err := listConversations()
	if err != nil || len(all) != 1 || len(all[0].Messages) != 5 {
		t.Errorf("saved = %+v, %v; want one conversation with all 5 messages", all, err)
	}
}

func TestCommandPromptsNameTheShell(t *testing.T) {
	bodies, _ := agentSandbox(t, answer("true"), answer("true"))
	shell := shellrun.Describe(cfg.Shell)
	confirm := stdinForConfirm
	stdinForConfirm = strings.NewReader("n\n")
	t.Cleanup(func() { stdinForConfirm = confirm })
	if err := runComplete(completeCmd, []string{"list files"}); err != nil {
		t.Fatal(err)
	}
	if err := executeQuickCmd(quickCmd, []string{"do nothing"}); err != nil {
		t.Fatal(err)
	}
	has(t, "complete", (*bodies)[0], shell)
	hasNot(t, "complete", (*bodies)[0], "Prefer common, portable POSIX/Unix tooling")
	has(t, "quick", (*bodies)[1], shell)
}

// offered lists the names of the tools a request offers.
func offered(body string, names ...string) (out []string) {
	for _, n := range names {
		if strings.Contains(body, `"name":"`+n+`"`) {
			out = append(out, n)
		}
	}
	return out
}

func TestRoleToolsOnlyNarrow(t *testing.T) {
	all := []string{"read_file", "list_dir", "write_file", "edit_file", "run_command", "web_fetch", "delegate_task", "remember", "recall", "rag_search"}
	for name, c := range map[string]struct {
		role  string // the YAML line of the tools
		flags []string
		want  string
	}{
		"no list":               {"", nil, "read_file list_dir write_file edit_file run_command web_fetch delegate_task remember recall"},
		"a list":                {"tools: [read_file, edit_file]", nil, "read_file edit_file"},
		"a pattern":             {"tools: [\"*_file\"]", nil, "read_file write_file edit_file"},
		"with --tools":          {"tools: [read_file, edit_file]", []string{"--tools", "edit_file,run_command"}, "edit_file"},
		"it does not add":       {"tools: [read_file, run_command]", []string{"--tools", "read_file"}, "read_file"},
		"rag is a tool too":     {"tools: [read_file]", []string{"--rag", "docs"}, "read_file"},
		"named memory":          {"tools: [recall]", nil, "recall"},
		"an empty list is none": {"tools: []", nil, ""},
	} {
		t.Run(name, func(t *testing.T) {
			bodies, dir := agentSandbox(t, answer("ok"))
			put(t, filepath.Join(dir, "roles", "r.yaml"), "system: You review.\n"+c.role+"\n")
			agentTools = nil
			args := append([]string{"agent", "-r", "r", "do it"}, c.flags...)
			if _, err := ltRun(t, args...); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(offered((*bodies)[0], all...), " "); got != c.want {
				t.Errorf("offered %q, want %q", got, c.want)
			}
		})
	}

	t.Run("names no tool there is", func(t *testing.T) {
		bodies, dir := agentSandbox(t)
		put(t, filepath.Join(dir, "roles", "r.yaml"), "system: x\ntools: [no_such_tool]\n")
		if _, err := ltRun(t, "agent", "-r", "r", "do it"); err == nil || len(*bodies) != 0 {
			t.Errorf("err = %v after %d requests", err, len(*bodies))
		}
	})

	t.Run("in lt ci and for a call the model makes anyway", func(t *testing.T) {
		bodies, dir := agentSandbox(t, writes("a.txt", "x"), answer("ok"))
		put(t, filepath.Join(dir, "roles", "r.yaml"), "system: x\ntools: [read_file]\n")
		if _, err := ltRun(t, "ci", "-r", "r", "--write", "do it"); err != nil {
			t.Fatal(err)
		}
		if got := offered((*bodies)[0], all...); len(got) != 1 || got[0] != "read_file" {
			t.Errorf("offered %v", got)
		}
		if _, err := os.Stat("a.txt"); err == nil {
			t.Error("a tool outside the role's list ran")
		}
	})
}

func TestSavingARoleKeepsAnEmptyToolList(t *testing.T) {
	_, dir := agentSandbox(t)
	put(t, filepath.Join(dir, "roles", "r.yaml"), "system: x\ntools: []\n")
	r, err := roles.Load("r")
	if err != nil {
		t.Fatal(err)
	}
	if err := roles.Save(r); err != nil {
		t.Fatal(err)
	}
	if r, err = roles.Load("r"); err != nil || r.Tools == nil {
		t.Errorf("after saving, tools = %#v, %v: no tools became all tools", r.Tools, err)
	}
}

func TestBackgroundSaysThatTheTestsChanged(t *testing.T) {
	bgSandbox(t, writes("test_sum.py", "assert True"), answer("ok"))
	bgFlags.wait, bgFlags.check = true, "git --version"
	out, err := bg(bgStart, "make the tests pass")
	if err != nil {
		t.Fatal(err)
	}
	has(t, "start --wait", out, "test_sum.py", "changed")
	j := onlyJob(t)
	list, err := bg(bgList)
	if err != nil {
		t.Fatal(err)
	}
	has(t, "list", list, "ready", "tests changed")
	show, err := bg(bgShow, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	has(t, "show", show, "warning", "test_sum.py")
	bgFlags.yes = true
	merge, err := bg(bgMerge, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	has(t, "merge", merge, "warning", "test_sum.py")
}

func TestBackgroundIsQuietAboutOtherChanges(t *testing.T) {
	for _, c := range []struct{ file, check string }{{"sum.txt", "git --version"}, {"test_sum.py", ""}} {
		bgSandbox(t, writes(c.file, "x"), answer("ok"))
		bgFlags.wait, bgFlags.check = true, c.check
		out, err := bg(bgStart, "task")
		if err != nil {
			t.Fatal(err)
		}
		list, _ := bg(bgList)
		hasNot(t, c.file+" with check "+c.check, out+list, "warning", "tests changed")
	}
}

// An edit of a CRLF file, reviewed in parts and then undone, touches only the
// lines that were accepted and leaves every ending alone.
func TestReviewAndUndoOfAnEditInACRLFFile(t *testing.T) {
	for _, repo := range []bool{false, true} {
		gap := strings.Repeat("same\n", 10)
		args, _ := json.Marshal(map[string]string{"path": "f.txt", "old": "a\n" + gap + "b\n", "new": "A\n" + gap + "B\nC\n"})
		agentSandbox(t, toolCall("edit_file", string(args)), answer("done"))
		if repo {
			swarmRepo(t)
		}
		cfg.ConfirmCommands, agentYes = true, false
		crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
		before := crlf("first\na\n" + gap + "b\nlast\n")
		put(t, "f.txt", before)
		stdinForConfirm = strings.NewReader("r\nn\ny\n")
		t.Cleanup(func() { stdinForConfirm = nil })
		if err := runAgent(agentCmd, []string{"upper case"}); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile("f.txt"); string(got) != crlf("first\na\n"+gap+"B\nC\nlast\n") {
			t.Errorf("after the review (repository: %v): %q", repo, got)
		}
		if out, err := ltRun(t, "undo", "restore", "last"); err != nil {
			t.Fatalf("%s, %v", out, err)
		}
		if got, _ := os.ReadFile("f.txt"); string(got) != before {
			t.Errorf("after undo (repository: %v): %q", repo, got)
		}
	}
}

func TestSpokenTextExpandsNoReferences(t *testing.T) {
	bodies, _ := agentSandbox(t, answer("ok"), answer("ok"))
	resetListen(t)
	mockListenVoice(t, "read @secret.txt aloud")
	put(t, "clip.wav", "RIFF-fake-wav-bytes-0123456789")
	put(t, "secret.txt", "TOP-SECRET-CONTENT")
	listenFile, listenYes = "clip.wav", true
	for _, target := range []*bool{&listenAsk, &listenAgent} {
		listenAsk, listenAgent = false, false
		*target = true
		if err := runListen(listenCmd, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, body := range *bodies {
		has(t, "request", body, "@secret.txt")
		hasNot(t, "request", body, "TOP-SECRET-CONTENT")
	}
}

func TestConfigFlagReachesOtherProcesses(t *testing.T) {
	bgSandbox(t)
	put(t, "own.yaml", "model: mine\n")
	want, _ := filepath.Abs("own.yaml")
	var job []string
	bgSpawn = func(_ *os.File, args []string) error { job = args; return nil }
	if _, err := ltRun(t, "--config", "own.yaml", "bg", "start", "task"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(job, "--config="+want) {
		t.Errorf("the job is started with %q, want --config=%s: it runs in another folder", job, want)
	}

	var calls []ritualExecCall
	recordRitualExec(t, &calls, `{"type":"done","ok":true,"result":"x","changed":[]}`)
	seedRitual(t, rituals.Ritual{Name: "nightly", Schedule: "daily 07:30", Prompt: "p", Dir: t.TempDir()})
	if _, err := ltRun(t, "--config", "own.yaml", "ritual", "run", "nightly"); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || !strings.Contains(strings.Join(calls[0].args, " "), "--config "+want) {
		t.Errorf("the ritual is started with %+v", calls)
	}
}

func TestDoctorReportsAMissingNamedConfig(t *testing.T) {
	agentSandbox(t)
	if _, err := ltRun(t, "--config", "missing.yaml", "doctor"); err == nil || !strings.Contains(err.Error(), "missing.yaml") {
		t.Errorf("err = %v", err)
	}
}

func TestRoleToolsInSwarm(t *testing.T) {
	fast, smart, _ := swarmSandbox(t, says(answer("ONE")), says(answer("TWO")), judges("TWO"))
	activeRole = &roles.Role{Name: "r", Tools: []string{"grep"}}
	t.Cleanup(func() { activeRole = nil })
	if _, _, err := runSwarmTest(t, swarmOptions{}, "task"); err != nil {
		t.Fatal(err)
	}
	for _, m := range []*swarmModel{fast, smart} {
		if got := offered(m.asked()[0], "grep", "read_file", "list_dir", "web_fetch", "recall"); len(got) != 1 || got[0] != "grep" {
			t.Errorf("offered %v", got)
		}
	}
}
