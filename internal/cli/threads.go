package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emusoi/mia-core/internal/app"
	"github.com/emusoi/mia-core/internal/config"
	"github.com/emusoi/mia-core/internal/runtime"
)

// The conversations had with agents, as one history to look through and go on from: `mia recall`
// in every project mia knows, each found one with how to resume it, for a person at the
// terminal, for the list tmux opens (`mia tmux list`) and for an agent asking over MCP.

// thread is a conversation that mentions what was asked for, in whichever project.
type thread struct {
	app.Recalled
	Project string `json:"project"`
	Root    string `json:"root"`              // its repository's main checkout: where resuming it is run
	Resume  string `json:"resume"`            // the command that goes on with it, in its folder
	Machine string `json:"machine,omitempty"` // the machine it is on, when not this one
	Gone    bool   `json:"gone,omitempty"`    // its folder is there no more (a worktree removed, or moved to a machine): read, not resumed
	Writeup string `json:"writeup,omitempty"` // what was said and done in it, for a question asked of it
}

// elsewhere asks a machine's mia for the conversations there that mention text, given
// three seconds: a machine that is off, or whose mia is too old to look in every project,
// has none to offer and holds nothing up. With a budget each comes written out, given longer.
var elsewhere = func(machine runtime.Machine, text string, limit, budget int) []thread {
	// (The mia Ship installs, named in full: a shell that is not a login one has no path to it.)
	wait := 3 * time.Second
	if budget > 0 {
		wait = 20 * time.Second
	}
	out, err := runtime.RunWithin(wait, machine.SSH, "sh", "-c", `"$HOME/.local/bin/mia" recall --all --here --json --writeups "$2" "$1"`, "sh", text, strconv.Itoa(budget))
	var found []thread
	if err != nil || json.Unmarshal([]byte(out), &found) != nil {
		return nil
	}
	for i := range found {
		found[i].Machine = machine.Name
	}
	return found[:min(len(found), limit)]
}

// recalled is the conversations that mention text: of the repository at here, or with no here
// of every project mia knows, read at once, and with machines of every project on each machine
// mia knows too; newest first, no more than limit. With a budget, each is written out in no
// more than that many characters, and one that cannot be is left out.
func recalled(here, text string, limit, budget int, machines ...runtime.Machine) ([]thread, error) {
	repos := []app.Repository{{Name: filepath.Base(here), Path: here}}
	if here == "" {
		var err error
		if repos, err = app.Repositories(); err != nil {
			return nil, err
		}
	}
	found := make([][]thread, len(repos)+len(machines))
	var wg sync.WaitGroup
	for i, machine := range machines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			found[len(repos)+i] = elsewhere(machine, text, limit, budget)
		}()
	}
	for i, repo := range repos {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a, err := app.Open(repo.Path)
			if err != nil {
				return // a project whose folder is gone has nothing to resume
			}
			for _, r := range a.Recall(text, limit) {
				_, err := os.Stat(r.Cwd)
				found[i] = append(found[i], thread{Recalled: r, Project: repo.Name, Root: a.Root, Resume: a.ResumeCommand(r.Agent, r.Session), Gone: err != nil})
			}
		}()
	}
	wg.Wait()
	all := slices.Concat(found...)
	// (A conversation that went with its worktree to a machine is found twice, where it is now
	// and where its folder was: the one that can be gone on with is the one to offer.)
	kept := map[string]bool{}
	for _, t := range all {
		kept[t.Agent+"\x00"+t.Session] = kept[t.Agent+"\x00"+t.Session] || !t.Gone
	}
	all = slices.DeleteFunc(all, func(t thread) bool { return t.Gone && kept[t.Agent+"\x00"+t.Session] })
	slices.SortStableFunc(all, func(x, y thread) int { return y.At.Compare(x.At) })
	if limit > 0 && len(all) > limit {
		all = all[:limit]
	}
	if budget > 0 {
		opened := map[string]*app.App{}
		written := all[:0]
		for _, t := range all {
			if t.Machine == "" { // a machine's come written out
				a := opened[t.Root]
				if a == nil {
					var err error
					if a, err = app.Open(t.Root); err != nil {
						continue
					}
					opened[t.Root] = a
				}
				t.Writeup, _ = a.Writeup(t.Recalled, text, budget)
			}
			if t.Writeup != "" {
				written = append(written, t)
			}
		}
		all = written
	}
	if all == nil {
		all = []thread{} // printed as JSON
	}
	return all, nil
}

// cmdRecall is mia recall [--all] <text…>: in the repository here, and with --all or in no
// repository, in every project.
func cmdRecall(args []string, asJSON bool) int {
	everywhere := take(&args, "--all") || take(&args, "-a")
	only := take(&args, "--here")                             // of --all: this machine alone, as one machine asks another
	budget, _ := strconv.Atoi(takeValue(&args, "--writeups")) // and each written out, for a question asked there
	question := takeValue(&args, "--ask")
	with, model, effort := takeValue(&args, "--with"), takeValue(&args, "--model"), takeValue(&args, "--effort")
	const form = "mia recall [--all [--here]] <text…> [--ask <question> [--with <agent>] [--model <m>] [--effort <e>]]"
	if len(args) == 0 || (question == "" && with+model+effort != "") {
		return usageErr(form)
	}
	here := ""
	if dir, err := os.Getwd(); err == nil && !everywhere {
		if a, err := app.Open(dir); err == nil {
			here = a.Root
		}
	}
	if question != "" {
		return askRecalled(here, strings.Join(args, " "), question, cmp.Or(with, "claude"), model, effort, asJSON)
	}
	var machines []runtime.Machine
	if here == "" && !only {
		machines = otherMachines()
	}
	found, err := recalled(here, strings.Join(args, " "), 10, budget, machines...)
	if err != nil {
		return fail(err)
	}
	if asJSON {
		return emit(found)
	}
	if len(found) == 0 {
		fmt.Println("no conversation mentions it")
	}
	for i, r := range found {
		if i > 0 {
			fmt.Println()
		}
		who := r.Agent
		if r.Yours {
			who = "you"
		}
		where := filepath.Base(r.Cwd)
		if r.Machine != "" {
			where += " on " + r.Machine
		}
		if r.Gone { // nowhere to go on with it: its agent resumes a conversation only in its folder
			fmt.Printf("%s  %s\n  %s: %s\n  its folder %s is there no more\n", r.At.Local().Format("2006-01-02 15:04"), where, who, r.Line, r.Cwd)
			continue
		}
		fmt.Printf("%s  %s\n  %s: %s\n  cd %s && %s\n", r.At.Local().Format("2006-01-02 15:04"), where, who, r.Line, r.Cwd, r.Resume)
	}
	return exitOK
}

// otherMachines is the machines mia knows that are reached over ssh.
func otherMachines() []runtime.Machine {
	all, _ := runtime.Store{Path: config.RuntimesPath()}.All()
	return slices.DeleteFunc(all, func(m runtime.Machine) bool { return m.SSH == "" })
}

// askRecalled answers a question from the conversations that mention text, of the repository
// here or, with none, of every project on this computer: the newest few, each written out as a
// handoff is, read by the agent with nothing else, the answer printed and then the
// conversations it was read from, numbered as it names them. The agent runs in a folder of its
// own, so its conversation is none of a repository's.
// A machine's are written out there and asked of here, as one of this computer's.
func askRecalled(here, text, question, with, model, effort string, asJSON bool) int {
	asker := app.Outside()
	if here != "" {
		opened, err := app.Open(here)
		if err != nil {
			return fail(err)
		}
		asker = opened
	} else {
		asker.Config, _ = config.Load("") // yours alone: the agents' models in it
	}
	argv, stdin, err := asker.Asking(with, model, effort)
	if err != nil {
		return fail(err)
	}
	budget := recallBudget
	if !stdin {
		budget = recallBudget * 2 / 3 // the prompt is a word of the command, which Linux holds to 128 KB
	}
	var machines []runtime.Machine
	if here == "" {
		machines = otherMachines()
	}
	found, err := recalled(here, text, recallAsked, budget, machines...)
	if err != nil {
		return fail(err)
	}
	if len(found) == 0 {
		fmt.Println("no conversation mentions it")
		return exitOK
	}
	var prompt strings.Builder
	fmt.Fprintf(&prompt, "Answer the question below from these %d conversations the person had with coding agents, and from nothing else. "+
		"Say which conversation, by its number, each part of the answer comes from. Where they do not say, say so; do not guess. Answer in a few short paragraphs.\n\nQuestion: %s\n",
		len(found), question)
	for i, t := range found {
		fmt.Fprintf(&prompt, "\n\n## Conversation %d: %s, in %s (%s), last %s\n\n%s\n", i+1, t.Agent, t.Project, filepath.Base(t.Cwd), t.At.Local().Format("2006-01-02 15:04"), t.Writeup)
	}
	if !stdin {
		argv = append(argv, prompt.String())
	}
	asked := exec.Command(argv[0], argv[1:]...)
	var said strings.Builder // what it says as it works (codex says its answer there too), shown only when it fails
	asked.Dir, asked.Stderr = os.TempDir(), &said
	if stdin {
		asked.Stdin = strings.NewReader(prompt.String())
	}
	answer, err := asked.Output()
	if err == nil && strings.TrimSpace(string(answer)) == "" {
		err = errors.New("it answered nothing") // opencode, its model failing, still exits 0
	}
	if err != nil {
		os.Stderr.WriteString(said.String())
		return fail(fmt.Errorf("%s: %w", with, err))
	}
	if asJSON {
		return emit(struct {
			Answer string   `json:"answer"`
			From   []thread `json:"from"`
		}{strings.TrimSpace(string(answer)), found})
	}
	fmt.Printf("%s\n\n", strings.TrimSpace(string(answer)))
	for i, t := range found {
		where := filepath.Base(t.Cwd)
		if t.Machine != "" {
			where += " on " + t.Machine
		}
		fmt.Printf("%d  %s  %s  cd %s && %s\n", i+1, t.At.Local().Format("2006-01-02 15:04"), where, t.Cwd, t.Resume)
	}
	return exitOK
}

// recallAsked is how many conversations a question is answered from, and recallBudget how many
// characters of each: five of 30000, about 40000 tokens in all.
const recallAsked, recallBudget = 5, 30000
