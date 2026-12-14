# ReaderOS recovery guide

What to do when ReaderOS does not start, shows the wrong thing, or has to be
removed. Everything here is done over root SSH unless it says "on the screen".

> **Status of this document.** Every procedure below was exercised in the
> pre-deployment suite (`tests/device/predeploy.sh`) inside a sandbox root
> directory with host-native builds. On the one real device, a Kindle Oasis 2,
> the everyday paths are in use: updates (each keeping the previous release),
> SSH over the USB network, rescue mode, the screen lock, power-off and
> reboot. Procedures still marked "Kindle, unverified" have not been needed
> there and have not been tried on the device.

## 1. What protects the device

| Protection | How it works |
|---|---|
| SSH is independent | `readeros-ssh` is its own service with its own supervisor. It does not depend on the UI, the hardware service, the library or the active release. `readeros stop`, `readeros restart`, updates and rollbacks do not touch it. |
| Stable copies | The supervisors, the SSH server and the tools run from `/opt/readeros/recovery/` and `/opt/readeros/tools/`. These copies are replaced only after a release has passed its checks, so a broken release cannot break them. |
| Atomic switch | The active release is the symlink `/opt/readeros/current`. It is replaced by one `rename()`. A power cut leaves either the old or the new release active, never half of each. |
| Releases are kept | An update unpacks next to the old release. The old one stays on disk as `previous` until it is pruned (the active and the previous release are never pruned). |
| Data is separate | Reading positions, notes, bookmarks, handwriting and settings live in the data directory (`/var/lib/readeros`, on a Kindle `/var/local/readeros`), never inside a release. Each update first writes a backup to `<data>/backups/`. |
| Automatic rollback | The installer rolls back when the new release does not become healthy (exit code 3). Later, if the UI crashes `CRASH_LIMIT` times in a row, its supervisor rolls back once per boot and, if that does not help, shows the recovery screen. |
| Recovery screen | A minimal mode of the stable binary. It needs no library, no PDF engine and no hardware service. |
| No destructive deletes | The scripts move things aside (`releases/.trash`, `releases/.failed-<name>`, `backups/replaced-<time>`) instead of deleting system directories. |

## 2. Quick reference

| Symptom | Do this |
|---|---|
| UI frozen or misbehaving | `readeros restart` (SSH stays up) |
| UI broken after an update | `readeros rollback` |
| Screen shows "ReaderOS 恢复模式" | Section 3 |
| Notes or progress look wrong after an update | `readeros rollback --restore-data`, or section 6 |
| Cannot log in over SSH but the UI works | Section 7 |
| Want the device to boot without ReaderOS | `readeros recovery disable` (section 5) |
| `readeros` command missing or tools damaged | `readeros-recovery.sh repair-stable` (section 8) |
| Need to send logs to someone | `readeros recovery collect-logs` |
| Remove ReaderOS from the boot sequence | Section 9 |
| Nothing works and SSH is gone | Section 10 |

First command in every case:

```sh
readeros status            # services, active release, health checks
readeros recovery status   # binaries, flags, failed releases, backups
readeros logs app -n 100   # also: hardware, ssh, install, boot, recovery
```

## 3. Recovery mode

The recovery screen offers four actions, each with a confirmation: restart the
ReaderOS UI, roll back to the previous release, reboot, shut down. It also
shows the SSH address and the running version.

It appears in three situations:

1. **The UI keeps failing.** After `CRASH_LIMIT` (default 4) failed starts in a
   row the supervisor first tries one automatic rollback. If there is nothing
   to roll back to, or the rolled-back release fails too, it starts the
   recovery screen. The reason is shown on the screen and written to
   `<log>/supervisor-app.log`; failing releases are listed in
   `<data>/system/failed-releases.log`.
2. **You ask for it over SSH:** `readeros recovery enter [REASON]`.
3. **You ask for it on the screen:** Settings → recovery entry.

Leave it with `readeros recovery exit`, with the "restart UI" button on the
screen, or by rebooting. The request flag lives in the run directory (tmpfs),
so a reboot always clears it.

If the recovery screen appeared by itself, find out why before leaving it:

```sh
readeros logs app -n 200
readeros releases
cat /var/lib/readeros/system/failed-releases.log   # Kindle: /var/local/readeros/...
```

## 4. Rolling back

```sh
readeros rollback                  # asks for confirmation
readeros rollback --yes            # no question
readeros releases                  # list installed releases
readeros rollback --to 1.0.0       # a specific installed release
```

The rollback refuses to switch when the target release is missing, its binary
does not run, or its files do not match its manifest. After a manual rollback
`previous` points at the release you left, so running `readeros rollback`
again undoes it.

After an **automatic** rollback the failing release is moved to
`releases/.failed-<name>` and is not offered again. It is kept for inspection;
remove it by installing a fixed release (old `.failed-` directories are pruned
by later installs).

Exit codes of `readeros-rollback.sh`: `0` done, `1` refused / nothing to roll
back to, `2` switched but the services did not become healthy.

The reading data is not changed by a rollback unless you ask:

```sh
readeros rollback --restore-data          # newest backup taken before the release being left
readeros rollback --restore-data FILE     # a specific backup
```

## 5. Disabling and enabling ReaderOS

```sh
readeros recovery disable    # stop UI + hardware service, do not start them at boot
readeros recovery enable     # undo, start them now
```

`disable` writes `/etc/readeros/disabled`. SSH keeps running and keeps starting
at boot. This is the state a `--takeover manual` installation starts in.

**Kindle, unverified.** With the flag present the gate job lets the stock
interface start, so the device behaves like a normal Kindle that also runs an
SSH server. The gate also releases the stock interface by itself when

- a file named `READEROS_DISABLE` exists in the root of the user storage
  (`/mnt/us/READEROS_DISABLE`) — create it over SSH or over USB mass storage
  (which also works while ReaderOS has the screen) and reboot. The ReaderOS
  UI is not started on such a boot;
- ReaderOS did not come up on three boots in a row
  (`<data>/system/boot-attempts`; the counter is cleared when the UI answers);
- the UI does not answer within `GATE_TIMEOUT_SEC` (default 90 s) of boot;
- the UI supervisor has been gone for 30 s (`readeros stop`).

These fail-safes exist so that a broken ReaderOS ends in the stock interface
rather than a blank screen. Whether upstart on a given firmware honours
`start on starting lab126_gui` exactly this way must be confirmed on the
device with a `--takeover manual` installation first (see
README-DEPLOYMENT.md).

### Probation

`readeros recovery enable --probation` (used by the trial from the USB
storage) marks the next boot. On that boot ReaderOS shows a question instead
of the library: "ReaderOS is the boot interface now". It is answered with two
buttons that appear one after the other in two different places ("keep
ReaderOS", then "confirm"), so only somebody who can read the screen keeps
ReaderOS. Touches and key presses alone are no answer: on the first real
device the touch panel worked while the screen still showed the stock boot
progress screen. The boot gate waits `GATE_PROBATION_SEC` (default 300 s) for
the answer. Without it, or with the answer "back to the device's own system",
it writes `/etc/readeros/disabled`, stops the UI and lets the stock interface
start; `boot.log` says "probation failed". `readeros recovery enable` without
the option, or `readeros recovery disable`, removes the mark.

### Leaving ReaderOS without a working screen

- **Both page keys held down for 5 seconds** return the device to its own
  system: ReaderOS is disabled at boot and stopped, the stock interface
  starts. It needs neither the screen nor the touch panel.
- The recovery screen (`readeros recovery enter` over SSH; it also comes up
  by itself when the interface cannot run) has "back to the device's own
  system", which does the same.
- A file named `READEROS_DISABLE` in the root of the USB-visible storage: at
  the next boot the ReaderOS UI is not started and the stock interface is.
  `readeros recovery enable` removes the file.

Whenever the boot gate lets the stock interface through, it stops the
ReaderOS UI first. The UI holds the touch screen and the keys for itself; next
to it the stock interface could be seen but not operated.

## Who puts the device to sleep

ReaderOS takes the touch screen and the keys for itself (`INPUT_GRAB=1`), so
the stock power daemon of a Kindle (`powerd`) sees no activity. Left alone it
suspends the device ten minutes after the boot, in the middle of reading or
of an SSH session, and the power key press that wakes it is then read by
ReaderOS as "go to sleep".

There is one owner now: while ReaderOS has the screen, the boot gate sets
`com.lab126.powerd preventScreenSaver 1` (and back to `0` when the stock
interface is let through). ReaderOS sleeps by itself after `IDLE_SLEEP_MIN`
minutes without a touch or a key press (readeros.conf, default 10, 0 = never).
It stays awake while the cable carries the USB network, so that an SSH
session is not cut off, and while the boot confirmation is open.

## Power-off and reboot on a Kindle

The stock shutdown job (`/etc/upstart/shutdown.conf`) first asks the stock
screen program for a shutdown picture and waits up to 10 s for it, then
stops the X job and waits up to 60 s. While ReaderOS owns the screen both
waits run out: the paused window manager never lets the picture appear, and
the X job cannot stop, because the stock interface behind it is still held
at the boot gate.

The upstart task `readeros-shutdown` (installed and removed together with
`readeros-gate`) therefore runs first, `on starting shutdown`
(`tools/readeros-shutdown.sh`): the ReaderOS UI paints the power-off
picture, the X job is stopped, the gate leaves without releasing the stock
interface, and the paused boot progress program is ended. The stock job
then finds X stopped and goes straight on. A power-off or reboot takes about
ten seconds instead of seventy-five. What happened is in
`logs/boot.log` (lines `shutdown:` and `gate:`).

The task cannot keep the device from shutting down: it always ends
successfully, and after 15 s at the latest. Should a shutdown hang anyway,
holding the power key for 40 s restarts the device, and removing
`/etc/upstart/readeros-shutdown.conf` (root file system read-write, see
above) returns to the slow but untouched stock sequence.

### What paints on the panel at boot

The ReaderOS UI starts as soon as the file systems are there, long before the
X server. On a Kindle the X server, its window manager and the program that
shows the boot progress screen start later and paint over it. When the gate
takes the screen it therefore pauses the window manager and the boot progress
program (`GATE_HOLD_CMD` replaces the default), and starts the ReaderOS UI
afresh, so that it opens the display as it is then and draws everything. On
every release the paused programs are continued (`GATE_RELEASE_CMD`). Nothing
of the stock system is ended or changed.

## The screen lock

`readeros lock set` (the passcode is read from the input, or given as an
argument; 4 to 8 digits) switches the screen lock on: the passcode is asked
for after every start and wake-up, before anything of the library can be
seen or touched, also through `readeros ctl`. *Settings* changes it or
switches it off, after asking for the current one. After five wrong entries
the device refuses entries for 30 s, then for twice as long each time, up to
15 minutes; the count survives a restart.

A forgotten passcode is removed over SSH, which asks for the key and not for
the passcode: `readeros lock clear` (the running UI unlocks at once).
`readeros lock status` shows whether the lock is on.

What it does not do: it does not encrypt the storage. Somebody who gets the
device to export its storage over USB, or who leaves ReaderOS for the stock
system (both page keys for five seconds, see "Leaving ReaderOS without a
working screen"), can read the books and the exported notes. The recovery
screen that replaces a reader UI that cannot start is not locked either. The
self-test skips its UI walk while the screen is locked.

## 6. Reading data

```sh
readeros recovery list-backups
readeros recovery restore-data /var/lib/readeros/backups/data-<time>-before-<version>.tar.gz
```

A backup holds `library.json`, `books/<id>/state.json`, `books/<id>/annotations.json`
and settings. It does not hold the PDF files (they stay in the Books
directory), caches, logs or SSH keys. The newest five backups are kept.

Restoring never deletes: the data being replaced is moved to
`<data>/backups/replaced-<time>/`. To undo a restore, stop the UI
(`readeros stop`), move those files back, and `readeros start`.

Every state file is written to a temporary file, synced, then renamed. After a
power cut a file is either the old or the new version. If a book's
`state.json` is unreadable the book opens at page 1 and the damaged file is
kept beside it with a `.corrupt-<time>` suffix.

## 7. SSH problems

SSH listens on the ports in `SSH_PORTS` (default 22 and 2222) and accepts
public keys only (`SSH_PASSWORD_AUTH=0`).

```sh
./ssh-test.sh root@DEVICE            # from the computer: reachability, key login, uid 0
readeros ssh-info                    # on the device: addresses, ports, host key fingerprint
readeros logs ssh -n 100
```

| Problem | Fix |
|---|---|
| "Permission denied (publickey)" | Your key is not authorized. From a session that still works: `readeros recovery add-key /path/to/id.pub`. |
| "REMOTE HOST IDENTIFICATION HAS CHANGED" | The host key was regenerated (new install or `repair-ssh` after the key file was lost). Compare the fingerprint with `readeros ssh-info`, then `ssh-keygen -R DEVICE`. |
| Connection refused | The SSH service is down: `readeros recovery repair-ssh --restart` from the other port, a serial console, or (Kindle) the stock interface's own access. |
| Login works, then closes | Usually wrong permissions. `repair-ssh` resets `/etc/readeros/ssh` to 0700 and `authorized_keys` to 0600 and re-creates a missing host key. |

`repair-ssh` re-creates missing files, fixes permissions, restores the stable
copy of the SSH server if it is gone, adds a missing `root` line to
`/etc/passwd`, and starts the service. Without `--restart` it does not
interrupt open sessions.

Never copy a private key to the device. `add-key` and the installer refuse a
file that contains `PRIVATE KEY`.

If no SSH session works at all, the remaining ways in are the ones the device
had before ReaderOS: a serial console, or the vendor interface (section 10).
ReaderOS has no password login to fall back on by design.

## 8. Damaged installation

```sh
readeros-recovery.sh status
```

shows for each binary whether it runs.

| Damaged | Fix |
|---|---|
| Stable copies (`/opt/readeros/recovery`, `/opt/readeros/tools`) | `sh /opt/readeros/current/tools/readeros-recovery.sh repair-stable` |
| Active release | `readeros rollback`, or install the package again (`./deploy.sh root@DEVICE`) |
| Both | Install again. The installer needs only a shell, `tar`, `gzip` and the two archives. Config, keys and reading data are kept. |

If the `readeros` command is not found, call the tools by path:
`/opt/readeros/tools/readeros`, or
`sh /opt/readeros/current/tools/readeros-recovery.sh`.

## 9. Removing ReaderOS

```sh
readeros recovery uninstall-boot         # the device boots as before; SSH service stays
readeros recovery uninstall-boot --all   # also remove the SSH service
```

Use `--all` only when you have another way in. Programs, configuration and
reading data are left in place. To remove them as well, after
`uninstall-boot`, move the directories away by hand, for example:

```sh
mv /opt/readeros /opt/readeros.removed
mv /var/lib/readeros /var/lib/readeros.removed     # Kindle: /var/local/readeros
mv /etc/readeros /etc/readeros.removed
```

and delete the `.removed` copies once you are sure. The Books and Exports
directories are yours and are never touched.

### Files ReaderOS adds or changes outside its own directories

| File | Change | Removed by |
|---|---|---|
| `/etc/systemd/system/readeros{,-hardware,-ssh}.service` | added (systemd) | `uninstall-boot` (`-ssh` only with `--all`) |
| `/etc/upstart/readeros{,-hardware,-ssh,-gate}.conf` | added (upstart / Kindle) | `uninstall-boot` (`-ssh` only with `--all`) |
| `/etc/init.d/readeros`, `/etc/rc?.d/S99readeros` | added (SysV) | `uninstall-boot --all` |
| `/etc/inittab` | one marked block appended, only when there are no `rc?.d` directories; original saved as `/etc/inittab.readeros-backup` | `uninstall-boot --all` |
| `/etc/passwd`, `/etc/group`, `/etc/shadow` | a `root` line appended **only if missing**; original saved as `<file>.readeros-backup`. An existing entry is never changed and no password is ever set. | by hand, from the backup |
| `/etc/shells` | `/bin/sh` appended if the file exists and lacks it | by hand |
| `/usr/local/bin/readeros` or `/usr/bin/readeros` | symlink to `/opt/readeros/tools/readeros` | by hand |
| log link (`LOG_LINK`, e.g. `/var/log/readeros` on a Kindle) | symlink to the log directory | by hand |

Nothing else on the root filesystem is modified. No vendor file is replaced or
deleted, and the stock interface is not uninstalled or altered.

## 10. Last resort

If SSH is unreachable and the screen shows neither ReaderOS, the recovery
screen nor the stock interface:

1. Hold the power button for a hard reboot (about 40 s on a Kindle). The
   run-directory flags are cleared and the boot-attempt counter advances.
2. **Kindle, unverified:** reboot up to three times. On the fourth boot the
   gate lets the stock interface start. From there, connect USB, create the
   empty file `READEROS_DISABLE` in the root of the Kindle drive, and reboot;
   ReaderOS then stays out of the way while SSH (if it starts) remains.
3. Use the access method the device had before ReaderOS (serial console, or
   whatever provided root in the first place) and run
   `sh /opt/readeros/tools/readeros-recovery.sh uninstall-boot`.
4. Restore the vendor firmware with the vendor's own procedure. ReaderOS does
   not modify the bootloader, the kernel or the vendor's recovery partition,
   so those procedures are expected to keep working; this has not been tested.

Because steps 2–4 have never been exercised on real hardware, do the first
installation on a device with `./deploy.sh root@DEVICE --takeover manual`,
confirm SSH survives a reboot, and only then run `readeros recovery enable`.
