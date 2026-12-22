# Global skills

`global` installs a skill once for every project. A local directory is copied into the store at `~/.apm/global/objects/`, and each target gets a link to it, or a copy: `~/.claude/skills/<name>`, `~/.codex/skills/<name>`, `~/.gemini/config/skills/<name>` (antigravity). `config.yaml` says what the user wants and `state.json` what is on disk. A path apm-go did not make is left alone unless `--force` is given. This file covers a local directory; a git or registry source needs the network. The property tests of the same area are the `verify-globalskill` skill.

## Sub-features

- `global-install` puts a skill into the store and into the named targets.
- `global-list` shows it, as a table or as JSON.
- `global-upgrade` finds a new revision and projects it.
- `global-rollback` projects the earlier revision again.
- `global-group` puts a skill on a target through a group.
- `global-doctor` finds a missing projection and repairs it.
- `global-gc` deletes the revisions nothing uses.
- `global-conflict` leaves the user's own skill alone and says how to replace it.
- `global-uninstall` removes the skill from every target and from the store.
- `global-link` projects the user's directory itself.
- `global-bridge` runs the same through `-g`, with a deprecation line.

## How to get to it (user POV)

- Run `apm-go global install <dir> --target <list>`, optionally with `--link`, `--skill <name>`, `--group <group>`, `--tag <tag>` or `--force`.
- Run `apm-go global list`, `global list --json`.
- Run `apm-go global upgrade [--check] <skill>` or `--all`; `global rollback <skill>`.
- Run `apm-go global enable` or `global disable` with a skill or `--group <group>`, and `--target <list>`.
- Run `apm-go global group create`, `add`, `remove`, `delete` or `list`.
- Run `apm-go global doctor [--fix]`, `global gc [--keep N] [--dry-run]`, `global uninstall <skill>`.
- Run `apm-go install -g`, `update -g` or `uninstall -g`, the deprecated form.

## Driving it with verify.sh

Preconditions:

- `sandbox/work/demo/SKILL.md` has the frontmatter `name: demo`, `description: demo skill` and the text `v1`.
- `sandbox/home` is empty. `H` below is `RUN/sandbox/home`; the steps run in this order, from `sandbox/work`.
- A step exits `0` unless its text gives another exit code.

- **global-install.** Run `$V run RUN g-list0 -- global list`: ` i No global skills installed`, and `H` stays empty. Run `$V run RUN g-install -- global install ./demo --target claude,codex`. Exit code `0`. stdout is ` + Installed demo (<12 hex>) for claude, codex` and one line `   + claude:demo -> <path> (<mode>)` for each target; `<mode>` is `symlink`, `junction` or `copy`. The tree gains `config.yaml`, `state.json`, `state.lock` and `objects/demo/sha256-<64 hex>/SKILL.md` below `H/.apm/global/`, and the two projections.
- **global-list.** Run `$V run RUN g-json -- global list --json`. Exit code `0`. The JSON has `"id": "demo"`, `"source_type": "local-copy"`, `"update_status": "up_to_date"` and the two targets. The tree is unchanged.
- **global-upgrade.** Change `v1` to `v2` in `demo/SKILL.md`. Run `$V run RUN g-check -- global upgrade --check demo`: ` i demo: update available (sha256-<64 hex>)`; only `state.json` changes. Run `$V run RUN g-upgrade -- global upgrade demo`: ` + demo: <old> -> <new>`. A second object appears and the first one stays.
- **global-rollback.** Run `$V run RUN g-rollback -- global rollback demo`: ` + demo: <new> -> <old>`, and `H/.claude/skills/demo/SKILL.md` says `v1`.
- **global-group.** Run `$V run RUN g-create -- global group create writing demo`: ` + Created group writing with demo`, nothing deployed. Run `$V run RUN g-on -- global enable --group writing --target antigravity`: ` + Enabled group writing for antigravity`, and `H/.gemini/config/skills/demo` appears. Run `$V run RUN g-del1 -- global group delete writing`: exit code `1`, ` x group writing is enabled on antigravity, so it was not deleted; disable it there first:` and the command to run. Run `$V run RUN g-off -- global disable --group writing --target antigravity`, then the delete again: ` + Deleted group writing`.
- **global-doctor.** Remove the link `H/.claude/skills/demo` itself (`rm` on a symlink, `cmd //c rmdir` on a junction). Run `$V run RUN g-doc1 -- global doctor`: exit code `1`, ` ! missing-projection: claude:demo <path>`. Run `$V run RUN g-doc2 -- global doctor --fix`: exit code `0`, the same line and ` + fixed claude:demo (projected)`. Run `$V run RUN g-doc3 -- global doctor`: ` + No problems found`.
- **global-gc.** Run `$V run RUN g-gc1 -- global gc --keep 0 --dry-run`: ` + Would remove demo revision <new>`. Without `--dry-run`: ` + Removed demo revision <new>`, and that object is gone. A third run says ` i Nothing to remove`.
- **global-conflict.** Write `H/.gemini/config/skills/demo/SKILL.md` with the text `MINE`. Run `$V run RUN g-conflict -- global enable demo --target antigravity`. Exit code `1`. stdout has ` + Enabled demo for antigravity`, `   ! antigravity:demo conflict at <path>: …`, the command with `--force` that replaces it, and ` x 1 target(s) were not updated; follow the steps above`. The file still says `MINE`.
- **global-uninstall.** Run `$V run RUN g-uninstall -- global uninstall demo`. Exit code `0`. stdout has ` + Uninstalled demo`, one `removed <path>` line for each target, and `   i removed revision <old> from the store`. `objects/` is empty; the user's `MINE` stays.
- **global-link.** Run `$V run RUN g-link -- global install ./demo --link --target claude`: ` + Installed demo (local-link <path>) for claude`, no object. `global upgrade demo` says ` i demo: skipped (a local-link skill follows its directory)`. `global rollback demo` exits `1` with ` x skill demo is a local-link skill and has no revisions`. After `global uninstall demo`, `sandbox/work/demo` is still there.
- **global-bridge.** Run `$V run RUN g-bridge -- install -g ./demo --target claude`. Exit code `0`. The first line of stdout is ` ! --global/-g is deprecated; use 'apm-go global install ./demo' instead. It will be removed in a future release.` `update -g` names `apm-go global upgrade --all`, and `uninstall -g ./demo` names `apm-go global uninstall demo`. `update -g --dry-run` exits `2`; stderr ends `run 'apm-go global upgrade --check --all'`.
- **Proof.** The `.out` and `.rc` of each step, `H/.apm/global/config.yaml` and `state.json` read after `g-install` and `g-uninstall`, and the tree diffs of `g-install`, `g-upgrade` and `g-uninstall`.

## Gotchas

- The store follows `HOME` and `USERPROFILE`. `APM_CONFIG_DIR` does not move it.
- Without the right to make symlinks on Windows, claude and codex get a junction and antigravity a copy. A copy makes `global doctor` print ` i degraded-copy: …`.
- `Installed` and `Enabled` are printed before a conflict. Read the exit code, not the first line.
- `global install` with no `--target` in an empty home exits `1`: no target is there to take as the default.
- `rm -r H/.claude/skills/demo/`, with the slash at the end, goes through the link and deletes the stored object.
- A second `global rollback` goes one revision further back; it does not switch between two.
- A package with several skills needs `--skill`: ` x the package has 2 skills: a, b; pick one or more with --skill (for example --skill a); nothing was changed`.
- `state.lock` can appear after a command that changed nothing else.
