# Code signing policy

Free code signing provided by [SignPath.io](https://about.signpath.io), certificate by [SignPath Foundation](https://signpath.org).

The release workflow builds the Windows download on GitHub's own runners, from this repository. SignPath signs `Spytify.exe`, `spytifyd.exe`, `spytify-cli.exe` and `spytify-tap.exe` once an approver has approved the release. `ffmpeg.exe` and the DLLs in the `opengl` folder come from other projects and are not signed: FFmpeg and LAME, built from their sources by the same workflow, and Mesa, as [pal1000/mesa-dist-win](https://github.com/pal1000/mesa-dist-win) builds it. Neither is `uninstall.cmd` ([UNINSTALL.md](UNINSTALL.md)), a batch file, which Authenticode cannot sign. Each release's notes say whether its files are signed.

- **Committers and reviewers:** [jwallet](https://github.com/jwallet), the [spytify organization](https://github.com/orgs/spytify/people)'s only member. A change from anyone else comes as a pull request, which a committer reviews before merging it.
- **Approvers:** [jwallet](https://github.com/jwallet), who approves each release's signing request in SignPath, by hand.
- **Privacy:** see [PRIVACY.md](PRIVACY.md). The window app, `Spytify.exe`, sends crash reports and statistics to its developers through [Sentry](https://sentry.io), in the United States. Its first launch says what it sends and shows the switch, which you can untick there or later in Settings > Privacy; nothing is sent before you close that dialog. The recorder, `spytifyd`, and `spytify-cli` send no report. The window app also asks GitHub (`api.github.com`) for new versions, which **Check for updates** in Settings turns off, and the window app and the recorder download covers from the addresses the player gives.
