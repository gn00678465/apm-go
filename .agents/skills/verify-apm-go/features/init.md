# Initialize a project

`init` creates a project directory with an `apm.yml`. `plugin init` does the same and adds a `plugin.json`, and with `--format agent-plugin` an `mcp.json` too. On a TTY both ask for metadata and targets in a framed transcript; with `--yes`, without a TTY, or under CI they use defaults and print plain status lines.

## Sub-features

- `init-yes` creates `<name>/apm.yml` with defaults and no prompt.
- `init-exists` stops on an existing `apm.yml` when nobody can be asked.
- `init-overwrite` runs again on an existing project with `--yes` or `--force` and overwrites `apm.yml`.
- `init-target` pins the targets of `--target`, and refuses an unknown one.
- `init-tty` asks metadata, targets and a confirmation, then writes what was answered.
- `init-tty-overwrite` asks before it overwrites; the default is No.
- `init-tty-no-target` asks again when no target is selected.
- `init-abort` leaves the prompt with `^C`.
- `plugin-init-yes` creates `apm.yml` and `plugin.json`.
- `plugin-init-agent` creates the portable Agent Plugins form.
- `plugin-init-refused` rejects a bad name and two format selectors.

## How to get to it (user POV)

- Run `apm-go init <name> --yes` in a terminal or a script, optionally with `--force` or `--target <list>`.
- Run `apm-go init` with no name, or with `.`, to use the current directory.
- Run `apm-go init <name>` in a terminal and answer the prompts.
- Run `apm-go plugin init <name> --yes --target claude`, optionally with `--format agent-plugin` or `--claude-plugin`; or without `--yes` in a terminal.

## Driving it with verify.sh

Preconditions:

- `sandbox/work` is empty.
- `tmux` is on `PATH` for the steps with `tty` in their name and for `init-abort`; on Windows, see "Drive" in SKILL.md.

- **init-yes.** Run `$V run RUN init-yes -- init demo --yes`. Exit code `0`. stdout has ` > Created project directory: demo`, ` + APM project initialized successfully!`, a `Created Files` table listing `apm.yml`, and a `Next Steps` panel. `init-yes.tree` gains exactly one file, `./work/demo/apm.yml`; it starts with `name: demo` and `version: 1.0.0`.
- **init-exists.** Run `$V run RUN init-exists -- init demo`. Exit code `1`. stdout ends ` x apm.yml already exists; use --yes to overwrite`. The tree is unchanged.
- **init-overwrite.** Run `$V run RUN init-again -- init demo --force --target claude,agent-skills`. Exit code `0`. stdout adds ` ! apm.yml already exists` and ` i --yes specified, overwriting: apm.yml`, also when the flag was `--force`. The tree lists the same single file; `apm.yml` has `targets:` with `- claude` and `- agent-skills`.
- **init-target.** Run `$V run RUN init-bad -- init bad --target foo`. Exit code `1`. stdout ends ` x target "foo" is not supported by init; allowed: copilot, claude, opencode, codex, antigravity, agent-skills`. The empty directory `bad/` stays.
- **init-tty.** Run `$V tty RUN`, then `$V keys RUN '$APMGO init tui' Enter` and `$V expect RUN 'Author'`. The screen shows the frame `┌  Setting up your APM project` and one form, `Project metadata`, with four fields: `Project name`, `Version`, `Description`, `Author`, each prefilled. Send `$V keys RUN Enter` four times (one per field), then `$V expect RUN 'Select targets for this project'`. The list is `copilot`, `claude`, `opencode`, `codex`, `antigravity`, none selected. Send `$V keys RUN Down`, `$V keys RUN Space`, then `$V expect RUN '\[•\] claude'`. Send `$V keys RUN Enter` and `$V expect RUN 'Is this OK'`; the note `About to create` above it lists name, version, description, author and `targets:     claude`. Send `$V keys RUN Enter`, then `$V expect RUN 'Done!' init-tty`. The transcript ends with an `Initializing` note that holds the success content, then `└  Done!`. `sandbox/work/tui/apm.yml` has `targets:` with `- claude`.
- **init-tty-overwrite.** After `init-tty`, run `$V keys RUN 'clear; $APMGO init tui' Enter` and `$V expect RUN 'Continue and overwrite'`. Send `$V keys RUN Enter`, which takes the default `No`; `$V expect RUN 'Initialization cancelled'`. Exit code `0`, `apm.yml` unchanged.
- **init-tty-no-target.** Run `$V keys RUN 'clear; $APMGO init tui3' Enter`, `$V expect RUN 'Author'`, Enter four times, `$V expect RUN 'Select targets for this project'`, Enter with nothing selected. `$V expect RUN 'Continue without pinning targets'`; the line above is `! No targets selected. APM will auto-detect targets from your filesystem on every compile.` Leave with `$V keys RUN C-c`.
- **init-abort.** Run `$V keys RUN 'clear; $APMGO init tui2' Enter` (a name that does not exist yet), `$V expect RUN 'Author'`, then `$V keys RUN C-c` and `$V expect RUN 'user aborted'`. The screen shows ` x read project metadata: user aborted` and the shell prompt `verify$` returns.
- **plugin-init-yes.** Run `$V run RUN plugin-init -- plugin init plug --yes --target claude`. Exit code `0`. The `Created Files` table lists `apm.yml` and `plugin.json`. The tree gains `./work/plug/apm.yml` and `./work/plug/plugin.json`; `plugin.json` has `"name": "plug"` and `"version": "0.1.0"`; `apm.yml` has `targets:` with `- claude`.
- **plugin-init-agent.** Run `$V run RUN plugin-agent -- plugin init ag --yes --format agent-plugin --target claude`. Exit code `0`. The tree gains `apm.yml`, `plugin.json` and `mcp.json` below `./work/ag/`; `plugin.json` starts with a `$schema` of `agent-plugins.org`.
- **plugin-init-refused.** Run `$V run RUN plugin-two -- plugin init x --format agent-plugin --claude-plugin`: exit code `2`, stderr ends `Error: Choose one bundle format selector; received: --format agent-plugin, --claude-plugin`. Run `$V run RUN plugin-name -- plugin init Bad_Name --yes`: exit code `1`, stdout ` x invalid plugin name "Bad_Name": must be lowercase letters, digits, and hyphens, …`. Neither creates a directory.
- **Proof.** For the non-interactive steps, the `.out`, `.rc` and `.tree` files. For `init-tty`, `evidence/init-tty.screen` plus `apm.yml` read from the sandbox.

## Gotchas

- `$V run` is never interactive: stdin is `/dev/null` and there is no TTY, so `init` without `--yes` takes the non-interactive path there. Only `$V tty` reaches the prompts.
- An older version left stray characters such as `2026;2$y2027;0$y` at the shell prompt after the form. They did not show at `0324b32` with tmux 3.5a. If you see them, send `$V keys RUN C-u` before the next command.
- Send keys only after `expect` has shown the prompt. Text typed early lands in whichever field has focus.
- Typing into `Project name` changes the `name:` in `apm.yml` but not the directory, which is the argument given to `init`.
- The project directory is created before the prompts. After `init-abort` the directory `tui2/` exists and is empty.
- A plugin gets version `0.1.0` with `--yes` and `1.0.0` from the form, unless the user types another.
- The `Next Steps` panel of `init` names `apm-go run <script>`. apm-go has no `run` command.
- `init-yes` prints `Created project directory: demo` on the overwrite run too, when the directory already exists.
