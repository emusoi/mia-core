# Getting started

## Install

mia runs on macOS and Linux and needs git and
[tmux](https://github.com/tmux/tmux/wiki/Installing). Environments also need
[podman](https://podman.io/docs/installation) or docker.

```bash
go install github.com/emusoi/mia-core/cmd/mia@latest
```

Add this to your shell's rc file, for `mia cd`, completion and, in zsh,
the prompt marks tmux jumps between (`bash` and `fish` work too):

```bash
eval "$(mia shell-init zsh)"
```

Check the installation and repository setup:

```bash
mia doctor
mia doctor --json           # the same checks for automation
```

A failing required check exits non-zero. Gateway and HTTPS notes are
non-fatal; direct HTTP needs no browser proxy or trusted certificate.

## The words

| word | means |
|---|---|
| worktree | a checkout of your repository in its own directory |
| name | a worktree's name: a place, like `monduli`, easy to remember; it never changes |
| session | the worktree's tmux session, `mia-<name>` |
| stack | several branches sharing one worktree, each on the one below |
| environment | a container where a worktree's code runs |
| machine | where environments run: this computer, or one you can ssh to |
| conversation | what was said to an agent in a worktree, kept where the agent keeps it |
| plugin | a program named `mia-<name>` that adds to mia |

Anywhere mia takes a worktree, you can give its name, its path, or its branch.

## A first worktree

In any git repository:

```bash
mia new due-dates
```

```
monduli — due-dates in a worktree of its own
/Users/you/src/shop.monduli
```

```bash
mia shell monduli          # its tmux session
mia cd monduli             # cd there
mia p ls                   # every worktree of this project
mia ls                     # every project
```

## In tmux

```bash
mia tmux install
```

adds mia to your tmux config. Then `prefix k` opens the one list, where
everything starts: type a name to go there, `claude fix the test` to start
an agent on it, `new <branch>` for a worktree, or any words to find what
was said. `?` in it says the rest. See [mia in tmux](tmux.md).

With an agent at work in a few worktrees, the status line says who needs
you, and a number in the list answers whoever has waited longest.

## Settings for a repository

```bash
mia config
```

opens `.git/mia/config.toml`. For example, to make every new worktree ready
to work in:

```toml
clone = ["node_modules"]
setup = ["npm", "install"]
```

mia keeps its own state in `.git/mia` and `~/.config/mia`, never in your files.
To share project settings, commit a `.mia.toml` in the main checkout instead.
Precedence is user global, then committed project, then local overrides.

```bash
mia config show             # effective TOML
mia config show --json      # the same settings for scripts
mia config validate         # parse and check all three files
```

The one exception is [`mia dev`](environments.md#mains-dev-server), and only
when you ask.
