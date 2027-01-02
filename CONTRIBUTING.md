# Contributing

Issues and pull requests are welcome. Run `gofmt` and `go test -race -timeout 20m ./...` before you push: CI runs the tests with `-race`, builds every platform, runs the PipeWire scenarios, and runs the tests and the shipped executables on Windows.

A change to what the bug tracker sends or scrubs (`internal/telemetry`) updates [PRIVACY.md](PRIVACY.md) in the same pull request.

What the app does and how to use it is on the [site](https://spytify.github.io/spytify/v2/overview.html); this page is about the code.

## How it works

```text
Spytify app ─┐                ┌── capture ◀── the application's own audio stream
spytify-cli ─┴─ JSON-RPC ──▶ spytifyd ◀── now playing ◀── the application's media interface
                                  └──▶ ffmpeg ──▶ tagged files
```

- **Two processes.** `spytifyd` captures, splits, encodes and tags, and keeps recording with no window open. The desktop app ([Fyne](https://fyne.io)) and `spytify-cli` are clients over a local socket.
- **Capture of one process.** Linux: its PipeWire stream, found with `pw-dump`, recorded with `pw-record` (PulseAudio: `parec --monitor-stream`). macOS: `spytify-tap`, a Swift helper using a Core Audio process tap. Windows: `spytify-tap.exe`, a C++ helper using WASAPI process loopback on the process tree.
- **Now playing.** MPRIS on Linux, the application's AppleScript interface on macOS, the Windows media session on Windows. Nothing is looked up on the web.
- **Cuts.** A track change notification is only roughly on time. The track length gives the expected end, and the quietest 20 ms around it gives the sample.
- **Finishing.** Each track goes to a temporary WAV, is checked, trimmed, normalised, encoded to `<name>.part`, tagged, then renamed, so a half-written file never has the final name.

## Build

Go 1.26 or later.

```sh
go build -o bin/ ./cmd/spytifyd ./cmd/spytify-cli ./cmd/spytify-ui   # Linux
scripts/build-linux.sh                                               # Linux packages: dist/*.tar.gz, .deb, .rpm
scripts/build-macos.sh                                               # macOS: bin/Spytify.app, with ffmpeg, and the command-line tools
scripts/build-windows.sh                                             # Windows, cross-compiled: bin/windows/*.exe, ffmpeg.exe and Mesa's OpenGL
```

- `spytifyd` and `spytify-cli` are pure Go (`CGO_ENABLED=0` works). The desktop app needs cgo:
  - Linux: `gcc`, `libgl1-mesa-dev`, `xorg-dev`, `libwayland-dev`, `libxkbcommon-dev`, `wayland-protocols` (Debian names).
  - macOS: the Xcode command line tools, which also build `spytify-tap`.
  - Windows: MinGW-w64 (`x86_64-w64-mingw32-gcc`, `-g++` and `-windres`), from Linux or macOS; it also builds `spytify-tap.exe` and puts the icon and version information in `Spytify.exe` ([`windows/spytify.rc`](windows/spytify.rc)). 7-Zip (`7z` or `7zz`) unpacks Mesa into `opengl\`: with no graphics driver offering OpenGL, the app draws its window with Mesa's, in software. For that, `Spytify.exe` must not link `opengl32.dll`, which go-gl/gl does: the script builds it with a copy of go-gl/gl whose loader is [`windows/go-gl-procaddr.go.in`](windows/go-gl-procaddr.go.in), and `checkexe` fails the build otherwise. A plain `go build` of the app links it, and draws without Mesa. `checkexe` also fails it when a binary carries data past its last section, as an unstripped link leaves its symbol table, or an export table, which cgo gives `Spytify.exe` for go-gl/glfw's callbacks and the script clears with `noexports`: antivirus engines take them for a hidden payload and a loader's entry points.
  - On Windows itself, [MSYS2](https://www.msys2.org)'s MinGW-w64 GCC builds the app for a local run, in PowerShell:

    ```powershell
    C:\msys64\usr\bin\bash.exe -lc 'pacman -Syu --noconfirm'   # again when it first updates MSYS2 itself
    C:\msys64\usr\bin\bash.exe -lc 'pacman -S --needed --noconfirm mingw-w64-x86_64-gcc'
    $env:Path = "C:\msys64\mingw64\bin;$env:Path"
    $env:CGO_ENABLED = '1'
    go build -o bin/ ./cmd/spytify-ui
    ```

    That `bin\spytify-ui.exe` is a plain `go build`: no icon or version information, no Mesa, and the symbol and export tables `checkexe` refuses. It is not one to ship.

    `scripts/build-windows.sh` builds the four programs of the download there too, in Git Bash with MSYS2's MinGW-w64 first on `PATH` (`export PATH="/c/msys64/mingw64/bin:$PATH"`), with the version information and manifests of a build on Linux; the icon's images are the same only with the same Go version. ffmpeg also needs `make` and `nasm`, and Mesa 7-Zip, which that MSYS2 does not have: `SPYTIFY_NO_FFMPEG=1 SPYTIFY_NO_MESA=1` leaves them out. [`.gitattributes`](.gitattributes) gives the files the build carries as they are LF line endings; a checkout older than that rule keeps CRLF ones until they are checked out again: `rm windows/*.manifest windows/mesa-LICENSES.txt && git checkout -- windows`.
  - The ffmpeg of the Windows zip and of the macOS app is built from source by [`scripts/build-ffmpeg.sh`](scripts/build-ffmpeg.sh) (it needs `make` and `nasm`; on a Mac, `brew install nasm`), with only the encoders, filters and formats Spytify runs. The Mac's is universal and runs from macOS 14.2, as the app. `SPYTIFY_NO_FFMPEG=1` leaves it out of either build. Code that runs ffmpeg for something new adds the component to the script's list, with a test that runs it, and runs the tests with that build: the script says how.
- The scripts build every program with `-tags release`, which leaves out what only the tests and a [run from source](#run-from-source) use: `spytifyd --fake` and its scripted player, [`internal/fake`](internal/fake). A plain `go build` keeps them. `checkexe`, and the macOS and Linux scripts, fail the build when a program holds `internal/fake`.
- What the app needs at run time (ffmpeg, PipeWire, the macOS permissions) is on the [Install](https://spytify.github.io/spytify/v2/install.html) page.
- The macOS app is ad-hoc signed: macOS asks for its permissions again after every rebuild, and another Mac refuses it until it is signed and notarised.

Build variables, read from the environment or an untracked `build.env`; CI takes them from repository variables:

| Variable | What it does | Without it |
| --- | --- | --- |
| `SPYTIFY_DEFAULT_PROCESS` | the application recorded by default: its bare name, matching `Name.app`, `Name.exe` or `name` | no default: choose it in Settings > App > Advanced > Player, or set `SPYTIFY_TARGET_PROCESS` |
| `SPYTIFY_SENTRY_DSN` | the Sentry project of the [bug tracker](PRIVACY.md) | nothing is sent and the switch is hidden; a crash shows a dialog to report by hand |

A version with `dev` or `+` in it, such as CI's, reports as the `development` environment. Run-time variables (`SPYTIFY_TARGET_*`, `SPYTIFY_FFMPEG`, `SPYTIFY_SOCKET`…) are on the [Advanced](https://spytify.github.io/spytify/v2/advanced.html#configuration) page.

### Run from source

`spytifyd --fake` plays a timeline of [`testdata/timelines`](testdata/timelines) through a scripted player inside the recorder, so a build from source runs with no player and no C compiler, only ffmpeg on `PATH`. Only a build from source has it: the scripts of [Build](#build) leave it out with `-tags release`, and their `spytifyd`, as in a release or a CI run's artifacts, answers `--fake` with `flag provided but not defined: -fake`. On Windows, in PowerShell, from the repository:

```powershell
$env:CGO_ENABLED = '0'
go build -o bin/ ./cmd/spytifyd ./cmd/spytify-cli
$dev = "$env:TEMP\spytify-dev"
$env:SPYTIFY_CONFIG = "$dev\config.toml"; $env:SPYTIFY_SOCKET = "$dev\spytify.sock"
$env:LOCALAPPDATA = "$dev\local"; $env:APPDATA = "$dev\roaming"; $env:USERPROFILE = "$dev\home"
.\bin\spytifyd.exe --fake testdata\timelines\basic.json --fake-realtime --set "output.dir=$dev\out"
```

The five variables keep the run apart from an installed Spytify. `SPYTIFY_CONFIG` and `SPYTIFY_SOCKET` move the settings and the socket. `LOCALAPPDATA` moves the log, the crash reports and the session marker, which an installed app would take for its own. `APPDATA` moves the `.env`. `USERPROFILE` moves the window app's preferences, which Fyne keeps in `%USERPROFILE%\AppData\Roaming\fyne`, not under `APPDATA`: without it, the app reads an installed Spytify's and writes them back when it quits. They last as long as the window. Build before setting them, as `go` keeps its build cache under `LOCALAPPDATA` and, unless `GOPATH` is set, its modules under `USERPROFILE`. The log, debug lines included, goes to the console and to `%TEMP%\spytify-dev\local\Spytify\spytifyd.log`. In a second window:

```powershell
$env:SPYTIFY_SOCKET = "$env:TEMP\spytify-dev\spytify.sock"
.\bin\spytify-cli.exe start      # three tagged MP3 files in %TEMP%\spytify-dev\out within 20 s
.\bin\spytify-cli.exe events     # every event, as JSON lines
.\bin\spytify-cli.exe shutdown
```

The app, built as above, joins that recorder from a third window. Set the same five variables, then:

```powershell
$env:SPYTIFY_TARGET_PROCESS = 'fakeplayer'
.\bin\spytify-ui.exe
```

On Linux and macOS, the recorder and the client take the same flags. There, `SPYTIFY_CONFIG` and `SPYTIFY_SOCKET` move the settings and the socket. On Linux, `XDG_STATE_HOME` moves the log and the crash reports and `XDG_CONFIG_HOME` moves the `.env`.

## Settings

Every setting is a row of [`internal/settings/table.go`](internal/settings/table.go). Code reads one through its generated `settings.Key`, such as `v.Bool(settings.RecorderTrimSilence)`, never through a string, so a misspelt or removed setting does not build. A change to the table runs `go generate ./internal/settings` too; CI checks it did.

## Protocol

Clients speak newline-delimited JSON-RPC 2.0 on the socket, or on TCP with `spytifyd --listen 127.0.0.1:7811`. Actions are requests; events are notifications sent to every client. Go clients import `github.com/spytify/spytify/pkg/proto`; others use [`pkg/proto/schema.json`](pkg/proto/schema.json), generated from the same types (`go generate ./pkg/proto`). The [Advanced](https://spytify.github.io/spytify/v2/advanced.html#protocol) page lists every method and event.

## Tests

```sh
go test -race -timeout 20m ./...    # unit tests, the fake-player scenarios, the CLI end to end
```

`internal/ui` takes 7 to 10 minutes under `-race`, and `go test` stops a package at 10 by default: give it 20, as CI does.

- **Scenarios.** [`testdata/timelines`](testdata/timelines) drive the real core with a scripted player: notifications from 300 ms early to 800 ms late, gapless albums, ads, a sample-rate change, a pause, duplicates, skips, seeks. Each file must match its source by cross-correlation: peak within 2 ms of zero, residual under −50 dBFS. A timeline's `"media_session"` block has the scripted player tell a media session as the player does on Windows, which the recorder reads through the poller and tracker of its Windows watch, on every OS. An item's `stall_ms` holds the player that long at the item's start, saying it plays, with no sound: [`stalled-ad.json`](testdata/timelines/stalled-ad.json) stands 92 s at an ad, as the player did. The block's `"video": true` plays the player's video mode, a setting of its own: an item's `video` (its title, album, cover, length and `intro_ms`) plays in its place, its track maybe named first, its sound the video's, and none until the video starts (`video_start_ms`), as the player did on 2027-01-01. [`video.json`](testdata/timelines/video.json) plays two videos with the covers the player gave for them, stand-ins of the same shapes: a 16:9 frame letterboxed in a 300 × 300 square, and one squeezed into it, round things drawn tall. A timeline's `takes` is how many takes the session must announce. `spytifyd --fake <timeline>` plays one by hand ([Run from source](#run-from-source)).
- **Real PipeWire and MPRIS**, through `cmd/fakeplayer`; CI runs it in a container with no sound card:

  ```sh
  . scripts/pipewire-session.sh      # D-Bus, PipeWire, WirePlumber and a null sink
  go test -tags integration -v ./test/integration/
  ```

  On Windows, `cmd/fakeplayer` plays a timeline through WASAPI to an output. The capture helper records it by process loopback, and the Volume Mixer shows its slider. Its media session, under the app id `fakeplayer.exe`, says what it plays (title, artists, album, track number, cover, length and a dated position) and obeys play, pause, next, previous and a restart, as the recorder and `spytify-cli control` send them. It tells the session as the player does on the PC of the captures in [`internal/meta/testdata`](internal/meta/testdata) (`smtc-order-*.txt`): a pause at once, a resume 280 ms after the sound, a new item's timeline 150 ms before its title, its position every 4.5 s, playing or paused, and an item played again only with that report. A timeline's `"media_session"` block tells it as the player does elsewhere, with the fields of the in-recorder fake player (`report_every_ms`, `title_lag_ms`, `timeline_lag_ms`, `status_lag_ms`) and others of its own: `{"timeline_lag_ms": 3500, "status_lag_ms": 10000, "report_every_ms": 4500}` as on the PC of #963, `{"no_session": true}` with no media session (#960, #976), `{"app_id": " "}` under an app id that names no one (#965), `{"restart": "echo"}` for a restart told and not made. A block says the whole way: `{}` tells each change at once. [`mediasession.go`](internal/fake/mediasession.go) lists the fields. While its status is late, Windows drops a play or a pause that the status says is done already: a pause then a play from the recorder may leave it paused. A timeline's `"audio_output"` block makes it play with no output for a while, as with a headset that is unplugged (#802). `{"no_stream_until_ms": 13000}` opens no stream for its first 13 s of audio, lead-in included: it has no audio session, as the player had none at Record. `{"lost_at_ms": 4000, "then": "move", "gap_ms": 1500}` drops its stream, with what the stream held, at 4 s, and opens one again 1.5 s later. With `"then": "stop"` it opens none again, with `"then": "silence"` one that plays zeros, and with `"session_says": "paused"` its media session says paused meanwhile, playing otherwise. It only closes and opens its own stream: Windows tells of no device gone, the default output stays, no endpoint comes back with a new id, and its audio session stays listed, inactive, where a device that goes away takes it. [`outage.go`](cmd/fakeplayer/outage.go) lists the fields. Give it an output nobody listens to, such as VB-Cable's: by default it plays to the default output. The recorder is a plain one, started without `--fake`, with the variables of [Run from source](#run-from-source) and the capture helper, built here with MSYS2's GCC ([Build](#build)):

  ```powershell
  go build -o bin/ ./cmd/fakeplayer ./cmd/spytifyd ./cmd/spytify-cli
  C:\msys64\mingw64\bin\g++.exe -O2 -std=c++17 -static -municode -s -o bin\spytify-tap.exe windows\spytify-tap\main.cpp -lole32 -luuid
  $env:SPYTIFY_TARGET_PROCESS = 'fakeplayer'; $env:SPYTIFY_TAP = "$PWD\bin\spytify-tap.exe"   # with the variables of Run from source, in both windows
  .\bin\spytifyd.exe --set "output.dir=$env:TEMP\spytify-dev\out"
  .\bin\fakeplayer.exe --device "CABLE Input" testdata\timelines\basic.json   # in a second window, then spytify-cli start
  ```

  On every OS, with `--recorder` and the recorder's socket (`--recorder $env:SPYTIFY_SOCKET`), it sends a timeline's `actions`, which the scenario tests send to the recorder, as `spytify-cli control` does: each one when its moment of the stream is heard, so the command comes back through the player's media controls. Without `--recorder`, it prints each one it does not send. A timeline's `"player_actions"`, in the same form, are the user acting in the player's own window, which no one asked of it: `[{"at_ms": 12000, "cmd": "next"}]` skips to the next item from the player. Both count the lead-in as the timeline does, and a paused stream does not move: a moment after a pause comes that much later. [`actions.go`](cmd/fakeplayer/actions.go) has them.

  `SPYTIFY_FAKE_DEVICE="CABLE Input" go test ./cmd/fakeplayer` plays silence to that output and checks the player's audio session: none before its first stream, active while a stream plays, inactive once the output is lost. With `SPYTIFY_FAKE_SESSION=1`, it also publishes the media session for a few seconds, reads it back as the recorder does and presses its buttons: the keyboard's media keys may go to it meanwhile. CI's Windows runners list no media sessions.

  `SPYTIFY_FAKE_E2E=1 SPYTIFY_FAKE_DEVICE="CABLE Input" SPYTIFY_TAP=$PWD/bin/spytify-tap.exe go test ./test/fakeplayer` records it from end to end, through the capture helper and `spytifyd --once`, and checks what the recorder makes of each case today: no stream at Record, an output lost for a while or for good, actions through the recorder and in the player, a short track. It plays about 4 minutes to that output. [Its tests](test/fakeplayer/recording_windows_test.go) list the variables that keep the runs, check kept runs again, or record with another recorder, such as a release's.

  `TestUIStaysIdleWhileRecording`'s 12 % limit is for CI's runner. In a virtual machine on a busy host, such as podman's on a Mac, the app is charged the time the host takes back: the same app read 11 to 12 % with the Mac at its usual load, 18 to 65 % with its cores busy. There, compare two builds with `SPYTIFY_UI_BINARY`, in turn, rather than reading the limit.

- **macOS capture**, against what `afplay` plays. It needs the System Audio Recording permission, so not in CI: `go test -tags macos_capture -v ./test/macos/`.
- **AppleScript**, against FakePlayer ([`macos/fakeplayer`](macos/fakeplayer)), a scriptable app that plays a timeline: `scripts/build-fakeplayer-macos.sh && SPYTIFY_FAKE_APP=$PWD/bin/FakePlayer.app go test -run TestJXAWithTheFakePlayer -v ./internal/meta/`.
- **Sentry**, against a fake server ([`internal/telemetry/fakesentry`](internal/telemetry/fakesentry)): with the bug tracker off, nothing may reach it; with Sentry out of reach, every call must return. Against a real test project: `SPYTIFY_SENTRY_LIVE_DSN=<dsn> go test -run TestLiveSentry -v ./internal/telemetry/`.
- **The Windows desktop.** The tests that put something on the screen of whoever runs them (a file opened in Notepad, an Explorer window, a toast, a console window) run only on CI or with `SPYTIFY_REAL_OPEN=1`. Elsewhere, the toast is handed to a stand-in for Windows.
- **A real player.** `gate1` writes ten test tracks to play from the player's local files, then compares each recording with its track by the same rule:

  ```sh
  go run ./internal/tools/gate1 export -dir ~/Gate1   # then play them, recording to WAV or FLAC with normalize off
  go run ./internal/tools/gate1 check -dir ~/Gate1 -out ~/Spytify
  ```
- **The real player's media session.** A recording bug is proven on the real player, not on a fake one: the fake players tell their media session by a recipe (a title 150 ms late, a report every 4.5 s), and the player does things no recipe had, such as an ad renamed in place to the next track's title (#1132). On Windows, with `debug.media_session_capture` on (Settings, Advanced), the recorder writes each read of the player's media session that differs from the one before to `media-session.jsonl`, next to `spytifyd.log`: when the read answered, the status, the position and when the player dated it, the length, the title, artists, album and track number, or why the read gave nothing. Each cover it reads is a line with its size, and the picture is in `media-session-covers`. The file starts over at 16 MB, its lines kept in `media-session.1.jsonl`. Nothing sends it anywhere. Once a bug is proven, its regression test is a timeline made from that capture:

  ```sh
  go run ./internal/tools/sessiontimeline -capture media-session.jsonl -out testdata/timelines -name ad-renamed -from 2027-01-01T16:52:00-05:00 -to 2027-01-01T16:53:00-05:00 -standin-covers
  ```

  It writes `ad-renamed.json` and `ad-renamed.capture.jsonl`. The timeline's `"media_session": {"capture": …}` has the in-recorder fake player give the captured reads as they were, at the same times of the audio, in place of its own reports: the recorder reads them when the capture did. Its items are the audio the reads tell of: each item lasts from the start the player dated to the next item's start, an item renamed in place stays one item, one that began under the title before it takes the title that follows, and a pause or a seek is kept where the position says. The files hold no player name: the session's app is left out, and its name is "Player" wherever the player wrote it, as the artist of its ads. Every cover the capture kept goes with the timeline, and the replay shows each with the read that showed it, as a video's frame after its album cover. Each item's art is the first cover the player gave for it. Without `-standin-covers`, the real covers are copied, for a local proof only. A committed timeline takes stand-ins of the same size and format, grey but for the black bands of a frame letterboxed in a square, because a real cover is someone's artwork and an ad's shows the player's name. Write the items' kinds and the timeline's `expect` yourself. `cmd/fakeplayer` plays the items and ignores the capture: Windows dates what a session is told itself.

## Releases

Push a tag such as `2.0.0-alpha.1` (no `v`, like v1's tags), or run the **release** workflow from the Actions tab. It builds the Linux packages (amd64, arm64), the macOS disk image and the Windows zip, and drafts a GitHub release with their checksums; a manual run can publish it at once. A version with a `-` is a pre-release. Every CI run also keeps these builds on its summary page.

Signing turns on once the repository has the secrets, otherwise the files ship unsigned and the release notes say so:

- macOS, hardened runtime ([`scripts/sign-macos.sh`](scripts/sign-macos.sh)): `MACOS_CERT_P12` (a Developer ID Application certificate, base64), `MACOS_CERT_PASSWORD`, `MACOS_SIGN_IDENTITY`.
- macOS notarisation ([`scripts/notarize-macos.sh`](scripts/notarize-macos.sh)): `NOTARY_KEY` (an App Store Connect API key, base64), `NOTARY_KEY_ID`, `NOTARY_ISSUER`.
- Windows Authenticode through [SignPath](https://about.signpath.io), with the certificate of [SignPath Foundation](https://signpath.org), free for open source: the secret `SIGNPATH_API_TOKEN` (the API token of a SignPath user who may submit the project's signing requests) and the variables `SIGNPATH_ORGANIZATION_ID`, `SIGNPATH_PROJECT_SLUG`, `SIGNPATH_SIGNING_POLICY_SLUG` and `SIGNPATH_ARTIFACT_CONFIGURATION_SLUG` (Settings > Secrets and variables > Actions). With the secret but a variable missing, the job fails before it builds anything.
- Windows Authenticode with a certificate's `.pfx` ([`scripts/sign-windows.sh`](scripts/sign-windows.sh)), when there is no `SIGNPATH_API_TOKEN`: `WINDOWS_CERT_PFX` (base64), `WINDOWS_CERT_PASSWORD`. Since June 2023, a new code signing key is kept in hardware or a cloud HSM, so it no longer comes as a `.pfx`.

With SignPath, the **windows** job builds the folder as before, then uploads Spytify's own four programs as the run's `windows-unsigned` artifact. SignPath checks that this workflow built them on GitHub's runners, from this repository and a branch its signing policy allows. Then each release waits for an approver, jwallet, to approve its signing request by hand in SignPath: nothing is signed before that. The step waits up to an hour for it, then puts the signed programs in place of the unsigned ones. `checkexe -signed` checks them again: everything it checks in a build, and a signature at the end of each file. Only then are they zipped and checksummed. `ffmpeg.exe` and Mesa's DLLs are not signed: they are other projects' programs, which SignPath Foundation does not sign. Nor is `uninstall.cmd`, a batch file, which Authenticode cannot sign.

SignPath Foundation requires a code signing policy on the project's home page and on its download pages. It is [POLICY.md](POLICY.md), which the README links at its top. Every release's notes end their own part with a section of the same name, signed or not, that links it and says so when SignPath did not sign the release.

SignPath Foundation also requires uninstall instructions wherever the install instructions are. [UNINSTALL.md](UNINSTALL.md) ships in every download, with an uninstaller beside the programs: [`packaging/uninstall.cmd`](packaging/uninstall.cmd) in the Windows zip, [`packaging/uninstall.sh`](packaging/uninstall.sh) in the Linux tarball, the macOS disk image and the macOS command-line zip; the .deb and the .rpm install UNINSTALL.md in `/usr/share/doc/spytify`. Each removes only the folders the code uses, named in it, after asking: a folder Spytify starts to use goes into UNINSTALL.md and both uninstallers. They stop no process and run nothing but `launchctl` and `systemctl` to remove the login service, and never delete the program itself. `checkexe -folder` allows `uninstall.cmd` at the top of the Windows folder, and no other script.

[`windows/signpath-artifact-configuration.xml`](windows/signpath-artifact-configuration.xml) is the project's artifact configuration in SignPath. SignPath reads its own copy, so a change goes to both. It also has every signed program say it is Spytify, of the version the workflow passes, as the version resource of [`scripts/build-windows.sh`](scripts/build-windows.sh) does.

SignPath's signing policy lists the branches it signs from. A release run from the Actions tab on `main` is built from `main`; SignPath's documentation does not say whether it accepts a build started by a tag.

## Site

The site is built by GitHub Pages from the `gh-pages` branch. `v2/settings.md` and the protocol section come from the code: `go run ./internal/tools/gendocs -out <gh-pages checkout>`. The release workflow's **site** job fails when they differ from what gendocs writes for the release; the draft is made all the same.

The README's pictures, [`assets/recording-light.png`](assets/recording-light.png) and [`assets/recording-dark.png`](assets/recording-dark.png), come from the UI's test window, put in the macOS window of [`internal/ui/testdata/window`](internal/ui/testdata/window): `SPYTIFY_README_CAPTURE=1 go test -run TestTheReadmeCapture ./internal/ui/` draws them again. That window is an empty Spytify window of the same size, taken once on a Retina screen in each appearance, black inside and then white. The site's Overview loads them from `main`, so it shows the new ones once they are merged.
