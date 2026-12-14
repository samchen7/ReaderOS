# ReaderOS — deployment to an ARM Linux e-ink device

ReaderOS is a self-contained reading system for black-and-white e-ink
devices: library, PDF reader, piano-score mode, copybooks, game records of
Go, search, highlights, notes, handwriting, export, brightness, Wi-Fi,
battery, sleep and a recovery mode.
This package installs it on a device over **root SSH** and lets you update it
and roll it back the same way.

On the device ReaderOS needs **no Node.js, no browser, no desktop
environment and no network**. It consists of three statically linked ARM
programs (no shared libraries at all) and a set of POSIX shell scripts.

> **Read this first — what has and has not been verified**
>
> * Every release is built and tested on a development computer first: the
>   ARM binaries are checked statically (architecture, static linking), and
>   the complete install / update / rollback / crash-recovery logic is run
>   with the same scripts against a sandbox directory, using a build of the
>   same source for the development computer and the simulated hardware
>   layer (`tests/device/predeploy.sh`).
> * **One physical device has run it: a Kindle Oasis 2 (KOA2, firmware
>   5.15.1.1),** where ReaderOS is the boot interface. The
>   hardware adapters (framebuffer and EPDC refresh, touch, front
>   light through `powerd`, battery, suspend, USB network) and the Kindle
>   integration (upstart jobs, holding back the stock interface, `lipc`
>   commands, paths) work there. Where a section says *exercised on simulated
>   hardware*, the behaviour has not been seen on the device yet.
> * Any other device model, including other Kindles, is **untested**. For a
>   first deployment on such a device use `--takeover manual` (below), which
>   changes nothing about how the device boots except for adding an SSH
>   service.
> * ReaderOS does not jailbreak anything. It needs a device on which you
>   already have a root shell over SSH.

## 1. Contents

| File | Purpose |
| --- | --- |
| `readeros-device.tar.gz` | The application release: UI binary, tools, service files, configuration templates, licences |
| `readeros-runtime.tar.gz` | Runtime bundle: PDF engine (`readeros-pdf`, MuPDF) and SSH server (`dropbearmulti`, Dropbear) |
| `deploy.sh` | Run on your computer: checks, uploads, installs, verifies, rolls back on failure |
| `verify-device.sh` | Run on your computer: checks a device that runs ReaderOS |
| `ssh-test.sh` | Run on your computer: tests the root SSH access |
| `readeros-install.sh` | Runs on the device (started by `deploy.sh`): install or update engine |
| `readeros-update.sh` | Runs on the device: update an existing installation |
| `readeros-rollback.sh` | Runs on the device: return to the previous release |
| `readeros-recovery.sh` | Runs on the device: recovery tools |
| `usb-stage.sh` | Run on your computer: copies everything for an installation without a network onto the device's USB storage, and collects the results afterwards |
| `readeros-usb-setup.sh` | Runs on the device from its USB storage: backs up the root partition, verifies the backup, installs |
| `manifest.json` | Version, architecture, components, size and SHA-256 of every file |
| `SHA256SUMS` | Checksums of everything above |
| `README-DEPLOYMENT.md`, `README-RECOVERY.md` | This document and the recovery guide |

No private key is part of the package. The SSH host key is generated on the
device at the first start; of your own key pair only the **public** key is
copied.

## 2. Requirements

**Device**

* 32-bit ARMv7 CPU with VFPv3 (Cortex-A7/A8/A9 …), Linux. The UI is built
  with Go, whose runtime officially needs kernel 3.2 or newer; the installer
  warns on older kernels and checks that the binary really starts.
* 100 MB of RAM or more, about 60 MB free where ReaderOS is installed
  (`/opt/readeros` by default; the directory must support symbolic links).
* A Linux framebuffer (`/dev/fb0`), ideally with the i.MX EPDC update
  ioctls, and evdev input devices for touch and keys.
* **A root shell over SSH that already works** (for a Kindle: jailbreak plus
  a USB network / SSH package). `deploy.sh` uses it for the first install.
* systemd, upstart or SysV init (detected automatically).

**Your computer**: `sh`, `ssh`, `tar`, `gzip` and a SHA-256 tool (macOS or
Linux), and an SSH key pair (`ssh-keygen -t ed25519`).

## 3. Deploy

```sh
# 1. Does root SSH work?  (USB network: the device is 192.168.15.244)
./ssh-test.sh root@192.168.15.244

# 2. Check everything, change nothing
./deploy.sh --dry-run root@192.168.15.244

# 3a. First time on a device model nobody tested: install, start only SSH
./deploy.sh --takeover manual root@192.168.15.244
#     then on the device:  readeros start   (look at the screen)
#                          readeros recovery enable   (boot into ReaderOS from now on)

# 3b. Normal deployment: install, start, verify, boot into ReaderOS
./deploy.sh root@192.168.15.244

# 4. Optional: let the script reboot the device and check the cold boot
./deploy.sh --reboot root@192.168.15.244
```

Useful options: `-p PORT`, `-i IDENTITY`, `--authorized-keys FILE.pub`,
`--platform kindle|generic`, `--books-dir DIR`, `--base-dir DIR`,
`--keep-failed`, `--no-ui-walk` (`./deploy.sh --help`).

What `deploy.sh` does, in order:

1. verifies the packages against `SHA256SUMS` and refuses packages that
   contain anything that looks like a private key;
2. checks that it can log in as root with a public key;
3. checks CPU architecture, memory, free disk space and system version, and
   refuses a package built for another architecture;
4. uploads the packages (plain `ssh … cat >`, no scp or sftp needed);
5. runs `readeros-install.sh` on the device, detached from the SSH session
   so that a dropped connection cannot interrupt it. The installer
   * verifies the SHA-256 of the upload again,
   * unpacks into a new directory `releases/<version>` and checks every file
     against the manifest,
   * creates the configuration on a first install (never overwrites it),
   * makes sure `root` exists in `/etc/passwd`, `/etc/group`, `/etc/shadow`
     (it never sets or changes a password) and installs your public key,
   * backs up the reading data,
   * switches the `current` symbolic link atomically,
   * installs the boot services,
   * starts the services (SSH is started only if it is not running and is
     never restarted by an update),
   * waits until the new release answers and runs the self test (UI,
     library, PDF, touch and key path, brightness, Wi-Fi, battery, USB),
   * **rolls back automatically** when anything fails;
6. removes the upload;
7. verifies the result over a new connection, including a login on the
   ReaderOS SSH ports;
8. with `--reboot`: reboots and checks that SSH and the library come back;
9. prints the SSH address, the service status and the log location.

Exit codes: `0` success · `1` refused before anything changed · `3` update
failed and was rolled back · `4` first install failed (UI stopped, SSH kept)
· `5` no answer after `--reboot`.

### Slow or lossy links

`deploy.sh`, `verify-device.sh` and `ssh-test.sh` open a new SSH connection
for every step, each with a 15 second timeout. On a link where the handshake
itself takes that long (a busy Wi-Fi network, a device that dozes), open one
connection first and let the scripts reuse it. `READEROS_SSH_OPTS` is placed
in front of the built-in options, so its values win:

```sh
ssh -o ConnectTimeout=120 -o ControlMaster=yes -o ControlPath=$HOME/.ssh/ro-%C \
    -o ControlPersist=3600 -i ~/.ssh/readeros_ed25519 -p 2222 -Nf root@DEVICE
export READEROS_SSH_OPTS="-o ControlPath=$HOME/.ssh/ro-%C -o ConnectTimeout=120"
./deploy.sh -p 2222 -i ~/.ssh/readeros_ed25519 root@DEVICE
ssh -o ControlPath=$HOME/.ssh/ro-%C -p 2222 -O exit root@DEVICE   # when done
```

The value is split on spaces, so paths in it must not contain any. A shared
connection belongs to one port: the checks on the other ReaderOS SSH port
still open their own connection and use the timeout given here.

### Without a network: installation from the USB storage

When root SSH cannot be reached before ReaderOS is installed (no USB
network, a Wi-Fi link that drops the handshake), the device's own USB storage
carries the installation. Nothing travels over a network:

```sh
# device connected and in USB drive mode
./usb-stage.sh --authorized-keys ~/.ssh/readeros_ed25519.pub /Volumes/Kindle
# eject; on the device run readeros-setup/readeros-usb-setup.sh as root
#   KOReader: file browser > readeros-setup > long-press the file > "Execute script"
#   KUAL:     "ReaderOS setup" (stage with --kual)
# wait for "done" or "FAILED" in the top line of the screen, reconnect, then
./usb-stage.sh --collect ./device-results /Volumes/Kindle
```

`readeros-usb-setup.sh` runs detached from the program that started it and

1. writes read-only facts about the device to `report/` (input devices,
   frame buffer, front light, power, boot jobs, firewall);
2. checks the packages against `SHA256SUMS`;
3. writes an image of the root partition and an archive of `/var/local` to
   `backup/`, reads the image back and compares its length with the
   partition. **Without a verified image nothing is installed**;
4. runs `readeros-install.sh` with `--takeover manual` (change it with
   `usb-stage.sh --takeover`): the files and the SSH service are installed,
   the device keeps booting into its own interface;
5. writes the state of the services to `report/`.

`status.txt` ends with `RESULT=ok` or `RESULT=failed`, `STEP=` and `REASON=`.
`--collect` copies everything back and verifies the image again on the
computer. Keep that image: it is the only way back to the exact system the
device had before.

#### Trying the screen, then booting into ReaderOS

`usb-stage.sh` also writes `readeros-usb-trial.sh` next to the setup script.
It is for a device that has ReaderOS in manual mode and is started the same
way:

```sh
./usb-stage.sh --authorized-keys KEY.pub --trial-enables-boot /Volumes/Kindle
```

1. A package of another version than the installed one is installed first, as
   an update (manual mode is kept, the old release stays for a rollback).
2. Another reading program (KOReader) is **ended**, not paused. Such a
   program takes the touch screen and the page keys for itself (`EVIOCGRAB`)
   and keeps them for as long as its process exists, so a paused one leaves
   ReaderOS with a screen that shows the library but ignores every touch.
   The device's own interface, which comes back when that program ends, is
   held the same way that program holds it (status bar off, window manager
   paused; `TRIAL_HOLD_CMD` / `TRIAL_RELEASE_CMD` in `setup.conf` replace the
   defaults). Then the ReaderOS screen is started for this session only.
3. Within `--trial-wait` seconds (default 240) somebody has to open any book
   on that screen. A touch or page key that reaches ReaderOS and changes what
   is shown proves that the panel can be read and that touches land where
   they should. The power key is no proof.
4. Without the proof ReaderOS stops and the device's own interface gets the
   screen back; nothing was changed. `status.txt` says whether no touch
   arrived at all or touches arrived without effect. `report/` holds two
   screenshots of what ReaderOS rendered and `trial-input.json`: every input
   device with its name, axis ranges, who holds it (`grab`: `held` by
   ReaderOS, `busy` = another program has it), the number of raw events and
   the newest of them as `type/code/value`. `readeros ctl input` prints the
   same at any time.
5. With the proof and `--trial-enables-boot`, `readeros recovery enable
   --probation` makes ReaderOS the boot interface and the device reboots.

The first boot is **on probation**: ReaderOS shows a question that has to be
answered on the screen with two buttons in two different places within
`GATE_PROBATION_SEC` (300 s); otherwise ReaderOS disables itself and the stock
interface starts. A screen that cannot be read or operated can therefore not
lock anybody out, and both page keys held down for 5 seconds leave ReaderOS at
any time (README-RECOVERY.md).

## 4. What is where on the device

| Path | Content | Touched by an update |
| --- | --- | --- |
| `/opt/readeros/releases/<version>/` | One complete release: `bin/readeros`, `runtime/`, `tools/`, `services/`, `config/` (templates), `assets/` | a new directory is added |
| `/opt/readeros/current` → `releases/<v>` | The active release (symbolic link, switched by `rename(2)`) | switched |
| `/opt/readeros/previous` → `releases/<v>` | The release a rollback returns to | switched |
| `/opt/readeros/recovery/` | Known-good copies of the UI binary (supervisors, recovery screen) and of the SSH server | only after a release passed all checks |
| `/opt/readeros/tools/` | `readeros`, `readeros-*.sh` (known-good copies) | only after a release passed all checks |
| `/opt/readeros/app`, `runtime`, `assets`, `config`, `logs` | Convenience links into the active release, `/etc/readeros` and the log directory | – |
| `/etc/readeros/` | `layout.conf`, `device.conf`, `readeros.conf`, `ssh/authorized_keys`, `ssh/dropbear_ed25519_host_key` | never overwritten |
| `/var/lib/readeros/` | Reading data: positions, bookmarks, highlights, notes, handwriting, settings, `backups/`, `cache/` (covers, PDF text and metadata) | never (backed up first) |
| `/var/log/readeros/` | Logs, rotated at 512 kB, 3 old files each | – |
| `/var/run/readeros/` | Sockets, pid and state files (volatile) | – |
| `/mnt/user/Documents/Books/` | Your PDFs and game records, sorted by folder: `Scores/`, `Copybooks/`, `Go/`, `Drawings/`, `Gallery/` (see section 6). Anything copied here is found automatically | never |
| `/mnt/user/Documents/Dictionaries/` | StarDict dictionaries for the lookup on the search page and in books (see section 6) | never |
| `/mnt/user/Documents/Exports/` | Notes exported with `readeros ctl export-notes` (TXT, Markdown, JSON), collected logs | never |

On a **Kindle** the installer writes a different `layout.conf`, because
`/var/lib` and `/var/log` are not persistent there: reading data in
`/var/local/readeros`, logs in `/var/local/readeros/logs` (linked from
`/var/log/readeros`), books in `/mnt/us/documents/Books`, exports in
`/mnt/us/documents/Exports`. The root file system is remounted read-write
only while the installer writes to it.

**The power-off picture.** E-ink keeps its last picture without power, so
what is painted right before the device powers off or reboots stays on the
screen while it is off and during the first seconds of the next boot.
ReaderOS paints `assets/poweroff.png` of the active release there (a
1264x1680 8-bit gray PNG; other sizes are fitted). To use another picture,
replace `device/assets/poweroff.png` before building the package, or point
`POWEROFF_IMAGE` in `readeros.conf` at a PNG on the device.
`native/cmd/mklogo` makes such a picture from a logo:
`go run ./cmd/mklogo LOGO.png OUT.png 1264 1680 421` (canvas size, width of
the logo). It is painted for every power-off and reboot, also for a
`reboot` typed over SSH; see "Power-off and reboot on a Kindle" in
README-RECOVERY.md.

Outside these directories the installer creates or changes only: the init
files (`/etc/systemd/system/readeros*.service`, or
`/etc/upstart/readeros*.conf`, or `/etc/init.d/readeros` with its runlevel
links), a `readeros` link in `/usr/local/bin` or `/usr/bin`, and — only if
`root` is missing there — lines in `/etc/passwd`, `/etc/group`,
`/etc/shadow` (a `*.readeros-backup` copy is kept).

## 5. Boot, services and failure handling

```
kernel → drivers → root file system → init
   ├─ readeros-ssh.service        Dropbear, independent of everything else
   ├─ readeros-hardware.service   frontlight, battery, power, Wi-Fi, USB
   └─ readeros.service            the UI: starts directly in the library
```

Each service is one supervisor (`readeros supervise app|hardware|ssh`,
running from the known-good binary in `/opt/readeros/recovery`) that

* restarts its process when it exits or crashes (delay growing from 1 s to
  30 s),
* kills and restarts it when it does not answer its health check — at start
  (`START_TIMEOUT_SEC`) or later (`HEALTH_FAILURES` missed checks),
* is itself restarted by the init system (`Restart=always` / `respawn`).

When the UI fails `CRASH_LIMIT` times in a row the supervisor rolls back to
the previous release (once per boot). If that is not possible or does not
help, it starts the **recovery screen**: a minimal mode of the known-good
binary that needs no library, no PDF engine and no hardware service and
offers restart, rollback, reboot, power off and the SSH address.

The SSH service has no dependency on the other two, runs from its own
known-good copy of the server and is not touched by updates, rollbacks or UI
crashes. The UI can therefore never take the remote access down with it.

**Kindle:** an upstart task `readeros-gate` starts `on starting lab126_gui`
and keeps the stock interface from starting while ReaderOS owns the screen.
It lets the stock interface through when ReaderOS is disabled, was stopped,
did not answer within `GATE_TIMEOUT_SEC` (90 s) or failed to come up on
three boots in a row — so a broken ReaderOS ends in the stock interface, not
in a dead screen. With `--takeover manual` the gate job is not installed at
all; `readeros recovery enable` installs it. *(Unverified on hardware.)*

Kindle specifics taken from a firmware 5.15.1.1 root file system (Oasis 2):
`/var` is a tmpfs and `/var/local` and `/mnt/us` are mounted later, so the
boot script waits for the mount points named by `DATA_MOUNT` / `BOOKS_MOUNT`
in `layout.conf` before it touches the data directory; the jobs start
`on started filesystems` and stop `on stopping filesystems`.

## 6. SSH

* Server: Dropbear, static ARM binary. Ports `22` and `2222`
  (`SSH_PORTS`); the second port keeps ReaderOS reachable when another SSH
  server already owns port 22.
* Authentication: **public key only** by default. `SSH_PASSWORD_AUTH=1` in
  `/etc/readeros/readeros.conf` additionally allows the root password of
  `/etc/shadow`.
* Keys: `/etc/readeros/ssh/authorized_keys` (mode 600, directory 700). Add
  one more with `readeros recovery add-key FILE.pub`.
* Host key: ed25519, generated on the device at the first start, mode 600.
  It survives updates, so there is no host-key warning after one.
* Address: with USB networking the device is `192.168.15.244`; set the USB
  network interface of your computer to `192.168.15.201`, netmask
  `255.255.255.0`. On a Kindle the USB port is switched to the network at
  boot (`USB_DEFAULT_MODE=network` in device.conf; `keep` leaves it a USB
  drive, and *Settings* switches at any time). The hardware service keeps
  trying for about five minutes at boot, because the system service that
  switches the gadget (volumd on a Kindle) starts later than ReaderOS.
* Bound to the cable: on a Kindle the Wi-Fi radio is switched off after a
  boot (`WIFI_AT_BOOT=off`) and the firewall lets SSH in on the USB network
  only (`SSH_FIREWALL_CMD`, run for every SSH port each time the listener
  starts; the stock firewall drops everything else).
* Rescue mode is the second way in when something is wrong: it turns Wi-Fi
  on and lets SSH in over Wi-Fi as well (`SSH_RESCUE_OPEN_CMD`), still with
  the key only, until the next boot. It is switched on by `readeros rescue
  on`, by the button on the recovery screen, and by itself when the reader
  UI cannot run (the recovery screen comes up) or the boot gate has to give
  up on ReaderOS. The recovery screen and *Settings* then show the Wi-Fi
  address. The computer and the device have to be in the same network.

```sh
ssh -p 2222 root@192.168.15.244
scp -P 2222 book.pdf root@192.168.15.244:/mnt/us/documents/Books/     # Kindle path
ssh -p 2222 root@192.168.15.244 'cat > /mnt/us/documents/Books/book.pdf' < book.pdf
```

A copied PDF appears in the library by itself (the Books directory is
rescanned periodically and on *Rescan*). A file that is still being copied,
is damaged or is not a PDF is skipped and listed as such; it never blocks
the library.

### Sorting by folder: books, piano scores, copybooks, game records, gallery

The folder a file lies in decides what it is. Nothing is guessed from the
file name, and the type is not set on the device: that sorting is done on a
computer (USB storage mode, or `scp`) by dragging files between folders.
ReaderOS creates these folders at its first start (an existing folder of the same type, such as `06_素描`, is used instead). Inside a type the user
groups things with sub-folders, which the shelves show as they are (below).

| Folder inside `Books/` | Takes | Shown as |
|---|---|---|
| `Scores/` (also `钢琴谱`, `乐谱`, `琴谱`, `曲谱`) | PDF | Piano score: whole pages, page keys turn pages |
| `Copybooks/` (also `字帖`) | PDF, PNG, JPG | Copybook for handwriting practice (below) |
| `Go/` (also `围棋`, `棋谱`, `Weiqi`) | SGF, PDF | Game record of Go on a board (below); a PDF there is read like a book and listed with the games |
| `Drawings/` (also `素描`, `Drawing`, `Sketches`) | PNG, JPG, PDF | Drawing (素描): a picture is shown like a copybook (below); a PDF is a book of drawings and is read like a book (from 1.0.24) |
| `Gallery/` (also `图库`, `Covers`, `封面`, `Pictures`, `图片`) | PNG, JPG | Not content: the gallery of pictures that covers are chosen from |
| anywhere else, sub-folders included | PDF | Book |

Folder names are matched without regard to upper and lower case; sub-folders
of a sorting folder belong to it. A file moved from one folder to another
stays the same book (it is recognised by its content): position, notes and
handwriting move with it. So does a file that is given another name on the
computer, and it shows the new name as its title (`title - author.pdf`
gives both); a title or an author typed on the device is kept.

*Numbers in front of folder names.* A folder may carry a number that only
keeps the folders in the order wanted on the computer: `02_钢琴谱`,
`3-楷书`, `1. Bach`, `2、行书` (one to three digits, then `_`, `-`, `.` or
`、`). The number is not part of the name: `02_钢琴谱` is the scores folder,
the folder `3_楷书` is shown as *楷书*, and folders with numbers come in
the order of their numbers (2 before 10). A year is not such a number
(`1939 镰仓` keeps its name). When the storage has a folder of a type under
another name, the empty folder ReaderOS made for that type is removed.

*A shelf for the books.* Books need no folder, but a folder named `书架`
(also `书籍`, `图书`, `阅读`, `Shelf`, `Reading`, with or without a number) is
taken as the shelf of the books: the folders inside it are what the shelf
shows.
With that, a whole collection can be kept on the computer as one folder and
copied as it is:

    Books/01_书架/中国古典/红楼梦.pdf        book, in the folder 中国古典
    Books/01_书架/陀思妥耶夫斯基/封面.jpg    the picture of that folder
    Books/02_钢琴谱/肖邦/夜曲/夜曲全集.pdf   piano score, in 肖邦 > 夜曲
    Books/03_字帖/3_楷书/多宝塔碑.pdf        copybook, in 楷书
    Books/04_围棋/吴清源/1_十番棋/…/x.sgf    game record, in its folders

*EPUB.* ReaderOS reads PDF. `native/cmd/mkbook` turns an EPUB into a PDF
on the computer (`go run ./cmd/mkbook [-out DIR] [-font-size 10.5]
BOOK.epub ...`): the chapters are joined, set in one plain style on pages of
the size and proportions of the screen (a page fills it at its real size,
about 25 lines of 50 letters), and printed by an installed Chromium browser
(Google Chrome, Chromium or Edge) that runs without a window, with a profile
of its own and without the network. No word is split at the end of a line,
so every word can be selected, looked up and searched. Copy-protected books
are refused.

*Upgrading from 1.0.9 or earlier.* Those versions recognised piano scores by
their file names or by a button on the device. With the first start of a
version that sorts by folder, the files that were scores are moved into
`Books/Scores/` once (never over an existing file; a file that cannot be
moved stays where it is and becomes a book). Nothing else is moved.

**Shelves.** The library ("书架") has one shelf per type, in this order:
阅读 (books), 琴谱 (piano scores), 字帖 (copybooks), 棋谱 (game records),
素描 (drawings, from 1.0.22). Up
to 1.0.11 there was a fifth shelf with everything; it is gone, and a device
that was left on it opens on 阅读.

**Folders on the shelves.** A shelf shows what lies in the folder of its
type, as it was sorted on the computer: first the folders, then the books
that lie beside them. There is no second row of buttons; a book can be put
into another folder or into a group of its own from its page (below).

* A **folder** is a tile that looks like a small stack of sheets, with its
  name and the number of books in it (at any depth). A tap goes into it;
  the arrow above the tiles, beside the path, goes out again, to the page
  that was left. A tap on the button of the shelf that is shown goes back
  to its top. Folders may be as deep as wanted
  (`陀思妥耶夫斯基/中文`, `陀思妥耶夫斯基/英文`). The folder that was open
  is remembered per shelf, over a restart too.
* A folder is shown while there is at least one book somewhere inside it.
* **The picture of a folder.** A picture named `封面`, `cover` or `folder`
  (`.jpg`, `.jpeg` or `.png`) inside a folder is shown on its tile in place
  of the name. It is replaced like a book: put another file of that name
  into the folder on the computer. Format as for covers: portrait 3:4, about
  600 × 800 px, grayscale; anything else is cropped around its centre. Such
  a picture is never a book, a copybook or a picture of the gallery. The
  folders of the types themselves (`01_书架`, …) have no tile, so a picture
  there is not used.
* **Groups made on the device** (from 1.0.18; up to 1.0.16 they were the
  "sections" in a second row of buttons, 1.0.17 did not show them). *Group*
  on the page of a book lists the folders of its shelf and *New group…*:
  the book is then shown in that folder or group, at the top of its shelf,
  and nowhere else. **No file is moved**: the library remembers the place
  with the reading data, so copying the collection from the computer again
  changes nothing. A group that is no folder of the storage is a tile like
  a folder for as long as it holds a book; inside it, the pencil beside the
  path renames it or dissolves it (its books go back to where their files
  lie). *Back to its own folder* on the page of a book takes one book back.
  Folders of the storage are renamed on the computer, not on the device.
  The game records are found by their folders only and have no groups.

**Inside a folder of game records.** A collection of games has hundreds of
files that look alike. The shelf of the game records shows its folders as
tiles like every shelf (a player, say, with a picture); inside one of them
it is a list and not a row of covers: one
row for each folder (with the number of games in it, at any depth) and each
file, in the order of the names on the storage. The page keys turn the
pages of a long folder. A row shows
the name of the file (without the extension, underscores as spaces), so the
names given on the computer are what is seen: `1939-12-26 执黑 木谷实
中盘胜.sgf`. A game opens on its board at once and returns to the same page
of the list; its row then says how far it was looked at. A file that lies in
two folders is in
both lists and is one game with one position. The title of a record
(search, page of the record) is the name the record gives itself (`GN`),
else the name of its file. A PDF in the folder is listed with the games and
opens the page of the book.

**Game records of Go.** An `.sgf` file in `Go/` opens on a board (9 to 19
lines). The page keys, a swipe and a tap on the right or left half of the
board step through the game; the buttons below jump to the start, ten back,
one back, one on, ten on, the end, open the number line, and switch the
numbers of the moves on the stones on and off. Shown are the setup and
handicap stones, captures, the last move, labels and marks of the record,
the players with their ranks and captured stones, and the comment of the
move (a tap on a long comment shows all of it). Only the **main line** is
shown: where the record has variations, the line under the board says how
many were left out. Text is read as UTF-8, else as GBK. The position is
remembered like the page of a book. Records cannot be edited or annotated.

**Reading: the bars.** A tap in the middle of a page shows two bars. The
lower one has icons only: bookmark, pen, search, jump, rotate.

* **Jump** opens a number line: tap or drag the knob, move it by one with
  the arrows or the page keys, or tap the number field beside it and type a
  page. Bookmarks are marked above the line. Nothing moves before the
  tick is pressed; a typed number inside the book jumps at once.
* **Pen** starts a note on the page. Everything written until *done* (the
  tick) is one note; the *T* button gives it a typed text. A note with text
  and no stroke is stored as a plain note of the page. In the lists a
  handwritten note shows how many strokes it has, or, once it has text, how
  long the text is and the text. The other buttons: undo the last stroke,
  clear the page, **history** (the notes of this page, each with *edit
  text* and *delete*), and the **eraser**. The eraser works on this note or
  on the earlier ones (its second row chooses) in three sizes, and cuts
  strokes where it passes.
* A stroke becomes a **straight line** from its first point to the finger
  when the finger rests for three seconds without lifting; the line then
  follows the finger until it lifts.
* A note with text shows a small *T* mark beside its strokes; a tap on it
  (outside the pen mode) shows, edits or deletes the note.

`ink.json` keeps all strokes of a page in one list, as before, and says per
note how many of them are its own: after a rollback to 1.0.10 the
handwriting is still shown.

**The gallery and the covers.** Pictures get into the gallery with a
computer: put them into `Books/Gallery/` (the dashboard keeps it as
`05_图库`). On the device, *Settings > Gallery* shows them; a tap on a
picture shows it as large as the screen (tap right or left, or the page
keys, for the next and the one before; the bar below it goes back or deletes
the picture). On the page of a book, *Change cover > Choose from the
gallery* makes one of them the cover.

From 1.0.19 the gallery has **folders**, like the shelves: folders made
inside the gallery folder, at any depth, in the order of the numbers in
front of their names (`2_旅行`), which are not shown. Pictures follow the
numbers in front of theirs (`03_….jpg`).

A folder can be **locked**, which is done with the dashboard on the
computer (加密…). It then holds a `vault.json` and one `.rosp` file per
picture instead of the pictures; the format is the `vault` package
(`native/internal/vault`, the same file as in the dashboard).

* The device shows that the folder is there, with a lock and the number of
  its pictures. A tap asks for the password of the folder; working it out
  takes a few seconds, on purpose.
* What the password opens is kept in memory only: no copy in the cache, no
  name in the log. The folders are locked again when the device sleeps, when
  the lock screen comes, when the gallery is left, and with 锁上.
* The password typed last is tried first on the next locked folder, so
  folders with one password ask once.
* The cover picker does not offer locked folders: a cover is a copy that
  anyone can see.
* A forgotten password cannot be recovered. Pictures and folders are added,
  renamed, locked and unlocked on the computer; the device only shows and
  deletes.

* The book gets **its own copy** of the picture (with its reading data, in
  `books/<id>/cover.png`). Deleting the picture from the gallery, on the
  device or on a computer, changes no cover. The copy is removed when the
  book gets another cover.
* A picture named like the file of a book (`My Book - Author.pdf` →
  `My Book - Author.png`) or like its title (`My Book.jpg`) becomes the cover
  of that book by itself, once, when it appears or is replaced. A cover
  chosen on the device afterwards stays.
* Recommended: **PNG** (JPG for photographs), portrait **3:4**, about
  **600 × 800 px**, grayscale. Other sizes work: the picture is cropped
  around its centre to 3:4 and kept at 432 × 576, 8-bit gray, which is all
  the panel can show. Large photographs only cost scanning time.

**Books: the size of the page.** On the upright screen a book shows the
whole page. On a screen that lies on its side that would leave the page
small between two white bands, so there (from 1.0.20) the page is as wide as
the screen and is read in parts from top to bottom, two for the usual page:
the page keys, a tap or a swipe go to the lower part and then to the next
page, and two short ticks at the edges mark where the part before ended.

A book whose print is small can be enlarged: the *aA* button of the reader's
bar shows the buttons of the view, laid out as those of the copybooks:

* bottom corners: smaller and larger, 100 % to 180 % in steps of 10; beside
  them *Reset* and the enlargement;
* an arrow in the middle of each edge: move the window by an eighth of the
  screen. Left and right stay for the whole book (the margin that is cut
  off is the same on every page); up and down last until the next page turn;
* top right: done.

The page keys still go through all of an enlarged page, part by part, so
nothing is skipped. A change of the enlargement keeps the line at the top of
the screen there. The enlargement is stored per book and per direction of
the screen (`books/<id>/view.json`). Highlights, notes and handwriting keep
their places: they are stored in the coordinates of the page. Piano scores
keep their own layout and have no enlargement. A whole page is rendered at
the enlarged size (at most 13 million pixels), and only two such pages are
kept in memory instead of three.

**The front light while reading.** The sun at the end of the reader's bar
(books and scores), beside *Rotate* in the buttons of a copybook and at the
right of the head of a game record opens the brightness control over the
page; a tap beside it closes it.

**Copybooks and drawings.** A PDF or a picture in `Copybooks/`, and a
picture in `Drawings/`, opens in the copybook view (a PDF in `Drawings/`
is read like a book from 1.0.24). A copybook is a picture, whatever its format: nothing in it is treated
as text (no search, no notes, no reading order). The screen is a window onto
the page, placed with buttons that lie where they act:

* an arrow in the middle of each edge of the screen: move the window that
  way, by an eighth of the screen;
* bottom corners: smaller (left) and larger (right), 100 % (the whole page
  fits) up to 160 % in steps of 5 %; beside them *Whole page* with the
  enlargement and, for a PDF with several pages, the page number (tap: go
  to a page);
* for a picture whose window can move: beside each arrow a button that goes
  straight to that edge of the picture.
* top left: back; top right: rotate, and the button that hides all buttons.

With the buttons hidden nothing but the page is on the screen, and touching
it does nothing, so that a hand can rest on it; a tap in the **top right
corner** brings the buttons back. The page keys turn the pages of a copybook
with several pages; the window stays at the same place on every page. For a
picture (one page) the page keys move the window most of a screen (3/4) on
instead.

A picture whose long side is at least twice its short side is a **scroll**
(a 手卷 or a hanging scroll): at 100 % its short side fills the screen, and
it is read along its length. A wide scroll opens at its right end and the
page keys go to the left, the order of Chinese calligraphy; the button
*从右往左 / 从左往右* in the bottom right turns that, and is stored. *Whole
page* is called *Reset* for a scroll. Page, enlargement, place and reading
order are stored per copybook.

*From 1.0.23* a picture can carry its **reading order in the file**: a
JPEG comment segment or a PNG `tEXt` chunk `ReaderOS-Order` with the value
`rtl`, `ltr`, `ttb` or `btt` (written by the dashboard on the Mac; see
`native/internal/core/pictureorder.go`). Such a picture is a scroll whatever
its shape: at 100 % it fills the screen across its order (the height for
`rtl`/`ltr`, the width for `ttb`/`btt`), it opens at the end where the
order starts, and the page keys move along it towards the other end. The
order is shown in the bottom right but cannot be changed on the device; when
it changes in the file, the picture opens again at its start. Only the visible part is
rendered (the PDF helper's `region` command), so memory and time do not grow
with the enlargement.

**Dictionaries.** ReaderOS reads dictionaries in the **StarDict** format
from the folder `Dictionaries/` next to the books
(`/mnt/us/documents/Dictionaries` on a Kindle, which is the folder
`dictionaries` the stock system made there: the storage does not tell upper
from lower case; `DICT_DIR` in `layout.conf` names another place). No dictionary is part of the package. A dictionary is
the files `NAME.ifo`, `NAME.idx`, `NAME.dict.dz` (or `NAME.dict`) and,
optionally, `NAME.syn`, in the folder itself or up to two folders below it;
it is found without a restart. Words are looked up in two places:

* on the search page: the word that was typed comes first in the results
  (*全部*), and the choice *词典* lists it with the words that begin the
  same way;
* in a book with a text layer: select a word (long press) and tap the book
  button of the selection bar.

A short article opens as a card over the page, a long one takes the screen
and is turned with its buttons or the page keys. When the word itself has no
article, the base form of an English word is tried (*walked* → *walk*, also
through the dictionary's own `.syn` file) and the beginning of a Chinese
phrase (*学习了* → *学习*). The device keeps one word in 32 of each index in
memory and reads a few kilobytes per lookup, so a dictionary of a million
words costs about a megabyte of memory; the first lookup after a start reads
each index once. Not supported: a compressed index (`.idx.gz`: unpack it),
pictures and sounds in articles, markup (it is reduced to plain text).

`native/cmd/mkdict` converts free dictionary data into such files on the
computer (`go run ./cmd/mkdict -format ecdict|cedict|tsv -name NAME -in FILE
-out DIR/base`): ECDICT (English words, Chinese meanings), CC-CEDICT
(Chinese words, pinyin, English meanings) or a tab-separated list of your
own, and `-format moe` the spreadsheet of a dictionary of the Ministry of
Education of Taiwan (國語辭典簡編本: Chinese meanings; its licence, CC BY-ND
3.0 TW with a usage notice, forbids changing the entries or converting them
to simplified characters, so the articles stay traditional and `-cedict
FILE` adds the simplified spellings to the index only). Keep the source's
licence text beside the converted files. Dictionaries are shown in the order
of their paths; number the folders (`1-…`, `2-…`) to choose it. `go run
./cmd/mkdict -lookup WORD -in DIR` prints what the device would find.

**Deleting.** *Delete* on the page of a book removes its file from the
device after a confirmation, and after the screen passcode when a passcode
lock is set. Position, notes and handwriting are kept in the data store, as
when a file is removed on a computer: the same file put back has them again.

**Exporting notes.** There is no export on the device. From a computer:

```sh
ssh -p 2222 root@192.168.15.244 readeros ctl export-notes md     # or txt, json
```

writes `readeros-notes-<time>.md` into the Exports folder
(`/mnt/us/documents/Exports` on a Kindle) and prints its path; copy it with
`scp` or over the USB storage.

**What the settings do not offer.** The settings on the device are four
pages: display, connection, device, gallery. Recovery tools (restart the
interface, roll back, return to the stock system) are not reachable from
them: use `readeros recovery …` over SSH. The recovery screen itself still
comes up on its own when the interface cannot run.

## 7. Managing an installed system

```sh
readeros status                 # services, versions, SSH address, paths
readeros restart [app|hardware|ssh|all]
readeros stop | start           # stop never touches SSH unless you name it
readeros logs [app|hardware|ssh|install|boot] [-n N] [-f]
readeros rollback [--yes] [--to VERSION] [--restore-data]
readeros recovery status|enter|exit|disable|enable|repair-ssh|add-key|collect-logs|…
readeros health                 # self test including the running services
readeros releases               # installed releases
readeros ssh-info
```

The service names are `readeros.service`, `readeros-hardware.service` and
`readeros-ssh.service` (systemd units, upstart jobs `readeros`,
`readeros-hardware`, `readeros-ssh`).

## 8. Update and rollback

Update: run `./deploy.sh root@device` with the new package. Or copy
`readeros-device.tar.gz` to the device and run

```sh
readeros update --package readeros-device.tar.gz --package-sha256 <sha256>
```

The runtime bundle only has to be given when the new release needs another
runtime version. An update never deletes anything in place: the new release
is unpacked next to the old one, the link is switched, and the old release
stays as `previous`. Releases older than that are moved to
`releases/.trash` and removed there. No script contains a recursive delete
of a system directory.

Rollback: `readeros rollback` (asks; `--yes` does not). It switches the link
back, restarts UI and hardware service and waits for them. The reading data
is not touched unless you add `--restore-data`, which puts back the backup
taken before the update and moves today's data to `backups/replaced-<time>`.

## 9. Hardware adaptation

Every hardware function has a real adapter and a simulated one behind the
same interface (`native/internal/hal`):

| Function | Real adapter | Configuration keys (`/etc/readeros/device.conf`) |
| --- | --- | --- |
| E-ink display: init, full / page / interface / fast refresh | Linux framebuffer + mxcfb `SEND_UPDATE` / `WAIT_FOR_UPDATE_COMPLETE` ioctls; falls back to a plain framebuffer | `FB_DEVICE`, `EPDC_VARIANT`, `EPDC_WF_FULL`, `EPDC_WF_PARTIAL`, `EPDC_WF_UI`, `EPDC_WF_FAST`, `FB_INVERT` |
| Rotation, portrait / landscape | software rotation of the canvas and of the touch coordinates | `DISPLAY_ROTATION` |
| Touch | evdev multitouch (protocol A and B) and single touch | `INPUT_DEVICES`, `INPUT_GRAB`, `TOUCH_SWAP_XY`, `TOUCH_MIRROR_X`, `TOUCH_MIRROR_Y` |
| Keys (page forward / back, power, home) | evdev key events | `INPUT_DEVICES` |
| Frontlight | sysfs backlight class, a command, or the power daemon of a Kindle | `FRONTLIGHT_BACKEND` (`auto`, `sysfs`, `powerd`), `FRONTLIGHT_PATH`, `FRONTLIGHT_LEVELS`, `FRONTLIGHT_SET_CMD`, `FRONTLIGHT_POWERD_GET`, `FRONTLIGHT_POWERD_SET` |
| Battery | sysfs power_supply class | `BATTERY_PATH` |
| Sleep / wake / power off / reboot | `/sys/power/state` or commands | `POWER_SUSPEND_CMD`, `POWER_PRE_SUSPEND_CMD`, `POWER_POST_RESUME_CMD`, `POWER_REBOOT_CMD`, `POWER_SHUTDOWN_CMD` |
| Wi-Fi scan / connect / disconnect / status | wpa_supplicant control socket | `WIFI_IFACE`, `WPA_CTRL_DIR`, `WIFI_ENABLE_CMD`, `WIFI_DISABLE_CMD`, `WIFI_DHCP_CMD` |
| USB storage / USB network | commands that switch the gadget | `USB_NETWORK_CMD`, `USB_STORAGE_CMD`, `USB_IFACE`, `USB_ADDRESS`, `USB_DEFAULT_MODE` |

Most values are detected automatically; set a key only when the detection is
wrong. `readeros selftest --services` shows what was detected (display size
and refresh counters, input devices, frontlight, battery, Wi-Fi, USB).
A capability whose device node is missing is reported and switched off; the
rest keeps working (reading works without the hardware service).

**The front light of a Kindle.** The stock power daemon (`powerd`) owns the
light: it has its own table from level to LED current (far from linear: on
an Oasis 2 level 12 of 24 is raw 68 of 4095, level 24 is raw 1448) and, with
its automatic brightness on (`flAuto`), it sets the light again whenever the
room changes. Writing the sysfs file beside it gave levels that jumped, were
far too bright in the lower half, and were taken back by the daemon. So on a
Kindle (`FRONTLIGHT_BACKEND=auto`) ReaderOS asks the daemon instead
(`lipc-set-prop com.lab126.powerd flIntensity N`, the range from
`flMaxIntensity`), and the first change of the brightness on the device
switches the automatic brightness off (`flAuto 0`): what is set by hand
stays. `FRONTLIGHT_BACKEND=sysfs` brings the old behaviour back.
*(Verified on the Oasis 2 by hand with these commands; the released code
path is exercised with stand-in commands in the tests.)*

**Saving power while nobody reads** (from 1.0.20). The front light is off
while the device sleeps and at its lowest step while the passcode is asked
for (never brighter than the reader had it); the reader's own level comes
back with the unlocked screen. That level is written to `light.json` in the
data directory while the light is down, because the boot gate starts the
interface again shortly after a boot, and what the hardware reports then is
the dimmed light. A passcode screen that nobody answers goes back to sleep
after one minute instead of `IDLE_SLEEP_MIN`; before any idle sleep the
hardware is read once more, so that a computer on the USB network that was
attached meanwhile keeps the device awake. The library is not looked at
while the passcode screen is shown. Wi-Fi is left as the user set it.
*(Exercised on simulated hardware; the real light and the real suspend are
for the device to show.)*

**Many files at once** (from 1.0.21). While the library is on screen the
interface looks at the book folder every two minutes (every five seconds
before 1.0.25: one look walks the whole folder, about 1.5 s on the Kindle
with 8000 files) and scans it when something changed; waking up and 刷新
look at once. A computer that sends thousands of files in batches made
it scan with every batch: reading the new files and rewriting the index
while the storage was taking the next ones. On 2026-12-08 an Oasis 2 froze
in such a sync (about 2900 game records being read while 80 MB PDFs
arrived; the kernel log of the freeze did not survive the restart, so this
is the suspect, not a proven cause). `readeros ctl scan-hold SECONDS` asks
the folder check to wait (at most ten minutes, `0` ends it); the Kindle
dashboard sends it with every step of a sync and ends with
`readeros ctl rescan`, which scans once and ends the hold. A hold that
nobody renews runs out by itself, and 刷新 on the page is never held.
Two more things from the same evening: a book folder that cannot be read to
its end (the storage is remounted shortly after a boot) is no longer
scanned, because every file that was not reached counted as removed and was
read again afterwards; and a file that only moved (a renamed folder) is no
longer logged as removed, one line `files moved` says how many there were.
*(Exercised on simulated hardware and in the release check; whether it
keeps the device from freezing only a large sync on the device can show.)*

**One unlock per boot.** The boot gate of a Kindle starts the interface
again about twenty seconds after the boot, when the stock interface has let
go of the screen. A passcode typed before that would be asked for twice, so
an unlock is noted in `/run/readeros/unlocked` together with the boot id of
the kernel: an interface that is restarted in the same boot (the gate, an
update, a crash) comes up unlocked if the screen was unlocked. Locking, the
sleep and every new boot ask for the passcode as before; the note is lost
with the power.

**Wi-Fi at boot.** The hardware service switches Wi-Fi off at boot when the
setting says so, also against the stock system that switches it on a little
later. It stops doing that the moment Wi-Fi is switched on from the device
or over SSH.

**Times of a FAT storage.** A FAT file system keeps times in steps of two
seconds and may round them the other way after a restart. A file with the
same size whose time moved by less than two seconds is the same file and is
not read again.

**First start on real hardware — things to check**, because none of this
could be tested without the device:

1. The picture: if the screen stays unchanged, try the other
   `EPDC_VARIANT` values; if it is mirrored, rotated or inverted, set
   `DISPLAY_ROTATION` / `FB_INVERT`.
2. Touch: if taps land in the wrong place, set `TOUCH_SWAP_XY` /
   `TOUCH_MIRROR_X` / `TOUCH_MIRROR_Y`.
3. Frontlight and battery: `FRONTLIGHT_PATH`, `BATTERY_PATH`.
4. Kindle: the `lipc-set-prop` commands for Wi-Fi and USB in `device.conf`,
   the upstart start event and the behaviour of the gate; suspend and wake
   with the stock power daemon running.

After changing `device.conf`: `readeros restart`.

## 10. Tests

`tests/device/predeploy.sh` in the source tree builds the packages and runs
the pre-deployment tests; `build/predeploy-report.txt` is its report.

| Requirement | How it is tested here |
| --- | --- |
| ARM architecture, shared-library dependencies | ELF headers and ARM build attributes of the three packaged binaries: 32-bit ARMv7 hard-float, static, no interpreter, no `NEEDED` entry |
| Package / root file system integrity | checksums, manifest of every file, tar contents (owner, no links, no absolute paths), no key material, shell syntax (`sh`, `dash`), service files |
| init start, UI auto-start | sandbox install; repeated cold boots through the boot script; unit / job files for systemd, upstart and SysV as the installer writes them |
| SSH login, root permissions | real Dropbear (host build of the same source) in the sandbox: key login, refused keys, refused passwords, file permissions, restart, surviving sessions. The login user in the sandbox is the developer account; `root` is exercised only as account entries |
| Service auto-restart, start timeout | kill -9 and SIGSTOP of UI, hardware service, SSH listener and of a supervisor |
| PDF, touch, keys, e-ink refresh, Wi-Fi, sleep / wake | functional tests of the UI code against the simulated hardware layer, and the self test of the installed sandbox system |
| Data integrity after power loss | kill -9 of every process while pages are turned and bookmarks written, repeated; also in the middle of an update |
| Failed update → automatic rollback | releases that crash at start or never answer; damaged uploads; wrong architecture |
| Consecutive cold boots | repeated stop / wipe of the runtime directory / start |
| Memory and CPU | resident memory of all processes and idle CPU on the development computer (ARM figures will differ) |

`./verify-device.sh root@device` repeats the checks that make sense on real
hardware (`--all`, `--reboot-test N`).

## 11. Building from source

```sh
scripts/device/build-mupdf.sh arm        # static MuPDF libraries
scripts/device/build-pdfhelper.sh arm    # readeros-pdf
scripts/device/build-dropbear.sh arm     # dropbearmulti
scripts/device/build-packages.sh         # everything in out/
tests/device/predeploy.sh                # pre-deployment tests
```

The cross compiler (Zig) is in `.toolchain/`, the unmodified MuPDF and
Dropbear sources in `third_party/`, the Go dependencies are vendored;
nothing is downloaded during a build and nothing is installed system-wide.

### Working on the interface: the browser preview

```sh
scripts/preview.sh            # then open http://127.0.0.1:8138/
scripts/preview.sh --fresh    # forget settings, positions and notes of earlier runs
```

The preview runs the interface code of the device (`native/internal/ui`) in
one process on the simulated hardware layer and shows the panel in a browser
on this computer: a click is a touch, the arrow keys are the page keys, `P`
is the power key. After a change to a Go source file, the font or the
power-off picture it rebuilds and restarts by itself and the page reconnects
(the interface starts again on the library). The books are the files in
`build/preview/Books/` (the sample library at first: books, scores,
copybooks and gallery pictures in their folders; put other files there). The
sample copybooks and cover pictures in `fixtures/copybooks/` and
`fixtures/covers/` are drawn by `go run ./cmd/mkfixtures ../fixtures` (in
`native/`). A change to the PDF helper (`native/pdfhelper/`) needs
`scripts/device/build-pdfhelper.sh host` and a restart of the preview.

Layout, fonts and sizes are pixel for pixel those of the device. What the
preview cannot show is the e-ink panel: ghosting, the flash of a full
refresh, gray levels, and the speed of the device. The side panel counts the
refreshes of each class instead. It needs the PDF helper for this computer
(`scripts/device/build-mupdf.sh host`, `scripts/device/build-pdfhelper.sh host`).

## 12. Limitations

* Run on one device model only, the Kindle Oasis 2 (see the box at the top).
* Chinese is typed by pinyin (the "中" key of the on-screen keyboard, from
  1.0.12): candidates appear above the keys, the space key takes the first
  one. The table knows single characters and two-character words; a longer
  run of pinyin is chosen piece by piece. No handwriting recognition, no
  other input methods.
* Game records: the main line only (variations are counted, not shown);
  no editing, no notes on a record.
* SSH offers shell, `scp` (legacy protocol; with OpenSSH 9 use `scp -O`) and
  port forwarding, but no SFTP subsystem.
* The practice counter of the desktop simulator's score mode is not part of
  the device UI.

## 13. Licences

MuPDF (PDF rendering) is licensed under the **GNU AGPL v3**; Dropbear under
an MIT-style licence; the embedded Droid Sans Fallback font under Apache
2.0; the Go runtime and libraries under BSD licences. The texts are in
`assets/licenses/` of the release. ReaderOS itself is licensed under the
GNU AGPL v3 (`LICENSE` in the repository). If you pass this package on, the
AGPL obliges you to offer the corresponding source code (the unmodified third
party sources and the ReaderOS sources and build scripts).
