# Pack a plugin

`pack` turns a plugin project into a distributable bundle: a directory `build/<name>-<version>/` holding `plugin.json`, or an archive of it. It can report what it would write without writing, and it can emit its result as JSON. `plugin validate` checks a `plugin.json` and writes nothing.

## Sub-features

- `plugin-validate` reports five checks and leaves the project untouched.
- `pack-bundle` writes the bundle directory and a `.claude-plugin/plugin.json` manifest.
- `pack-archive` writes a `.zip` (default) or a `.tar.gz`.
- `pack-dry-run` lists what it would write and writes nothing.
- `pack-json` puts a JSON document on stdout and status lines on stderr.
- `pack-secrets` keeps a secret of `.mcp.json` out of the bundle and reports hidden characters.
- `pack-refused` stops on a format apm-go does not make, and on an output outside the project.
- `pack-gates` checks a marketplace before a release, with an exit code for each kind of failure.
- `plugin-validate-bad` reports a broken or misspelled manifest.

## How to get to it (user POV)

- Run `apm-go plugin validate <dir>`, optionally with `--strict`.
- Run `apm-go pack` in a plugin project.
- Run `apm-go pack --archive -o <dir>`, optionally with `--archive-format tar.gz`.
- Run `apm-go pack --dry-run -o <dir>`.
- Run `apm-go pack --json`.
- Run `apm-go pack --force -v` to write over a generated manifest and list the files.
- Run `apm-go pack --check-clean`, `--check-versions` or `--strict-metadata`, and `-m <format>`, `--marketplace-path <format>=<path>` or `--offline`, in a project with a `marketplace:` block.

## Driving it with verify.sh

Preconditions:

- `sandbox/work/plug` was created by `$V run RUN plugin-init -- plugin init plug --yes --target claude` (see [init.md](./init.md)).
- Drives of `pack` use `--cd plug`; `plugin validate` runs from `sandbox/work`.
- `sandbox/work/gate/apm.yml` has `name: gate`, `version: 1.0.0`, `license: MIT` and a `marketplace:` block with `owner:` (`name: me`) and one package (`name: pkg-a`, `source: ./pkgs/a`); `gate/pkgs/a/apm.yml` has `name: pkg-a` and `version: 1.0.0`.
- `sandbox/work/bad/plugin.json` is `{`; `sandbox/work/typo/plugin.json` is `{"name":"x","descripton":"d"}`.

- **plugin-validate.** Run `$V run RUN plugin-validate -- plugin validate plug`. Exit code `0`. stdout starts ` > Validating plugin 'plug/plugin.json'...`, lists `Structure`, `Name`, `Fields`, `Paths`, `Unrecognized` each as `passed`, and ends ` i Summary: 5 passed, 0 warnings, 0 errors`. stderr is empty. `plugin-validate.tree` equals `plugin-init.tree`.
- **pack-dry-run.** Run `$V run RUN pack-dry --cd plug -- pack --dry-run -o dry`. Exit code `0`. stdout has ` i Would write plugin manifest to …/plug/.claude-plugin/plugin.json` and `dry-run: Would pack 1 file(s) -> …/plug/dry/plug-0.1.0`. The tree is unchanged: no `dry/`, no `.claude-plugin/`.
- **pack-bundle.** Run `$V run RUN pack --cd plug -- pack`. Exit code `0`. stdout has ` + Generated plugin manifest: …/plug/.claude-plugin/plugin.json` and ` + Packed 1 file(s) -> build/plug-0.1.0`. The tree gains `./work/plug/build/plug-0.1.0/plugin.json` and `./work/plug/.claude-plugin/plugin.json`.
- **pack-archive.** Run `$V run RUN pack-zip --cd plug -- pack --archive -o dist`. Exit code `0`. stdout has ` + Packed 1 file(s) -> dist/plug-0.1.0.zip` with a byte count. The tree gains `./work/plug/dist/plug-0.1.0.zip`. With `--archive-format tar.gz -o dist2` the file is `dist2/plug-0.1.0.tar.gz`.
- **pack-json.** Run `$V run RUN pack-json --cd plug -- pack --json`. Exit code `0`. `pack-json.out` is one JSON document with `"ok": true` and the keys `dry_run`, `warnings`, `errors`, `metadata_enrichment`, `marketplace`, `bundle`, `plugin_manifests`, `version_alignment`, `drift`; it parses (`jq . RUN/evidence/pack-json.out`). The status line about the manifest (` ! … already exists; skipping plugin.json generation. …` after an earlier pack, ` + Generated plugin manifest: …` in a new project) is in `pack-json.err`, not in `.out`.
- **pack-secrets.** Write `plug/skills/hello/SKILL.md` with a U+200B in it, and `plug/.mcp.json` with a server `srv` whose `env` has `"API_TOKEN": "x"`. Run `$V run RUN pack-secrets --cd plug -- pack --force -v`. Exit code `0`. stdout has ` ! Secrets withheld from plugin.json … srv.env. …`, ` ! Bundle contains 1 hidden character(s) across source files …`, ` ! Overwriting … (--force).`, ` + Packed 3 file(s) -> build/plug-0.1.0` and the three files.
- **pack-refused.** Run `$V run RUN pack-agent --cd plug -- pack --format agent-plugin`: exit code `2`, stdout ` x bundle format 'agent-plugin' is not yet supported by apm-go; use --format claude-plugin`. Run `$V run RUN pack-out --cd plug -- pack -o ../out`: exit code `1`, stdout ends ` x output path "../out" escapes the project root …`. Neither changes the tree.
- **pack-gates.** Run these in `gate`, in this order:
  - `$V run RUN gate-dirty --cd gate -- pack --check-clean`: exit code `4`, ` x Marketplace working tree dirty [outputs=claude]`, `[missing on disk; would be created]`, tree unchanged.
  - `$V run RUN gate-pack --cd gate -- pack -v`, then `$V run RUN gate-clean --cd gate -- pack --check-clean`: exit code `0`, ` + Marketplace working tree clean [outputs=claude]`, tree unchanged.
  - `$V run RUN gate-path --cd gate -- pack --marketplace-path claude=dist/mp.json`: exit code `0`, the tree gains `gate/dist/mp.json`. `pack -m none` exits `0` with ` i No marketplace outputs selected; nothing to write.`; `pack -m nope` exits `1`.
  - Set the version of `pkg-a` to `2.0.0`. `$V run RUN gate-both --cd gate -- pack --check-versions --check-clean`: exit code `3`, ` x     pkgs/a: expected 1.0.0, found 2.0.0`, then the lines of the dirty tree.
  - Replace the package with `name: tool`, `source: https://example.invalid/acme/tool`, `ref: 0123456789abcdef0123456789abcdef01234567`. `$V run RUN gate-meta --cd gate -- pack --strict-metadata`: exit code `5`, ` x Marketplace metadata is incomplete: Package 'tool': …`. `$V run RUN gate-offline --cd gate -- pack --offline`: exit code `1`, `--offline has no cached refs to resolve`.
- **plugin-validate-bad.** Run `$V run RUN val-bad -- plugin validate bad`: exit code `1`, ` x Structure: invalid JSON: …`. Run `$V run RUN val-typo -- plugin validate typo`: exit code `0`, ` ! Unrecognized: unrecognized field 'descripton' (did you mean 'description'?)`; with `--strict` the same lines and exit code `1`. A directory with no manifest exits `1` with ` x no plugin.json found in <dir> (looked in …)`.
- **Proof.** The `.out`, `.err`, `.rc` of each step, the tree diff of each writing step, and the unchanged tree of `plugin-validate` and `pack-dry-run`.

## Gotchas

- Drive `pack-dry-run` before `pack-bundle`. After a real pack, `.claude-plugin/plugin.json` exists and later runs print ` ! … already exists; skipping plugin.json generation` instead of the `Generated` line.
- Every `pack` in the scaffold prints ` ! No 'license:' field in apm.yml; …`. It is a warning on stdout, exit code stays `0`. `pack --json` does not print it.
- Under `--json` an empty stdout or a status line in stdout is a failure of the contract when the exit code is `0`. A run that ends with an error prints the ` x …` line on stdout and no JSON.
- `ls` hides `.claude-plugin/`. Use the `.tree` file to see what was written.
- `pack` makes each output the project asks for: the bundle when `apm.yml` has `dependencies:`, the marketplace when it has a `marketplace:` block, and the `plugin.json` when a target is claude or copilot. The marketplace itself is [marketplace.md](./marketplace.md).
- `--check-versions` is not read-only by itself: the outputs are written first. `--check-clean` makes the run read-only.
- `--strict-metadata` with the `.invalid` host asks the DNS for a name that cannot exist. It needs no reachable network.
