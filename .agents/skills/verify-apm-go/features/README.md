# apm-go verification map

This directory is the maintained source for verifying the user-facing behaviour of apm-go. Read this index before driving the binary, then use the matching feature file as the recipe.

## Baseline preconditions

- `V=.claude/skills/verify-apm-go/scripts/verify.sh`, run from inside the repo.
- `$V doctor` exits 0.
- A fresh run from `$V new NAME`; its printed path is `RUN` in every recipe.
- Fixtures are created inside `RUN/sandbox/work` before the first drive. Several recipes copy a fixture from `tools/parity/cases/`; that directory is a read-only input.

## Driving conventions

- Start every recipe from an empty `sandbox/work` unless its preconditions say otherwise.
- Treat every command as literal. Keep names and flags unchanged.
- Non-interactive drives go through `$V run RUN STEP ... -- ARGS`. Interactive drives go through `$V tty` / `keys` / `expect`.
- Paths in output are absolute sandbox paths. Compare against the path shape, not a recorded string. A path that apm-go builds uses the separator of the system: `build/plug-0.1.0` here is `build\plug-0.1.0` on Windows.
- Recorded output in these files was observed at commit `0324b32`, the non-interactive steps on Windows and the interactive ones on Linux. It tells you what to look for; it is not an expected-value table. The parity corpus and `tools/realexec.sh` own exact bytes.

## Proof and skip reporting

- CLI proof is the five evidence files of the step: command, stdout, stderr, exit code, tree.
- Mutation proof includes the file read back from the sandbox and a tree diff against the previous step.
- Read-only proof is an identical tree before and after.
- Record the feature ID and the entry point used with every artifact.
- Report an unreachable path with the command attempted and the unmet precondition (network, a credential, a TTY).
- Do not report a skipped entry point as verified through a different one.

## Feature entry contract

Each feature file starts with an H1 title and one paragraph describing the user-visible behaviour. It then uses exactly four H2 sections in this order.

1. `Sub-features` lists short IDs with one line for each behaviour.
2. `How to get to it (user POV)` lists every user entry point.
3. `Driving it with verify.sh` starts with `Preconditions:` and uses labeled bullets that pair each user action with an exact command and observable result.
4. `Gotchas` lists traps that can waste or invalidate a verification run.

Keep implementation details out of the map. Name only user paths, stable handles, required state, commands, and observable proof.

## Features

- [Initialize a project](./init.md) covers `init` and `plugin init`, non-interactive and on a TTY.
- [Install, audit, uninstall](./install.md) covers a local-path dependency through install, frozen install, audit, and uninstall, and a file of the user's in the way.
- [Update and list dependencies](./update.md) covers `update`, `update --dry-run`, `deps list` and `deps tree` on a local-path dependency.
- [Install an MCP server](./install-mcp.md) covers `install --mcp` with a stdio command, its conflict, and removing the server.
- [Global skills](./global.md) covers `global` with a local directory, and the deprecated `-g` form of `install`, `update` and `uninstall`.
- [Compile instructions](./compile.md) covers `compile` writing `AGENTS.md` and leaving it untouched on a repeat.
- [Pack a plugin](./pack.md) covers `pack` in bundle, archive, dry-run and JSON forms, its release gates, and `plugin validate`.
- [Marketplace](./marketplace.md) covers authoring a marketplace, registering it, browsing, searching and checking it, and installing from it.
- [Small commands](./utilities.md) covers `doctor`, `experimental`, `self-update --check`, `validate`, `normalize` and `completion`.

## Not mapped yet

Every command has a feature file. These paths of them need a remote and have no recipe; do not claim one of them verified:

- `install` and `update` of a git or registry dependency, and an `update` that moves a version.
- `install --mcp NAME` with no command, which asks an MCP registry, and its prompt for credentials.
- `marketplace` with a URL or `owner/repo` source, and `check`, `outdated` and `package update` on a pinned remote package.
- `global install` from git or a registry.
- `doctor` with a network row that passes, and `self-update` on a release build.
