[![Spytify](assets/logo-wordmark.png)](https://spytify.github.io/spytify/v2/overview.html)

[![Build](https://github.com/spytify/spytify/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/spytify/spytify/actions/workflows/ci.yml?query=branch%3Amain)
[![Tests](https://img.shields.io/endpoint?url=https%3A%2F%2Fraw.githubusercontent.com%2Fspytify%2Fspytify%2Fbadges%2Ftests.json)](https://github.com/spytify/spytify/actions/workflows/ci.yml?query=branch%3Amain)
[![Latest release](https://img.shields.io/github/v/release/spytify/spytify?include_prereleases&label=version)](https://github.com/spytify/spytify/releases)
[![Downloads](https://img.shields.io/github/downloads/spytify/spytify/total.svg?color=yellow&label=downloads)](https://github.com/spytify/spytify/releases)
[![Sub Reddit](https://img.shields.io/reddit/subreddit-subscribers/spytify.svg?label=r%2Fspytify)](https://www.reddit.com/r/spytify)
[![Donate](https://img.shields.io/badge/support-donate-ff69b4)](https://spytify.github.io/spytify/v2/donate.html)

**Records an application's audio, splits it into tracks and tags them.**

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/recording-dark.png">
  <img alt="Spytify recording a session in FLAC: the current track on its cover's colours at 1:33 of 3:10 with its L and R level, three files saved and one skipped as already recorded" src="assets/recording-light.png">
</picture>

Spytify records the sound one application plays, nothing else, and saves each track as its own file, cut at the right sample and tagged with the title, artist, album and cover the application reports. It runs on Linux, macOS 14.2 or later and Windows 10 version 2004 or later.

**[Download](https://github.com/spytify/spytify/releases)** · [Install](https://spytify.github.io/spytify/v2/install.html) · [Documentation](https://spytify.github.io/spytify/v2/overview.html) · [FAQ](https://spytify.github.io/spytify/v2/faq.html)

## A recorder, not a downloader

Spytify records what your computer already plays, like Audio Hijack or OBS. It downloads nothing, emulates no streaming protocol and circumvents no DRM.

Stream downloaders pull files through a service's own protocol; those are what services go after with legal action. Recording can break a service's terms, and what the service may do then is close your account. It is rare and has never happened to the maintainer, but use a separate free account. This is not legal advice: see [Legal](https://spytify.github.io/spytify/v2/legal.html).

## Privacy

Spytify's bug tracker, Sentry, is on by default. Untick it at the first launch or in Settings > Privacy, and nothing is sent at all.

- **Sent:** crashes, errors with a picture of the window, and recording counts, with the system, the version and the country: what it takes to fix a bug and to know where it happened.
- **Never kept:** your computer's name, your user name, your home folder, your IP address or any MAC address. Sentry reads the country from the IP address, then drops it.
- Your computer is known only by a code made from its machine ID, for Spytify alone.

Everything the bug tracker sends: [PRIVACY.md](PRIVACY.md).

## Run from source

Go 1.26 or later and ffmpeg on `PATH`: no player and no C compiler. `spytifyd --fake` plays a scripted player from [`testdata/timelines`](testdata/timelines) inside the recorder. On Windows, in PowerShell, from the repository:

```powershell
$env:CGO_ENABLED = '0'
go build -o bin/ ./cmd/spytifyd ./cmd/spytify-cli
$dev = "$env:TEMP\spytify-dev"
$env:SPYTIFY_CONFIG = "$dev\config.toml"; $env:SPYTIFY_SOCKET = "$dev\spytify.sock"
$env:LOCALAPPDATA = "$dev\local"; $env:APPDATA = "$dev\roaming"
.\bin\spytifyd.exe --fake testdata\timelines\basic.json --fake-realtime --set "output.dir=$dev\out"
```

The four variables keep the run's settings, socket, log and crash reports in `%TEMP%\spytify-dev`, away from an installed Spytify's. In a second window:

```powershell
$env:SPYTIFY_SOCKET = "$env:TEMP\spytify-dev\spytify.sock"
.\bin\spytify-cli.exe start      # three tagged MP3 files in %TEMP%\spytify-dev\out within 20 s
.\bin\spytify-cli.exe events     # every event, as JSON lines
.\bin\spytify-cli.exe shutdown
```

On Linux and macOS, build with `CGO_ENABLED=0 go build -o bin/ ./cmd/spytifyd ./cmd/spytify-cli` and run `bin/spytifyd` and `bin/spytify-cli` with the same flags. There, `SPYTIFY_CONFIG` and `SPYTIFY_SOCKET` move the settings and the socket. [CLAUDE.md](CLAUDE.md) goes on to the window app and to the tests on Windows.

## Build and contribute

Building from source, the architecture, the tests and releases: see [CONTRIBUTING.md](CONTRIBUTING.md). The repository's rules for a change are in [CLAUDE.md](CLAUDE.md).

## License

MIT, see [LICENSE](LICENSE).
