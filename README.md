# Siphon

[![CI](https://github.com/mustafaberatdemirci/siphon/actions/workflows/ci.yml/badge.svg)](https://github.com/mustafaberatdemirci/siphon/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/mustafaberatdemirci/siphon)](https://github.com/mustafaberatdemirci/siphon/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**A fast, single-file downloader for mega.nz, gofile, mediafire, pixeldrain,
bunkr, cyberdrop, cyberfile, Google Drive, Dropbox and direct links.** No Java, no Python, nothing to install:
download one file and run it.
With yt-dlp or gallery-dl installed, it also queues video and gallery pages
from [thousands more sites](#thousands-more-sites-through-yt-dlp-and-gallery-dl).

- **mega over 8 connections**, decrypted on the fly, and when the transfer
  quota runs out it **resumes by itself seconds after you switch VPN
  servers**.
- **A persistent queue** in a window: pause, resume, cancel, several downloads
  at once; closing the window keeps it running in the notification area.
- **It tells you why a site stopped working.** `siphon doctor` checks each site
  layer by layer (DNS, TLS, Cloudflare challenge, fetch, parse, item page,
  CDN) and names the layer that broke, instead of "0 files downloaded".

<p align="center">
  <img src="docs/demo.gif" alt="A mega folder link is pasted into the Add links dialog; its nine files are queued and three download at a time over 8 connections each; the transfer quota runs out and the jobs wait with a banner saying to switch VPN; after the switch they resume and finish by themselves" width="880" />
</p>

It comes as two programs that share one download pipeline:

- **`siphon-gui`**: a window with a persistent download queue (IDM-style).
- **`siphon`**: a command-line tool for scripts and batch runs, and
  `siphon serve`: the queue in a browser, for a server or a container (see
  [Server mode](#server-mode-the-queue-in-a-browser)).

## Install

Download the archive for your system from the
[latest release](https://github.com/mustafaberatdemirci/siphon/releases/latest)
and unpack it. Each archive has the window version and `siphon`, the command
line tool; there is nothing to install. `SHA256SUMS.txt` lists the checksums
of every archive.

| System | Archive | Run |
| --- | --- | --- |
| Windows | `siphon-<version>-windows-amd64.zip` | `siphon-gui.exe` |
| macOS (Apple Silicon and Intel) | `siphon-<version>-macos-universal.zip` | `Siphon.app` (drag it to Applications) |
| Linux, x86-64 | `siphon-<version>-linux-amd64.tar.gz` | `siphon-gui` |
| Linux, ARM64 (Raspberry Pi 4/5, …) | `siphon-<version>-linux-arm64.tar.gz` | `siphon-gui` |

- **Windows:** SmartScreen may warn about an unknown publisher the first
  time; choose *More info → Run anyway*. Windows 11 on ARM runs the same
  download.
- **macOS:** the app isn't notarized by Apple, so macOS refuses it the first
  time. On macOS 15 and later open *System Settings → Privacy & Security* and
  choose *Open Anyway*; on earlier versions right-click `Siphon.app` and
  choose *Open*. Or once, in a terminal:
  `xattr -dr com.apple.quarantine /Applications/Siphon.app`.
- **Linux:** the window version needs glibc 2.34 or newer (Ubuntu 22.04,
  Debian 12, RHEL 9 and later) and the OpenGL, X11 and Wayland client
  libraries, present on any desktop install. `siphon.png` is its icon, for a
  launcher entry.

### With a package manager

- **Windows, [Scoop](https://scoop.sh):**
  ```
  scoop bucket add siphon https://github.com/mustafaberatdemirci/siphon
  scoop install siphon
  ```
  Siphon is then in the Start menu, `siphon` on the PATH, and
  `scoop update siphon` updates both.
- **Debian, Ubuntu, Mint** (x64 or ARM64): download the `.deb` from the
  release and `sudo apt install ./siphon_<version>_amd64.deb`.
- **Fedora, RHEL, openSUSE:** download the `.rpm` and
  `sudo dnf install ./siphon-<version>-1.x86_64.rpm` (`zypper install` on
  openSUSE).

The packages put both programs in `/usr/lib/siphon` with the browser
extension, `siphon` and `siphon-gui` on the PATH, and Siphon in the
applications menu. Siphon tells you about new versions; the package manager
installs them.

To build it yourself instead, see [Building](#building).

## Features

- **Resumable downloads.** Progress lives in a `.part` file and a
  `.part.state` sidecar. Interrupted downloads continue where they stopped,
  even after a crash. `If-Range` is used so that pieces of two different
  versions of a file are never glued together. Where the server names no
  version but the site gives the file's SHA-256 (mediafire), the hash plays
  that role: it is checked over the finished file.
- **Several downloads, several connections each.** Several files download at
  once (4 by default), and a large file is split into chunks fetched over
  several connections. A connection that finishes its chunk takes the next
  one, so all of them stay busy until the end of the file. The number of
  connections drops by itself when a server answers `503`/`429`, and so
  does the number of a site's files downloading at once. See
  [Connections per file](#connections-per-file).
- **Integrity checks.** Every file is hashed with SHA-256, and compared with
  the site's hash when it gives one. mega files are also checked against
  their meta-MAC.
- **mega.nz decryption.** mega files are encrypted on your side. Siphon
  decrypts them while downloading (AES-128-CTR) using only Go's standard
  library, so plaintext is written to disk.
- **Quota handling (mega).** When mega's per-IP transfer quota runs out:
  - the affected jobs wait instead of failing;
  - Siphon checks every 10 seconds whether the quota has opened, so the
    downloads continue by themselves within seconds of a VPN server switch
    (or when the quota resets);
  - it can optionally run your own "switch VPN" command.
- **Domain rotation (bunkr).** When a bunkr domain is blocked, Siphon moves
  on to the next one. It recognizes a block whether it shows up as a DNS
  failure, a certificate error, a connection timeout or a Cloudflare
  challenge. Blocked domains are retried later.
- **No duplicates.** A `done.jsonl` ledger in the output folder records what
  was downloaded. On another run, Siphon checks a recorded file before
  skipping it: a file with the recorded size and modification time is
  skipped without being read, and one that changed is hashed again. For a
  regular download, an existing file with no matching ledger entry needs a
  matching checksum from the site to be reused.
- **Safe file names on Windows.** Siphon handles reserved device names
  (`CON`, `NUL`, `COM1`, …), trailing dots and spaces, and the 255-character
  limit per path component. Invisible characters that reverse the display
  order (a name shown as `photoexe.jpg` that really ends in `.exe`) are
  dropped.
- **Marked as downloaded (Windows).** Like a browser, Siphon marks every
  finished file as coming from the internet, so Windows warns before
  starting a downloaded program and Office opens a downloaded document in
  Protected View. The mark names the page without its `#key` or `?query`.
- **Archives unpacked when they finish (optional).** With **Settings →
  Archives** (or `-extract`), a finished zip or tar (plain, `.tar.gz`,
  `.tar.bz2`) is unpacked next to itself: one folder inside goes there as
  it is, several things go into a folder named after the archive, and a name
  already in use gets " (2)". 7z, rar, `.tar.xz` and archives in parts
  (`name.part1.rar`, `name.7z.001`, `name.r00`…) need
  [7-Zip](https://www.7-zip.org/) installed, and are unpacked once every
  part in the queue has finished. Nothing inside may land outside that
  folder, links are skipped, names are made safe as downloads' are, the
  files keep the "downloaded" mark, and unpacking stops when an archive
  grows past 200 times its size. A password-protected archive is left as it
  is, and said so. Deleting the archive afterwards is a separate choice;
  a deleted archive is downloaded again if its link is added again.
- **Site definitions in a TOML file.** The site definitions are embedded in
  the binary, and a `sites.toml` next to the exe can override them. When a
  site adds a domain or moves an endpoint, you edit a file instead of
  waiting for a new release.

## Supported links

| Site | Links |
| --- | --- |
| mega | `mega.nz/file/<id>#<key>`, `mega.nz/folder/<id>#<key>` (with subfolders), and the legacy `#!` / `#F!` forms |
| gofile | `gofile.io/d/<id>` (with subfolders; `?password=…` for a protected folder), and download server links |
| mediafire | `mediafire.com/file/<key>`, `mediafire.com/?<key>`, `mediafire.com/folder/<key>` (with subfolders), and download server links |
| pixeldrain | `pixeldrain.com/u/<id>` (file), `pixeldrain.com/l/<id>` (list), and the mirror domains |
| bunkr | `bunkr.*/a/<id>` (album), `bunkr.*/f/<id>`, `/v/`, `/i/` (single file), across the known bunkr domains |
| cyberdrop | `cyberdrop.cr/a/<id>` (album), `cyberdrop.cr/f/<id>` (file), the old `.me` / `.to` domains, and download server links |
| cyberfile | `cyberfile.me/<code>` (file), `cyberfile.me/folder/<hash>` (folder, with subfolders), and download server links |
| Google Drive | `drive.google.com/file/d/<id>`, `open?id=`, `uc?id=` (file), `drive.google.com/drive/folders/<id>` (folder, with subfolders), and `docs.google.com/document`, `/spreadsheets`, `/presentation` links (exported as `.docx`, `.xlsx`, `.pptx`) |
| Dropbox | `dropbox.com/scl/fi/…` and `/s/…` (file), `dropbox.com/scl/fo/…` and `/sh/…` (folder, as one zip), and download server links |
| Any direct file link | `https://example.com/files/setup.zip`, or a link that redirects to a file |

Subfolders become folders on disk, under a folder named after the album or
the top folder.

A few site notes:

- **gofile** only lists files to an account. Siphon makes a guest account
  and reuses it for a day (gofile limits how often those can be made); to
  use your own account, put its token in `sites.toml` (see
  [Configuration](#configuration)).
- **Google Drive** works for files and folders shared with "anyone with the
  link"; no account is used. Large files come without the "can't scan for
  viruses" stop. A file Google won't hand out (no longer shared, or
  downloaded too often that day) is said so instead of saving Google's
  page. A folder's files are listed without sizes; each shows its size
  when it starts.
- **Dropbox** gives a shared folder as one zip it builds on the fly: it
  downloads over one connection and starts over if interrupted. Turn on
  **Settings → Archives** (or `-extract`) to have it unpacked when done.
- **cyberdrop** files download over one connection and start over if
  interrupted: its servers name no file version and it gives no hash, so
  pieces fetched at different times couldn't be proven to match.
- **cyberfile** gives one download connection per IP address: its files
  download one at a time over one connection (a second one only gets
  `429 Too Many Requests`). They resume after an interruption. When
  cyberfile has lost a file's data, its download server answers every
  valid link with a 404 that still names the file; Siphon says so instead
  of retrying.

A direct file link is anything the sites above don't recognize. Siphon asks
the server for the file's first byte to learn its name and size, then
downloads it like any other file: resumable, over several connections when
the server supports ranges, and recorded in the ledger. The name comes from
the server's `Content-Disposition`, otherwise from the URL.

Two kinds of links are never saved as a file:

- A link that opens a **web page**. Saving a login or "file not found" page
  as "the file" would look like a success. A page may still be a video or a
  gallery, though: see below.
- A link on one of the sites above that the site doesn't recognize, such as a
  mega link with a truncated key or a mega storage URL. As a plain file it
  would be a web page or encrypted bytes.

### Thousands more sites through yt-dlp and gallery-dl

If [yt-dlp](https://github.com/yt-dlp/yt-dlp) (video and audio, about 1,800
sites) or [gallery-dl](https://codeberg.org/mikf/gallery-dl) (images and
galleries, about 300 sites) is installed, a web page link goes to them:
yt-dlp first, then gallery-dl.

- A video becomes one job. A playlist or channel becomes one job per video,
  in a folder named after the playlist. A gallery becomes one job.
- The tool does the downloading; Siphon runs it in the queue, shows its
  progress, and records the result in the ledger, so the next run skips it.
  Pause stops the tool and every program it started (ffmpeg, for one), and
  resuming continues its partial file.
- **Installing them is one click:** **Diagnose → Install tools…** (or
  `siphon tools install`). Siphon lists what it can install with the sizes,
  and only after you confirm downloads each tool from its own official
  release, checks it against the SHA-256 published with that release, and
  puts it in `%AppData%\Siphon\tools`. Nothing is installed if a check fails;
  to update a tool, install it again. On Windows that covers yt-dlp, ffmpeg,
  gallery-dl and deno; on Linux and macOS, use your package manager for the
  ones Siphon doesn't offer (ffmpeg, and gallery-dl on macOS).
- Siphon doesn't bundle them. Tools you install yourself work too: on your
  PATH, or at absolute paths set in `sites.toml` (the `direct` entry).
  `siphon tools` (or **Diagnose** in the window) lists which ones were found,
  7-Zip among them (for unpacking archives; found on PATH or where its
  installer puts it, or named `sevenzip` in the `direct` entry).
  Siphon doesn't look for them in its own folder, and it refuses to save a
  download named like one of these tools (or `sites.toml`) in a folder where
  it would look for them, so a downloaded file is never started as a tool.
- Install **ffmpeg** too if you download video: many sites (YouTube among
  them) send picture and sound separately, and only ffmpeg can merge them.
  Without it, Siphon asks yt-dlp for the best single file that has both, and
  when there is none says so and points to Install tools; it never hands over
  the sound alone.
- To send a link to one tool on purpose, put its name in front:
  `yt-dlp:https://…` or `gallery-dl:https://…`.

yt-dlp's own requirements apply: for YouTube, for example, it wants a
JavaScript runtime (deno, one of the tools Siphon can install) to see every
format.

## How it compares

Siphon is small on purpose: seven file hosts done carefully, plus whatever
yt-dlp and gallery-dl reach. Other good tools cover more ground; this is
where each one fits.

| | Siphon | JDownloader 2 | cyberdrop-dl | gallery-dl | MEGAcmd |
| --- | --- | --- | --- | --- | --- |
| What you install | one file | an installer; a Java program | Python, then the package | Python and the package, or one exe | MEGA's own client |
| Interface | window and command line | window | terminal | command line | command line |
| Sites | mega, gofile, mediafire, pixeldrain, bunkr, cyberdrop, cyberfile, Google Drive, Dropbox; more through yt-dlp and gallery-dl | hundreds of file hosts | most of these, and many more | thousands of sites, gofile, bunkr, cyberdrop and pixeldrain among them; not mega or mediafire | mega |

- Need the most hosts, captcha solving or router reconnects: **JDownloader 2**.
- At home with Python and want one tool for many hosts: **cyberdrop-dl**.
- Galleries from thousands of sites: **gallery-dl**; Siphon hands such pages
  to it when it is installed.
- Only mega, the official way: **MEGAcmd**.
- One file with nothing to install, a window and a command line, mega's
  quota waited out, and a clear answer when a site breaks: **Siphon**.

## Building

Requirements:

- Go 1.27 or newer.
- For the GUI only: a C compiler, because Fyne uses cgo. On Windows, MinGW-w64
  works. On Debian or Ubuntu:
  `sudo apt install gcc libgl1-mesa-dev xorg-dev libxkbcommon-dev libwayland-dev`.

```sh
# Command-line tool (static, no cgo needed)
go build -o siphon.exe .

# Window version (-H=windowsgui hides the console window on Windows)
go build -ldflags -H=windowsgui -o siphon-gui.exe ./cmd/siphon-gui
```

Each result is a single file with the site definitions embedded; nothing
else needs to be installed. Live testing happens on Windows; CI builds and
tests Linux and macOS too.

## Using the window version

<p align="center">
  <img src="docs/screenshot.png" alt="Siphon's window laid out like a download manager: big toolbar buttons, a category tree (all downloads by kind, unfinished by state, finished) and a compact table with four files downloading over 8, 8, 3 and 4 connections, two queued, one paused, two complete and one failed" width="880" />
</p>

1. Press **Add links** (or just press Ctrl+V in the window: the dialog opens
   with what you copied), put in one link per line (blank lines and lines
   starting with `#` are ignored), check the folder and press **Add**.
   Dropping a file on the window opens the dialog with its links too: a
   list of links (`.txt`), a link shortcut (`.url`, what dragging a link
   from the browser to the desktop makes) or a saved page (`.html`, only the
   links of supported sites).
2. Siphon resolves each link and queues its files; each one starts as soon
   as it is queued. While links are being resolved, **Add links** turns into
   **Stop adding**: the links not added yet wait in the dialog, and more
   links can be added meanwhile. The queue is saved, so
   closing and reopening the app keeps the list, and unfinished downloads
   continue where they stopped. Links that couldn't be added are waiting in
   the dialog the next time it opens.

The window is laid out like a download manager's. The queue is a compact
table: file name, size, status (how far it is, with a thin progress line),
time left, transfer rate, the connections a download really has, and when it
was added. Click a column title to sort by it (again to reverse, a third time
for queue order; names sort the way people number them, `Day 2` before
`Day 10`). The category tree on the left narrows it down: **All downloads**
by kind (video, images, music, compressed, documents, programs),
**Unfinished** by state (downloading, queued, paused, waiting for quota,
failed), and **Finished**.

- **Select** rows with a click, several with Ctrl-click, a range with
  Shift-click, all shown with Ctrl+A.
- **Right-click** for resume, pause, show in folder, show error, copy link
  and remove, acting on every selected row. **Delete** removes them too; if
  any has a partial file, Siphon asks first and offers to delete it.
- **Double-click** a finished row to show the file in its folder, a failed
  one to read the whole error.
- **Change the order** with **Move to top / up / down / to bottom** in the
  right-click menu, or Ctrl+Home, Ctrl+Up, Ctrl+Down, Ctrl+End. The queue's
  order is the order downloads start in: a file moved to the top gets the
  next free slot, before an album added earlier. Running downloads go on.
- **Search** with the box at the right of the toolbar (Ctrl+F): only the
  rows with every word typed in their name or folder are shown.

The toolbar has:

| Button | What it does |
| --- | --- |
| Add links | Opens the dialog for links and the folder they go to. |
| Resume / Pause / Remove | Act on the selected rows. |
| Pause all / Resume all | Stops starting new downloads and pauses running ones; press again to resume. |
| Clear done | Removes finished rows from the list (the files stay). |
| Settings | Download folder, speed limit, downloads at once, connections per file and the VPN switch command. |
| Diagnose | Opens a window with the same layer check as `siphon doctor`, the external tools found, and **Install tools…**. |

The menu bar has the rest:

| Menu | Items |
| --- | --- |
| Tasks | Add links, Open download folder (the selected download's, or the last finished file's), Settings, When downloads finish (do nothing, quit Siphon, sleep, or shut the computer down; a dialog counts down a minute first, with Cancel, and the choice isn't kept for the next start), Quit. |
| Downloads | Resume, Pause, Remove, Select all; Move to top, up, down, to bottom; Resume all, Pause all; Retry failed (every failed job back in the queue), Clear finished, Cancel all (stops and removes every unfinished download, asking first and offering to delete the partial files; finished files are never touched). |
| Help | Diagnose, Install tools, Check for updates (asks now), Copy diagnostic info (the version, your system, the number of downloads per site and the last 200 lines of `siphon.log`, for a bug report; links' keys and tokens and your user folder are left out), About Siphon. |

In **Settings**, changes take effect right away (the language after a
restart, which Siphon offers to do on the spot):

| Setting | What it does |
| --- | --- |
| Language | English, Türkçe (Turkish), Deutsch (German), Español (Spanish), Français (French), Português (Portuguese) or Русский (Russian). **Automatic** (the default) follows the system's language when Siphon speaks it, English otherwise. |
| Download folder | Where new links are saved; the Add dialog can change it for a batch, and remembers it. |
| Speed limit | Total limit in MB/s across all downloads (empty or 0 = unlimited). |
| Downloads at once | How many files download at the same time (default 4). |
| Download hours | **Only between** two times, e.g. 02:00–08:00 for a night tariff (23:00–07:00 goes past midnight). Outside them nothing starts, and running downloads stop and go on by themselves when the hours come; the status line says when. |
| Connections per file | How many connections a single file may use; also applies to downloads already running. See below. |
| VPN switch command | Optional, only for mega's quota; see [Quota handling](#quota-handling-mega). |
| DNS | Who answers the sites' names: the system's DNS (the default), or Cloudflare, Google or Quad9 asked over HTTPS at their IP addresses. Gets around a provider sending a site to its block page. See [Diagnosing a site](#diagnosing-a-site-siphon-doctor). |
| Proxy | A proxy (`http://`, `https://`, `socks5://` or `socks5h://` with host and port, e.g. a VPN app's SOCKS5 port) and the sites that go through it; the others connect directly. Gets around a network that cuts connections naming a site. |
| Archives | **Unpack finished archives** (off by default) and **Delete the archive after unpacking**. See [Features](#features). |
| Notify when downloads finish | A system notification once nothing is left to download: how many files came, and how many failed (on by default). |
| Watch the clipboard | Links of supported sites you copy anywhere open the Add dialog (on by default). See [Browser integration](#browser-integration). |
| Browser integration | Lets the Siphon extension hand links and downloads to Siphon; **Install** and **Remove**. See [Browser integration](#browser-integration). |
| Check for updates | Once a day Siphon asks GitHub for the latest release (one request, nothing about you in it) and says on the status line when a newer one is out, with a notification the first time. Nothing is downloaded or installed: the release page has the files, and your queue and settings stay when you replace the program. On by default. |

**Closing the window doesn't stop the downloads.** Siphon hides in the
notification area next to the clock (on Windows 11 the icon may be under the
^ arrow) and keeps going. Click the icon to bring the window back; right-click
it and choose **Quit** to exit. Unfinished downloads are saved and continue
the next time you start Siphon. While downloads wait for quota the icon turns
orange. Only one Siphon runs at a time: starting it again brings up the
window that is already running.

## Browser integration

Links can reach Siphon from the browser in three ways. You confirm them in
Siphon before they are queued.

- **The clipboard.** Copy a link of a supported site anywhere (a chat, a
  forum, a document) and Siphon opens the dialog with it. Only the sites
  above count, not every web address you copy, and a link is offered once.
  Turn it off with **Settings → Watch the clipboard**.
- **The Siphon extension** for Chrome, Edge, Brave and Firefox:
  - right-click a link: **Download with Siphon**; or select text with links
    in it: **Download the selected links with Siphon**;
  - the toolbar button, or right-click the page: **Send this page's file
    links to Siphon**. Siphon keeps only the links of supported sites (by
    its `sites.toml`), not a page's every link;
  - **downloads**: a download the browser starts goes to Siphon instead when
    it matches the extension's rules (file types, a smallest size, sites
    never to capture; right-click the toolbar button, **Options**). The
    browser pauses the download while Siphon asks where to save it. The
    browser cancels its copy after Siphon confirms the job was saved to its
    queue. It resumes its copy if you cancel, the handoff expires, or Siphon
    cannot save the job. Siphon fetches the link without the browser's
    cookies, so exclude sites whose downloads need you to be signed in.
- **A launch with links**: `siphon-gui <link> …` hands them to the running
  window.

To set the extension up:

1. In Siphon, **Settings → Browser integration → Install**. This registers
   Siphon's command line program, which must be next to the window version
   (it is, in every download), as the extension's helper for each browser:
   a small file in `%AppData%\Siphon\browser` and a registry entry under
   your user on Windows, a file in each browser's profile folder on Linux
   and macOS. Only the Siphon extension can start it; web pages can't.
2. Load the extension from the `browser` folder next to Siphon
   (`/usr/lib/siphon/browser` from a Linux package; **Install** shows where),
   which has one for each kind of browser:
   - **Chrome, Edge, Brave**: open the extensions page (`chrome://extensions`,
     `edge://extensions`), turn on **Developer mode**, choose **Load
     unpacked** and pick `browser/chromium`.
   - **Firefox**: open `about:debugging`, **This Firefox**, **Load Temporary
     Add-on…**, and pick `manifest.json` in `browser/firefox`. A temporary
     add-on stays until Firefox restarts. When the release page has a
     `siphon-firefox-<version>.xpi` (signed by Mozilla), open it in Firefox
     instead: it installs for good.
3. The extension's **Options** page has **Check the connection to Siphon**.

Use the extension and the two Siphon programs from the same release for
automatic download handoff.

If Siphon isn't running, the extension starts it. **Remove** in Settings
takes the registration away again. When the registration points at a copy
of Siphon that is gone (an update removed the old version's folder, or you
moved the download), the window version moves it to itself when it starts.

## Using the command line

```sh
siphon [flags] [url ...]
siphon -i links.txt -out D:\Downloads
siphon --resolve-only https://pixeldrain.com/l/abc123   # print file URLs, download nothing
```

| Flag | Meaning |
| --- | --- |
| `-i <file>` | Read URLs from a file (one per line, `#` for comments). |
| `-out <dir>` | Output root (default: the current directory). |
| `-c <file>` | Use this `sites.toml` (see [Configuration](#configuration)). |
| `-v` / `-q` | More detail / only errors. |
| `-resolve-only` | Print the resolved download URLs and exit; the disk is not touched. |
| `-on-quota "<command>"` | Run this command when a site's quota runs out, then continue (at most 5 rounds). |
| `-dns <resolver>` | Resolve names over DNS-over-HTTPS: `cloudflare`, `google`, `quad9` or an `https://` address. |
| `-proxy <url>` | Send requests through this proxy (`http://`, `https://`, `socks5://`, `socks5h://`). |
| `-proxy-sites <list>` | Comma-separated sites the `-proxy` is for, e.g. `bunkr,cyberfile` (default: every site). |
| `-extract` | Unpack the archives a link downloaded once its downloads are over (zip and tar always; 7z, rar and parts with 7-Zip). Not after a link that was stopped. |
| `-extract-delete` | Like `-extract`, and delete each archive once unpacked. |

Exit codes:

| Code | Meaning |
| --- | --- |
| 0 | Everything resolved and downloaded. |
| 1 | Partial: some items failed, a URL was skipped, or the run was interrupted (Ctrl+C). |
| 2 | No URL could be resolved. |
| 3 | Usage or configuration error (bad flags, invalid TOML, unreadable input file). |

Press Ctrl+C to stop. Partial files are left consistent and continue on the
next run.

### External tools: `siphon tools`

```sh
siphon tools                    # which of yt-dlp, gallery-dl, ffmpeg, deno were found
siphon tools install            # install the missing ones (official releases, SHA-256 checked)
siphon tools install yt-dlp     # install or update one
```

### Diagnosing a site: `siphon doctor`

```sh
siphon doctor              # every site
siphon doctor bunkr -v     # one site, with details
siphon doctor bunkr -canary https://bunkr.example/a/abc   # check a specific album
```

The report has one row per layer: `DNS`, `TLS`, `Challenge`, `Fetch`,
`Parse`, `ItemPage`, `CDN`. Each row is `OK`, `WARN` or `FAIL`. If a canary
is an album or folder URL, the deeper layers are checked for real, using a
single item. The exit code is 1 if any layer failed. `WARN` does not affect
the exit code; for example, an unknown CDN host is worth knowing about but
doesn't break anything.

When `DNS`, `TLS` or `Fetch` fails, a `Network` row says whether your own
network blocks the site, and how:

- **DNS:** your DNS server's answer is compared with a public resolver's
  (1.1.1.1, asked over HTTPS). It counts as blocked when your DNS gives no
  address, or one that doesn't serve the site (a provider's block page).
  Siphon's own DNS (**Settings → DNS**, `-dns`), another DNS server, or a
  VPN gets around this.
- **The site's name:** a connection naming the site gets no answer, while the
  same server answers at once under another name. Something on the way
  reads the name and drops the connection. A VPN, a proxy for that site
  (**Settings → Proxy**, `-proxy`), or another network gets around this.

```
cyberfile
  DNS        FAIL  the address isn't the site's (see Network)
  TLS        FAIL  a handshake naming the site gets no answer (see Network)
  Fetch      FAIL  failed
  Network    FAIL  your network blocks cyberfile.me: its DNS gives a wrong address, and connections naming the site are cut; a VPN or a proxy (Settings > Proxy, -proxy) gets around it, another DNS server alone doesn't
                     system DNS: 195.175.254.2; public DNS (1.1.1.1): 91.149.226.12
```

The window version and the command line make the same check when a link
can't be added, or a download keeps failing, with a network error. They then
say it in the error or the status line instead of a bare "timeout".

| Flag | Meaning |
| --- | --- |
| `-c <file>` | Use this `sites.toml`. |
| `-v` / `-q` | More detail / only errors. |
| `-canary <url>` | Check this URL instead of the configured canaries (repeatable). |
| `-record` | Save the raw responses to disk, e.g. to compare them after a site changes. |
| `-record-dir <dir>` | Where to save them (default `recordings`). |
| `-dns`, `-proxy`, `-proxy-sites` | As for downloads: the sites are checked the way they are reached. |

## Server mode: the queue in a browser

`siphon serve` runs the window's download queue without a window, for a
home server, a NAS or a container, and serves a page to drive it from any
browser: add links (into a subfolder if you like), pause, resume, remove,
retry, the number of downloads at once and the speed limit.

```sh
siphon serve -out D:\Downloads                 # http://localhost:8080, this machine only
siphon serve -addr :8080 -out /srv/downloads   # reachable from the network
```

It prints the address to open, with the token in it:
`http://localhost:8080/#token=…`. The page and its API need that token;
it is made the first time and kept as `token` in the data folder (or set
it with `-token` or `SIPHON_TOKEN`). The page keeps it in the browser, and
the part after `#` never reaches a server or a log.

| Flag | Meaning |
| --- | --- |
| `-addr <host:port>` | Where to listen (default `127.0.0.1:8080`, this machine only; `:8080` for every network). |
| `-out <dir>` | Download folder. Links go here or into a folder inside it, never elsewhere. |
| `-data <dir>` | The queue and the token (default: Siphon's settings folder, `server`). One `siphon serve` per data folder. |
| `-token <t>` | The token, instead of the saved one. |
| `-max-active <n>` | Downloads at once (default 4). |
| `-extract`, `-extract-delete` | Unpack finished archives, and delete them after. |
| `-c`, `-dns`, `-proxy`, `-proxy-sites`, `-v` | As for downloads. |

The queue is its own, separate from the window's, and unfinished downloads
go on after a restart. The page speaks plain HTTP: to reach it from outside
your home network, put it behind a reverse proxy with HTTPS (or a VPN)
rather than opening the port.

### Docker

```sh
docker build -t siphon .
docker run -d --name siphon -p 8080:8080 \
  -v ./downloads:/downloads -v ./siphon-data:/data siphon
docker logs siphon        # the address with the token
```

Released versions are also published as
`ghcr.io/mustafaberatdemirci/siphon` (amd64 and arm64). `/downloads` is
where files go and `/data` keeps the queue and the token. The container runs
as user 1000: the two folders must be writable by it (`chown 1000 …`, or
`--user` with your own id). 7-Zip is included for `-extract`; yt-dlp and
gallery-dl are not.

## Connections per file

The **Connections per file** setting is a *request*. Each site has a *ceiling*
(`max_segments` in `sites.toml`), and the setting cannot exceed it:

| Site | Ceiling | Why |
| --- | --- | --- |
| pixeldrain | 1 | The free tier limits concurrent connections per IP. With a paid account and an API key you can raise it in your own `sites.toml`. |
| bunkr | 1 | One connection per file, up to four files at once. Measured (2026-11-11): its `*.scdn.st` file servers allow one connection per IP between them (a second gets `503`), so their files download one at a time (`host_limits`); its `*.cdn.cr` servers gave five files at once. |
| mega | 8 | Every byte range is decrypted independently. The meta-MAC is checked once over the finished file. |
| gofile | 4 | Measured: 10.4 MB/s over one connection, 12.9 MB/s over four. |
| mediafire | 4 | Its servers send no version header, but the SHA-256 from mediafire's API is checked over the finished file. |
| cyberdrop | 1 | No version header and no hash: pieces fetched at different times couldn't be proven to belong to the same file. |
| cyberfile | 1 | Measured: its download servers allow one connection per IP, so one file at a time, too. A second connection gets `429`. |
| Direct file links | 4 | A common download-manager default for servers Siphon knows nothing about. |

A file is split into chunks (4–32 MiB, depending on its size) kept in a
queue. Each connection takes the next free chunk as soon as it finishes one,
so fast connections take more chunks and all of them stay busy until the end
of the file. mega's chunks are requested the way mega's own clients ask for
them, with the byte range in the URL.

Even within the ceiling, a file gets fewer connections in these cases:

- It is smaller than 8 MiB; splitting would cost more than it gains.
- The server doesn't support range requests. Siphon falls back to a single
  stream by itself.
- Other downloads are using up the connection budget for the same host
  (`max_connections`). A file never waits for another file's extra
  connections: it starts on its own connection and picks up more as they
  free up.
- The server pushes back with `503`/`429`. Parallelism then drops by one per
  complaint.

A download that breaks is retried (`max_retries` times, within
`max_elapsed`), and both count failing, not working: an attempt that saved
more of the file than any before it starts the count over. A large file
over a connection that drops now and then keeps going for as long as it
keeps getting further. When the network itself is gone, the site's
downloads wait (15 seconds, doubling up to 5 minutes) instead of failing
one after the other.

When a file's download still gets `503`/`429` after its retries, the window
version doesn't count it as failed:

- If other files from the same server were downloading, that server allows
  fewer at once. The queue downloads that many files from it from then on
  and puts the file back in line; the site's other servers are not held to
  it. Every 15 minutes it tries one more, up to the site's limit, since
  servers loosen their limits too. (When the file was the only one from its
  server but others of the site were downloading, the site as a whole
  downloads fewer: some sites' servers share one limit.)
- If it was the only one, the server is busy. The site's downloads wait 30
  seconds, then 1, 2, 4 and 5 minutes; a file fails only when the server
  still refuses after that. **Resume** or **Retry failed** tries again at
  once.

Each running row shows how many connections its download really has (for
example `8 connections`), so you can see the effective value.

## Quota handling (mega)

mega limits anonymous downloads to a transfer quota per IP address, roughly
5 GB per several hours. When it runs out:

- The affected jobs switch to **waiting for quota**; they do not fail. Jobs
  from other sites keep going.
- A banner appears above the list, the taskbar button flashes, and, if
  Windows notifications are enabled, a notification is shown.
- Every 10 seconds Siphon asks for the first byte of one waiting file. When
  a byte comes back, either the quota has reset or your IP changed (for
  example, you switched VPN servers), and **all** waiting jobs continue at
  once. mega ties each download URL to the IP that asked for it, so after a
  VPN switch Siphon gets fresh URLs by itself. **Try now** skips the wait.
- If you set a **VPN switch command** (GUI) or `-on-quota` (CLI), Siphon
  runs it when the quota runs out, at most once every two minutes. It is a
  plain shell command that you write for your own VPN client. Leaving it
  empty is fine: switch servers in your VPN app and the queue notices.

## Configuration

The site definitions are embedded in the binary. To change them, put a
`sites.toml` in one of these places, which are searched in order:

1. the path given with `-c`;
2. next to the executable.

The current working directory is not searched: it is where the command line
saves downloads by default, and a downloaded file must not change Siphon's
settings.

This file is **laid over** the embedded definitions; it does not replace
them:

- Scalar values (`max_segments`, `user_agent`, …) override the embedded
  ones.
- Lists (`domains`, `cdn_patterns`, …) are *merged* with the embedded ones.
- Entries are removed only explicitly, with `domains_remove` or
  `cdn_patterns_remove`.

So a small file with only what you want to change is enough. For example, to
add a pixeldrain API key (paid account) and allow more connections:

```toml
schema_version = 1

[[site]]
name = "pixeldrain"
max_segments = 4

[site.extra]
api_key = "your-key-here"
```

The API key is sent with HTTP Basic auth and is never logged or recorded.

A gofile account token works the same way (gofile.io → *My profile*); without
one, Siphon uses a guest account:

```toml
schema_version = 1

[[site]]
name = "gofile"

[site.extra]
account_token = "your-token-here"
```

The per-site connection settings:

| Key | Meaning |
| --- | --- |
| `max_concurrent` | Files downloaded at once from the site (per host). |
| `max_segments` | Connections per file: the ceiling of the **Connections per file** setting. |
| `max_connections` | Connections to one host at once, the files' own connections included. Default: `max_concurrent` × `max_segments`. |
| `dns_resolver` | The site's DNS over HTTPS: `cloudflare`, `google`, `quad9` or an `https://` address; empty is the system's (or the window's and command line's setting). |
| `proxy` | The site's proxy: `http://`, `https://`, `socks5://` or `socks5h://` with host and port, a user and password allowed. It wins over the window's and command line's proxy for this site. |
| `host_limits` | Files at once from a pool of download servers, e.g. `host_limits = { "*.scdn.st" = 1 }`: the servers the pattern names share the number, and a file there gets no extra connections. The window's queue passes over a file whose pool is full and starts the next one that can run. `0` in your own file lifts an embedded limit. |
Invalid TOML is a hard error; Siphon doesn't silently fall back to the
embedded copy.

## Files Siphon writes

| File | Where | Purpose |
| --- | --- | --- |
| `<name>.part`, `<name>.part.state` | Next to the file being downloaded | Partial data and resume state; removed when the file completes. |
| `.siphon-locks/` | Each folder receiving downloads | Small lock files shared by Siphon processes using that folder. The locks end when the download stops or the process exits. Keep the folder in place while Siphon is running. On a file system without locks (some network and FUSE mounts) Siphon says so once and downloads without them; don't point two Siphon programs at that folder at once. |
| `done.jsonl` | Output root | Ledger of finished downloads (used to skip them next time). Like `queue.json` it holds the source links, a mega link's key included. On Linux and macOS a new one is readable by your user only; on Windows it has the download folder's permissions, so whoever can read that folder can read it. Leave it out when you share or pack the folder. |
| `queue.json` | `%AppData%\Siphon\` (the user config folder) | The GUI's queue. It holds the source links, and a mega link includes its key. One that can't be read (damaged, or written by a newer Siphon) is kept as `queue.json.unreadable-<time>` and the queue starts empty. |
| `siphon.log`, `siphon.log.1` | `%AppData%\Siphon\` | The window version's log: what each download did, its retries and errors. About 1 MB at most, the older half in `siphon.log.1`. Links' keys, query values (tokens, signed links) and your home folder are taken out before a line is written. |
| `instance.port` | `%AppData%\Siphon\` | While the window version runs: how a second launch and the browser extension reach it, with a key only your user can read. Removed on exit. |
| `instance.lock` | `%AppData%\Siphon\` | An empty file the running window version holds a lock on, so that only one runs at a time. It stays; the lock goes with the program. |
| `browser\` | `%AppData%\Siphon\` | Windows only: the browser integration's registration files (**Settings → Browser integration**). |
| `tools\` | `%AppData%\Siphon\` | The tools installed with **Install tools** (yt-dlp, ffmpeg, gallery-dl, deno). Delete the folder to remove them. |
| `server\` | `%AppData%\Siphon\` (or `-data`) | `siphon serve`'s `queue.json`, its `token` (readable by your user only on Linux and macOS) and its instance lock. |
| `gofile-guest.json` | `%AppData%\Siphon\` | The gofile guest account in use, reused for a day. Safe to delete. |

## What Siphon does not do

- **No captcha solving.** When a site asks for a captcha (pixeldrain does
  this per file), Siphon stops that site's downloads and tells you. Retrying
  would only make it worse.
- **No gaming of access controls.** For example, it doesn't inflate view
  counts, and it doesn't use public proxy lists. Per-site limits are
  respected, not circumvented.

## Development

```sh
go vet ./...
go test -race ./...
```

The tests run offline against local `httptest` servers. They cover the
resolvers, resume and segmented downloads, the mega crypto, the queue engine
and the GUI's view model. `-race` needs cgo, which means a C compiler. CI runs
them on Windows, Linux and macOS for every push and pull request.

A few tests check the real sites (mediafire, gofile, cyberdrop) with public,
neutral links and download next to nothing. They are skipped unless asked
for:

```sh
SIPHON_LIVE=1 go test ./internal/site -run Live -v
```

Every Monday the **Sites** workflow runs them together with `siphon doctor`
on GitHub (or on demand from the Actions tab). A failure opens an issue
labeled `site-check`, or comments on the one still open. Some sites block
cloud addresses, so check a failure from a home connection first.

The screenshot and the moving picture above are drawn by tests, off screen,
with sample jobs; after changing the window, regenerate them with
`SIPHON_SCREENSHOT=1 go test ./cmd/siphon-gui -run READMEScreenshot` and
`SIPHON_DEMO=1 go test ./cmd/siphon-gui -run READMEDemo`.
`SIPHON_SOCIAL=1 go test ./cmd/siphon-gui -run SocialPreview` redraws
`docs/social-preview.png`, the card shown where the repository's link is
shared; upload it in the repository's settings (Social preview).

**The browser extension** lives in `browser/`: one set of scripts and a
manifest for each kind of browser (Chromium and Firefox read the background
script differently). `sh browser/pack.sh <folder> [version]` builds both
into `<folder>/chromium` and `<folder>/firefox`, the way the release packs
them, with the version (e.g. `1.2.3`) written into both manifests when one
is given. `npx web-ext lint --source-dir <folder>/firefox` runs Mozilla's
add-on check. The release has Mozilla sign the Firefox one (an unlisted
add-on: not in the store, but it installs for good) when the repository has
the add-on store's API key as the secrets `AMO_JWT_ISSUER` and
`AMO_JWT_SECRET` (addons.mozilla.org → Tools → Manage API Keys). Mozilla
signs a version number once: the release packs the extension with the tag's
version, so the manifests in `browser/` needn't be changed for a release,
and pre-releases aren't signed.

**Translations.** The window's texts are written in English in the code and
wrapped in `T(...)` (or `Tf(...)` with format verbs); the English text is the
key. Each language is a map in `cmd/siphon-gui/translations_<code>.go`. A
test checks that every text has a translation in every catalog, with the
same format verbs, and that no catalog keeps a text the code no longer uses.
To add a language, copy `translations_de.go`, translate it, register it in
`catalogs` and `languageChoices` (`cmd/siphon-gui/i18n.go`), and list what
is still missing with
`SIPHON_I18N_MISSING=1 go test ./cmd/siphon-gui -run PrintMissing`.
Messages from the sites and the Diagnose report stay in English on purpose:
they are technical, and searching for them should find the same words.

The app icon is drawn in code (`cmd/siphon-gui/icon.go`); the release
packages use it as `docs/icon.png`, which a test keeps in step. After
changing the drawing, write it again with
`SIPHON_WRITE_ICON=1 go test ./cmd/siphon-gui -run IconFile`.

**Releasing:** add a `## 1.0.0` section to [CHANGELOG.md](CHANGELOG.md),
then push a tag such as `v1.0.0`. The release workflow builds both programs
for Windows (with the icon and version details Explorer shows), Linux (x64
and ARM64) and macOS (a universal `Siphon.app`), stamps the version into
them (`siphon -version`) and publishes the archives with their checksums,
with that section as the release notes. Linux also gets `.deb` and `.rpm`
packages (`packaging/linux/nfpm.yaml`), built on Debian 12 so that they run
on systems with glibc 2.34 or newer. After the release, the workflow moves
the Scoop bucket (`bucket/siphon.json`, written by `packaging/scoop.sh`) to
the new version with a commit on `main`, and, when the repository has the
secret `WINGET_TOKEN` (a classic GitHub token with the `public_repo`
scope), sends the winget manifests (`packaging/winget.sh`) to
microsoft/winget-pkgs as a pull request. A tag with a dash, such as
`v1.0.0-rc.1`, publishes a pre-release: a way to try the whole release out
before announcing it; it doesn't touch Scoop or winget.

## Responsible use

Siphon downloads what the sites serve to anyone with the link; it doesn't
bypass logins, paywalls, DRM or captchas. You are responsible for respecting
copyright and each site's terms of service.

If Siphon saves you time, a star on GitHub helps other people find it.
Bugs and site requests go to the
[issues](https://github.com/mustafaberatdemirci/siphon/issues/new/choose).

## License

[MIT](LICENSE)
