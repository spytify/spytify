# CLAUDE.md

Spytify records the sound one application plays and saves each track as a tagged file. Go, one module.

- `cmd/spytifyd`: the recorder. It captures, cuts, encodes and tags, and answers clients on a local socket (newline-delimited JSON-RPC, [`pkg/proto`](pkg/proto)).
- `cmd/spytify-cli` and `cmd/spytify-ui` (the window app, `Spytify.exe` once shipped, built with [Fyne](https://fyne.io)) are clients of that socket.
- `spytifyd --fake <timeline>` plays a scripted player inside the recorder: [`testdata/timelines`](testdata/timelines), [`internal/fake`](internal/fake). `cmd/fakeplayer` plays one through PipeWire and MPRIS, on Linux only.
- Settings are rows of [`internal/settings/table.go`](internal/settings/table.go). [CONTRIBUTING.md](CONTRIBUTING.md) has the architecture, the platforms' builds and the releases.

## Rules

- **Never write the recorded application's name** in a tracked file, a commit, a pull request or a GitHub comment: write "the player". The code never names it either; builds take it from the `SPYTIFY_DEFAULT_PROCESS` build variable.
- **A bug is fixed only once its cause is proven**: reproduced locally, with a test that fails on `main` and passes with the fix. Without that proof, say it is a hypothesis, or add logging to get it.
- **One pull request per fix or topic.**
- **Nothing an antivirus or an EDR could take for malware.** No new or unusual child process, no injection, no hooks, no PowerShell started by the program, nothing written to Startup, the Run keys or system folders, no downloading or running binaries, no new executable, no packing. Recent pull requests took such patterns out (#793, #798, #824, #827, #830), and `checkexe` guards the Windows binaries ([CONTRIBUTING.md](CONTRIBUTING.md#build)). When in doubt, do not do it: ask.
- Commits carry no `Co-Authored-By` or `Claude-Session` trailer. Pull requests carry no "Generated with" line and no signature.
- GitHub text is in English. A pull request's title is one sentence that says what works now, as in `git log`.
- A change to what the bug tracker sends (`internal/telemetry`) updates [PRIVACY.md](PRIVACY.md) in the same pull request. A change to the settings table runs `go generate ./internal/settings`; a change to the protocol runs `go generate ./pkg/proto`.

## Build

Go 1.26 or later. The recorder and the command line need no C compiler. On Windows, in PowerShell:

```powershell
$env:CGO_ENABLED = '0'
go build -o bin/ ./cmd/spytifyd ./cmd/spytify-cli
```

On Linux and macOS: `CGO_ENABLED=0 go build -o bin/ ./cmd/spytifyd ./cmd/spytify-cli`. `bin/` is ignored by git.

A plain `go build` is version `v0.0.0-dev`, a development build. It names no default player and has no bug tracker project, so it sends nothing to Sentry unless `SPYTIFY_SENTRY_DSN` is set. Unlike a release, it also reads a `.env` next to the binary and in the working folder: one left in the repository applies to every run from there.

## Run the recorder with the fake player

On Windows, everything the recorder keeps lives in `%APPDATA%\spytify` (settings, `.env`) and `%LOCALAPPDATA%\Spytify` (socket, log, crash reports, session marker). An installed Spytify uses these folders too, and its app reports the crashes it finds there. `SPYTIFY_CONFIG` and `SPYTIFY_SOCKET` move the settings and the socket, but only `LOCALAPPDATA` and `APPDATA` move the rest. So, in a PowerShell window of its own, from the repository:

```powershell
$dev = "$env:TEMP\spytify-dev"
$env:SPYTIFY_CONFIG = "$dev\config.toml"
$env:SPYTIFY_SOCKET = "$dev\spytify.sock"
$env:LOCALAPPDATA   = "$dev\local"
$env:APPDATA        = "$dev\roaming"
.\bin\spytifyd.exe --fake testdata\timelines\basic.json --fake-realtime --events "$dev\events.jsonl" --set "output.dir=$dev\out"
```

Build first, or in another window: `go build` keeps its cache under `LOCALAPPDATA` too. The variables last as long as that window. A recorder from an installed Spytify can run at the same time: it has its own socket.

The recorder prints its log, debug lines included, to the console and to `$dev\local\Spytify\spytifyd.log`. No flag sets a log level. `--events` appends every event to a JSON-lines file. `--listen 127.0.0.1:7811` also serves the protocol on TCP, for `spytify-cli --socket tcp://127.0.0.1:7811`. In a second window:

```powershell
$env:SPYTIFY_SOCKET = "$env:TEMP\spytify-dev\spytify.sock"
.\bin\spytify-cli.exe info       # versions and startup checks: fake player, ffmpeg, encoder, output folder
.\bin\spytify-cli.exe start      # the timeline plays from its start
.\bin\spytify-cli.exe status
.\bin\spytify-cli.exe events     # every event as JSON lines, until Ctrl-C; tail -f for the log alone
.\bin\spytify-cli.exe shutdown   # or Ctrl-C in the recorder's window
```

- `basic.json` gives three tagged MP3 files in `$dev\out\<artist>\<album>\` within 20 seconds. `settings.json` adds a cover, accents, a name too long for the disk and an ad that is skipped. Every file of `testdata\timelines` plays the same way: gapless albums, ads, a pause, seeks, a sample-rate change.
- Started again, the same timeline records nothing: each track is skipped as already recorded (`recorder.duplicates=skip`, the list is in `$dev\out\.spytify\recorded.jsonl`). Delete `$dev\out` or set `recorder.duplicates=overwrite`.
- `--set key=value` holds for that run only. `spytify-cli set encode.format=flac` saves to `$dev\config.toml`.
- Without `--fake-realtime`, a session takes well under a second. `spytifyd --once --fake <timeline> --set "output.dir=..."` records one session with no socket and exits.
- `spytify-cli: cannot reach spytifyd at …: connect: A socket operation encountered a dead network.` is how Windows says no recorder listens on that path. Either the recorder is not running yet, or the two windows have different `SPYTIFY_SOCKET` values.
- `cmd/fakeplayer` stops at once on Windows: `fakeplayer: session bus: exec: "dbus-launch": executable file not found in %PATH%`. Use `spytifyd --fake`.
- Delve is not needed. If it is installed, `dlv debug ./cmd/spytifyd -- --fake testdata\timelines\basic.json --fake-realtime` should work as for any Go program (not tried).
- Recording a real player on Windows needs the capture helper `spytify-tap.exe` (`SPYTIFY_TAP`), which `scripts/build-windows.sh` builds. Not covered here.

On Linux and macOS the flags are the same. Set `SPYTIFY_CONFIG` and `SPYTIFY_SOCKET` the same way. On Linux, `XDG_STATE_HOME` moves the log and the crash reports and `XDG_CONFIG_HOME` moves the `.env`. On macOS they stay in `~/Library/Application Support`.

## The window app

The app needs cgo. On Windows, use the MinGW-w64 GCC of [MSYS2](https://www.msys2.org) (`C:\msys64`), about 470 MiB once installed:

```powershell
C:\msys64\usr\bin\bash.exe -lc 'pacman -Syu --noconfirm'   # twice when it first updates MSYS2 itself
C:\msys64\usr\bin\bash.exe -lc 'pacman -S --needed --noconfirm mingw-w64-x86_64-gcc'
$env:Path = "C:\msys64\mingw64\bin;$env:Path"
$env:CGO_ENABLED = '1'
go build -o bin/ ./cmd/spytify-ui      # bin\spytify-ui.exe, about 4 minutes the first time
```

Run it against the recorder above, in a third window, with the same four variables plus the player's name. Then it joins that recorder instead of starting one, and keeps its own preferences under `LOCALAPPDATA` too:

```powershell
$dev = "$env:TEMP\spytify-dev"
$env:SPYTIFY_CONFIG = "$dev\config.toml"
$env:SPYTIFY_SOCKET = "$dev\spytify.sock"
$env:LOCALAPPDATA   = "$dev\local"
$env:APPDATA        = "$dev\roaming"
$env:SPYTIFY_TARGET_PROCESS = 'fakeplayer'
.\bin\spytify-ui.exe
```

The window shows "fakeplayer is running" and follows, track by track, the session that `spytify-cli start` begins. This build is for local runs only. It links `opengl32.dll` and keeps its symbol table and cgo's export table, which the shipped `Spytify.exe` does not have: that one comes from `scripts/build-windows.sh`, cross-compiled from Linux or macOS ([CONTRIBUTING.md](CONTRIBUTING.md#build)).

## Test

On Linux and macOS, as CI's `unit` job: `go test -race -timeout 40m ./...`. Under `-race`, `internal/ui` alone takes 7 to 10 minutes, and 16 to 19 on CI's macOS runner.

On Windows with no C compiler, as CI's `windows` job (all but the window app). This takes about 2 minutes:

```powershell
$env:CGO_ENABLED = '0'
$pkgs = go list -e ./... | Where-Object { $_ -notmatch '/internal/ui$|/cmd/spytify-ui$' }
go vet $pkgs
go test -count=1 $pkgs
```

`-e` keeps `go list` quiet about the window app, which cannot build without cgo. The tests run the ffmpeg on `PATH`, and some read files with ffprobe. CI puts the shipped, smaller `ffmpeg.exe` first: a test that needs an ffmpeg component the shipped build leaves out passes with a full ffmpeg and fails there.

**A pull request against `main`.** Run the same tests on `main` alone, then on `main` with the pull request merged, in a throwaway worktree:

```powershell
$n = 123   # the pull request
git fetch origin main "pull/$n/head:pr-$n"
git worktree add --detach "$env:TEMP\spytify-pr-$n" origin/main
Push-Location "$env:TEMP\spytify-pr-$n"
$env:CGO_ENABLED = '0'
$pkgs = go list -e ./... | Where-Object { $_ -notmatch '/internal/ui$|/cmd/spytify-ui$' }
go test -count=1 $pkgs > "$env:TEMP\pr-$n-main.txt"
git merge --no-edit "pr-$n"
$pkgs = go list -e ./... | Where-Object { $_ -notmatch '/internal/ui$|/cmd/spytify-ui$' }
go test -count=1 $pkgs > "$env:TEMP\pr-$n-merged.txt"
Select-String '^(FAIL|--- FAIL|ok|panic)' "$env:TEMP\pr-$n-main.txt", "$env:TEMP\pr-$n-merged.txt"
Pop-Location
git worktree remove --force "$env:TEMP\spytify-pr-$n"
git branch -D "pr-$n"
```

A fix's test fails in `pr-<n>-main.txt` and passes in `pr-<n>-merged.txt`, and nothing else changes. Compile errors print to the console rather than to the files.

**Formatting on Windows.** Git for Windows checks files out with CRLF line endings (`core.autocrlf=true` in its system `gitconfig`), so `gofmt -l .` lists every Go file. Commits are stored with LF. Check the committed versions instead, in Git Bash:

```sh
for f in $(git diff --name-only --diff-filter=d origin/main... -- '*.go'); do git show "HEAD:$f" | gofmt -l | sed "s|<standard input>|$f|"; done
```

It prints nothing when every changed file is formatted.

CI ([`.github/workflows/ci.yml`](.github/workflows/ci.yml)) runs nothing for a change to Markdown files alone.

Other tests: the scenarios are `go test -run TestScenarios ./internal/core` (`SPYTIFY_KEEP_OUTPUT=<dir>` keeps their files), and [CONTRIBUTING.md](CONTRIBUTING.md#tests) lists PipeWire, macOS capture, AppleScript, Sentry and real-player tests. On Windows, `gh` may not be on Git Bash's `PATH`: call `C:\Program Files\GitHub CLI\gh.exe`.
