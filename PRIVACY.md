# Privacy

Spytify has one switch for what it sends its developers: the **Sentry bug tracker** (Settings > Privacy). It is on by default. At the first launch, the window says what it sends, links this page and shows the switch, where you can untick it: nothing is sent before you close that dialog. The window app alone has the bug tracker: the recorder, `spytifyd`, and `spytify-cli` send no report, whether the window app runs or not. Only official builds send anything: a build of your own has no bug tracker project (see `SPYTIFY_SENTRY_DSN` in [CONTRIBUTING.md](CONTRIBUTING.md#build)) and sends nothing.

## Never kept

Before a report leaves your computer, Spytify removes your computer's name, and turns your user name into `<user>`, your home folder into `~` and your output folder into `<output>` wherever they appear. On Windows, your home folder is found whether it is written with backslashes or slashes. The default output folder, `~/Spytify`, or `~/Music/Spytify` up to 2.0.0-alpha.7, names no one past your home folder: it stays as it is, your home folder as `~`.

In a picture of Spytify's window, a blur covers the output folder's field, and your user name, your home folder and your output folder in every text where they appear: the rest of the text shows. It also covers the name of the output device the player plays to, wherever the window shows it: in its bar while a session records, in the warnings that name it, and in Diagnostics' player output check, which is never sent. No picture is taken while the window is hidden in the tray, or while an error message or the folder picker is open.

On Sentry's side, the project is set to:

- keep no IP address: Sentry reads the country from it first;
- remove any IP address or MAC address found anywhere in a report;
- mask user names in file paths;
- run the default scrubbers.

Your computer is known only by a code made from its machine ID for Spytify alone: the same after a reinstall, and of no use to any other app. Spytify reads the machine ID only once the switch is on and its choice was shown, never before. Reports also carry the system, Spytify's version and the country. On macOS, they also carry the system's version and build, such as 15.1.1 (24B91), and the Mac's model and chip, such as Mac14,2 and Apple M2: the kind of Mac, never which one, with no names or folders. A crash carries the ones it ran on.

## Sent while the switch is on

- Crashes of Spytify and of the recorder, with their trace and the error lines printed with it, at the next launch, without asking. With a crash, how much memory, threads and handles Spytify used, how much of that memory it still held once it last freed what it no longer needed, how much memory your computer had left and, on Windows, how much space was left on the drive Windows is on, at most a minute before, how many tracks its list held, and the size of Spytify's window, the size it had before, when its size last changed and how many pixels per point the display draws it with (its scale), as numbers only, and where the program that crashed runs from (as below).
- Problems that are not crashes, such as no sound reaching the recorder, a file that could not be encoded, or no graphics driver to draw the window, with the steps and clicks that led there and a picture of Spytify's window. Each is counted; one computer in ten sends its details, once per version. When the recorder doesn't start, these details say whether it was found next to the app, whether it ran, how it stopped, the steps it said it was still in a few seconds in (such as reading the output folder), which of the download's other programs are next to the app when it is missing, and the last lines it wrote while starting, with no folder names. When the recorder hears nothing while the player plays, they say how long it has waited, whether any sound came earlier in the session, how often the recording helper restarted and how it stopped, the system's error when it could not start, and its last messages, with your output device's name and folders taken out: they say how the output connects (USB, Bluetooth, AirPlay…), and on Windows its kind (speakers, headphones, a display…), whether it is plugged in, and whether the player's sound reaches the recorder. When a track cannot be encoded, they say how long its file's path is, whether its folder is still there, where the output folder is (as below) and how much memory your computer had left, with no folder names; and, about the recording handed to the encoder, its size when Spytify read it and once the encoder failed, its length and format (sample rate, channels, bits), the part of it kept once silence was trimmed, how long passed between the read and the encoding, and the encoder's first lines, with your output folder, home folder and user name taken out. When a recording's temporary file is gone before it is saved, they say whether the file and its folder are still there, how many temporary recordings that folder holds and how many of them another recording session made, how long before the recording had ended, whether Keep anyway was saving it, whether the output folder was changed since the recording started, and where the output folder is (as below), with no folder names. When a recording cannot be written to the output folder, they say the error number, where the output folder is (as below), how long the player's last pause lasted and how long ago it ended, how long the recording's file had been open, and how long ago your computer woke from sleep, with no folder names.
- Each launch: whether the recorder got ready, how long it took, the names of the checks that fail, and whether the window is drawn in software for want of a graphics driver. When the recorder doesn't start: whether it was found next to the app, whether it ran, how long the window waited, whether it stopped and with what exit code, the system's error number when it could not run, whether its socket was there, the steps it said it was still in (as above) and, when it is missing, which of the download's other programs are next to the app, never a line it wrote.
- Each launch, where the output folder is, never its path: whether it is the default one, whether it exists, the error number when it cannot be written to, the kind of drive (fixed, removable or external, network, missing) and its file system, the cloud service that syncs it (OneDrive, Dropbox, Google Drive, iCloud, Nextcloud, pCloud, MEGA, Box or "other", never an account or a business's name), which of your folders it is in (Music, Documents…), and whether your Music folder is `~/Music` and which cloud syncs it.
- Each launch, and with a crash, where Spytify runs from, never its path: the kind of drive and its file system, the cloud service that syncs its folder (named as above), and which of your folders it is in (Downloads, Desktop…, or the temporary folder, where Windows unpacks a program started from inside its zip).
- How far a new install got, once each: launched, recorder ready, first recording, first sound, first saved track.
- How long saving a track takes, for one track in a hundred.
- Recording counts, for every track: saved (with its format), skipped (with the reason, such as an ad or a duplicate) or kept by hand after being cut short, how its start was found and how far from where the player said the track changed. These carry no name of a track, an artist or an album.
- **Send to the developers** (in Diagnostics, which Logs and the Record tab open, when a check fails): the checks that fail, with what they found (where the output folder is, as above; when only silence came while the player played, its status and volume, whether any sound came, how long ago the track, the session and the computer's last wake from sleep started, and the recording helper's restarts and last messages, as above), the end of the recorder's log and a picture of Spytify's window, which you can untick, with an optional comment, once you have seen them.

The names of tracks, artists and albums do go where they appear in an error message, a log line or the window's picture, which also shows the covers on screen.

Reports go to the developers' project on [Sentry](https://sentry.io), in the United States.

## When the switch is off

Nothing is sent or collected, not even in memory. **Send to the developers** is disabled, and a crash shows a dialog saying no report was sent, with the error and its trace, folded, to copy or to report on GitHub yourself.

## Other connections

Spytify makes two other connections, whether the switch is on or off. They are not reports: neither one sends anything about you or your recordings, though the server sees your IP address, as with any web page.

- Once per launch, the window app asks GitHub (`api.github.com`) for Spytify's latest releases, to offer an update. Turn off **Check for updates** in Settings to stop it.
- When the player gives a track's cover as a web address, the recorder downloads the cover from there to put it in the file, and the window app to show it.

## It never gets in the way

A report that cannot be made or sent is dropped, and at quit the app waits at most 2 seconds for what is queued.
