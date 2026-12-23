# Install an MCP server

`install --mcp <name> -- <command>` adds an MCP server to `apm.yml`, writes it into the config file of each target, and records it in `apm.lock.yaml`. It does not start the command. A name that exists is replaced only with `--force`, or after a question on a TTY. This file covers a stdio command, which needs no network.

## Sub-features

- `mcp-add` writes a new server.
- `mcp-same` finds the same server configured already.
- `mcp-conflict` refuses another command for a name that exists.
- `mcp-force` replaces it.
- `mcp-tty` shows the difference and asks; the default is No.
- `mcp-update` brings the config files back in line with `apm.yml`.
- `mcp-remove` takes the server out of the three files.

## How to get to it (user POV)

- Run `apm-go install --mcp <name> --target <target> -- <command> [args]`, optionally with `--force` or `--env KEY=VALUE` before the `--`.
- Run `apm-go install --mcp <name> --url <url> --transport http` for a remote server.
- Run `apm-go update` in a project whose `apm.yml` has MCP servers.
- Run `apm-go uninstall <name>`.

## Driving it with verify.sh

Preconditions:

- `sandbox/work/mcp` holds a copy of `tools/parity/cases/mcp-install-stdio/fixture/` (an `apm.yml` with `target: claude` and no dependencies).
- `tmux` is on `PATH` for `mcp-tty`; on Windows, see "Drive" in SKILL.md.

- **mcp-add.** Run `$V run RUN mcp-add --cd mcp -- install --mcp two --target claude -- npx -y foo`. Exit code `0`. stdout has `+- MCP Servers (1)`, `|   >  two (self-defined, stdio)`, ` + Configured 1 server`, ` + Added MCP server 'two'`, `    transport: stdio`. The tree gains `.mcp.json`, `apm.lock.yaml` and an empty `.claude/`. `.mcp.json` has `two` with `"type": "stdio"`, `"command": "npx"` and `"args": ["-y", "foo"]`; `apm.yml` has it under `dependencies.mcp`; the lock has it under `mcp_servers`, `mcp_configs` and `mcp_target_servers`.
- **mcp-same.** Run the same command as `mcp-same`. Exit code `0`. stdout has `|   + two (already configured)`, ` + All servers up to date`, ` + Deployed MCP server 'two'`. The tree is unchanged.
- **mcp-conflict.** Run `$V run RUN mcp-conflict --cd mcp -- install --mcp two --target claude -- npx -y bar`. Exit code `2`. stdout is empty; stderr ends `Error: MCP server 'two' already exists in …apm.yml. Use --force to replace (non-interactive).` The tree is unchanged.
- **mcp-tty.** In `$V tty RUN`, run `$V keys RUN 'cd mcp; $APMGO install --mcp two --target claude -- npx -y bar' Enter` and `$V expect RUN 'Replace MCP server' mcp-tty`. The screen has ` ! MCP server "two" already exists. Replacement diff:` and `  -   args: [-y foo] -> [-y bar]`. Send `$V keys RUN Enter`; `$V expect RUN 'unchanged'`. Exit code `0`, `apm.yml` still has `foo`.
- **mcp-force.** Run `$V run RUN mcp-force --cd mcp -- install --mcp two --target claude --force -- npx -y bar`. Exit code `0`. stdout has ` + Updated 1 server` and ` + Replaced MCP server 'two'`.
- **mcp-update.** Run `$V run RUN mcp-plan --cd mcp -- update --dry-run`: ` i [dry-run] would reconcile MCP/LSP configuration; no files written`. Run `$V run RUN mcp-update --cd mcp -- update`: stdout ends ` + MCP/LSP configuration reconciled. No APM dependencies to update.` Both exit `0`.
- **mcp-remove.** Run `$V run RUN mcp-remove --cd mcp -- uninstall two`. Exit code `0`. stdout has ` i Removed two from dependencies.mcp in apm.yml`. `.mcp.json` stays with an empty `mcpServers`; `apm.lock.yaml` is gone.
- **Proof.** The `.out`, `.err` and `.rc` of each step, and `.mcp.json`, `apm.yml` and `apm.lock.yaml` read from the sandbox after `mcp-add` and `mcp-remove`.

## Gotchas

- Flags of apm-go go before `--`. A `--force` after it becomes an argument of the server's command.
- `--mcp <name>` with no command and no `--url` asks an MCP registry, which needs the network.
- A `.mcp.json` that does not parse ends an `install` with ` x MCP cleanup failed for .mcp.json: …` when a server has to be removed from it. The lock is not written then.
