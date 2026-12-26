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

**[Download](https://github.com/spytify/spytify/releases)** · [Install](https://spytify.github.io/spytify/v2/install.html) · [Documentation](https://spytify.github.io/spytify/v2/overview.html) · [FAQ](https://spytify.github.io/spytify/v2/faq.html) · [Uninstall](#uninstall) · [Code signing policy](#code-signing-policy)

## A recorder, not a downloader

Spytify records what your computer already plays, like Audio Hijack or OBS. It downloads nothing, emulates no streaming protocol and circumvents no DRM.

Stream downloaders pull files through a service's own protocol; those are what services go after with legal action. Recording can break a service's terms, and what the service may do then is close your account. It is rare and has never happened to the maintainer, but use a separate free account. This is not legal advice: see [Legal](https://spytify.github.io/spytify/v2/legal.html).

## Privacy

Spytify's bug tracker, Sentry, is on by default. Untick it at the first launch or in Settings > Privacy, and nothing is sent at all.

- **Sent:** crashes, errors with a picture of the window, and recording counts, with the system, the version and the country: what it takes to fix a bug and to know where it happened.
- **Never kept:** your computer's name, your user name, your home folder, your IP address or any MAC address. Sentry reads the country from the IP address, then drops it.
- Your computer is known only by a code made from its machine ID, for Spytify alone.

Everything the bug tracker sends: [PRIVACY.md](PRIVACY.md).

## Code signing policy

Free code signing provided by [SignPath.io](https://about.signpath.io), certificate by [SignPath Foundation](https://signpath.org).

The release workflow builds the Windows download on GitHub's own runners, from this repository. SignPath signs `Spytify.exe`, `spytifyd.exe`, `spytify-cli.exe` and `spytify-tap.exe` once an approver has approved the release. `ffmpeg.exe` and the DLLs in the `opengl` folder come from other projects and are not signed: FFmpeg and LAME, built from their sources by the same workflow, and Mesa, as [pal1000/mesa-dist-win](https://github.com/pal1000/mesa-dist-win) builds it. Each release's notes say whether its files are signed.

- **Committers and reviewers:** [jwallet](https://github.com/jwallet), the [spytify organization](https://github.com/orgs/spytify/people)'s only member. A change from anyone else comes as a pull request, which a committer reviews before merging it.
- **Approvers:** [jwallet](https://github.com/jwallet), who approves each release's signing request in SignPath, by hand.
- **Privacy:** see [PRIVACY.md](PRIVACY.md). Spytify sends crash reports and statistics to its developers through [Sentry](https://sentry.io), in the United States, unless you turn the bug tracker off at the first launch or in Settings > Privacy. It also asks GitHub (`api.github.com`) for new versions, which **Check for updates** in Settings turns off, and downloads covers from the addresses the player gives.

## Uninstall

Quit Spytify first: close its window, or choose Quit in its tray menu. The recorder stops with it. Then delete the program and, to leave nothing behind, its settings, logs and caches. Your recordings stay in the output folder, `~/Spytify` by default. Its hidden `.spytify` folder holds the list of tracks already recorded and any unfinished recording; delete it too if you are done with them.

- **Windows:** delete the folder you unzipped Spytify into. Then delete:
  - `%APPDATA%\spytify` (settings);
  - `%APPDATA%\fyne\org.spytify.ui` (the window's preferences);
  - `%LOCALAPPDATA%\Spytify` (logs, crash logs, the Library's covers);
  - `%LOCALAPPDATA%\fyne\org.spytify.ui` (the notifications' icon).
- **macOS:** if you ran `spytify-cli service install`, run `/Applications/Spytify.app/Contents/MacOS/spytify-cli service uninstall` first. Move Spytify from Applications to the Bin, then delete:
  - `~/Library/Application Support/Spytify` (settings, logs, crash logs);
  - `~/Library/Preferences/fyne/org.spytify.ui` (the window's preferences);
  - `~/Library/Caches/spytify` (the Library's covers).

  Spytify stays listed in System Settings > Privacy & Security > Screen & System Audio Recording until you remove it there.
- **Linux:** if you ran `spytify-cli service install`, run `spytify-cli service uninstall` first. Remove the package (`sudo apt remove spytify` or `sudo dnf remove spytify`), or delete the folder you extracted the tarball into. Then delete:
  - `~/.config/spytify` (settings);
  - `~/.config/fyne/org.spytify.ui` (the window's preferences);
  - `~/.local/state/spytify` (logs, crash logs);
  - `~/.cache/spytify` (the Library's covers).

## Build and contribute

Building from source, the architecture, the tests and releases: see [CONTRIBUTING.md](CONTRIBUTING.md).

## License

MIT, see [LICENSE](LICENSE).
