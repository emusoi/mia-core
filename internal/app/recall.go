package app

import (
	"bytes"
	"cmp"
	"encoding/gob"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	gutf8 "unicode/utf8"
)

// Recalled is one conversation that mentions what was asked for.
type Recalled struct {
	Conversation
	Agent string `json:"agent"` // whose conversation it is: claude, codex, pi, opencode, agy, a plugin's
	// Worktree is the one its folder is or is in, as a list of
	// conversations names it: which copy n counts in, of one that was copied.
	Worktree string `json:"worktree"`
	N        int    `json:"n"`     // the turn it came up in, to open the conversation at; 0 when in a subagent's
	Yours    bool   `json:"yours"` // you said it; otherwise the agent did
	Line     string `json:"line"`  // the words around it
}

// spoken is what recall keeps of one conversation: what was asked and said in it, without the
// tools' output that is most of a transcript, as it stood when the conversation was last
// written to.
type spoken struct {
	Format int // recallFormat when it was read; one read by an older mia is read again
	Active time.Time
	Last   int // the last turn read
	Turns  []spoke
	// Of a subagent's transcript, kept by its file: the conversation that sent it and its folder.
	Session, Cwd string
}

// recallFormat is what spoken keeps: 1 added the files the agent edited and wrote, 2 each of
// several one change made.
const recallFormat = 2

type spoke struct {
	N     int
	At    time.Time
	Yours bool
	Text  string
}

// Recall is the agent conversations of the repository and its worktrees
// that mention text, newest first, one line each from where it came up —
// your own words over the agent's. None is an empty list, not nil: it is
// printed as JSON. What is asked and said in each is kept beside the
// repository's other caches and read on from only where a conversation was
// written to since, so asking again is a look through that and not through
// every transcript (twelve seconds of them, in a repository much worked in).
func (a *App) Recall(text string, limit int) []Recalled {
	in, records := a.where()
	path := filepath.Join(a.MiaDir, "cache", "recall.gob")
	kept := map[string]*spoken{}
	if f, err := os.Open(path); err == nil {
		_ = gob.NewDecoder(f).Decode(&kept) // one that cannot be read is read again from the transcripts
		_ = f.Close()
	}
	var agents []Agent
	for _, agent := range a.agents() {
		if agent.talks != nil {
			agents = append(agents, agent)
		}
	}
	needle := strings.ToLower(text)
	var mu sync.Mutex
	var wg sync.WaitGroup
	found, seen, changed := []Recalled{}, map[string]bool{}, false
	subs := map[string]Recalled{} // what a conversation's subagents said, by the conversation
	for _, agent := range agents {
		wg.Add(1)
		go func() {
			defer wg.Done()
			heads, _ := agent.talks.heads(in) // an agent that cannot say hides no other's
			for _, h := range heads {
				key := agent.Name + "\x00" + h.ID + "\x00" + h.Cwd
				mu.Lock()
				s := kept[key]
				seen[key] = true
				mu.Unlock()
				if s == nil || s.Format != recallFormat {
					s = &spoken{Format: recallFormat}
				}
				if active := instant(h.Active); len(s.Turns) == 0 || !s.Active.Equal(active) {
					// (Its last turn again too: it may have been read while it was being written.)
					after := max(s.Last-1, 0)
					if turns, ok, err := agent.talks.turns(in, h.ID, h.Cwd, after); err == nil && ok {
						s.Turns = slices.DeleteFunc(s.Turns, func(t spoke) bool { return t.N > after })
						for _, t := range turns {
							if (t.Kind == turnAsked || t.Kind == turnSaid) && t.Text != "" {
								s.Turns = append(s.Turns, spoke{N: t.N, At: t.At, Yours: t.Kind == turnAsked, Text: t.Text})
							} else if line := changedLine(t, h.Cwd); line != "" {
								s.Turns = append(s.Turns, spoke{N: t.N, At: t.At, Text: line})
							}
							s.Last = max(s.Last, t.N)
						}
						s.Active = active
						mu.Lock()
						kept[key], changed = s, true
						mu.Unlock()
					}
				}
				if best := s.mentions(needle); best != nil {
					r := Recalled{Conversation: Conversation{Session: h.ID, Cwd: h.Cwd, At: best.At, Account: h.Account}, Agent: agent.Name, N: best.N, Yours: best.Yours, Line: around(best.Text, needle)}
					mu.Lock()
					found = append(found, r)
					mu.Unlock()
				}
			}
			its, ok := agent.talks.(transcripts)
			if !ok {
				return
			}
			for file, written := range its.asides(in) {
				key := agent.Name + "\x00sub\x00" + file
				mu.Lock()
				s := kept[key]
				seen[key] = true
				mu.Unlock()
				if s == nil || s.Format != recallFormat || !s.Active.Equal(written) {
					s = &spoken{Format: recallFormat, Active: written}
					s.Session, s.Cwd, s.Turns = its.aside(file)
					mu.Lock()
					kept[key], changed = s, true
					mu.Unlock()
				}
				if best := s.mentions(needle); best != nil && in.holds(s.Cwd) {
					mu.Lock()
					subs[agent.Name+"\x00"+s.Session+"\x00"+s.Cwd] = Recalled{Conversation: Conversation{Session: s.Session, Cwd: s.Cwd, At: best.At}, Agent: agent.Name, Line: around(best.Text, needle)}
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	for _, r := range found { // a conversation that mentions it itself is listed once, by that
		delete(subs, r.Agent+"\x00"+r.Session+"\x00"+r.Cwd)
	}
	found = append(found, slices.Collect(maps.Values(subs))...)
	for key := range kept {
		if !seen[key] {
			delete(kept, key)
			changed = true
		}
	}
	if changed && os.MkdirAll(filepath.Dir(path), 0o755) == nil {
		if f, err := os.CreateTemp(filepath.Dir(path), "recall-*"); err == nil {
			if gob.NewEncoder(f).Encode(kept) == nil && f.Close() == nil {
				_ = os.Rename(f.Name(), path)
			}
			_ = os.Remove(f.Name()) // gone already when it was renamed
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].At.After(found[j].At) })
	// (A conversation an agent lists more than once, one for each account's folder it is in, is one.)
	listed := map[string]bool{}
	found = slices.DeleteFunc(found, func(r Recalled) bool {
		key := r.Agent + "\x00" + r.Session + "\x00" + r.Cwd
		was := listed[key]
		listed[key] = true
		return was
	})
	if limit > 0 && len(found) > limit {
		found = found[:limit]
	}
	for i := range found {
		found[i].Worktree, _ = a.worktreeOf(found[i].Cwd, records)
	}
	return found
}

// changedLine is a tool turn that changed a file, its path from the folder the conversation
// was in: "Edited internal/app/app.go +2 −1", which recall finds by the path; "" for any other.
// A change to several files, as a codex patch is, names each after it: "Edited 3 files +9 −2:
// a.go, b.go, c.go".
func changedLine(t Turn, cwd string) string {
	if t.Kind != turnTool || (t.File == "" && len(t.Files) == 0) || !(strings.HasPrefix(t.Text, "Edited ") || strings.HasPrefix(t.Text, "Wrote ")) {
		return ""
	}
	fromCwd := func(file string) string {
		if rel, err := filepath.Rel(cwd, file); err == nil && filepath.IsAbs(file) && !strings.HasPrefix(rel, "..") {
			return rel
		}
		return file
	}
	if t.File == "" {
		files := make([]string, len(t.Files))
		for i, file := range t.Files {
			files[i] = fromCwd(file)
		}
		return t.Text + ": " + strings.Join(files, ", ")
	}
	return strings.Replace(t.Text, filepath.Base(t.File), fromCwd(t.File), 1)
}

// mentions is the turn of it that holds needle: your own words over the agent's, the latest of
// each; nil when none does.
func (s *spoken) mentions(needle string) *spoke {
	var best *spoke
	for i := range s.Turns {
		t := &s.Turns[i]
		if strings.Contains(strings.ToLower(t.Text), needle) && (best == nil || t.Yours || !best.Yours) {
			best = t
		}
	}
	return best
}

// holding is the files that hold needle, in any ASCII case when fold,
// read a few at once. Go reads them, as /usr/bin/grep on macOS takes
// seconds where this takes a fraction of one.
func holding(files []string, needle string, fold bool) []string {
	want := []byte(needle)
	if fold {
		want = asciiLower(want)
	}
	hit := make([]bool, len(files))
	next := make(chan int)
	var wg sync.WaitGroup
	for range goruntime.NumCPU() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				data, err := os.ReadFile(files[i])
				if err != nil {
					continue
				}
				if fold {
					data = asciiLower(data)
				}
				hit[i] = bytes.Contains(data, want)
			}
		}()
	}
	for i := range files {
		next <- i
	}
	close(next)
	wg.Wait()
	var found []string
	for i, f := range files {
		if hit[i] {
			found = append(found, f)
		}
	}
	return found
}

func asciiLower(b []byte) []byte {
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return b
}

// around is the words either side of the needle, on one line.
func around(text, needle string) string {
	text = strings.Join(strings.Fields(text), " ")
	i := strings.Index(strings.ToLower(text), needle)
	if i < 0 {
		i = 0
	}
	start, end := max(i-60, 0), min(i+len(needle)+80, len(text))
	for start > 0 && !gutf8.RuneStart(text[start]) {
		start--
	}
	for end < len(text) && !gutf8.RuneStart(text[end]) {
		end++
	}
	out := text[start:end]
	if start > 0 {
		out = "…" + out
	}
	if end < len(text) {
		out += "…"
	}
	return out
}

// transcriptDirs is claude's project folders for the repository and its
// worktrees, in each of its accounts' folders: claude names each after its
// path, every other character a -, and a worktree <root>.<name> starts the
// same.
func transcriptDirs(root string) []string {
	var dirs []string
	for _, h := range homesOf("claude") {
		found, _ := filepath.Glob(filepath.Join(h.dir, "projects", projectPrefix.ReplaceAllString(root, "-")+"*"))
		dirs = append(dirs, found...)
	}
	return dirs
}

// Writeup is a found conversation as a handoff writes it, without the handoff's head: who
// said what, in order, and each thing done in a line. One over budget characters is the turns
// around those that mention needle, the latest that fit, each run of them said where it is.
func (a *App) Writeup(r Recalled, needle string, budget int) (string, error) {
	folders, _ := a.where()
	turns, _, err := a.turnsIn(folders, r.Session, r.Cwd, r.Agent, 0)
	if err != nil {
		return "", err
	}
	turns = slices.DeleteFunc(turns, thought)
	head := Head{ID: r.Session, Agent: r.Agent, Cwd: r.Cwd, Worktree: r.Worktree}
	written := func(run []Turn) string {
		text, _ := handoff(head, run, time.Now(), 0, "")
		if i := strings.Index(text, "\n### "); i >= 0 {
			text = text[i:]
		} else if i := strings.Index(text, "\n- "); i >= 0 { // a run of things done alone
			text = text[i:]
		}
		return strings.TrimSpace(text)
	}
	if whole := written(turns); len(whole) <= budget {
		return whole, nil
	}
	// ponytail: the turns either side of each that mentions it; a wider look if two are too few
	const either = 2
	needle = strings.ToLower(needle)
	keep := make([]bool, len(turns))
	for i, t := range turns {
		if strings.Contains(strings.ToLower(t.Text+" "+t.File), needle) {
			for j := max(i-either, 0); j <= min(i+either, len(turns)-1); j++ {
				keep[j] = true
			}
		}
	}
	var runs [][]Turn
	for i := 0; i < len(turns); i++ {
		if !keep[i] {
			continue
		}
		j := i
		for j < len(turns) && keep[j] {
			j++
		}
		runs, i = append(runs, turns[i:j]), j
	}
	if len(runs) == 0 { // it came up in a subagent's, which is not in this one's turns
		text, _ := handoff(head, turns, time.Now(), budget, "")
		return strings.TrimSpace(text), nil
	}
	var kept []string
	for size, k := 0, len(runs)-1; k >= 0; k-- { // the latest first: what was decided last stands
		text := written(runs[k])
		if size += len(text); size > budget && len(kept) > 0 {
			kept = append(kept, fmt.Sprintf("[… %d earlier turns that mention it are left out here]", k+1))
			break
		}
		kept = append(kept, text)
	}
	slices.Reverse(kept)
	return fmt.Sprintf("[%d turns; only those around where it comes up are here, each said by its number]\n\n", len(turns)) + strings.Join(kept, "\n\n[…]\n\n"), nil
}

// askedAlone is how each agent is asked one thing and answers on stdout, keeping nothing: its
// command, and whether the prompt is its stdin, or else its last word.
var askedAlone = map[string]struct {
	argv  []string
	stdin bool
	with  func(model, effort string) []string // its model and effort so, where not as it is started
}{
	"claude": {argv: []string{"claude", "-p"}, stdin: true},
	"codex":  {argv: []string{"codex", "exec", "--ephemeral", "--skip-git-repo-check", "-s", "read-only"}, stdin: true},
	"pi":     {argv: []string{"pi", "-p", "--no-session", "--no-tools"}, stdin: true},
	"agy":    {argv: []string{"agy", "-p"}},
	// archived, its session is in none of its lists; it is started as mini, which run is not
	"opencode": {argv: []string{"opencode", "run", "--archived"}, stdin: true, with: words([]string{"-m", "%s"}, nil)},
}

// Asking is the command that asks agent one thing, with a model and an effort — those given,
// or the ones the configuration starts it with — and whether the prompt is its stdin; when
// not, it is the command's last word. Of an agent that has no such way, it says which do.
func (a *App) Asking(name, model, effort string) (argv []string, stdin bool, err error) {
	way, ok := askedAlone[name]
	agent := slices.IndexFunc(a.agents(), func(one Agent) bool { return one.Name == name })
	if !ok || agent < 0 {
		return nil, false, fmt.Errorf("%s answers no question put to it alone — %s do", name, strings.Join(slices.Sorted(maps.Keys(askedAlone)), ", "))
	}
	argv = slices.Clone(way.argv)
	with := way.with
	if with == nil {
		with = a.agents()[agent].with
	}
	if with != nil {
		argv = append(argv, with(cmp.Or(model, a.Config.Agents[name].Model), cmp.Or(effort, a.Config.Agents[name].Effort))...)
	}
	return argv, way.stdin, nil
}
