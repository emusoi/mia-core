package app_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/emusoi/mia-core/internal/app"
	"github.com/emusoi/mia-core/internal/gittest"
)

func TestWhyFindsTheConversationThatMadeALinesCommit(t *testing.T) {
	gittest.Isolate(t)
	repo := gittest.New(t)
	repo.Write("a.go", "one\ntwo\n")
	repo.Commit("two lines")
	sha := strings.TrimSpace(repo.Git("rev-parse", "HEAD"))

	claude := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	project := filepath.Join(claude, "projects", regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(repo.Root+".kijenge", "-"))
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	line := func(kind, content string) string {
		return fmt.Sprintf(`{"type":%q,"sessionId":"s1","cwd":"/w","timestamp":"2026-11-02T10:00:00Z","message":{"content":%s}}`, kind, content)
	}
	transcript := strings.Join([]string{
		line("user", `"add the second line"`),
		line("assistant", `[{"type":"tool_use","name":"Bash","input":{"command":"git commit -m x"}}]`),
		line("user", fmt.Sprintf(`[{"type":"tool_result","content":"[main %s] two lines"}]`, sha[:7])),
		line("user", `"thanks"`),
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(project, "s1.jsonl"), []byte(transcript), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := app.Open(repo.Root)
	if err != nil {
		t.Fatal(err)
	}
	why, err := a.Why(filepath.Join(repo.Root, "a.go") + ":2")
	if err != nil {
		t.Fatal(err)
	}
	if why.Commit != sha || len(why.Conversations) != 1 {
		t.Fatalf("one conversation for %s: %+v", sha, why)
	}
	if c := why.Conversations[0]; !c.Made || c.Session != "s1" || c.Asked != "add the second line" {
		t.Errorf("made in s1, after you asked for it: %+v", c)
	}
	if _, err := a.Why("nothing-here"); err == nil {
		t.Error("a target naming no commit is refused")
	}
}

func TestRecallFindsTheConversationYouSaidItIn(t *testing.T) {
	gittest.Isolate(t)
	repo := gittest.New(t)
	claude := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	write := func(worktree, session, kind, content string) {
		project := filepath.Join(claude, "projects", regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(repo.Root+worktree, "-"))
		if err := os.MkdirAll(project, 0o755); err != nil {
			t.Fatal(err)
		}
		line := fmt.Sprintf(`{"type":%q,"sessionId":%q,"cwd":%q,"timestamp":"2026-11-02T10:00:00Z","message":{"content":%s}}`+"\n", kind, session, repo.Root+worktree, content)
		file := filepath.Join(project, session+".jsonl")
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(line), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".kijenge", "mine", "user", `"fix the Retry loop in the poller"`)
	write("", "theirs", "assistant", `[{"type":"text","text":"I changed the retry loop."}]`)
	write(".temeke", "other", "user", `"nothing to see"`)
	write(".temeke", "sub/subagents/agent-1", "user", `"look into the retry loop for me"`)
	a, err := app.Open(repo.Root)
	if err != nil {
		t.Fatal(err)
	}
	got := a.Recall("retry loop", 10)
	if len(got) != 3 {
		t.Fatalf("two conversations mention it: %+v", got)
	}
	for _, r := range got {
		if r.Session == "sub" && (r.Yours || r.N != 0) {
			t.Errorf("a subagent's prompt is claude's words, not yours, in its parent's conversation and no turn of it: %+v", r)
		}
		if (r.Session == "mine") != r.Yours || !strings.Contains(strings.ToLower(r.Line), "retry loop") || r.Agent != "claude" {
			t.Errorf("who said it, and the words around it: %+v", r)
		}
		if r.Session != "sub" && r.N != 1 {
			t.Errorf("the turn it came up in: %+v", r)
		}
	}
}

func TestRecallFindsTheConversationThatEditedAFile(t *testing.T) {
	gittest.Isolate(t)
	repo := gittest.New(t)
	claude := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	cwd := repo.Root + ".kijenge"
	project := filepath.Join(claude, "projects", regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(cwd, "-"))
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	line := func(kind, content string) string {
		return fmt.Sprintf(`{"type":%q,"sessionId":"edits","cwd":%q,"timestamp":"2026-11-02T10:00:00Z","message":{"content":%s}}`+"\n", kind, cwd, content)
	}
	edit := fmt.Sprintf(`[{"type":"tool_use","id":"t1","name":"Edit","input":{"file_path":%q,"old_string":"a","new_string":"b"}},{"type":"tool_use","id":"t2","name":"Read","input":{"file_path":%q}}]`,
		cwd+"/internal/poll/poll.go", cwd+"/internal/seen/seen.go")
	if err := os.WriteFile(filepath.Join(project, "edits.jsonl"), []byte(line("user", `"make it quicker"`)+line("assistant", edit)), 0o644); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(project, "edits", "subagents")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	subEdit := fmt.Sprintf(`[{"type":"tool_use","id":"t3","name":"Write","input":{"file_path":%q,"content":"x"}}]`, cwd+"/internal/tick/tick.go")
	if err := os.WriteFile(filepath.Join(sub, "agent-1.jsonl"), []byte(line("assistant", subEdit)), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := app.Open(repo.Root)
	if err != nil {
		t.Fatal(err)
	}
	got := a.Recall("internal/poll", 10)
	if len(got) != 1 || got[0].Session != "edits" || got[0].Yours || !strings.Contains(got[0].Line, "Edited internal/poll/poll.go") {
		t.Fatalf("the conversation that edited it, by its path from the worktree: %+v", got)
	}
	if got := a.Recall("tick/tick.go", 10); len(got) != 1 || got[0].Session != "edits" || !strings.Contains(got[0].Line, "Wrote internal/tick/tick.go") {
		t.Errorf("a file its subagent wrote finds the conversation that sent it: %+v", got)
	}
	if got := a.Recall("seen.go", 10); len(got) != 0 {
		t.Errorf("a file only read is not one it changed: %+v", got)
	}
}

// A conversation too long to hand over whole is written out as the turns around where the
// words come up, the latest that fit, and not as its first and last turns.
func TestAWriteupOverItsBudgetIsTheTurnsAroundTheWords(t *testing.T) {
	gittest.Isolate(t)
	repo := gittest.New(t)
	claude := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", claude)
	project := filepath.Join(claude, "projects", regexp.MustCompile(`[^a-zA-Z0-9]`).ReplaceAllString(repo.Root, "-"))
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	var lines strings.Builder
	for i := range 60 {
		text := fmt.Sprintf("filler %d %s", i, strings.Repeat("x", 200))
		switch i {
		case 10:
			text = "early: we keep the cookie"
		case 30:
			text = "later: we dropped the cookie for a token"
		}
		kind, content := "user", fmt.Sprintf("%q", text)
		if i%2 == 1 {
			kind, content = "assistant", fmt.Sprintf(`[{"type":"text","text":%q}]`, text)
		}
		fmt.Fprintf(&lines, `{"type":%q,"sessionId":"long","cwd":%q,"timestamp":"2026-11-02T10:00:00Z","message":{"content":%s}}`+"\n", kind, repo.Root, content)
	}
	if err := os.WriteFile(filepath.Join(project, "long.jsonl"), []byte(lines.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := app.Open(repo.Root)
	if err != nil {
		t.Fatal(err)
	}
	found := a.Recall("cookie", 1)
	if len(found) != 1 {
		t.Fatalf("found %+v", found)
	}
	got, err := a.Writeup(found[0], "cookie", 1600)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, "we dropped the cookie for a token") || !strings.Contains(got, "filler 29 ") || strings.Contains(got, "filler 59 ") || strings.Contains(got, "filler 0 ") {
		t.Errorf("the turns around the latest mention, and not the first and last:\n%s", got)
	}
	if strings.Contains(got, "we keep the cookie") || !strings.Contains(got, "1 earlier turns that mention it are left out") {
		t.Errorf("the earlier mention, over the budget, is said to be left out:\n%s", got)
	}
	if whole, _ := a.Writeup(found[0], "cookie", 1<<20); !strings.Contains(whole, "filler 0 ") || !strings.Contains(whole, "filler 59 ") || strings.Contains(whole, "# Handoff") {
		t.Errorf("one within its budget is whole, with no handoff head:\n%.300s", whole)
	}
}

// A codex patch of several files finds its conversation by each of them, though its line
// names none.
func TestRecallFindsACodexPatchByEachFileItChanged(t *testing.T) {
	gittest.Isolate(t)
	repo := gittest.New(t)
	agentHomes(t)
	put(t, filepath.Join(os.Getenv("HOME"), ".codex", "sessions", "2026", "11", "02", "rollout-2026-11-02T10-00-00-x1.jsonl"),
		`{"timestamp":"2026-11-02T10:00:00Z","type":"session_meta","payload":{"id":"x1","cwd":`+quoted(repo.Root)+`}}`,
		`{"timestamp":"2026-11-02T10:01:00Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"rename the flag"}]}}`,
		`{"timestamp":"2026-11-02T10:01:00Z","type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","call_id":"k2","input":"*** Begin Patch\n*** Update File: `+repo.Root+`/cmd/flag.go\n@@\n-old\n+new\n*** Add File: docs/flag.md\n+the flag\n*** End Patch"}}`)
	a, err := app.Open(repo.Root)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"cmd/flag.go", "docs/flag.md"} {
		if got := a.Recall(file, 10); len(got) != 1 || got[0].Session != "x1" || !strings.Contains(got[0].Line, "Edited 2 files +2 −1: cmd/flag.go, docs/flag.md") {
			t.Errorf("%s: %+v", file, got)
		}
	}
}

// A codex of today runs its tools from a script, one exec of calls of them: it is the files its
// patches change, or else the commands it runs, or else the tool it uses, and not "Used exec".
func TestACodexExecScriptIsWhatItRanOrChanged(t *testing.T) {
	gittest.Isolate(t)
	repo := gittest.New(t)
	agentHomes(t)
	exec := func(call, script string) string {
		input, _ := json.Marshal(script)
		return `{"timestamp":"2026-11-02T10:01:00Z","type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"` + call + `","input":` + string(input) + `}}`
	}
	put(t, filepath.Join(os.Getenv("HOME"), ".codex", "sessions", "2026", "11", "02", "rollout-2026-11-02T10-00-00-x1.jsonl"),
		`{"timestamp":"2026-11-02T10:00:00Z","type":"session_meta","payload":{"id":"x1","cwd":`+quoted(repo.Root)+`}}`,
		`{"timestamp":"2026-11-02T10:01:00Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"rename the flag"}]}}`,
		exec("k1", `const results = await Promise.allSettled([
  tools.exec_command({cmd:"rg -n \"flag\" cmd",max_output_tokens:3000}),
  tools.exec_command({cmd:"sed -n '1,40p' cmd/flag.go"}),
]);`),
		exec("k2", `text(await tools.apply_patch("*** Begin Patch\n*** Update File: cmd/flag.go\n@@\n-old\n+new\n*** End Patch"));
const patch = "*** Begin Patch\n*** Update File: cmd/flag.go\n@@\n-a\n+b\n*** Add File: docs/flag.md\n+the flag\n*** End Patch";
text(await tools.apply_patch(patch));`),
		exec("k3", "text(await tools.view_image({path:`/tmp/shot.png`}));"),
		exec("k4", "text(await tools.apply_patch(String.raw`*** Begin Patch\n*** Add File: docs/raw.md\n+a \\s match\n+and \\` one\n*** End Patch`));"))
	a, err := app.Open(repo.Root)
	if err != nil {
		t.Fatal(err)
	}
	turns, err := a.ConversationTurns("x1", 0)
	if err != nil || len(turns) != 5 {
		t.Fatalf("turns %+v, %v", turns, err)
	}
	if turns[1].Text != `Ran rg -n "flag" cmd; sed -n '1,40p' cmd/flag.go` || turns[2].Text != "Edited 2 files +3 −2" || turns[3].Text != "Used view_image" || turns[4].Text != "Edited raw.md +2 −0" {
		t.Errorf("what each exec did: %q %q %q %q", turns[1].Text, turns[2].Text, turns[3].Text, turns[4].Text)
	}
	if got := a.Recall("docs/flag.md", 10); len(got) != 1 || !strings.Contains(got[0].Line, "Edited 2 files +3 −2: cmd/flag.go, docs/flag.md") {
		t.Errorf("found by a file it changed: %+v", got)
	}
}
