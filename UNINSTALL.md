# Uninstall Spytify

Quit Spytify first: close its window, or choose Quit in its tray menu. The recorder stops with it.

## With the uninstaller

The Windows zip, the Linux tarball, the macOS disk image and the macOS command-line zip come with an uninstaller beside the programs. It asks before it removes anything. It removes Spytify's settings, the window's preferences, its logs, crash logs and caches. On Linux and macOS, it also stops and removes spytifyd's login service, if `spytify-cli service install` set one up. It leaves your recordings, and the program itself, which you remove afterwards:

- **Windows:** double-click `uninstall.cmd` in Spytify's folder. Then delete the folder.
- **macOS:** with the disk image open, run `sh /Volumes/Spytify/uninstall.sh` in Terminal, or `sh uninstall.sh` in the command-line zip's folder. Then move Spytify from Applications to the Bin.
- **Linux, from the tarball:** run `sh uninstall.sh` in the tarball's folder. Then delete the folder.
- **Linux, from a package:** the .deb and the .rpm have no uninstaller. Remove the package with `sudo apt remove spytify` or `sudo dnf remove spytify`. Then remove your own folders by hand, as below.

`sh uninstall.sh -y` does not ask first.

## By hand

- **Windows:** delete Spytify's folder. Then delete:
  - `%APPDATA%\spytify` (settings);
  - `%APPDATA%\fyne\org.spytify.ui` (the window's preferences);
  - `%LOCALAPPDATA%\Spytify` (logs, crash logs, the Library's covers);
  - `%LOCALAPPDATA%\fyne\org.spytify.ui` (the notifications' icon).
- **macOS:** if you ran `spytify-cli service install`, run `/Applications/Spytify.app/Contents/MacOS/spytify-cli service uninstall` first. Move Spytify from Applications to the Bin, then delete:
  - `~/Library/Application Support/Spytify` (settings, logs, crash logs), and `~/Library/Application Support/spytify` too on a case-sensitive disk;
  - `~/Library/Preferences/fyne/org.spytify.ui` (the window's preferences);
  - `~/Library/Caches/spytify` (the Library's covers).
- **Linux:** if you ran `spytify-cli service install`, run `spytify-cli service uninstall` first. Remove the package, or delete the tarball's folder, then delete:
  - `~/.config/spytify` (settings);
  - `~/.config/fyne/org.spytify.ui` (the window's preferences);
  - `~/.local/state/spytify` (logs, crash logs);
  - `~/.cache/spytify` (the Library's covers).

## What stays

Your recordings stay in the output folder, `~/Spytify` by default. Its hidden `.spytify` folder holds the list of tracks already recorded and any unfinished recording: delete it too if you are done with them.

On macOS, Spytify stays listed in System Settings > Privacy & Security > Screen & System Audio Recording until you remove it there.
