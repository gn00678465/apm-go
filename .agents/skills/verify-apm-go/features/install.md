# Install, audit, uninstall

`install` resolves the dependencies of `apm.yml`, copies each into `apm_modules/`, deploys its primitives into the target's directories, and records every deployed file with its hash in `apm.lock.yaml`. `audit` re-checks those hashes. `uninstall` removes the package, its deployed files, and its `apm.yml` entry. This file covers a local-path dependency, the one source that needs no network.

## Sub-features

- `install-local` installs `./dep` and deploys one instruction to `.claude/rules/`.
- `install-frozen` re-runs `install` under CI and verifies against the lock without resolving. A recorded file that is not on disk is deployed from the lock (issue #65); a file with other content is an error.
- `audit-clean` reports the deployed files as verified.
- `audit-tampered` fails when a deployed file was edited.
- `audit-content` scans the deployed files for hidden Unicode characters.
- `install-user-file` leaves a file of the user's at a deploy path, and `--force` writes over it.
- `install-subset` installs one skill of a package as a dev dependency.
- `install-refused` stops on a missing path or an unknown skill.
- `uninstall-dry-run` says what it would remove and changes nothing.
- `uninstall-clean` removes the package and what it deployed.
- `uninstall-modified` keeps a deployed file the user edited.

## How to get to it (user POV)

- Run `apm-go install <path> --target <target>` to add and install one dependency.
- Run `apm-go install` to install what `apm.yml` declares, optionally with `--force`, or with `--frozen` and `-v`.
- Run `apm-go install <path> --dev --skill <name>` to take part of a package.
- Run `apm-go audit` in an installed project, optionally with `-v` or `--content`.
- Run `apm-go uninstall <path>`, optionally with `--dry-run` or `-v`. `_local/<directory name>` names the same package.

## Driving it with verify.sh

Preconditions:

- `sandbox/work/proj` holds a copy of `tools/parity/cases/install-local-path-dep/fixture/` (copy its contents, including `dep/`): `cp -r tools/parity/cases/install-local-path-dep/fixture/. RUN/sandbox/work/proj/` after `mkdir`.
- Every drive uses `--cd proj`, unless the step names another directory.
- `sandbox/work/userfile` holds the same fixture plus `dep/.apm/agents/ag.agent.md`, `dep/.apm/skills/sk/SKILL.md` and `dep/.apm/skills/other/SKILL.md` (each with `name` and `description` frontmatter), and the user's own `.claude/agents/ag.md` with the text `MINE`.

- **install-local.** Run `$V run RUN install-local --cd proj -- install ./dep --target claude`. Exit code `0`. stdout has ` + Validating 1 package...`, ` > Resolving ./dep...`, ` i Targets: claude  (source: --target flag)`, the block `   + ./dep (local)` with `  |-- 1 rule(s) integrated -> .claude/rules/`, and ` + Installed 1 APM dependency in <time>.`. The tree gains `proj/.claude/rules/example.md`, `proj/apm.lock.yaml` (mode `0600`, not on Windows), `proj/.gitignore`, and a copy of the package under `proj/apm_modules/_local/dep/`. `apm.yml` now lists `- ./dep` under `dependencies.apm`. `apm.lock.yaml` has one dependency with `repo_url: _local/dep`, `name: local-dep`, `version: 1.0.0`, `package_type: apm_package`, `source: local`, `local_path: ./dep`, `deployed_files: [.claude/rules/example.md]`, a `deployed_file_hashes` entry whose sha256 equals the hash of that file in the tree, and a `deployments` row for the same file. A second `install` prints `1 rule(s) adopted` and `(files unchanged)` for the block.
- **audit-clean.** Run `$V run RUN audit --cd proj -- audit`. Exit code `0`, stdout ends ` + audit: 1 deployed files verified`. With `-v` the package and the path follow as a list. `audit.tree` equals `install-local.tree`.
- **install-frozen.** Run `$V run RUN install-ci --ci --cd proj -- install`. Exit code `0`. stdout is ` i CI environment detected, defaulting to frozen install` and ` + Frozen install: all dependencies pinned and verified`. The tree is unchanged. `install --frozen -v` without `--ci` prints the second line and then `  - _local/dep`. Remove `.claude/rules/example.md` and run it again: exit code `0`, and the file is back with the same hash.
- **uninstall-dry-run.** Run `$V run RUN uninstall-dry --cd proj -- uninstall ./dep --dry-run`. Exit code `0`. stdout has ` i Dry run: Would remove 1 package(s):` and ends ` + Dry run complete - no changes made`. The tree is unchanged.
- **audit-content.** Run `$V run RUN audit-content --cd proj -- audit --content`. Exit code `0`, stdout ` + audit --content: 1 file(s) scanned, no hidden characters`. After a line with a U+200B is appended to the rule (`printf 'hid\342\200\213den\n' >> …/example.md`), the exit code is `2` and stdout has ` ! warning: zero-width U+200B at .claude/rules/example.md:2:4 (Zero-width space)`.
- **audit-tampered.** Append a line to `RUN/sandbox/work/proj/.claude/rules/example.md` with a file tool, then run `$V run RUN audit-tampered --cd proj -- audit`. Exit code `1`. stdout has ` x content-integrity violation: .claude/rules/example.md expected sha256:…, observed sha256:…` and ` x audit failed: 1 content-integrity violation(s) (first: .claude/rules/example.md)`.
- **uninstall-modified.** With the file still edited, run `$V run RUN uninstall-modified --cd proj -- uninstall ./dep`. Exit code `0`. stdout has ` ! keeping ".claude/rules/example.md": modified since deploy (hash mismatch)`, ` i Removed _local/dep from apm_modules/`, ` ! Kept 1 deployed file(s) that were modified or are shared`, and ` + Uninstall complete: Removed 1 package(s) from apm.yml, Removed 1 package(s) from apm_modules/`. The tree keeps `.claude/rules/example.md`, keeps `apm_modules/` as an empty directory, and loses `apm.lock.yaml`; `apm.yml` no longer lists `./dep`.
- **uninstall-clean.** In a second copy of the fixture (`sandbox/work/proj2`), run `$V run RUN install-second --cd proj2 -- install ./dep --target claude` and then `$V run RUN uninstall-clean --cd proj2 -- uninstall ./dep` without editing anything. Exit code `0`. stdout has ` i Cleaned 1 stale file from ./dep`. The tree loses `.claude/` with the rule in it, the content of `apm_modules/` (the empty directory stays) and `apm.lock.yaml`.
- **install-subset, install-user-file.** Run `$V run RUN subset --cd userfile -- install ./dep --dev --skill sk --target claude`. Exit code `0`. stdout has ` i Skill subset: sk`, `  |-- 1 skill(s) integrated -> .claude/skills/`, `   ! 1 file skipped -- local files exist, not managed by APM` and `    Use 'apm-go install --force' to overwrite`. `.claude/agents/ag.md` is still `MINE`, `.claude/skills/` holds `sk` alone, and `apm.yml` has the entry under `devDependencies.apm` with `path: ./dep` and `skills:`. Then run `$V run RUN forced --cd userfile -- install --force`: exit code `0`, `  |-- 1 agents integrated -> .claude/agents/`, and the agent is the package's.
- **install-refused.** Run `$V run RUN no-skill --cd userfile -- install ./dep --dev --skill nope`: exit code `1`, stdout ends ` x --skill nope: unknown skill(s) nope`. Run `$V run RUN no-path --cd userfile -- install ./missing`: exit code `1`, stdout has ` x ./missing -- path does not exist` and `All packages failed validation. Nothing to install.`
- **Proof.** The `.out` and `.rc` of each step, `apm.yml` and `apm.lock.yaml` read from the sandbox after `install-local`, and the tree diffs `install-local` → `audit` (empty) and `install-second` → `uninstall-clean`.

## Gotchas

- A step name is used once per run: `$V run` refuses a second `install-local`.
- The tree covers the whole sandbox, so compare two steps of the same project with no step of another project between them.
- A claude rule at a deploy path is written over without `--force` (PRODUCT.md, "Files the user put where a primitive deploys"). Use an agent, a command or a skill to see a file left alone.
- `uninstall` of a name that is not in `apm.yml` prints ` ! "<name>": not found in apm.yml` and exits `0`.
- What a run that stopped halfway leaves behind is the subject of the `verify-deploy-ownership` skill.
- Without `--ci`, a plain `install` resolves again and may rewrite the lock. Frozen behaviour needs `--ci` or the `--frozen` flag.
- A local package is copied to `apm_modules/_local/<directory name>` and the lock's `repo_url` is `_local/<directory name>` (issue #50). A lock from before that change names it `_local/<name>-<8 hex>`; a frozen install reads such a lock as it is, and any other install converts it.
- The sandbox sits inside the apm-go repository. The helper sets `GIT_CEILING_DIRECTORIES` so git inside the sandbox does not discover that repository. The lock of a local-path dependency has no `resolved_commit` either way. A fixture that must be a git repository needs its own `git init` inside the sandbox.
- `install` adds `apm_modules/` to `.gitignore`, creating the file. That is one of the files the tree gains, and `uninstall` leaves it in place.
- stdout of `uninstall` prints the absolute sandbox path of `apm.yml`.
- A remote dependency (`owner/repo`) needs the network and a reachable host. It is not covered here. A plugin of a local marketplace needs none; see [marketplace.md](./marketplace.md).
