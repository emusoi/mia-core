package cli

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/emusoi/mia-core/internal/app"
	"github.com/emusoi/mia-core/internal/config"
	"github.com/emusoi/mia-core/internal/gittest"
	"github.com/emusoi/mia-core/internal/runtime"
)

// answered is what a mia api query printed, and how it exited.
func answered(t *testing.T, args ...string) ([]byte, int) {
	t.Helper()
	return printed(t, append([]string{"api"}, args...)...)
}

// printed is what mia printed when run with args, and how it exited.
func printed(t *testing.T, args ...string) ([]byte, int) {
	t.Helper()
	output, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stdout
	os.Stdout = output
	code := Run(args)
	os.Stdout = previous
	output.Close()
	data, _ := os.ReadFile(output.Name())
	return data, code
}

func TestConversationsAPIListsThemAndReadsOneAsTurns(t *testing.T) {
	gittest.Isolate(t)
	repo := gittest.New(t)
	t.Chdir(repo.Root)
	claude := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	t.Setenv("CODEX_HOME", "")

	data, code := answered(t, "conversations")
	if code != exitOK || string(data) != "[]\n" {
		t.Fatalf("none is an empty list: %q, exit %d", data, code)
	}
	if data, code := printed(t, "recall", "--json", "nothing", "says", "this"); code != exitOK || string(data) != "[]\n" {
		t.Fatalf("nothing recalled is an empty list: %q, exit %d", data, code)
	}
	project := filepath.Join(claude, "projects", regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(repo.Root, "-"))
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	root, _ := json.Marshal(repo.Root)
	line := `{"type":"user","cwd":` + string(root) + `,"timestamp":"2026-11-02T10:00:00Z","message":{"content":"make the list faster"}}` + "\n" +
		`{"type":"assistant","cwd":` + string(root) + `,"timestamp":"2026-11-02T10:00:05Z","message":{"content":[{"type":"text","text":"It is faster."}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(project, "c1.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}

	data, code = answered(t, "conversations", "--agent", "claude", "--limit", "5")
	var heads []app.Head
	if err := json.Unmarshal(data, &heads); err != nil || code != exitOK || len(heads) != 1 || heads[0].ID != "c1" || heads[0].Asked != "make the list faster" || heads[0].Turns != 1 {
		t.Fatalf("conversations = %s, exit %d, %v", data, code, err)
	}
	// when it started is the agent's to say and when it was last written to the disk's: both said one way
	var times []map[string]any
	utc := regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d{1,3})?Z$`)
	if err := json.Unmarshal(data, &times); err != nil || !utc.MatchString(times[0]["started"].(string)) || !utc.MatchString(times[0]["active"].(string)) {
		t.Errorf("started %v and active %v are not both UTC to the millisecond", times[0]["started"], times[0]["active"])
	}
	data, code = answered(t, "conversation", "c1", "--after", "1")
	var turns []app.Turn
	if err := json.Unmarshal(data, &turns); err != nil || code != exitOK || len(turns) != 1 || turns[0].N != 2 || turns[0].Kind != "said" || turns[0].Text != "It is faster." {
		t.Fatalf("conversation = %s, exit %d, %v", data, code, err)
	}
	if data, code = answered(t, "conversation", "c1", "--after", "2"); code != exitOK || string(data) != "[]\n" {
		t.Fatalf("nothing new is an empty list: %q, exit %d", data, code)
	}
	// by the worktree it is in, as the list names it: the main checkout's is its folder's name
	if data, code = answered(t, "conversation", "c1", "--worktree", heads[0].Worktree); code != exitOK || json.Unmarshal(data, &turns) != nil || len(turns) != 2 {
		t.Fatalf("conversation --worktree %s = %s, exit %d", heads[0].Worktree, data, code)
	}
	if _, code = answered(t, "conversation", "c1", "--worktree", "nowhere"); code != exitFailed {
		t.Errorf("a worktree it is not in exited %d", code)
	}
	if _, code = answered(t, "conversation", "nobody"); code == exitOK {
		t.Error("a conversation there is not exits non-zero")
	}
	if _, code = answered(t, "conversations", "--limit", "many"); code != exitUsage {
		t.Errorf("a limit that is no number is a usage error, exit %d", code)
	}
}

// mia conversation continue --dry-run says, as JSON too, the handoff, the
// window and the agent it would go on with, and writes and opens nothing.
func TestConversationContinueDryRunSaysWhatItWouldDo(t *testing.T) {
	gittest.Isolate(t)
	repo := gittest.New(t)
	t.Chdir(repo.Root)
	claude := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	project := filepath.Join(claude, "projects", regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(repo.Root, "-"))
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	root, _ := json.Marshal(repo.Root)
	line := `{"type":"user","cwd":` + string(root) + `,"timestamp":"2026-11-02T10:00:00Z","message":{"content":"make the list faster"}}` + "\n" +
		`{"type":"assistant","cwd":` + string(root) + `,"timestamp":"2026-11-02T10:00:05Z","message":{"content":[{"type":"text","text":"It is faster."}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(project, "c1.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}

	data, code := printed(t, "conversation", "continue", "c1", "--with", "codex", "--dry-run", "--json")
	var would app.Continued
	handoffs := filepath.Join(repo.Root, ".git", "mia", "handoffs")
	main := filepath.Base(repo.Root)
	if err := json.Unmarshal(data, &would); err != nil || code != exitOK || !would.DryRun || would.To.Agent != "codex" || would.To.Window.Name != "codex" ||
		would.From != (app.ContinuedFrom{Agent: "claude", ID: "c1", Worktree: main}) || would.Turns != 2 || filepath.Dir(filepath.Dir(would.Handoff)) != handoffs {
		t.Fatalf("would = %s, exit %d, %v", data, code, err)
	}
	// the source and the target each as one thing, for a view to read: no window had the one open, and the other's own conversation is not known yet
	var shape struct {
		From, To map[string]json.RawMessage
	}
	if err := json.Unmarshal(data, &shape); err != nil || len(shape.From) != 3 || len(shape.To) != 2 || string(shape.From["id"]) != `"c1"` || shape.To["window"] == nil || shape.To["id"] != nil {
		t.Errorf("from %v and to %v, %v", shape.From, shape.To, err)
	}
	said, code := printed(t, "conversation", "continue", "c1", "--worktree", main, "--with", "pi", "--dry-run")
	if code != exitOK || !regexp.MustCompile(`(?s)claude's conversation c1, 2 turns, would be written out to .*claude-c1\.md.*a window pi would open — pi — and be sent:\nRead .*\nnot carried over: what claude thought and what came back from its tools — pi has what was said and each thing done, in a line\n$`).Match(said) {
		t.Fatalf("said = %s, exit %d", said, code)
	}
	if _, err := os.Stat(handoffs); err == nil {
		t.Error("a dry run wrote the handoff")
	}
	for _, args := range [][]string{
		{"conversation", "continue", "c1"},                                        // with no agent
		{"conversation", "continue", "--with", "codex"},                           // of no conversation
		{"conversation", "continue", "c1", "--from", "claude", "--with", "codex"}, // --from is gone: a window's own is mia hand's
		{"conversation", "continue", "--from", "claude", "--with", "codex"},       // and with no id, nothing is said
		{"conversation", "continue", main, "c1", "--with", "codex"},               // a worktree is not said first
		{"conversation", "resume", "c1", "--with", "codex"},                       // resume goes on with its own
		{"conversation", "resume", "c1", "--dry-run"},                             // and has no dry run
		{"conversation", "continue", "c1", "--with", "codex", "--in", "x"},        // --in is resume's
	} {
		if _, code := printed(t, args...); code != exitUsage {
			t.Errorf("%v: exit %d", args, code)
		}
	}
	for _, args := range [][]string{
		{"conversation", "continue", "c1", "--with", "nobody", "--dry-run"}, // an agent mia does not know
		{"conversation", "continue", "c1", "--with", "claude", "--dry-run"}, // the agent it is with: its own resume loses nothing
		{"conversation", "continue", "c9", "--with", "codex", "--dry-run"},  // no such conversation
		{"hand", "--window", "claude", "codex", "--json"},                   // a window that has none open
	} {
		if data, code := printed(t, args...); code != exitFailed || len(data) != 0 {
			t.Errorf("%v: exit %d, printed %s", args, code, data)
		}
	}
	if _, err := os.Stat(handoffs); err == nil {
		t.Error("a refusal wrote a handoff")
	}
}

// mia api conversation --follow prints the turns in a line, then a line of
// only the new ones each time the transcript is written to, and ends with
// exit 0 when its stdin does.
func TestConversationFollowSaysEachTurnAsItIsWritten(t *testing.T) {
	gittest.Isolate(t)
	repo := gittest.New(t)
	t.Chdir(repo.Root)
	claude := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	project := filepath.Join(claude, "projects", regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(repo.Root, "-"))
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	root, _ := json.Marshal(repo.Root)
	transcript := filepath.Join(project, "c1.jsonl")
	if err := os.WriteFile(transcript, []byte(`{"type":"user","cwd":`+string(root)+`,"timestamp":"2026-11-02T10:00:00Z","message":{"content":"make the list faster"}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	in, typed, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	read, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdin, stdout := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = in, out
	t.Cleanup(func() { os.Stdin, os.Stdout = stdin, stdout })
	exited := make(chan int, 1)
	go func() { exited <- Run([]string{"api", "conversation", "c1", "--follow"}) }()
	lines := make(chan string)
	go func() {
		scanner := bufio.NewScanner(read)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		close(lines)
	}()
	next := func() []app.Turn {
		t.Helper()
		select {
		case line := <-lines:
			var turns []app.Turn
			if err := json.Unmarshal([]byte(line), &turns); err != nil {
				t.Fatalf("%q is not a line of turns: %v", line, err)
			}
			return turns
		case <-time.After(5 * time.Second):
			t.Fatal("no line came")
			return nil
		}
	}

	if turns := next(); len(turns) != 1 || turns[0].N != 1 || turns[0].Text != "make the list faster" {
		t.Fatalf("first line = %+v", turns)
	}
	f, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"type":"assistant","cwd":` + string(root) + `,"timestamp":"2026-11-02T10:00:05Z","message":{"content":[{"type":"text","text":"It is faster."}]}}` + "\n"); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if turns := next(); len(turns) != 1 || turns[0].N != 2 || turns[0].Kind != "said" || turns[0].Text != "It is faster." {
		t.Fatalf("second line = %+v: only the new turn", turns)
	}
	typed.Close()
	select {
	case code := <-exited:
		if code != exitOK {
			t.Errorf("stdin ended and it exited %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stdin ended and it went on")
	}
	out.Close()
	if line, more := <-lines; more {
		t.Errorf("a line came after the turns: %q", line)
	}
}

// mia fork said of a window that has no conversation open forks all the same, and says the
// fork's folder last, where the one list reads it.
func TestForkOfAWindowWithNoConversationForksAndSaysTheFolderLast(t *testing.T) {
	gittest.Isolate(t)
	repo := gittest.New(t)
	t.Chdir(repo.Root)
	t.Setenv("TMUX_PANE", "")
	said, code := printed(t, "fork", "second-try", "--window", "claude")
	lines := strings.Split(strings.TrimSpace(string(said)), "\n")
	if code != exitOK || len(lines) != 1 || !strings.Contains(lines[0], "second-try, forked with its uncommitted work, at ") {
		t.Fatalf("said %q, exit %d", said, code)
	}
	if _, code := printed(t, "fork", "a", "b", "c"); code != exitUsage {
		t.Errorf("three words: exit %d", code)
	}
}

// mia recall --ask hands claude the conversations that mention the words, written out, and
// the question, in a folder of its own; it prints the answer, then the conversations by number.
func TestRecallAskAnswersFromTheConversationsThatMentionIt(t *testing.T) {
	gittest.Isolate(t)
	repo := gittest.New(t)
	t.Chdir(repo.Root)
	claude := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("PI_CODING_AGENT_DIR", "")
	project := filepath.Join(claude, "projects", regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(repo.Root, "-"))
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	root, _ := json.Marshal(repo.Root)
	line := `{"type":"user","cwd":` + string(root) + `,"timestamp":"2026-11-02T10:00:00Z","message":{"content":"should sign-in keep a session cookie"}}` + "\n" +
		`{"type":"assistant","cwd":` + string(root) + `,"timestamp":"2026-11-02T10:00:05Z","message":{"content":[{"type":"text","text":"We decided on a token in memory."}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(project, "c1.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	bin, heard := t.TempDir(), filepath.Join(t.TempDir(), "heard")
	fake := "#!/bin/sh\n[ \"$1\" = -p ] || exit 9\ncat > " + heard + "\npwd >> " + heard + "\necho 'A token in memory (1).'\n"
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	said, code := printed(t, "recall", "sign-in", "--ask", "what did we decide?")
	if code != exitOK || !strings.HasPrefix(string(said), "A token in memory (1).\n\n1  ") || !strings.Contains(string(said), "claude --resume c1") {
		t.Fatalf("said %q, exit %d", said, code)
	}
	got, _ := os.ReadFile(heard)
	for _, has := range []string{"Question: what did we decide?", "## Conversation 1: claude", "should sign-in keep a session cookie", "We decided on a token in memory."} {
		if !strings.Contains(string(got), has) {
			t.Errorf("claude was not given %q:\n%s", has, got)
		}
	}
	if strings.Contains(string(got), "# Handoff") || strings.Contains(string(got), "\n"+repo.Root+"\n") {
		t.Errorf("claude was handed a handoff's head, or ran in the repository:\n%s", got)
	}
	// what a machine hands back when it is asked from another
	var there []thread
	if said, code := printed(t, "recall", "sign-in", "--json", "--writeups", "30000"); code != exitOK || json.Unmarshal(said, &there) != nil || len(there) != 1 ||
		!strings.Contains(there[0].Writeup, "We decided on a token in memory.") {
		t.Errorf("written out for another machine: %s, exit %d", said, code)
	}
	if said, code := printed(t, "recall", "nothing-like-it", "--ask", "why?"); code != exitOK || string(said) != "no conversation mentions it\n" {
		t.Errorf("none found: %q, exit %d", said, code)
	}
	// pi is handed it on its stdin, with no session kept and no tools; agy as its last word
	agents := map[string]string{
		"pi":  "#!/bin/sh\n[ \"$*\" = '-p --no-session --no-tools --model anthropic/claude-sonnet-5' ] || { echo \"$*\" >&2; exit 9; }\ncat > " + heard + "\necho 'From pi (1).'\n",
		"agy": "#!/bin/sh\n[ \"$1\" = -p ] || exit 9\nfor last; do :; done\nprintf '%s' \"$last\" > " + heard + "\necho 'From agy (1).' ; echo 'working…' >&2\n",
	}
	for name, script := range agents {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	opencode := "#!/bin/sh\n[ \"$*\" = 'run --archived -m openai/gpt-5.6-luna' ] || exit 9\ncat > " + heard + "\necho 'From opencode (1).'\n"
	if err := os.WriteFile(filepath.Join(bin, "opencode"), []byte(opencode), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, args := range map[string][]string{"pi": {"--with", "pi", "--model", "anthropic/claude-sonnet-5"}, "agy": {"--with", "agy"},
		"opencode": {"--with", "opencode", "--model", "openai/gpt-5.6-luna"}} {
		said, code := printed(t, append([]string{"recall", "sign-in", "--ask", "what did we decide?"}, args...)...)
		if got, _ := os.ReadFile(heard); code != exitOK || !strings.HasPrefix(string(said), "From "+name+" (1).\n\n1  ") || !strings.Contains(string(got), "We decided on a token in memory.") {
			t.Errorf("%s: said %q, exit %d, was given %q", name, said, code, got)
		}
	}
	if _, code := printed(t, "recall", "sign-in", "--ask", "why?", "--with", "cursor-agent"); code != exitFailed {
		t.Errorf("an agent with no way to be asked alone: exit %d", code)
	}
	// one whose model fails and that says nothing, exiting 0 all the same, as opencode does
	if err := os.WriteFile(filepath.Join(bin, "opencode"), []byte("#!/bin/sh\ncat >/dev/null\necho 'Error: model not found' >&2\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if said, code := printed(t, "recall", "sign-in", "--ask", "why?", "--with", "opencode"); code != exitFailed || len(said) != 0 {
		t.Errorf("an agent that answers nothing: said %q, exit %d", said, code)
	}
	if _, code := printed(t, "recall", "sign-in", "--with", "pi"); code != exitUsage {
		t.Errorf("--with and no question: exit %d", code)
	}
	// every project's, and each machine's written out there (one in a temporary folder, as this
	// one is, is no project)
	if err := (runtime.Store{Path: config.RuntimesPath()}).Add(runtime.Machine{Name: "fedora", SSH: "fedora"}); err != nil {
		t.Fatal(err)
	}
	was := elsewhere
	defer func() { elsewhere = was }()
	elsewhere = func(machine runtime.Machine, text string, limit, budget int) []thread {
		if budget != recallBudget {
			return nil
		}
		there := thread{Machine: machine.Name, Project: "demo", Writeup: "We chose a cookie after all."}
		there.Agent, there.Cwd, there.Resume = "claude", "/home/user/demo", "claude --resume f1"
		return []thread{there}
	}
	said, code = printed(t, "recall", "--all", "sign-in", "--ask", "why?", "--with", "pi", "--model", "anthropic/claude-sonnet-5")
	if got, _ := os.ReadFile(heard); code != exitOK || !strings.Contains(string(said), "1  ") || !strings.Contains(string(said), "demo on fedora  cd /home/user/demo && claude --resume f1") ||
		!strings.Contains(string(got), "## Conversation 1: claude, in demo (demo)") || !strings.Contains(string(got), "We chose a cookie after all.") {
		t.Errorf("--all with --ask: said %q, exit %d, was given %q", said, code, got)
	}
}
