# Marketplace

A marketplace author declares packages in the `marketplace:` block of `apm.yml` and runs `pack` to produce `.claude-plugin/marketplace.json`. A consumer registers a marketplace by path or URL, then lists, browses and searches it. The registry of registered marketplaces is a file in the user's config directory.

## Sub-features

- `mk-init` creates `apm.yml` with a `marketplace:` block.
- `mk-package-edit` removes, adds and changes a package entry.
- `mk-check` checks the entries of a marketplace that has local packages only.
- `mk-pack` writes `marketplace.json`.
- `mk-register` adds the marketplace to the user registry.
- `mk-read` lists, browses and searches the registered marketplace.
- `mk-verify` validates and audits it, and fetches it again.
- `mk-install` installs a plugin from it.
- `mk-unregister` removes it from the registry, after a question on a TTY.
- `mk-migrate` moves an old `marketplace.yml` into `apm.yml`.

## How to get to it (user POV)

- Run `apm-go marketplace init --name <name> --owner <owner>` in an empty directory.
- Run `apm-go marketplace package add <path> --name <name>`, `marketplace package set <name> --tags <list>` and `marketplace package remove <name> --yes`.
- Run `apm-go marketplace check`, `marketplace outdated` and `marketplace package update` in the marketplace directory.
- Run `apm-go marketplace migrate` in a directory with a `marketplace.yml`.
- Run `apm-go pack` in the marketplace directory.
- Run `apm-go marketplace add <path> --name <name>`, `marketplace list`, `marketplace browse <name>`, `marketplace validate <name>`, `marketplace audit <name>`, `marketplace update [name]`, `marketplace remove <name> --yes`.
- Run `apm-go search <query>@<marketplace>`.
- Run `apm-go install <plugin>@<marketplace>`.

## Driving it with verify.sh

Preconditions:

- `sandbox/work/plug` exists from `plugin init plug --yes --target claude` and has not been packed (no `build/`, `dist/`, `.claude-plugin/`).
- `sandbox/work/mk` is an empty directory.
- `sandbox/work/app` holds an `apm.yml` with `name: app` and `version: 1.0.0`.
- `sandbox/work/mig` holds the same with `name: mig`, a directory `p`, and a `marketplace.yml` with `name: mig`, `version: 1.0.0`, `owner:` with `name: me`, and one package `name: p`, `source: ./p`.

- **mk-init.** Run `$V run RUN mk-init --cd mk -- marketplace init --name mk --owner me`. Exit code `0`. stdout has ` + Created apm.yml with 'marketplace:' block` and a `Next Steps` panel (a box 80 columns wide with four numbered steps; step 3 wraps onto a second line). The tree gains `./work/mk/apm.yml`; it contains a package named `example-package`.
- **mk-package-edit.** Run `$V run RUN mk-rm-example --cd mk -- marketplace package remove example-package --yes`; stdout is ` + Removed package 'example-package'`. Copy the plugin in: `mkdir -p RUN/sandbox/work/mk/packages && cp -r RUN/sandbox/work/plug RUN/sandbox/work/mk/packages/demo`, and write `packages/demo/.apm/instructions/example.instructions.md` with the text `Demo rule.` Run `$V run RUN mk-pkg-add --cd mk -- marketplace package add ./packages/demo --name demo --category tools --no-verify`; exit code `0`, stdout has ` ! packages: block structure required rewriting the whole list; …` (the list was empty) and ` + Added package 'demo' from ./packages/demo`. `apm.yml` lists `demo` and no `example-package`. Run `$V run RUN mk-pkg-set --cd mk -- marketplace package set demo --tags a,b`: ` + Updated package 'demo'`, and the entry has `tags: [a, b]`.
- **mk-check.** Run `$V run RUN mk-check --cd mk -- marketplace check`: the table has `demo` with `OK`, and ` + All 1 entries OK`. Run `$V run RUN mk-outdated --cd mk -- marketplace outdated`: the note of `demo` is `local package; skipped`, and ` i All packages are up to date`. Run `$V run RUN mk-pkg-update --cd mk -- marketplace package update`: only that last line. Each exits `0` and leaves the tree unchanged.
- **mk-pack.** Run `$V run RUN mk-pack --cd mk -- pack`. Exit code `0`. stdout has ` ! No 'license:' field in apm.yml; …`, ` + Built marketplace.json [claude] (1 package(s)) -> …/mk/.claude-plugin/marketplace.json` and ` i Marketplace artifacts ready:`. The file has `"name": "mk"` and one plugin with `"name": "demo"`, `"version": "0.1.0"`, `"category": "tools"`, `"source": "./packages/demo"`.
- **mk-register.** Run `$V run RUN mk-add -- marketplace add ./mk --name mk` (from `sandbox/work`). Exit code `0`, stdout has ` + Marketplace 'mk' registered (1 plugins)`. The tree gains `./home/.apm/marketplaces.json`, which lists `mk` with a `file://` URL of the sandbox path.
- **mk-read.** Run `$V run RUN mk-list -- marketplace list`; the `Registered Marketplaces` table has a row `mk`. Run `$V run RUN mk-browse -- marketplace browse mk`; the `Plugins in 'mk'` table has a row `demo` with install handle `demo@mk`. Run `$V run RUN search -- search demo@mk`; the `Search Results: 'demo' in mk` table has the row `demo`. Each exits `0` and leaves the tree unchanged.
- **mk-verify.** Run `$V run RUN mk-validate -- marketplace validate mk`: `Structure`, `Schema` and `Names` are `passed`, and ` i Summary: 3 passed, 0 warnings, 0 errors`. Run `$V run RUN mk-audit -- marketplace audit mk --strict`: ` + Summary: 1 clean, 0 bypass warning(s), 0 skipped, 0 unverifiable error(s)`. Run `$V run RUN mk-update -- marketplace update mk`: ` + Marketplace 'mk' updated (1 plugins)`. Each exits `0`.
- **mk-install.** Run `$V run RUN mk-install --cd app -- install demo@mk --target claude`. Exit code `0`. The tree gains `app/.claude/rules/example.md`. `app/apm.yml` lists the absolute path of `mk/packages/demo`; the lock has `repo_url: _local/demo`, `discovered_via: mk` and `marketplace_plugin_name: demo`.
- **mk-migrate.** Run `$V run RUN mk-migrate --cd mig -- marketplace migrate`. Exit code `0`. stdout has ` + Migrated marketplace.yml into apm.yml's 'marketplace:' block`. `marketplace.yml` is gone, and the block in `apm.yml` has `owner` and `packages`.
- **mk-unregister.** Run `$V run RUN mk-remove -- marketplace remove mk --yes`. Exit code `0`, stdout is ` + Marketplace 'mk' removed`. A following `marketplace list` says ` i No marketplaces registered. …`. Without `--yes` and without a TTY the exit code is `1`: ` x marketplace remove requires -y/--yes in a non-interactive environment`. In `$V tty RUN`, without `--yes`, `$V expect RUN 'Remove marketplace "mk"'` shows the question; it starts on `No`. Send `$V keys RUN Left` and `$V keys RUN Enter` to say yes. `marketplace package remove` asks in the same way.
- **Proof.** The `.out` / `.rc` of each step, `marketplace.json` and `marketplaces.json` read from the sandbox, and the tree diff of `mk-add` showing the registry file under `./home/.apm/`, never outside the sandbox.

## Gotchas

- The registry lives under `APM_CONFIG_DIR`, which the helper points at `sandbox/home/.apm`. A registry file appearing in the real `~/.apm` means the drive escaped the sandbox; stop and report it.
- `marketplace package add` without `--no-verify` checks the source, which for a remote source needs the network.
- `marketplace list` prints the absolute sandbox path in the `Source` column; the table is as wide as that path.
- `pack` reads a local package through its `apm.yml` alone.
- `marketplace build` is gone: exit code `1`, ` x 'marketplace build' has been removed; use 'apm-go pack' instead`.
- On a pinned remote package, `marketplace check`, `outdated` and `package update` need the network. Their network-free contract is pinned by `tools/realexec.sh`.
