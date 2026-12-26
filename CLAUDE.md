# CLAUDE.md

Spytify records the sound one application plays and saves each track as a tagged file. Go, one module.

- `cmd/spytifyd`: the recorder. It captures, cuts, encodes and tags, and answers clients on a local socket (newline-delimited JSON-RPC, [`pkg/proto`](pkg/proto)).
- `cmd/spytify-cli` and `cmd/spytify-ui` (the window app, `Spytify.exe` once shipped, built with [Fyne](https://fyne.io)) are clients of that socket.
- `spytifyd --fake <timeline>` plays a scripted player inside the recorder: [`testdata/timelines`](testdata/timelines), [`internal/fake`](internal/fake). Only a build without `-tags release` has it, such as a plain `go build` and the tests' builds. `scripts/build-*.sh`, and so CI's artifacts and the releases, build with the tag, and fail on a program that holds `internal/fake`. `cmd/fakeplayer` plays one as a process of its own: through PipeWire and MPRIS on Linux, through WASAPI and a media session on Windows.
- Settings are rows of [`internal/settings/table.go`](internal/settings/table.go). [CONTRIBUTING.md](CONTRIBUTING.md) has the architecture, the platforms' builds and the releases.

## Rules

- **Never write the recorded application's name** in a tracked file, a commit, a pull request or a GitHub comment: write "the player". The code never names it either; builds take it from the `SPYTIFY_DEFAULT_PROCESS` build variable.
- **A bug is fixed only once its cause is proven**: reproduced locally, with a test that fails on `main` and passes with the fix. Without that proof, say it is a hypothesis, or add logging to get it.
- **One pull request per fix or topic.**
- **Nothing an antivirus or an EDR could take for malware.** No new or unusual child process, no injection, no hooks, no PowerShell started by the program, nothing written to Startup, the Run keys or system folders, no downloading or running binaries, no new executable, no packing. Recent pull requests took such patterns out (#793, #798, #824, #827, #830), and `checkexe` guards the Windows binaries ([CONTRIBUTING.md](CONTRIBUTING.md#build)). When in doubt, do not do it: ask.
- Commits carry no `Co-Authored-By` or `Claude-Session` trailer. Pull requests carry no "Generated with" line and no signature.
- GitHub text is in English. A pull request's title is one sentence that says what works now, as in `git log`.
- A change to what the bug tracker sends (`internal/telemetry`) updates [PRIVACY.md](PRIVACY.md) in the same pull request. A change to the settings table runs `go generate ./internal/settings`; a change to the protocol runs `go generate ./pkg/proto`.

## Build and run

[CONTRIBUTING.md](CONTRIBUTING.md#run-from-source) has the recipe: `spytifyd` and `spytify-cli` built without cgo, the recorder with the fake player kept apart from an installed Spytify, its client in a second window, and the window app built on Windows with MSYS2's MinGW-w64 GCC ([Build](CONTRIBUTING.md#build)) and joined to that recorder. Run its commands as written; what follows is what it leaves out.

- A plain `go build` is version `v0.0.0-dev`, a development build. It names no default player and has no bug tracker project, so it sends nothing to Sentry unless `SPYTIFY_SENTRY_DSN` is set. Unlike a release, it also reads a `.env` next to the binary and in the working folder: one left in the repository applies to every run from there. `bin/` is ignored by git.
- An installed Spytify's recorder can run at the same time: it has its own socket.
- No flag sets a log level: every line, debug included, is logged. `--events <file>` appends every event to a JSON-lines file. `--listen 127.0.0.1:7811` also serves the protocol on TCP, for `spytify-cli --socket tcp://127.0.0.1:7811`. `spytify-cli info` gives the startup checks (fake player, ffmpeg, encoder, output folder), `status` the session, and `tail -f` the log alone.
- `settings.json` adds a cover, accents, a name too long for the disk and an ad that is skipped. Every file of `testdata\timelines` plays the same way: gapless albums, ads, a pause, seeks, a sample-rate change.
- Started again, the same timeline records nothing: each track is skipped as already recorded (`recorder.duplicates=skip`, the list is in `out\.spytify\recorded.jsonl`). Delete the output folder or set `recorder.duplicates=overwrite`.
- `--set key=value` holds for that run only. `spytify-cli set encode.format=flac` saves to `SPYTIFY_CONFIG`.
- Without `--fake-realtime`, a session takes well under a second. `spytifyd --once --fake <timeline> --set "output.dir=..."` records one session with no socket and exits.
- `spytify-cli: cannot reach spytifyd at …: connect: A socket operation encountered a dead network.` is how Windows says no recorder listens on that path. Either the recorder is not running yet, or the two windows have different `SPYTIFY_SOCKET` values.
- `cmd/fakeplayer` on Windows plays to the default output unless `--device` names another: give it `--device "CABLE Input"` (VB-Cable) so that nobody hears it. A recorder started without `--fake`, with `SPYTIFY_TARGET_PROCESS=fakeplayer` and the capture helper, records its tracks ([Tests](CONTRIBUTING.md#tests)). Its media session is in Windows' media flyout while it runs, and may take the keyboard's media keys. It is never built into the download: `checkexe -folder` fails `scripts/build-windows.sh` on any program but the shipped ones.
- MSYS2's GCC takes about 470 MiB once installed. The first build of the app takes about 4 minutes. Its window shows "fakeplayer is running" and follows, track by track, the session that `spytify-cli start` begins.
- Delve is not needed. If it is installed, `dlv debug ./cmd/spytifyd -- --fake testdata\timelines\basic.json --fake-realtime` should work as for any Go program (not tried).
- Recording a real player on Windows needs the capture helper `spytify-tap.exe` (`SPYTIFY_TAP`), which `scripts/build-windows.sh` builds. Not covered here.

## Test

On Linux and macOS, as CI's `unit` job: `go test -race -timeout 40m ./...`. Under `-race`, `internal/ui` alone takes 7 to 10 minutes, and 16 to 19 on CI's macOS runner.

On Windows with no C compiler, as the first test step of CI's `windows` job (all but the window app). This takes about 2 minutes:

```powershell
$env:CGO_ENABLED = '0'
$pkgs = go list -e ./... | Where-Object { $_ -notmatch '/internal/ui$|/cmd/spytify-ui$' }
go vet $pkgs
go test -count=1 $pkgs
```

`-e` keeps `go list` quiet about the window app, which cannot build without cgo. The tests run the ffmpeg on `PATH`, and some read files with ffprobe. CI puts the shipped, smaller `ffmpeg.exe` first: a test that needs an ffmpeg component the shipped build leaves out passes with a full ffmpeg and fails there.

CI's `windows` job also runs the window app's tests, with cgo and the runner's MinGW-w64 GCC, and `internal/meta` under `-race`. The pull request recipe below leaves them out: run them in both of its passes, with MSYS2's GCC ([Build](CONTRIBUTING.md#build)). As for the other packages, CI puts the shipped `ffmpeg.exe` first. The first build takes about 5 minutes; after it, they take about a minute on a machine doing nothing else:

```powershell
$env:Path = "C:\msys64\mingw64\bin;$env:Path"
$env:CGO_ENABLED = '1'
go vet ./internal/ui ./cmd/spytify-ui
go test -count=1 ./internal/ui
go test -race -count=1 ./internal/meta
```

They open no window or message box, and leave the settings of an installed Spytify alone. Tests replace `NoWindow`'s message box (`tellings`): one that reaches it panics instead of waiting for OK. Leave `CI` and `SPYTIFY_REAL_OPEN` unset: with either one, tests of the other packages (`internal/osopen`, `internal/ui/toast`, `test/windows`) open Notepad, Explorer, a toast or a console window on your desktop.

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
