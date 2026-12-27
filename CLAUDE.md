# jules-installer — Project Instructions

> Cross-platform installer binary for Jules.Solutions
> Stack: Go 1.26+, Bubbletea, Lipgloss, Bubbles
> Output: one static binary per platform and architecture: about 10 MB for macOS and Linux, about 16 MB for Windows, which carries the window

## Build

```bash
go build -o bin/jules-setup ./cmd/jules-setup   # dev build
make build                                       # with version info
make run                                         # build + run
goreleaser build --snapshot --clean              # cross-compile all platforms
```

## Release

1. Before the tag, on that very commit: start `integration.yml` by hand (Actions, "Run workflow") and see the arm64 Mac, "Integration (macos-latest)", green. CI's Mac is an Intel one, and in a night GitHub may have had no arm64 machine. Start `support-machine.yml` the same way and see all three Windows machines green. A tag can neither be moved nor deleted, so a fault that shows only after it costs the version's number.
2. A `v*` tag starts `release.yml`: it calls `ci.yml`, `integration.yml` and `support-machine.yml` (up to 90 minutes) on the tagged commit, then GoReleaser publishes. When GitHub has no arm64 Mac, it drops that job after 15 minutes and the release waits: "Re-run failed jobs" on the run continues it. For a test that failed, read the reason first: green at the second try lets the release through, and nobody is told.
3. Read the release page and start the public install line once. A release holds nine files: `Jules-Solutions-Installer.exe` and `Jules-Solutions-Installer-arm64.exe`, a zip for Windows and a tar.gz for Linux and for macOS, each for amd64 and arm64, and `checksums.txt`.

The scripts of the public install line, `scripts/install.ps1` and `scripts/install.sh`, are live within minutes of a merge. A check outside this repository reads them and takes a new last line for a script that was cut off, so that check (jules-ops) changes first. jules-auth keeps a spare copy of both, which changes the same day.

`nightly.yml` runs the integration tests every night. A red night is in the one issue «The nightly tests are red», which `tools/nightly` keeps: it tells a failed test from a machine GitHub never gave, and a missing machine is told in the third night in a row. A green night writes nothing. GitHub switches scheduled runs off after 60 days without activity in the repository, and that is told by nobody.

`internal/workflowpins` holds the gate of step 2, and the pins: actions stand at a commit, Go and GoReleaser at one exact version in every workflow. A newer one comes by pull request, and whoever changes a pin compares the commit with the tag on GitHub, because the test sees only its form.

## Architecture

```
cmd/jules-setup/main.go  →  parses flags (--tier, --local-tools-mcp, --yes, --resume, --headless);
                            on Windows opens the guided installer's window (window.go, after.go)
                            unless --headless, --yes or --tier; else runner.Run (headless) or TUI.
                            A window that cannot open (no WebView2, a build without it) is one box in German
                            and the end of the program (nowindow.go), never the terminal installer
internal/proc/           →  every program the window starts: no console window, the PATH as it is now, and without
                            the WEBVIEW2_ variables the window's library sets in this process (Environ)
internal/stages/         →  the window's stages, pages 2 to 10: the engine's and the profile's
                            steps in her scope, the stage marks in setup-state.json, --resume,
                            «Rückgängig machen»; the machine part through internal/elevate (5c's
                            one admin prompt with the support setup, page 9, the machine undo)
internal/elevate/        →  --elevated <plan>: the one admin phase behind its allow-list; one run at a time (lock.go:
                            closing her window does not end one, so the next start waits for it)
internal/support/        →  the support gate's machine setup and removal, run in the admin phase; Installed says
                            without an administrator whether support access is on the PC. The pages and the undo go
                            by that, never by her choice in this run
internal/runlog/         →  the window's log file under %LOCALAPPDATA%\JulesSolutions\installer, masked
cmd/jules-setup/gate.go  →  routes `jules-setup gate status|fertig|run|guard` to internal/gate and
                            `gate helper` to internal/gate/helper and `gate window` to internal/gate/window,
                            before the installer's flags are parsed
internal/gate/           →  the support gate (platform repo docs/units/guided-installer/support-gate.md):
                            the pure state machine, watch, pipe policy and protocol, record,
                            tamper compare and guard decision, tested on every OS; the Windows
                            service, named pipe, system layer and tamper reads (*_windows.go)
internal/gate/helper/    →  her session's helper: the banner "Jules ist verbunden" and the
                            "Jules war verbunden" window; portable decisions and loop, Win32 windows
internal/gate/window/    →  her Start-menu window «Jules Fernwartung» as a gui.ViewModel and its
                            clicks as gate requests; Session sends them, Main opens it in gui.Host
internal/tui/            →  Bubbletea model, styles, screens, components
                            (welcome, tier pick, rerun menu, auth, audit, setup, download, config, done)
internal/runner/         →  non-interactive install flow used by --yes. Same logical
                            pipeline as the TUI, no user prompts.
internal/auth/           →  3 auth methods (browser, device code, API key paste)
internal/audit/          →  environment detection, tier-aware severity + install filters
internal/setup/          →  interactive questions, vault download, tier-aware MCP writer
                            (supports optional jules-local stdio bridge via MCPWriteOptions),
                            jules-local from jules-api (local.go)
internal/config/         →  config types (incl. Tier, MCPPath, LocalToolsMCP), the platform's addresses
                            (MCPURL, APIURL, AuthURL); MCPURL is written nowhere else in the Go code,
                            file I/O (~/.config/jules/config.toml)
internal/dllpath/        →  Windows: DLLs come from System32 alone, never from the folder of the download;
                            importing it is enough, and it must import nothing but syscall. It also sets Windows'
                            switch against programs from the current folder. The program's manifest stays strict:
                            no dependentAssembly
internal/console/        →  Windows: the console a verb needs. The release is a console program, so a shell waits for it;
                            a console Windows opened for it alone is freed (cmd/jules-setup/console.go: which verb gets
                            what; useWindow in after.go answers there too whether a start opens the window)
internal/winclip/        →  Windows: empties the clipboard after she pasted her key
tools/nightly/           →  tells about a red night of the integration tests in one issue (nightly.yml)
tools/keyscan/           →  looks for the platform key on a PC after an install: files, names, alternate data streams.
                            Not part of the installer; its exit codes are in main.go
internal/update/         →  self-update checker (GitHub releases, notify-only)
pkg/version/             →  build-time version injection via ldflags
```

## Tier Model (v0.3.0+)

The installer forces a tier choice right after the welcome screen (or via `--tier 1|2` flag).

- **Tier 1 (`config.TierFull`)** — local vault, jules-local CLI, `.mcp.json` in vault root
- **Tier 2 (`config.TierRemote`)** — MCP-only, the entry in Claude Code's user config `~/.claude.json` (`CLAUDE_CONFIG_DIR` moves it)

Both tiers write the same entry: `"type": "http"`, `config.MCPURL`, embedded `X-API-Key` header. Claude Code skips an entry that has a `url` and no `type`. The writer merges: other servers and other keys in the file stay. File is mode 0600 (credential).

jules-local comes from `GET /api/vault/jules-local` (`internal/setup/local.go`): the API key goes to that one constant address and follows no redirect, and nothing is installed before the sha256 checks pass. A failed install is a failed setup, never a warning.

Flow:
```
Welcome → Tier pick → Auth → Audit → [Tier 1: Setup questions → Vault download → Install jules-local → MCP write → Done]
                                    → [Tier 2:                                   → MCP write                      → Done]
```

Re-run of the terminal installer (`--headless` on Windows; no `--resume`, valid `config.toml` with tier present) shows a menu: Change tier / Re-run audit / Re-write MCP / Sign in again / Toggle local-tools MCP (Tier 1) / Exit.

The terminal screens are tested by walking them (`internal/tui/walk_test.go`): the real program in Bubbletea's loop, its input the bytes a terminal sends, its output what a window of 80x24 shows. A new screen or field gets a walk. Bubbletea drops lines from the top when a screen is taller than the window; `fit` breaks lines that are wider.

The window has a resume of its own (platform repo `docs/units/guided-installer/contracts.md` section 5): a plain start that finds her consent in `setup-state.json` offers «Weitermachen» on page 1, `--resume` goes on without asking. It goes on at the first stage marked neither `done` nor `waiting` (`internal/stages/resume.go`), and only when the consent is for this version and its texts. `waiting` is a stage whose own part is done while another part waits for an administrator or a later version. The sign-in is `done` only once her key is in her 1Password; before that a start goes back to it. Page 10, once reached, is offered directly on page 1 in every version of the program. An undo writes the key `undo` before its first step; a start that finds it goes to page 10 and offers to finish the undo, and only a finished one takes the key away. Step 30 `-Uninstall` ends with 4 when her workspace stays because work of her own is in it; the other steps go on.

## Auth Flow

1. **Browser callback** (primary): listen on 127.0.0.1 → open `/installer/authorize` with an S256 `code_challenge` and `state` → receive a one-time code → `POST /api/auth/installer/token` with the code and verifier returns the key (`internal/signin`, shared with the guided window). Refusals become one sentence on the screen; a not-approved account is offered to stop and try later
2. **API key paste** (`k`): user pastes `dck_...` key manually

A sign-in's result counts only on its own screen: the browser's goes on in the background when the user pastes a key, and its timeout must not end what he does by then. The device code flow (`internal/auth/device.go`) exists, but no terminal screen offers it, because the code is never shown.

Auth service base URL: `https://auth.jules.solutions`

Key endpoints:
- Browser callback redirect: `GET /installer/authorize?redirect_uri=...&state=...&code_challenge=...&code_challenge_method=S256`
- Code exchange: `POST /api/auth/installer/token` (`{code, verifier}` → `{api_key, user_id}`)
- Device code: `POST /api/auth/device/code`
- Device token poll: `GET /api/auth/device/token?device_code=X`
- API key verify: `GET /api/auth/api-key/verify` (Bearer token)

## Config

Stored at `~/.config/jules/config.toml`. On Linux, respects `XDG_CONFIG_HOME`.

## Conventions

- `internal/` for private packages, `pkg/` for importable utilities
- All external commands via `os/exec` (no CGO — static binaries)
- Bubbletea import: `github.com/charmbracelet/bubbletea`
- Lipgloss import: `github.com/charmbracelet/lipgloss`
- Bubbles import: `github.com/charmbracelet/bubbles`
- Brand colors in `internal/tui/styles.go`

## Status

- **v0.2.0** (2026-04-10): auth flows, environment audit, TUI, vault download, MCP config, jules-local install, CC launch, --resume
- **v0.3.0** (2026-04-24): Tier 1 vs Tier 2 split, tier-aware audit severity, re-run menu, --tier flag, unified direct-SSE MCP shape. Also includes:
    - `--local-tools-mcp` flag + TUI screen + re-run menu toggle — opt-in Tier 1 jules-local stdio bridge (adds a second server entry in `.mcp.json`)
    - `--yes` flag + `internal/runner` package — non-interactive headless flow for CI / scripted / upgrade use cases. Integration test suite at `cmd/jules-setup/integration_test.go` under `-tags integration`.

## Deferred

- Stream device code progress to TUI in real time
- Homebrew tap + Scoop bucket for distribution
- Auto-download + replace binary on self-update (currently only notifies)
- Binary signing (Apple Developer + Windows Authenticode certs — Jules manual)
