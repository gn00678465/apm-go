# Small commands

Six commands that read or check one thing: `doctor` reports on the environment, `experimental` switches a feature flag, `self-update --check` looks for a release, `validate` and `normalize` read one YAML file, and `completion` prints a shell script.

## Sub-features

- `doctor-blocked` fails on a git configuration that turns HTTPS into HTTP.
- `experimental` enables, lists and disables the one flag.
- `self-update-dev` refuses a development build.
- `validate` accepts a manifest, warns, or names the error.
- `normalize` prints a YAML file again, or refuses unsafe YAML.
- `completion` prints a script for a shell.

## How to get to it (user POV)

- Run `apm-go doctor`.
- Run `apm-go experimental list`, `experimental enable registries`, `experimental disable registries`.
- Run `apm-go self-update --check`.
- Run `apm-go validate <file>` and `apm-go normalize <file>`.
- Run `apm-go completion bash`, `zsh`, `fish` or `powershell`.

## Driving it with verify.sh

Preconditions:

- `sandbox/home/.gitconfig` holds two lines, `[url "http://github.com/"]` and `insteadOf = https://github.com/`. It makes `doctor` stop before it asks the network.
- `sandbox/work` holds `ok.yml` (`name: a`, `version: 1.0.0`), `noname.yml` (`version: 1.0.0`), `warn.yml` (`name: a`, `version: "1"`) and `anchor.yml` (`a: &x 1`).

- **doctor-blocked.** Run `$V run RUN doctor -- doctor`. Exit code `1`. stdout has the title `Environment Diagnostics` and four rows: `git` with `+`, `network` with `x` and `HTTPS Git remote must not rewrite to insecure HTTP; …`, `auth` with `i` and `No token; unauthenticated rate limits apply`, `marketplace config` with `i`. The tree is unchanged. Remove `.gitconfig` afterwards.
- **experimental.** Run `$V run RUN exp-on -- experimental enable registries`: ` + Enabled experimental feature: registries`, and `home/.apm/config.json` has `"registries": true`. Run `$V run RUN exp-list -- experimental list`: the row `registries` says `enabled`. Run `$V run RUN exp-off -- experimental disable registries`: ` + Disabled experimental feature: registries`, and the file is `{}`. Each exits `0`. `experimental enable unknown` exits `1` with ` x Unknown experimental feature: unknown`.
- **self-update-dev.** Run `$V run RUN self-update -- self-update --check`. Exit code `1`. stdout is ` i Checking for updates...` and ` x Update check failed: self-update is not available for development builds; use install.sh or install.ps1`.
- **validate.** Run `$V run RUN val-ok -- validate ok.yml`: exit code `0`, no output. `validate noname.yml`: exit code `1`, stdout ` x noname.yml: name is required and must be a non-empty string`. `validate warn.yml`: exit code `0`, stdout ` ! 1 diagnostic(s) found in warn.yml`, stderr `  - version "1" does not match semver 2.0.0`.
- **normalize.** Run `$V run RUN norm-ok -- normalize ok.yml`: exit code `0`, and `cmp RUN/evidence/norm-ok.out RUN/sandbox/work/ok.yml` finds no difference. The tree is unchanged. `normalize anchor.yml`: exit code `1`, stdout ` x anchor.yml: YAML anchors are not allowed (line 1)`.
- **completion.** Run `$V run RUN comp-bash -- completion bash`. Exit code `0`. The first line starts `# bash completion V2 for apm-go`, and `bash -n RUN/evidence/comp-bash.out` finds no error.
- **Proof.** The `.out`, `.err` and `.rc` of each step, `config.json` read after `exp-on` and `exp-off`, and the unchanged trees of the reading steps.

## Gotchas

- `$V doctor` checks this harness. `$V run RUN STEP -- doctor` runs the command of apm-go.
- Without the `.gitconfig`, `doctor` runs `git ls-remote` against github.com.
- The list below a `validate` warning is on stderr and the warning itself on stdout.
- `normalize` writes to stdout and never to the file. It can change blank lines and indentation; `ok.yml` is a file it leaves as it is.
- `experimental disable` writes `config.json` again. The flag lasts for the whole run's sandbox.
- An unknown command or flag exits `1`, not `2` (issue #212).
