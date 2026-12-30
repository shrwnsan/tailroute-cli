# Changelog

All notable changes to tailroute CLI are documented in this file.

## [0.9.9] - 2026-12-30

### Added
- **The proxy resolves `*.ts.net` hostnames itself.** The socks5 layer previously failed every hostname dial with SOCKS5 reply 4 (host unreachable) unless the caller pre-resolved to an IP — only the ssh wrapper did, so curl/proxy users always failed. Resolution now runs netmap-first (the proxy's own tsnet peer table, immune to `/etc/hosts` pins and OS-layer breakage), then quad-100 with loopback answers filtered (a tunnel hosts-pin makes tailscaled answer 127.0.0.1 for the pinned name), then the system resolver. Public Funnel answers are preserved, IPv4 preferred, and a dialer-side fallback covers anything that still arrives unresolved. Verified live: hostname dials 200/302 for two peers with a tunnel hosts-pin active and no `/etc/resolver` overrides.
- **Optional dial probe for the proxy monitor.** Set `PROXY_MONITOR_PROBE_TARGET` (host:port of a tailnet peer with a reliably open port, e.g. an always-on SSH box) and a live proxy that fails a real SOCKS5 CONNECT is treated as crashed and restarted through the standard backoff and 3-in-60s window. The ratified PID-liveness contract is unchanged when unset. Found the hard way: the monitor reported healthy through a wedged proxy whose dials were all dead (2026-12-16 incident).

### Fixed
- **tsnet hostname resolution and a stale dependency.** tsnet's built-in resolver fails MagicDNS lookups on the vendored build, and the pinned `tailscale.com` v1.96.3 no longer compiles at all (broken `go-json-experiment` snapshot). `tailscale.com` is now v1.106.8, aligned with the deployed CLI, and resolution no longer depends on tsnet's broken table.
- **Honest proxy version fallback.** `proxy/build.sh` injects version and build date via ldflags, but the source hardcoded a stale beta string and never declared the build-date variable, so bare `go build` reported `0.5.0-beta.2` while the released artifact reported `v0.9.8`, and the date injection was a silent no-op. The fallback is now `dev`, the build date is captured and logged at startup, and release builds report the injected version.

### Changed
- Tests: 667 → 671 (hermetic socks5 resolution matrix with injected fake lookups — passthrough, IPv4 preference, loopback-poison rejection, Funnel-answer preservation; monitor dial-probe tick behavior including probe-failure restart wiring; proxy version/build-date reporting).

## [0.9.8] - 2026-11-17

### Added
- **One TTY-aware presentation layer for the whole CLI (`bin/lib-ui.sh`)** — every helper prints through a single gate (`TAILROUTE_COLOR=never/always` wins, then `NO_COLOR`, then `CLICOLOR_FORCE`/`FORCE_COLOR`, then `TERM=dumb`, then "is this file descriptor a TTY"), so color shows up exactly where a human is watching and never in pipes, logs, or CI output. Printers: `ui_ok` (green ✓), `ui_warn` (yellow `WARN:` token on stderr), `ui_fail` (red ✗ on stderr), `ui_bad` (red ✗ **on stdout** — for lines that are a command's payload, like `tunnel check`'s verdicts), `ui_dim`, and `ui_url` (underline only, plus an OSC 8 hyperlink in terminals that advertise support — iTerm, VS Code, Ghostty, WezTerm via `TERM_PROGRAM`, overridable with `TAILROUTE_LINKS=never/always`). Every variant keeps the plain text byte-identical, so piped consumers see the same words they always have.
- **`tunnel add` narrates the transaction as a ✓ ledger** — the old `Tunnel added:` block becomes `✓ ssh auth ok · peer reachable` → `✓ serve accepting on 443 · TLS cert valid` → `✓ /etc/hosts entry · registry updated` → the URL as the payoff line, then a `next:` hint naming `tunnel check` and `tunnel open`. On failure the same grammar narrates the unwind (`✗ …` → `→ rolling back…` → `✓ rolled back · job unloaded`), replacing `ROLLED BACK:` / `MANUAL REVERT NEEDED:` — which are now absent from the codebase.
- **`tunnel check` shows a per-forward chain verdict** — `✓ hosts → listener → TLS → HTTP 200` on top of the existing detail rows, with `—` marking each layer a breakage skipped. A failure adds a what/why/next block: the layer named in plain English, the reason, and the exact repair (`restart`, `remove && add`, `tunnel drift`, or "fix on the peer" for 5xx) plus the re-run command.

### Changed
- **A fresh `tunnel add` verifies TLS before the system-wide writes.** The transaction order is now plist → job → TLS verify → `/etc/hosts` → registry commit, so a certificate mismatch rolls back only the launchd job and its plist — it can no longer strand a hosts mapping or a registry entry that only `MANUAL REVERT` could fix. (Incremental forwards keep TLS-last deliberately: that path never touches hosts and restores the previous job.)
- **Warnings and errors say `WARN:`/`✗` and live on stderr** — the ⚠/WARNING variants are normalized, and ten install/uninstall/proxy messages moved from stdout to stderr where redirection users expect them. Scripts that captured them from stdout will now find them on stderr; `--json` outputs, registry rows, and exit codes are untouched.
- **Existing line formats are kept byte-identical downstream** — ` -> remote ` detail rows, `hosts: … -> 127.0.0.1`, the `http:` row (including the `upstream reports` wording), and the final `$peer: check FAILED` headline are unchanged on purpose: tools that parse `tunnel check` and `tunnel status` output keep working. The new ✓/✗/→ vocabulary appears only on the new ledger, chain, and verdict lines.
- Tests: 625 → 667 (ui gate matrix: TAILROUTE_COLOR/NO_COLOR/CLICOLOR_FORCE/TERM=dumb; per-printer stream and color assertions incl. ui_bad on stdout; `_ui_url_inline` newline contract; a textual guard that the add payoff and `tunnel open` call `ui_url` directly — a `$( )` capture would silently strip styling on a real TTY; ledger/chain/verdict coverage in the tunnel suites; row-format assertions pinned to the byte-identical contract).

## [0.9.7] - 2026-11-16

### Fixed
- **The proxy monitor survives macOS bash.** The daemon runs `/bin/bash` 3.2, where an empty array literal (`_ARR=()`) unsets the variable and any later `"${_ARR[@]}"` under `set -u` aborts with "unbound variable" — found in live use: the first crash of the proxy killed the monitor tick before any restart could happen. The crash window is now a space-separated scalar string, every expansion is total under `set -u`, and a regression test drives the first-crash-with-empty-window path. The monitor test suite passes under both `/bin/bash` 3.2 and Homebrew bash.

## [0.9.6] - 2026-11-16

### Added
- **The daemon restarts a crashed proxy.** `tailroute-proxy` ran as a bare background process with only a PID file; a crash left tunnel access silently broken until someone ran `proxy status` by hand. The daemon now runs a 30-second health monitor (T-001, parameters ratified by the owner 2026-11-13): a dead proxy restarts with exponential backoff (5s → 10s → 20s), and more than 3 restarts in any 60-second window disables auto-restart and surfaces the state instead of looping forever. The monitor never starts a proxy the user did not start (a missing PID file means "stopped on purpose") and never deletes the binary — a disabled monitor is re-armed by a manual `tailroute proxy start`. Every restart is logged with timestamps, `tailroute status` and `proxy status` show the monitor state (healthy / restarting / disabled), and the monitor does not take the reconcile lock, so DNS reconciliation never waits on proxy health or vice versa.

### Fixed
- **`tailroute status` no longer reports a daemon that is not running.** When the daemon is not in the user launchd domain, status falls back to `pgrep -f "tailroute daemon"` and printed "Running (PID …)" for the first hit, even when that hit was only a shell one-liner or editor whose command line contained those words. Status now checks that the process is a shell running the tailroute script with `daemon` as its subcommand, and skips any other match. Three tests cover a foreign match, a foreign match listed ahead of the real daemon, and the script launched by path.
- **`tailroute status` no longer reports a proxy that is not running.** The top-level status matched any process whose command line contained `tailroute-proxy` (a shell, an editor, a `tail` on the log) and printed "Running (pid …)" for it, while `tailroute proxy status` used the stricter check and said Stopped. Both now use the same check, and pid resolution examines every match instead of trusting the first, so a stray match can no longer hide the real proxy either. Three tests cover a foreign match, a foreign match listed ahead of the real proxy, and the real pid in `status`.

## [0.9.5] - 2026-11-12

### Fixed
- **`uninstall` restores MagicDNS with the Tailscale it finds.** The restore step called `/usr/local/bin/tailscale`, which does not exist on a Homebrew install on Apple silicon (`/opt/homebrew/bin`), and hid the failure, so a Mac whose daemon had turned MagicDNS off could finish uninstalling with it still off. It now uses the same detected binary as the daemon and prints the one command to run (`tailscale set --accept-dns=true`) if the restore fails. Three tests cover the binary used, a failing `set`, and a missing binary.

### Documentation
- **README explains why a healthy tunnel can still fail in a browser.** VPN browser extensions, proxy extensions, and the browser's secure-DNS setting resolve names themselves and skip `/etc/hosts`, so the tunnel hostname never maps. The note says how to spot it and confirm with `curl`.

## [0.9.4] - 2026-11-07

### Fixed
- **A tunnel added with `--allow-unverified-tls` stays visibly unverified.** Only `add` warned; `open` launched the browser silently, `list` dumped the registry, and `status` showed a bare word in the forward line. `open` now warns on stderr before opening, `list` warns on stderr per unverified tunnel while stdout stays the same JSON rows, and `status` adds a note ("certificate identity not verified"). Nothing is blocked by the warning.
- **A changed ssh host key is no longer treated like first-time trust.** The `add` pre-flight answered every `Host key verification failed` with "run `ssh proxy-<alias> true` to establish trust", which for a `REMOTE HOST IDENTIFICATION HAS CHANGED` failure invites accepting an impostor. It now says the key changed, to stop unless a rebuild was expected, and to remove the old entry with `ssh-keygen -R` before trusting the new one. Tests now cover the unknown and changed host key paths, the plist's `StrictHostKeyChecking=yes`/`BatchMode=yes` (never `accept-new`), literal `~` in plist paths and adopted plists, and the login-startup keys.
- **`uninstall` finds the right user and says what it left behind.** Under `sudo` it used `$SUDO_USER` and nothing else, so a plain root shell resolved to root and silently skipped the tunnel cleanup. Now a root shell with no `SUDO_USER` falls back to the console user, but only when that is a real account (not `root`, `loginwindow`, or a `_` service account); otherwise the daemon is still uninstalled and the per-user cleanup is skipped with a note instead of a guess. The target user is validated before it reaches `dscl` or `sudo -u` (account-name characters only, uid must be numeric and non-zero), and the per-user launchd unload now runs only when the user has a `gui/<uid>` domain, saying so when they do not. Finally, uninstall lists other users on the Mac who still have tunnel registries (their jobs and `/etc/hosts` entries are not touched) and tells them to run `tailroute tunnel remove-all`.
- **Rewriting `~/.ssh/tailroute-proxy.sh` keeps a backup.** Replacing the wrapper (a legacy `nc -z` migration or `--replace-wrapper`) overwrote a file the user may have edited, with no copy left. The previous content is now saved as `tailroute-proxy.sh.bak` (mode 0600) before the rewrite, a symlink at the backup path is replaced rather than followed, and a failed backup aborts the rewrite. Nothing is written when the wrapper is already current or the replace is refused. The unused `tunnel_migrate_legacy_wrapper` helper is removed; migration already happens inside the installer.
- **A held `/etc/hosts` lock is no longer bulldozed.** When the plain `mkdir` for the machine-wide hosts lock failed because another operation held it, the privileged fallback ran `mkdir -p` on the same directory, which succeeds on an existing directory, and then chowned it to the caller. Every contended acquire therefore "won" on the first try and two users could edit `/etc/hosts` at once. The fallback now runs only when the lock directory does not exist, and creates it with a plain `mkdir` so a concurrent holder still wins.
- **Registry and journal writes are flushed to disk before they are published.** Both used tmp-file plus rename without `fsync`, so a power loss or kernel panic right after a transaction step could leave a zero-length registry or a journal that never recorded the step. The registry writer now `fsync`s the temp file before the rename and the directory after it. The journal does the same through a small python `os.fsync` helper (macOS has no `fsync(1)`), and a failed flush fails the journal write instead of reporting it written.
- **`tunnel status` and `tunnel add` no longer call an unreachable peer "not accepting".** The remote backend probe treated every non-zero exit alike, so an ssh failure (peer unreachable, auth, host key) read as a closed port, and JSON consumers saw a false `not accepting`. The probe now returns three states: `accepting`, `not accepting` (ssh ran and the port refused), and `unknown` (ssh itself failed, exit 255). `status` prints `backend unknown` with a hint that the backend may be starting or down, `add` warns that the check could not run, and `unknown` does not mark a forward unhealthy in `--json`, matching `--skip-remote-check`.
- **`proxy-config shell` lists your Tailscale peers again.** The status JSON was piped into `python3 -` while the same command also supplied the script as a heredoc; the heredoc replaced the pipe, so python never saw the JSON and the "Available peers" line always fell back to "see 'tailscale status'". The JSON is now passed as an argument.
- **`shellcheck bin/*.sh` passes with zero findings** (it reported 1 error, 4 warnings, and 22 notes). Besides the peer-list bug above, the changes are behavior-preserving: declare-then-assign for two `local x="$(...)"` sites, quoting in the LaunchAgents glob and label-prefix strip, an unused constant and variable removed, `SC1091` suppressed at the 16 `source` sites (the gate runs without `-x`), and the intentional patterns annotated where they occur.

## [0.9.3] - 2026-11-03

### Fixed
- **The CLI can find a Homebrew-installed `tailroute-proxy`.** Proxy paths were hardcoded to `~/.tailroute/bin` and `/usr/local/bin`, but Homebrew installs both binaries into its own prefix (`/opt/homebrew/bin` on Apple Silicon). On any Apple Silicon brew install the proxy sat beside the CLI and `proxy status` still reported `Binary: Not installed`, `proxy start` refused, and `proxy auth` claimed the binary was absent. Discovery now checks the managed copy first, then the directory the executable itself lives in, then the legacy system path, then `PATH`, so a package install is found without hardcoding a prefix. The sibling directory is captured before the libs load because every `lib-*.sh` reassigns `SCRIPT_DIR` to its own directory — under Homebrew that is the prefix's `lib`, next to but not the same as the `bin` holding both binaries. `proxy status` now names the origin (`managed`, `ships with the CLI`, `legacy system-wide install`, `found on PATH`), and `proxy uninstall` leaves a package-owned copy alone while saying where it remains.
- **`proxy start` and `proxy auth` no longer prompt a caller that cannot answer.** The missing-binary path was an interactive `read`, so a GUI or scripted caller hit EOF and died through `set -e` with the reason on stdout only — the app discarded stdout, which is how "Start does nothing" looked. The justification now goes to stderr, and the decision is explicit: `--yes`/`-y` installs first, `--no`/`-n` refuses, and without a flag a non-TTY caller gets the refusal instead of a prompt. `proxy uninstall` follows the same rule and keeps the proxy state (Tailscale auth) when there is no TTY, since deleting it is not a safe guess.

## [0.9.2] - 2026-11-03

### Added
- **`tunnel repair <peer> [--dry-run]` rebuilds a missing launchd plist from the registry.** A lost plist used to be "repaired" with `tunnel remove && tunnel add`, which is not a repair: `remove` deletes the registry row holding the forward map, and `add` then rebuilds blind — lowest free local port, remote ports from Serve detection, locals allocated sequentially from that base. The stored `local:remote` pairing is never consulted because the row holding it is already gone, so bookmarked URLs change even when detection succeeds, and the rebuild can abort on a neighbouring port *after* the remove has deleted everything. The registry row survives a lost plist, so everything needed is still on disk: repair renders the plist from that row and leaves the forwards, ssh alias, hosts mapping, and registry entry untouched. It refuses when the plist already exists (that is `restart`'s job) and when the row has no forwards; `--dry-run` prints what would be rebuilt and writes nothing. The rebuilt job is enabled before bootstrap, so a repaired tunnel does not come up disabled and die at the next login.

### Changed
- **Plist-missing advice now points at `tunnel repair`** instead of the destructive remove-and-re-add sequence — in `tunnel start`'s refuse path, `tunnel restart`'s preflight, and `tunnel status`'s repair note. The `remove && add` advice that remains (stale forwards in `drift`, a missing hosts entry in `check`, an interrupted `update` journal) is genuinely a re-registration: those conditions need the forward set or hosts mapping rebuilt, which a plist repair cannot do.

## [0.9.1] - 2026-11-01

### Fixed
- **The proxy version-skew warning no longer fires on identical binaries.** Go release builds print a leading `v` (`v0.9.0`) while the CLI version constant has none (`0.9.0`), and both the startup skew check and the running-binary mismatch report compared the two raw. Both now strip an optional leading `v` before comparing, and the messages still show the version text exactly as the binary printed it.
- **`proxy install` re-downloads on a version mismatch instead of only warning.** Refreshing the proxy used to require deleting `~/.tailroute/bin/tailroute-proxy` first. The download is staged to a sibling temp file and renamed into place atomically, so a half-written download never replaces a working binary. A matching version is still a no-op.
- **`proxy install --force` (`-f`) re-downloads even when the versions match.**

## [0.9.0] - 2026-10-27

### Added
- **`tunnel stop [<peer>|--all]` parks a tunnel without tearing it down** — until now the only ways to stop one were a destructive remove/re-add (two sudo prompts for the hosts edit, TLS re-verification, and a fresh local-port allocation that could silently move the bookmarked URL) or a raw `launchctl bootout` that status then misreported as a failure. Stop records the intent in launchd's per-user disabled-services store (`disable` then `bootout`, in that order — a bootout alone would be undone by `RunAtLoad` at the next login), so the tunnel stays parked across logins and reboots while the registry entry and hosts mapping survive untouched: `start` restores the same label, same local port, and same bookmarked URL with no sudo and no re-registration. The disabled store is upsert-only and `enable` writes an explicit `enabled` line that nothing ever deletes, so the parked state is detected by exact whole-line match against `"<label>" => disabled` — presence-greps would misread running tunnels as stopped, and unanchored greps collide on label prefixes (`web` matches `web-2`'s line). Failure branches are explicit: a failed disable surfaces launchctl's stderr; a job that survives bootout reports `disabled but still loaded — retry: stop · undo: start`; a missing plist still parks the label (fail-safe against a restored plist resurrecting at login) and points at `remove && add`. Idempotent both ways (`Already stopped` / `Already running`), empty registry is a clean no-op, and the not-found contract matches `remove` (exit 3 with the registered-tunnels hint).
- **`tunnel start [<peer>|--all]` resumes a parked tunnel** with a normative operation order: the plist-exists check runs first (a missing plist fails before *any* launchctl call — the store is byte-identical afterwards), then an unconditional `enable` *before* the loaded check (a loaded-but-disabled tunnel must not read as "already running" while the flag survives to kill it at the next login — the enable repairs that state), then bootstrap, then a listener poll per forward. A slow listener is today's "not listening yet" warning with the log path and a pointer to `tunnel check` — a warning, not a failure: start performs no preflight and no TLS re-verification, because it restores an already-verified configuration. Both verbs take the per-user transaction lock and refuse while an incomplete recovery journal exists (a crashed `add` can hold a plist whose TLS was never verified; nothing may bootstrap past that check).
- **`tunnel status` tells "stopped on purpose" apart from "broken"** — a deliberately parked tunnel reports `Job: stopped (by request)` and exits 0 (a parked fleet is not degraded; scripts that exit on status no longer fail forever), while an unexpectedly dead job keeps `not-running` with the stale-hosts repair hint. A loaded-but-disabled job reports `running` plus a reconcile note (`start <peer>` to keep it, `stop <peer>` to park it) and exits 1, because the state matches neither intent. `--json` gains additive per-tunnel `"stopped"` and `"disabled"` booleans (schema stays version 2; consumers treating unknown `job` values as not-running keep working), tunnel-level `healthy` is true for a parked tunnel with hosts + plist intact, and a failed store read counts as "flag unknown" — only `running`/`not-running` are ever reported, because a wrong `stopped` would hide a dead tunnel.

### Changed
- **`tunnel restart` runs under the per-user transaction lock** like every other mutator — an unlocked restart racing stop/start could land a disable flag inside its bootout→bootstrap window and die rc=5, or leave the loaded-but-disabled state behind. It also refuses on parked tunnels (restarting one would be an implicit start): the single-peer form errors with the start hint, the all-form skips parked tunnels as `Skipped: <peer> (stopped)` without failing, and loaded-but-disabled is refused with the reconcile hint in both forms.
- **`tunnel add` and `tunnel remove` keep the disable flag coherent** — remove clears it unconditionally after the bootout step (a removed-then-re-added peer must not bootstrap into a disabled label; a failed clear is a warning), and add enables the label immediately before its single bootstrap, the one call both fresh adds and prototype adoptions flow through (a manually disabled prototype therefore adopts and boots cleanly instead of rolling back). The incremental update path (`tunnel add <peer> --remote-port …`) refuses on a parked or flagged job before touching anything — its verify-then-commit contract needs a live listener, and the registry and plist stay byte-identical on refusal.
- **`tunnel check` and `tunnel open` speak parked** — check's listener layer reads `closed — stopped by request` with the start repair on a parked tunnel (a crashed job still reads "the tunnel job is down" with the restart repair; the two failure classes stay distinct), keeping the output tokens downstream parsers match (` -> remote `, `: check FAILED/PASSED`); open refuses with the start hint before the browser is ever launched.
- Tests: 528 → 529 (stop/start verb suites: usage, not-found, parking, idempotence, failure seams, missing-plist fail-safe, round-trip port/plist stability, journal gate, lock contention; status state table in human and JSON; restart refusals; add/remove hygiene incl. disabled-prototype adoption; stopped-aware check/open; help documents both verbs).

## [0.8.17] - 2026-09-30

### Fixed
- **Log rotation now covers the log the daemon actually writes — and the legacy line finally rotates at all** — `etc/newsyslog.d/tailroute.conf` listed only the legacy launchd sink `/var/log/tailroute.log` (which reached 152MB before that daemon was retired), while the current brew-services daemon logs to the Homebrew prefix (`/opt/homebrew/var/log/tailroute-daemon.log`, `/usr/local/var/log/…` on Intel) — unrotated, 2.7MB and growing. The legacy line is now CORRECTED, not just joined by new ones: its `@midnight` when-field is not valid newsyslog syntax (the binary's parser rejects it — "malformed 'at' value" — with no midnight token, and entries with invalid when-fields are dropped at parse time), so `/var/log/tailroute.log` was silently never rotated; all three lines now use Apple's own `$D0` convention (rotation fires when the size limit is exceeded OR daily at midnight). newsyslog silently skips absent files, and no signal number is given: the launchd-held stdout fd keeps writing into the renamed archive until the next daemon restart, so this bounds active-path growth, not the archive. The install gap is fixed where a fix can land today: the standalone `sudo ./install.sh` flow already copied the conf, but the brew layout never runs `do_install` and the formula stages only the plist, so that guard silently no-oped there (observed 2026-09-24: the plist landed, the conf didn't); the root daemon now stages the conf into `/etc/newsyslog.d` at startup — silent no-op when the shipped conf is absent or the destination already matches, one `action=log_rotation_config note=staged` line when it stages or refreshes, and never fatal: a rotation config must not gate routing. **Release-checklist dependency for 0.8.17: on brew-installed daemons this staging is inert until the tap formula ships `etc/newsyslog.d/tailroute.conf` into the prefix (it currently stages only the plist) — ship that formula line in the same release, or brew installs keep their unrotated log growth.**
- **The integrity check no longer crash-loops on a retired/foreign install layout** (#47) — `verify_checksum_manifest` ran `shasum --check` over the global `/var/db/tailroute/installed.checksums`, and shasum fails identically on a content mismatch and on a listed file that no longer exists. The manifest is written by the standalone `sudo tailroute install` listing `/usr/local/bin/*`, so a machine that later retired that layout kept failing the check on the missing `/usr/local/bin/tailroute` at every daemon start — observed 2026-09-30 as a launchd KeepAlive loop ("WARNING: 1 listed file could not be read" → CRITICAL → exit) that also took down the Homebrew daemon, which runs the same global check but executes the brew prefix's files. Verification now splits missing from mismatched before invoking shasum, and the split is layout-aware: a missing entry outside this invocation's own `SCRIPT_DIR`/`LIB_DIR` layout is skipped — a foreign-layout file this daemon never executes cannot be evidence of tampering with this install — while a missing entry inside the active layout fails closed, because the entry script's `SCRIPT_DIR`→`LIB_DIR` fallback would otherwise silently `source` whatever sits in the fallback directory as root. A manifest with no surviving entries verifies as nothing-to-check like an absent one, a manifest line that is not a checksum line (torn write, hand edit) is refused outright rather than trusting shasum's exit (mixed with valid lines it only draws a WARNING there), and a content mismatch on a file that still exists still refuses to run. The reinstall advice is layout-aware: `sudo tailroute install` (standalone) or `brew reinstall tailroute-cli` (Homebrew).
- Tests: 408 → 417 (staging: missing / stale / identical; rotation config covers all three log paths and uses valid `$D0` when-fields — `@midnight` guarded against; integrity manifest skips missing foreign-layout entries, refuses a deleted active-layout entry, verifies all-deleted manifests as nothing-to-check, and still refuses a gone entry alongside a tampered file).

## [0.8.16] - 2026-09-24

### Fixed
- **Tunnel hosts mappings land inside the managed block when it already exists** — the existing-block branch of the hosts transform printed the new mapping *after* the `# END tailroute-tunnel` marker, outside the block. Removal only touches lines between the markers while post-write verification greps the whole file, so every peer registered once the block existed — the second peer onward, and every unmanaged-line adoption — ended up with a mapping its own `tunnel remove` could never delete: "ERROR: post-write verification failed (mapping still present)", with a manual hosts edit as the only way out. The mapping is now printed *before* the END line, matching the fresh-block branch and the adoption path's in-block contract. Existing installs that already carry mappings below the block keep working (hosts resolution ignores the markers) but stay unmanaged until moved inside or re-added.
- Tests: 406 → 408 (the second add must land inside the block; the second-added peer's remove must succeed).

## [0.8.15] - 2026-09-23

### Fixed
- **`proxy status`/`is_proxy_running` validate the pid registry against reality and self-heal** (#42) — the pidfile was trusted on a bare `kill -0`, so a recycled or replaced pid read as the proxy: during the 2026-09-21 incident the registry pointed at a pid that no longer owned 1055 and status repeated the lie for days. A registry entry now counts only when it is alive, actually a `tailroute-proxy` process (`ps` comm), and still owns the SOCKS listener when one exists (`lsof`); bogus entries are removed and a pgrep-resolved pid is written back in, so the registry heals in both directions. The startup window (spawned, not yet listening) is exempt from the ownership check, and `proxy status` reports a foreign listener on the port ("held by pid N (…command…) — not tailroute-proxy") instead of a bare "Stopped".
- **One canonical proxy binary per install, with version awareness** (#42) — `sudo tailroute install` (source checkout) places the proxy at `/usr/local/bin` while `proxy install` manages `~/.tailroute/bin`, and `proxy start` silently fell back between generations (two binaries, dated Mar/Apr, both observed spawning on one host). `proxy install` now checks the binary's `--version` against the CLI version (flagging skew or unversioned pre-0.5 binaries) and retires a leftover system-path binary by renaming it to `tailroute-proxy.retired` (never `rm`) — except when this script itself *is* the `/usr/local/bin` install, whose binary is canonical. `proxy start` warns when it falls back to the legacy path.
- **`proxy auth` surfaces auth state instead of promising a phantom URL** (#42) — it printed "Open the URL below" with nothing under it, and read a `tailscaled.state` file as "already authenticated" when that file also exists in NeedsLogin state — exactly where the 0.5.0-beta.1 tsnet proxy loops (`tsnet connected, state: NeedsLogin`, no URL ever printed). `proxy auth` now checks the proxy log: surfaces a pending login URL, detects the NeedsLogin loop (exit 1) and points at the working `TS_AUTHKEY` pre-auth path, and only then reports authenticated. `proxy status` shows "Needs login" on a running but unauthenticated proxy.
- **The Tailscale auth key no longer leaks through argv** — `proxy start` passed `--auth-key "$TS_AUTHKEY"` on the command line, publishing the key to every local user via `ps`; it now travels through the environment (which tsnet reads natively). This also fixes a latent `set -u` crash: a bare `$TS_AUTHKEY` aborted `proxy start` whenever the variable was unset.
- **`status` names the repair when the daemon is installed but down** — a bare "Daemon: Not running" gave no hint that the plist is present and the label may just be unloaded or throttled; when `/Library/LaunchDaemons/com.tailroute.daemon.plist` exists it now reads "Not running (installed — start with: sudo launchctl bootstrap system …)". (Defect 1 of #42: the literal "Not running while healthy" report did not reproduce on v0.8.14 — the pgrep fallback finds the daemon — but the installed-but-dead state is real and was invisible.)
- Tests: 383 → 405 (new `tests/test-proxy.sh`: fixture process table, scratch HOME; no live process, port, or binary touched).

## [0.8.14] - 2026-09-23

### Added
- **Every tunnel verb now accepts the ssh alias where the label goes** — `tunnel check prime` for the tunnel registered as `oci-prime` resolves to it instead of dead-ending on "not found". The v0.8.12 not-found hint taught the alias but only displayed it; now a UNIQUE `sshAlias` maps to its label for `check`, `drift`, `status`, `restart`, `remove`, `open`, and `add` (including the incremental `--remote-port` update, which previously failed the tailscale lookup on the alias). Precedence is exact-label-first, so every input that worked before behaves identically, and an unresolvable argument passes through unchanged — each verb's existing not-found error still renders verbatim. An alias shared by more than one registry entry is refused with the candidate list — never guessed, because `remove` and `restart` act on the answer. Resolution reads only the inert registry index (no mkdir, no lock, no journal), so `check` and `drift` stay write-free and `remove` may resolve before taking the transaction lock.
- `restart` and the incremental `add --remote-port` path now lowercase the peer argument like every other verb, so `tunnel restart OCI-Prime` no longer misses a registered `oci-prime`.
- Tests: 367 → 383.

## [0.8.13] - 2026-09-12

### Fixed
- **`sudo tailroute install` works from a Homebrew install** — `do_install` staged libraries via `$script_dir/lib-*.sh`, which matches nothing under the brew layout (the formula installs libs into `../lib`), so a fresh install copied zero libraries and then aborted at the integrity manifest with `shasum: /usr/local/bin/lib-*.sh: No such file or directory` — a half-installed daemon, no `launchctl bootstrap`. This was the documented quick-start path (`brew install shrwnsan/tap/tailroute-cli` → `sudo tailroute install`), so every fresh Homebrew install hit it. Install now delegates to `install_lib_files()`, globbing the same `LIB_DIR` the runtime resolves (beside the script in a source checkout, `../lib` under Homebrew), keeps the only-if-newer copy semantics, and fails with an explicit `no lib-*.sh files found` error instead of a cryptic shasum line if the layout is broken.
- **The wrapper's SOCKS5 probe actually probes** (T-433) — the `proxy-config ssh` wrapper's hand-built greeting+CONNECT pipeline has been dead since introduction (doubled `| \` backslashes inside the quoted heredoc, the port sent as ASCII hex text instead of two raw bytes, `dd` resolved at `/usr/bin` where macOS ships `/bin/dd`, and a `-q` flag macOS `/usr/bin/nc` doesn't have) — every connection silently routed direct. The probe is now `nc -X 5 -x "$PROXY_ADDR:$PROXY_PORT" -z -w 3 "$HOST" "$PORT"`: nc performs the real SOCKS5 CONNECT to the actual target and its exit code alone decides proxy vs direct.
- Tests: 361 → 365.

## [0.8.12] - 2026-09-04

### Added
- **Not-found errors now list the registered tunnels** — every tunnel verb that misses a peer (`check`, `status <peer>`, `open`, `restart`, `remove`, `update --remote-port`) appends a registry index to the error: label, ssh alias (when it differs from the label), and URL. Typing an ssh alias where the label goes — `tunnel check micro` for the tunnel registered as `oci-micro` — now shows the right name instead of a dead end.
  - Stderr only: stdout output and exit codes are unchanged at every site, so JSON consumers and scripted pipelines are unaffected. An empty or unreadable registry adds nothing.
  - `tunnel drift` is deliberately unchanged — it treats unknown peers as data ("peer reports X — not registered"), which is better than an error.
- Tests: 348 → 361.

## [0.8.11] - 2026-09-03

### Added
- **`tunnel check <peer>`** — the browser's truth. A read-only diagnostic that walks the exact browser path from this Mac — hosts mapping → local listener → TLS/SNI → HTTP → adaptive branch — against the tunnel's registry data, and prints a per-layer verdict naming the repair for the first break. It is the first command that can see the 502 class: a peer's Serve upstream down behind a perfectly valid certificate reports "fix the service on the peer", where `status` (transport facts) and `add` (cert-only verification) both reported healthy. Inert by construction and test-enforced: probes and prints only — byte-identical registry, hosts, and launchd state, zero ssh to the peer. Exit codes: 0 path proven, 1 failure or no verdict, 2 usage, 3 unknown peer.
  - App answers (404/500) are reported as *delivered* — the path is proven; only Serve-generated 502/503/504 fail the verdict, and a multi-forward tunnel degrades only when a real path failure exists.
  - A registry entry with no forwards gets "no verdict", never a false-healthy claim.
  - Deliberate boundaries: explicit peer required (no bare form, no flags, no `--json` in v1); `--allow-unverified-tls` tunnels always show the TLS layer as unverified; the standalone e2e script is untouched.
  - Help now carries the read-only verb map: *status = inventory · drift = the peer's claim · check = the browser's truth*.

### Fixed
- **The stale-tunnel note names the repair** — `status`'s stale case (hosts entry present but job not running) was the only detected-but-verbless state in the renderer; the note now ends with `repair: tailroute tunnel restart <peer>`, matching the plist-missing and orphan precedents.
- Tests: 330 → 348.

## [0.8.10] - 2026-09-03

### Fixed
- **Shutdown can no longer leave MagicDNS in the wrong state** — the poll subshell previously died instantly on daemon shutdown (subshells reset inherited traps), so a reconcile killed mid-toggle orphaned the in-flight `tailscale` RPC and lost its state write — and because shutdown restored MagicDNS *before* killing the poll, an in-flight disable could land after the restore and leave MagicDNS in the opposite of the intended state. The poll now stops cooperatively: it traps TERM/INT, lets an in-flight reconcile run to completion (state written, lock released) and kills only its tick sleep (`sleep` runs as `sleep N & wait` so an idle stop is immediate). A shared `stop_poll` makes the signal and EXIT paths quiesce identically, and shutdown stops the poll *before* reading the manifest, so the restore acts on the state the toggle actually left. A TERM landing in the tick's spawn window is re-checked after the pid is captured, so the stop cannot block out the full poll interval. Worst-case shutdown latency is one in-flight tailscale RPC; launchd's default 20s `ExitTimeOut` remains the backstop (no `ExitTimeOut` is configured; a wedged `tailscaled` can still make shutdown unbounded — same failure shape as earlier releases, not a regression).
- **Steady-state re-asserts log at debug** — the periodic re-assert shared its mode-branch INFO lines with genuine transitions, so a quiet routing table produced ~1440 INFO lines/day (plus the unconditional `[DNS]` audit line per apply). INFO now means "something changed or something's wrong": genuine transitions and `reconcile force` still log INFO; steady-state re-asserts and unchanged ticks log at debug (set `DEBUG=1` via the daemon's launchd `EnvironmentVariables` to see them). The `[DNS]` audit line remains the per-apply heartbeat. Completes the log-noise work begun in 0.8.8.
- Tests: cooperative poll stop (in-flight toggle completes, shutdown ordered after it, spawn-gap stop, prompt idle exit), POLL_PID clear, re-assert log level across all three modes. 324 → 329.

## [0.8.9] - 2026-09-03

### Fixed
- **Time-based re-assert with a uniform self-heal SLA** — the re-assert interval is now wall-clock (`RECONCILE_REASSERT_SECONDS`, default 60, replaces `RECONCILE_REASSERT_TICKS`): out-of-band MagicDNS changes self-heal within ~60s on both the event and safety-net paths, instead of ~15 minutes on a quiet routing table. Implemented with bash's `SECONDS` (no fork per check); system sleep counts as elapsed, so the daemon re-asserts on the first tick after wake, and a backward wall-clock step (NTP) costs at most one interval before a re-assert.
- **The poll subshell no longer outlives the daemon** — a daemon exit without a signal (route-monitor stream death, a `set -e` failure) orphaned the poll: it kept reconciling every 60s forever, reparented to launchd and invisible to `launchctl`, adding a duplicate apply per minute per orphan. The daemon now kills the poll via an EXIT trap, and a dead monitor stream logs a WARN and exits non-zero so launchd restarts a clean daemon.
- **Policy applies at daemon startup** — a freshly started daemon reconciles once instead of waiting up to 60s for the first route event or poll tick; startup failure is non-fatal (the event loop retries) so launchd KeepAlive cannot crash-loop. With applied state inherited at fork, the poll's first tick is a genuine time-gated re-assert rather than a duplicate apply.
- Tests: re-assert interval, clock-step-back guard, invalid-value sanitization, startup reconcile (applies / failure-tolerant / lock-held), monitor-EOF restart with poll cleanup. 318 → 324.

## [0.8.8] - 2026-09-03

### Fixed
- **Reconcile logs and toggles on mode transitions, not every invocation** — route events can fire every few seconds while Tailscale is up, and `reconcile()` re-ran `enable/disable_magicdns` and logged an INFO line on every call (~21k identical lines/day under launchd, each a `tailscale` CLI spawn). Unchanged modes now short-circuit at debug level; MagicDNS is re-asserted every `RECONCILE_REASSERT_TICKS` (default 15) unchanged ticks so out-of-band changes still self-heal (~1 minute while route events flow, up to ~15 minutes on a quiet routing table). `reconcile force` (used by the SIGHUP handler) bypasses the short-circuit. Invalid `RECONCILE_REASSERT_TICKS` values fall back to the default instead of fatally aborting under `set -u`.
- Tests: unchanged-skip, re-assert threshold, force bypass, vpn-transition, tick-input sanitization, log-level pin. 312 → 318.

## [0.8.7] - 2026-09-03

### Fixed
- **`tunnel status` shows every tunnel, not just the first** — the per-forward backend probe's ssh call ran inside the rows loop and consumed its stdin, swallowing every registry entry after the first; multi-tunnel users saw exactly one peer in status while `list` and `peers` showed them all. The probe and the tailscale lookup now close stdin.
- Tests: two-peer registry renders both peers. 311 → 312.

## [0.8.6] - 2026-09-03

### Changed
- **Sanitized test fixtures and docs of real environment values** — a real tailnet hostname, real peer hostnames, and the real peer IP had leaked into test fixtures, the e2e script default, and one changelog line; all replaced with generic equivalents (`prime.tailnet.ts.net`, `micro.tailnet.ts.net`, `100.100.100.100`). No behavior change; 311/311.

## [0.8.5] - 2026-09-03

### Fixed
- **Serve-port autodetect reports the listen port, not the backend port** — the autodetect probe ran `tailscale serve status` without `--json`, and its human-text fallback regex matched the indented `|-- proxy http://127.0.0.1:<backend>` lines while missing implicit-443 listen lines (no port in the URL). A peer serving `https://<peer>.ts.net → http://127.0.0.1:3001` autodetected **3001** — a port with no serve listener — so bare `tunnel add` produced a probe warning and a TLS-verify rollback. The probe now requests `--json` (listen ports from Web/TCP keys), and the text fallback for ancient builds only trusts column-0 listen URLs, defaulting https to 443. Same-port proxying (`:10254 → :10254`) had masked the bug on same-port proxies; implicit-443 peers exposed it.
- Tests: real captured fixtures (implicit-443 text, JSON listen-vs-backend, multi-port order, empty/no-config, end-to-end add). 305 → 311.

## [0.8.4] - 2026-09-02

### Features
- **`tunnel peers`** — registered tunnels at a glance: one line per tunnel with the peer, its ssh alias when it differs from the label, forward count, and the primary URL. Registry-only — no probing, instant, unlike `status`'s per-forward ssh checks; `tunnel list`'s JSON contract is unchanged. Empty registry prints the add hint and exits 0.

### Tests
- Peers index (alias, count, primary URL, zero remote probes) and empty-registry hint. 303 → 305.

## [0.8.3] - 2026-09-02

### Fixed
- **`tunnel status` parses rows without collapsing empty fields** — bash `read` collapses consecutive whitespace-IFS delimiters, so the *empty* notes field of every healthy tunnel (tab-tab in the row) shifted all later fields one slot left: the v0.8.2 `Alias:` line never rendered in production, and the plist state leaked into a ghost `Notes: present` line that real status output has shown all along. The rows themselves were always correct (the JSON view proved it) — only the renderer's parse was broken. Tabs are now translated to the unit separator before the read, so empty fields survive; the preflight lookup parse (where an empty DNS field would shift IP/suffix/online) got the same hardening.
- Found live on 0.8.2: production status showed no `Alias:` line while the JSON view did.
- Tests: regression case with the healthy empty-notes row. 302 → 303.

## [0.8.2] - 2026-09-02

### Fixed
- **Backend probes work on peers without `nc`** — the probe ran `/usr/bin/nc` on the peer; Ubuntu peers without netcat installed made every probe exit 127, so `tunnel status` reported "backend not accepting" even for healthy forwards (found live: the production peer has no `nc` at all — which also masked the v0.7.8 probe-target fix). The probe now uses `nc` from the peer's PATH when present and falls back to bash's built-in `/dev/tcp` when it isn't. Verified against a live listener with `nc` hidden from PATH.

### Added
- **`tunnel status` shows the ssh alias** — an `Alias: <name>` line when a tunnel's stored `--ssh-alias` differs from its peer label (default setups stay uncluttered), and `sshAlias` in `status --json` for parity with `tunnel list`.
- Tests: probe fallback on nc-less peers, refusing-target fidelity, alias-line presence/absence (including legacy entries without the key), JSON parity. 295 → 302.

## [0.8.1] - 2026-09-02

### Features
- **`tunnel drift` with no peer audits every registered tunnel** — one section per peer in registry order (same format as the single-peer report), probed sequentially. Exit 0 when every peer produced a verdict; 1 when any peer's probe failed or its serve reply was unparseable. An empty registry prints a hint and exits 0. `tunnel drift <peer>` is unchanged (including unregistered-peer support), and flags are still refused in both forms — the read-only, applies-nothing invariant holds and is now tested for the loop path too.
- Tests: 5 new (290 → 295).

## [0.8.0] - 2026-09-02

### Features
- **`tunnel drift <peer>`** — a read-only advisor that compares what the peer's `tailscale serve` config claims (queried over ssh) against your local registry: forwards the registry is missing (with the exact `tunnel add` command to run), full forward sets with URLs, serve entries for peers you haven't registered, and "serves nothing" verdicts. The probe has three outcomes (claims / probe failed / unrecognizable reply); the command takes no flags by design — drift applies nothing, ever: it cannot change the registry, hosts, launchd jobs, or the peer's serve config, and prints copy-pasteable commands for you to run instead.
- Safety is tested, not promised: every outcome asserts a byte-identical snapshot of the config dir, hosts file, and LaunchAgents (listings and bytes), and that the only remote command ever executed is `tailscale serve status`.
- Tests: 24 new (probe outcomes, exit-code discipline, unregistered peers, inertness). 262 → 290.

## [0.7.9] - 2026-09-02

Hardening for the incremental-update transaction (T-437/T-438, spec from the adversarial review).

### Fixed
- **Update transactions journal before they mutate anything** — the registry was rewritten *before* the journal write, so a crash in that window left a journal that couldn't vouch for the state it found (and a failed journal write is now fatal to the operation instead of ignored). The update path also replaces its registry entry via a single atomic operation instead of remove-then-add, closing a two-save window where a crash could lose the entry outright.
- **Snapshot failures abort loudly** — a missing job plist or a failed `plist.prev` copy used to be silently ignored, leaving rollback with nothing to restore; the update now refuses to start unless the snapshot exists.
- **`tunnel journal clear [--force]`** — incomplete journals can be cleared by rule instead of `rm`: `add` refuses without `--force` (live hosts mapping), `update` clears with the remove+add remedy printed, `remove` clears freely, completed entries always clear. Status hints now point at the command.

### Added
- **Registry `transactions[]` history** — every add/update/remove records `{op, ts, forwards before/after, source}`, capped at the last 20; evidence of the final transaction survives in the `.bak` even for removed entries.
- Tests: 15 new (journal-before-mutation, fatal boundaries, per-op clear rules, transaction recording/capping, CLI wiring). 251 → 262.

## [0.7.8] - 2026-09-02

### Fixed
- **Backend health checks probe the peer's Tailscale IP, not its loopback** — the `tunnel add` remote-port soft check and `tunnel status`'s per-forward backend check ran `nc` against the peer's loopback address, where Tailscale Serve listeners never bind; every healthy serve target warned "remote port N not accepting" and status showed "backend not accepting" for working forwards. Both now probe the same IP:port the launchd forward actually dials.
- **`Forward added` printed twice** on incremental adds — once before the URL list and once after; now printed exactly once, after the URLs.

### Added
- Tests: probe targets the peer ts IP on both the add and status paths, the WARN still fires when the target refuses, and the single "Forward added" placement. 247 → 251.

## [0.7.7] - 2026-09-02

### Fixed
- **Incremental adds no longer demand a new ssh config entry** — `tunnel add <peer> --remote-port …` on an already-registered tunnel ran the ssh preflight with a default `proxy-<peer>` alias and prompted to generate a config entry, even though the tunnel's registry entry stores the alias it was created with (`--ssh-alias`). The stored alias is now adopted when no `--ssh-alias` is given; an explicit flag still wins. First-time adds are unchanged.

## [0.7.6] - 2026-09-02

### Features
- **Comma-separated `--remote-port` lists** — `tunnel add <peer> --remote-port 8000,8765,10254,10255` replaces four invocations with one. Mixing forms works (`--remote-port 8000 --remote-port 8765,10254`); all new forwards still land in ONE incremental transaction: one journal, one job regeneration, one restart, all-or-nothing rollback.

### Fixed
- **Local-port collision when appending multiple forwards at once** — the first multi-forward incremental update handed every new forward the same local port: `tunnel_pick_port` consulted only the registry, which doesn't yet reflect ports allocated earlier in the same transaction. Allocation now excludes ports picked earlier in the call. Latent since the incremental-forward work (existing tests only ever appended one forward at a time); found by the new comma-list test.

## [0.7.5] - 2026-09-02

Hotfix: two launchd-vs-shell asymmetry bugs found by the first real tunnel add on a Homebrew install — both passed every sandboxed test and failed only in production.

### Fixes
- **TLS verification no longer misreads LibreSSL success as failure** — `/usr/bin/openssl` (LibreSSL) exits non-zero after a *successful* verified handshake, reporting the server's post-handshake close as an error. The verifier treated that as "TLS handshake failed" and rolled back every real `tunnel add` on macOS. Verification now judges the output (certificate present, `Verify return code: 0 (ok)`) instead of the exit status, and distinguishes untrusted/expired certificates from failed handshakes. The tests' fabricated openssl fixtures (exit 0, no certificate text) never exercised the real binary; the mock now mirrors captured LibreSSL behavior.
- **Preflight warns when tunnel auth can't survive launchd** — launchd jobs run without `SSH_AUTH_SOCK`, so a passphrase-protected key reachable only through the ssh-agent authenticates the interactive preflight but kills the tunnel job afterward. Preflight now re-tests auth without the agent socket and prints the fix (`ssh-add --apple-use-keychain` plus `UseKeychain yes` in the Host block) before any state is created.

### Added
- Tests: LibreSSL exit-status regression, untrusted-chain rejection, agent-dependent-auth warning.

## [0.7.4] - 2026-09-02

Hotfix batch for the production-asymmetry bugs found by the first real tunnel adds: code paths that only run as a non-root user against root-owned system paths — invisible to the test sandbox until now.

### Fixes
- **`/etc/hosts` temp files now land in a writable directory** — `hosts apply`/`adopt` asked `mktemp` to create their temp file *inside the hosts directory*, which only root can write; every non-root `tunnel add` failed before touching a single byte. The temp file is now created in the caller's `TMPDIR` and the privileged step installs it.
- **Hosts lock creation falls back to cached sudo** — the machine-wide lock lives under root-owned `/var/db/tailroute`, so a user-run CLI could never create it and reported the lock as busy forever. `acquire` now uses the cached sudo credential once per call to create the directory, hand it to the invoking user, and set it group/other-readable (0755, so stale-lock detection stays possible).
- **The sudo fallback actually fires** — the once-per-call guard referenced an uninitialised variable; under the CLI's `set -u` the first attempt at a root-owned lock parent aborted instead of falling back. Found by its own new regression test.
- **SSH preflight failures now say why** — the preflight check swallowed ssh's stderr; a `tunnel add` stopped on "ssh proxy-A failed" with no clue. It now surfaces what ssh said, with targeted hints (tailnet SSH policy denial, key auth failure, untrusted host key) and the exact re-run command including `--ssh-alias`.
- **`sudo -v` runs before prototype adoption** — the credential cache is now warmed before the hosts work that needs it, so a mid-transaction expiry can't strand a rollback.

### Added
- Top-level help documents `tunnel open`; `tunnel add` help documents serve-port autodetect, incremental `--remote-port`, and `--allow-unverified-tls`; `tunnel status` help matches what it actually reports.
- Tests: hosts edits via writable mktemp, lock acquisition via the sudo fallback, preflight policy-denial hints, help surface coverage.

## [0.7.3] - 2026-09-01

Hotfix: the daemon crashed at startup when run as a root launchd service.

### Fixes
- **Missing HOME under launchd** — system services run without `$HOME`, and the library path defaults expanded it under `set -u`, killing `tailroute daemon` instantly (services showed `error`, exit 78). The entry point now defaults `HOME` to `/var/root` when unset. Found by the first real `brew services start`.
- New integration test invoking the CLI with `HOME` unset.

## [0.7.2] - 2026-09-01

Completes the 0.7.1 hotfix: the library-location whitelist fix and its regression test were omitted from the 0.7.1 tag.

### Fixes
- **Location warning under Homebrew** — the sanity check in `lib-dns.sh` only accepted `bin/` directories; Homebrew installs load libraries from `lib/` and warned on every invocation. (The layout-resolution fix itself shipped in 0.7.1.)
- The Homebrew-layout integration test claimed in the 0.7.1 notes is actually in this release.

## [0.7.1] - 2026-09-01

Hotfix: the Homebrew formula was broken on first run.

### Fixes
- **Homebrew layout** — the entry script looked for its libraries beside itself, but the formula installs them to `../lib`; it now resolves both layouts (source checkout and Homebrew) and exits with a clear error if neither is found. First reported by the first-ever `brew install` of 0.7.0.
- **Location warning under Homebrew** — the library-path sanity check only accepted `bin/` directories, so Homebrew installs (`lib/`) emitted a warning on every invocation.
- New integration test simulating the Homebrew prefix layout (script in `bin/`, libraries in `../lib`), asserting clean and warning-free invocation.

## [0.7.0] - 2026-09-01

Hardening release for browser tunnels (PRD-004): valid TLS is mandatory at `add`, tunnels survive crashes mid-setup, and `status` reports the full truthful state. Plus incremental forwards, serve port autodetect, and `tunnel open`.

### Features
- **TLS identity verification at `add`** — the peer's Serve certificate must match its hostname or the add rolls back completely (no partial state); `--allow-unverified-tls` is the explicit opt-out, recorded in the registry (#6).
- **Durable, crash-safe transactions** — every add/update/remove step is journaled before it runs; after a crash, `status` reports the incomplete journal with recovery steps, and every failure path rolls back cleanly. `/etc/hosts` edits are serialized machine-wide (hosts lock), so concurrent users can't interleave. Registry schema bumped to v2 (`peerID`, `jobID`, `allowUnverifiedTLS`, `transactions[]`) with automatic in-place v1 migration (#9).
- **Unattended-proof SSH jobs** — LaunchAgent jobs now carry `BatchMode=yes`, `ConnectTimeout=10`, `StrictHostKeyChecking=yes`: they fail fast instead of hanging on a prompt, and pre-flight failures explain how to establish trust first. Per-tunnel logs are cleaned up on remove (#10).
- **Incremental forwards** — `tunnel add <peer> --remote-port N` on an existing tunnel appends a forward to the *running* job transactionally; any failure restores the previous healthy job, plist, and registry entry. Forward identity is `(peer, localPort, remotePort)`; duplicates are refused (#11).
- **Per-forward, self-repairing status** — `status` reports listener, backend, and TLS state for *every* forward (human + JSON `forwards` array), the adaptive path in use (socks5/direct), plist presence, and recognized orphans (stray hosts lines / launchd jobs) with exact repair commands. Mixed healthy/degraded forwards degrade the exit code (#11, #15).
- **Serve port autodetect** — `add` without `--remote-port` probes the peer's `tailscale serve status` and forwards to its real listen ports (silent fallback to 443 on locked-down peers) (#13).
- **`tunnel open <peer>`** — opens the tunnel's bookmarkable URL in the default browser; unknown peers exit 3 like `status` (#14).

### Fixes
- **`sudo tailroute uninstall` cleans the correct user** — resolves the invoking user via `SUDO_USER`/dscl instead of root's `$HOME`; removes that user's tunnels, registry, LaunchAgents, and logs (#8).
- **Target-aware SOCKS5 probe** — the adaptive wrapper checks SOCKS readiness per peer and falls back to direct; legacy always-proxy wrappers migrate automatically (#7).

### Internal
- `TUNNEL_WAIT_TRIES` knob — listener-wait depth configurable; test suite ~9 min → ~80 s, production default unchanged (#12).

## [0.6.0] - 2026-08-25

### Features
- **Browser tunnels (PRD-004 Phase 1)** — `tailroute tunnel add <peer>` opens a peer's Tailscale Serve endpoint in any browser with valid TLS while the VPN stays connected: launchd-managed SSH forwards + managed `/etc/hosts` block. `add`/`remove` are transactional (user-space lock, rollback with manual-revert guidance); `status` distinguishes transport from backend health, detects IP/tailnet-suffix drift and SSH key rotation, and supports `--json` with exit codes 0/1/2/3; `list`, `restart`, `--remote-port`, and `--ssh-alias` included. Existing hand-rolled prototype jobs are adopted via `--adopt` instead of colliding.
- **Adaptive ProxyCommand by default** — `tailroute proxy-config ssh` now generates an ssh config that routes through the SOCKS5 proxy when it is up and connects directly when it is not (works in router-side-VPN topologies where the always-proxy form broke every connection). `--no-adaptive` keeps the previous raw form; `--replace-wrapper` guards the installed `~/.ssh/tailroute-proxy.sh`.
- **Install-time integrity** — `do_install()` records a SHA-256 manifest of the installed wrapper and libs (`/var/db/tailroute/installed.checksums`, root:wheel 0600); the daemon verifies it before sourcing any lib and refuses to start on mismatch; the proxy binary is `codesign`-verified at install and daemon start.
- `tailroute uninstall` now removes per-user browser tunnels (hosts entries, plists, launchd jobs).

### Fixes
- Proxy download URL now points at tailroute-cli releases (was the main repo, which never hosted the assets).
- Release binaries are built on a macOS runner so the Go linker adhoc-signs them (arm64 macOS refuses to run unsigned binaries, and the new install-time verification requires a valid signature).

### Security
- Peer-derived data (hostnames self-reported by other tailnet members) is validated before any use in plists, /etc/hosts, ssh config, or the registry; `/etc/hosts` mappings are structurally limited to the current tailnet's MagicDNS suffix — arbitrary-domain mapping is impossible.
- Tunnel ssh jobs pin loopback binds (`127.0.0.1`), disable ControlMaster sharing, and log under `~/Library/Logs/Tailroute` with `0600` files.

## [0.5.0-beta.2] - 2026-04-09

### Fixes
- Proxy node now persists identity across restarts (`--ephemeral` defaults to `false`). Previously, ephemeral mode required re-authentication on every start.
- `tailroute proxy start` now passes `TS_AUTHKEY` to the proxy binary, enabling automatic authentication when the env var is set.
- Proxy auth wait loop now polls for up to 2 minutes for the `Running` state, reliably printing the browser auth URL. Previously, the one-shot check often missed the URL before the SOCKS5 server started.

## [0.5.0-beta.1] - 2026-03-27

First public beta release.

### Features
- Automatic MagicDNS toggle when Tailscale + VPN are both active
- SOCKS5 proxy (`tailroute-proxy`) for Tailscale mesh access through VPN
- SSH config helpers (`tailroute proxy-config ssh`)
- Shell helpers (`tailroute proxy-config shell`)

### Install
```bash
brew install shrwnsan/tap/tailroute-cli
sudo tailroute install
```

### Requirements
- macOS 12+ (Monterey or later)
- Tailscale CLI daemon
- VPN using `utun` interface

[Apache License 2.0](LICENSE)
