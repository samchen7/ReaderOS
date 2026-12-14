# ReaderOS

ReaderOS is a reading system for a black-and-white e-ink reader. It replaces
the stock interface of a jailbroken **Kindle Oasis 2** and becomes the
interface the device boots into. The device shows a library sorted by folder:
books, piano scores, copybooks, Go game records and drawings. Each type has a
reader made for it. Nothing runs in the cloud; there is no account and no
store, and the device needs no network.

Current release: **1.0.25** (`device/VERSION`). Free software under the GNU
AGPL v3 (see [Licence](#licence)). The repository is set up as a template:
see [Using this repository as a template](#using-this-repository-as-a-template).

> **Warning.** Installing ReaderOS changes how the device boots. It needs a
> jailbroken device with root SSH, and a mistake on the small root partition
> can leave the device unable to start its interface. Take the backup
> described in [docs/device/README-DEPLOYMENT.md](docs/device/README-DEPLOYMENT.md)
> first and keep [docs/device/README-RECOVERY.md](docs/device/README-RECOVERY.md)
> at hand. Only the Kindle Oasis 2 (KOA2, firmware 5.15.1.1) has been used as a
> real device. ReaderOS does not jailbreak anything. It comes with no warranty
> and no support: you use it at your own risk.

## What it does

| Area | Behaviour |
| --- | --- |
| Library | Shelves 阅读 (books), 琴谱 (piano scores), 字帖 (copybooks), 棋谱 (Go game records), 素描 (drawings). The folder a file lies in decides its type; sub-folders become folder tiles, a `封面.jpg` in a folder is its picture. Paged, never scrolled. |
| Books | PDF reader with search in the book, bookmarks, highlights, notes, handwriting on a separate layer, dictionary lookup (StarDict files on the device), zoom, landscape. EPUBs are converted to PDF on the computer (`native/cmd/mkbook`). |
| Piano scores | Whole pages; the page keys turn pages; landscape on demand. |
| Copybooks and drawings | Copybooks (PDF, JPG, PNG) and pictures of drawings (JPG, PNG) in a zoom and pan viewer; a PDF of drawings is read like a book. Viewer: 100 to 160 % in 5 % steps; pictures also get buttons that jump to an edge. Long scrolls (one side at least twice the other) fill the screen by their short side and can be read left to right or right to left. A reading order chosen in the dashboard (right to left, left to right, top to bottom, bottom to top) is stored in the picture file; the picture then opens where it starts and the page keys move along it. |
| Go game records | SGF files on a board, move by move, main line only. Collections are browsed by their folders. |
| Gallery | Pictures that covers are chosen from; folders can be locked with a password (made by the dashboard). |
| Search and notes | Titles, authors, text, notes and bookmarks; notes export to TXT, Markdown or JSON. |
| Input | On-screen keyboard with letters, digits and pinyin input for Chinese. |
| Device | Front light, Wi-Fi, battery, sleep and wake, screen lock with a passcode, English or Chinese interface, a recovery screen and a rescue mode. |

## How it fits together

```
 Mac                                             Kindle Oasis 2 (ARMv7, Linux)
 +-------------------------------+  USB cable   +------------------------------------+
 | a companion app (optional,    |  storage     | /mnt/us/documents/Books/  the      |
 | not included): keeps the      | -----------> |   collection, sorted by folder     |
 | collection, syncs it          |              |                                    |
 |                               |  USB network | /opt/readeros/  (this repository)  |
 | this repository:              |  SSH         |   readeros       UI, hardware      |
 |   build, test, deploy.sh      | -----------> |                  service, control  |
 |   scripts/preview.sh          | 192.168.15.x |   readeros-pdf   MuPDF helper      |
 +-------------------------------+              |   dropbearmulti  SSH server        |
                                                | /var/local/readeros/  reading data |
                                                +------------------------------------+
```

* **On the device** ReaderOS is three statically linked ARM programs and a
  set of POSIX shell scripts. It needs no Node.js, no browser and no shared
  libraries. An upstart job starts it at boot in place of the stock
  interface. A recovery path leads back to the stock interface.
* **The collection** is kept on the computer and copied to
  `documents/Books` as it is. A companion app (not part of this
  repository) can manage and sync it; copying files by hand or with `scp`
  works just as well.
* **Reading data** (positions, notes, handwriting, settings) lives in
  `/var/local/readeros` on the device. Books are recognised by their content,
  so renaming or moving a file keeps its data.

## Repository layout

```
native/                  the device software (Go)
  cmd/readeros/          the single executable on the device: UI, hardware service, control commands
  cmd/preview/           the device interface in a browser, on simulated hardware
  cmd/mkbook/            EPUB -> PDF typeset for the screen (runs on the computer)
  cmd/mkdict/            builds StarDict dictionaries; checks a lookup
  cmd/mkpinyin/          builds the pinyin table of the keyboard
  cmd/mkrelease/         writes the manifest of a release
  cmd/elfcheck/          checks built binaries (static, architecture)
  cmd/mkfixtures/        generates sample books, copybooks and records
  cmd/mklogo/            builds the power-off picture
  internal/ui/           screens, readers, widgets, input handling
  internal/library/      folder scanning, sorting, the library index
  internal/core/         file types, layouts, shared logic
  internal/hal/          hardware layer: real (framebuffer, EPDC, evdev, sysfs) and simulated
  internal/svc/          service layer: layout, logs, supervision, control socket
  internal/pdf/          talks to the readeros-pdf helper (MuPDF)
  internal/gfx/          8-bit gray canvas, text, embedded font
  internal/dict/ pinyin/ lock/ vault/ store/ i18n/ fixture/
  vendor/                vendored Go dependencies (golang.org/x/{image,sys,text})
device/                  what is installed: VERSION, config templates, init services, tools, assets
  host/                  scripts run on the computer: deploy.sh, ssh-test.sh, usb-stage.sh, verify-device.sh
scripts/device/          build scripts: Go environment, MuPDF, PDF helper, Dropbear, packages
scripts/preview.sh       browser preview of the device interface
tests/device/            predeploy.sh: install, update, rollback and recovery tests in a sandbox
docs/device/             deployment and recovery guides
fixtures/                sample content used by tests and the preview (all generated)
scripts/make-fixtures.mjs  generates the sample PDFs in fixtures/ (Node.js, computer only)
```

Not in git (see `.gitignore`): `.toolchain/` (Zig cross compiler, Go
caches), `third_party/` (unmodified MuPDF, Dropbear and pinyin sources),
`build/`, `out/` (release packages), `dist/`, and `device-backups/` (images
taken from the real device, which hold personal data).

## Using this repository as a template

Press **Use this template** on GitHub to start your own reading system from
this one. The new repository starts with a single commit and no history.

1. **Pick the device.** `device/config/device.conf.generic` and
   `layout.conf.generic` describe a generic ARM Linux e-ink device; every
   hardware value has an auto-detected default. The adapters for the
   framebuffer, e-ink refresh, touch, keys, front light, battery and Wi-Fi
   are in `native/internal/hal/`. Section 9 of the
   [deployment guide](docs/device/README-DEPLOYMENT.md) explains each one.
   On an untested device, deploy with `--takeover manual` first.
2. **Shape the library.** The folder a file lies in decides its type
   (`native/internal/core/classify.go`); the readers for each type are in
   `native/internal/ui/`. Interface text is in `native/internal/i18n/`.
3. **Work in the browser preview** (`scripts/preview.sh`). It runs the same
   Go interface on simulated hardware, pixel for pixel.
4. **Replace the sample content** in `fixtures/` with your own generated
   samples: `go run ./cmd/mkfixtures ../fixtures` (in `native/`) draws the
   pictures, `node scripts/make-fixtures.mjs --force` writes the PDFs
   (Node.js 22; `pdftoppm` optional). Keep personal books and device
   backups out of the repository; `.gitignore` already excludes
   `device-backups/`, `build/` and `out/`.
5. **Rename it** if you like: search for `readeros` (binaries, paths,
   services, the control command) and `ReaderOS` (interface and docs).
6. **Test before every release:** `go test ./internal/... ./cmd/...` in
   `native/` and `bash tests/device/predeploy.sh`.
7. **Keep the licence.** A project made from this template is covered by the
   AGPL v3 as well. Keep `LICENSE` and `THIRD_PARTY_NOTICES.md`.

## Working on it

All commands run from the repository root on macOS (Apple silicon).

**Go environment.** Every Go command needs this first; it keeps caches inside
the project, uses the vendored modules and turns off network access:

```bash
. scripts/device/goenv.sh
```

**Browser preview** of the device interface. It is the same Go UI code on
simulated hardware, pixel for pixel, and rebuilds when a source file
changes:

```bash
bash scripts/preview.sh             # http://127.0.0.1:8138/
bash scripts/preview.sh --fresh     # forget settings and positions of earlier runs
```

A click is a touch, the arrow keys are the page keys. The preview cannot show
e-ink ghosting, gray levels or the speed of the device. It needs the PDF
helper for the Mac (`scripts/device/build-mupdf.sh host`,
`scripts/device/build-pdfhelper.sh host`).

**Tests.**

```bash
cd native && go test ./internal/... ./cmd/...   # unit and interface tests (about a minute)
bash tests/device/predeploy.sh                  # full pre-deployment suite (about 15 minutes)
```

`predeploy.sh` builds the packages and runs installation, update, rollback,
crash and power-loss tests against a sandbox directory. Its report is
`build/predeploy-report.txt`. Every release is installed only after it
passes.

**Building a release.**

```bash
scripts/device/build-mupdf.sh arm        # static MuPDF libraries
scripts/device/build-pdfhelper.sh arm    # readeros-pdf
scripts/device/build-dropbear.sh arm     # dropbearmulti
scripts/device/build-packages.sh         # everything in out/
```

The version comes from `device/VERSION`. The packages and `deploy.sh` land in
`out/`, with `manifest.json` and `SHA256SUMS`.

**Restoring the build environment** after a fresh clone. The ignored folders
have to be put back by hand. Nothing is downloaded during a build:

* `.toolchain/zig/`: Zig 0.17.1 for macOS. `.toolchain/bin/` holds small
  wrappers (`arm-cc`, `arm-c++`, `arm-ar`, `arm-ranlib`, same for `arm64`)
  that call `zig cc -target arm-linux-musleabihf -mcpu=cortex_a8` and so on.
  They contain absolute paths, so recreate them when the folder moves.
* `third_party/src/mupdf-1.28.7-source/`, `third_party/src/dropbear-2026.94/`:
  the unmodified upstream source releases.
* `third_party/src/rime-pinyin-simp-koreader/`: `zh_pinyin_data.lua` from
  KOReader v2026.07.1, with its LICENSE and NOTICE (see that folder's README).
* Go itself is the system installation (Homebrew); modules are vendored.

## Installing on the device

Plug the Kindle in, make sure the USB network is up (the Mac's "RNDIS/Ethernet
Gadget" interface on `192.168.15.201`, the Kindle on `192.168.15.244`), then:

```bash
cd out
sh deploy.sh -i <private key> root@192.168.15.244
```

`deploy.sh` checks the packages and the device, uploads, verifies checksums,
backs up the reading data, unpacks the new release next to the old one,
switches over and checks the services. It rolls back by itself when a check
fails. The previous release stays on the device for `readeros rollback`.
After an update the interface restarts; if the screen was locked, it asks for the passcode.

The full procedure (first installation, installation from USB storage
without a network, trial mode, cold-boot check) is in
[docs/device/README-DEPLOYMENT.md](docs/device/README-DEPLOYMENT.md). What
to do when something goes wrong is in
[docs/device/README-RECOVERY.md](docs/device/README-RECOVERY.md).

On the device:

```sh
readeros status                # services, memory, books
readeros version               # active and previous release
readeros logs app -n 50        # logs: app | hardware | ssh | install | boot
readeros ctl state             # what the interface shows
readeros rollback              # back to the previous release
readeros recovery disable      # boot into the stock interface again
```

## Documentation

| Document | Contents |
| --- | --- |
| [docs/device/README-DEPLOYMENT.md](docs/device/README-DEPLOYMENT.md) | Requirements, installation, what is where on the device, boot and services, SSH, folders and shelves, every reader in detail, hardware adaptation, tests, building, limitations |
| [docs/device/README-RECOVERY.md](docs/device/README-RECOVERY.md) | Recovery mode, rollback, disabling ReaderOS, the screen lock, SSH problems, damaged installation, removal |
| [CHANGELOG.md](CHANGELOG.md) | What changed in recent releases |
| [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) | Third-party components and their licences |

## Licence

Copyright (C) 2026 samchen7

ReaderOS is free software: you can redistribute it and/or modify it under the
terms of the GNU Affero General Public License as published by the Free
Software Foundation, version 3. It is distributed in the hope that it will be
useful, but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See [LICENSE](LICENSE).

The AGPL is required by MuPDF, which is statically linked into the
`readeros-pdf` helper. Other components keep their own licences, listed in
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md). If you give a ReaderOS
package to anyone, offer them the corresponding source code as well.

Kindle and Kindle Oasis are trademarks of Amazon.com, Inc. or its affiliates.
ReaderOS is an independent project, not affiliated with or endorsed by Amazon.
