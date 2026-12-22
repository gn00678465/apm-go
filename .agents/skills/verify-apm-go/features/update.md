# Update and list dependencies

`update` resolves the dependencies of `apm.yml` again, copies them into `apm_modules/`, deploys what changed, and rewrites `apm.lock.yaml`. `update --dry-run` shows the plan and writes nothing. `deps list` and `deps tree` read what is installed. This file covers a local-path dependency; a new version of a git or registry package needs the network.

## Sub-features

- `deps-list` shows each installed package with the number of its primitives.
- `deps-tree` shows the packages as a tree.
- `update-nothing` finds nothing to do.
- `update-changed` deploys the new content of a local package.
- `update-dry-run` prints a plan and writes nothing.
- `update-refused` rejects an unknown package, and a named package under CI.

## How to get to it (user POV)

- Run `apm-go update`, or `apm-go update <package>` for one package, optionally with `--dry-run`, `--force` or `--no-frozen`.
- Run `apm-go deps list`, optionally with `--skills`.
- Run `apm-go deps tree`.

## Driving it with verify.sh

Preconditions:

- `sandbox/work/proj` holds a copy of `tools/parity/cases/install-local-path-dep/fixture/`, and `$V run RUN install --cd proj -- install ./dep --target claude` has run (see [install.md](./install.md)).
- `sandbox/work/proj2` holds the same fixture, not installed, with `- ./dep` written by hand under `dependencies.apm`.

- **deps-list.** Run `$V run RUN deps-list --cd proj -- deps list`. Exit code `0`. stdout has the title `APM Dependencies (Project)` and a row `_local/dep` with `1.0.0`, `local`, `1` under `Instructions` and `-` under the others. The tree is unchanged. With `--skills` the lines ` i Skills by package:` and `  - _local/dep: -` follow.
- **deps-tree.** Run `$V run RUN deps-tree --cd proj -- deps tree`. Exit code `0`. stdout is `install-fixture (local)` and `└── ./dep@1.0.0`.
- **update-nothing.** Run `$V run RUN update --cd proj -- update`. Exit code `0`. stdout is ` i Targets: claude  (source: apm.yml)`, `_local/dep`, `└── 1 instruction -> .claude/rules/`, ` i Already up to date`. The tree is unchanged. `update ./dep` and `update _local/dep` print the same.
- **update-changed.** Append a line to `proj/dep/.apm/instructions/example.instructions.md`, then run `$V run RUN update-changed --cd proj -- update`. Exit code `0`. stdout ends ` + Installed 1 dependency` and `  - _local/dep (depth 1)`. The tree changes `.claude/rules/example.md`, the copy below `apm_modules/_local/dep/`, and `apm.lock.yaml`.
- **update-dry-run.** Run `$V run RUN update-plan --cd proj2 -- update --dry-run`. Exit code `0`. stdout is `Update plan for apm.yml` and `  - + _local/dep@ (new)`. `proj2` gains no lock, no `.claude/` and no `apm_modules/`.
- **update-refused.** Run `$V run RUN update-nope --cd proj -- update nope`: exit code `1`, stdout ` x update: package "nope" not found in manifest`. Run `$V run RUN update-ci --ci --cd proj -- update ./dep`: exit code `1`, stdout ` x cannot update in frozen install mode; use --no-frozen to override`.
- **Proof.** The `.out` and `.rc` of each step, the unchanged trees of the reading steps, and the tree diff of `update-changed`.

## Gotchas

- The plan compares versions. A local package whose files changed and whose version did not gives an empty stdout from `update --dry-run`, and `update` still deploys the change.
- `--ci` stops `update <package>` only. `update` with no name still writes under CI.
- `deps` with no subcommand prints the help to stderr and exits `2`; `deps nope` exits `2` with `Error: No such command 'nope'.`
- `update` ends with other lines than `install`: they do not share a summary.
