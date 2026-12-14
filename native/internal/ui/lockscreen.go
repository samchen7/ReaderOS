package ui

import (
	"fmt"
	"image"
	"os"
	"strings"
	"time"

	"readeros/internal/gfx"
	"readeros/internal/hal"
	"readeros/internal/lock"
)

// The screen lock (see package lock): when a passcode is set, it is asked
// for after the start and after every wake-up, before anything of the
// library can be seen or touched. The settings can change it or switch it
// off; "readeros lock clear" over SSH removes a forgotten one.
//
// It is not shown in the recovery-only screen (that one appears when the
// reader cannot start, and has to stay usable), and not while the first
// boot is being confirmed.

// The interface can be started again while the device stays on: the boot
// gate does it about twenty seconds after a boot, to take the screen from
// what the system painted meanwhile, and an update does it. The passcode
// that was typed before such a restart is not asked for again: unlocking
// leaves a mark that names this boot, in a directory that is gone with the
// next boot, and locking (going to sleep) takes it away. A start that finds
// the mark of this boot was a restart of an unlocked screen.

func (a *App) markUnlocked() {
	if a.env.UnlockedMark == "" || a.env.BootID == "" {
		return
	}
	if err := os.WriteFile(a.env.UnlockedMark, []byte(a.env.BootID), 0o600); err != nil {
		a.logError("lock", "cannot leave the mark of the unlocked screen", "error", err.Error())
	}
}

func (a *App) clearUnlocked() {
	if a.env.UnlockedMark != "" {
		_ = os.Remove(a.env.UnlockedMark)
	}
}

func (a *App) stillUnlocked() bool {
	if a.env.UnlockedMark == "" || a.env.BootID == "" {
		return false
	}
	b, err := os.ReadFile(a.env.UnlockedMark)
	return err == nil && strings.TrimSpace(string(b)) == a.env.BootID
}

// lockNow locks the screen if a passcode is set.
func (a *App) lockNow() {
	a.clearUnlocked()
	a.forgetGallery()
	if a.env.LockFile == "" || a.env.RecoveryOnly {
		return
	}
	cfg, err := lock.Load(a.env.LockFile)
	if err != nil {
		// A damaged passcode file must not lock the owner out for good, and
		// not silently unlock either: it is reported in the log, and SSH
		// ("readeros lock set / clear") repairs it.
		a.logError("lock", "passcode file not usable, the screen is not locked", "error", err.Error())
		return
	}
	if cfg == nil {
		return
	}
	a.lockCfg, a.locked, a.lockEntry, a.lockMsg = cfg, true, "", ""
	a.scopeChanged()
	a.invalidate()
}

// lockShown reports whether the lock screen is what is on the panel.
func (a *App) lockShown() bool {
	return a.locked && a.bootConfirm != BootPending
}

// ReloadLock follows a passcode file that was changed from outside
// ("readeros lock clear" for a forgotten passcode): a lock screen whose
// passcode is gone goes away, a changed passcode is the one asked for.
func (a *App) ReloadLock() {
	if !a.locked {
		return
	}
	cfg, err := lock.Load(a.env.LockFile)
	if err != nil {
		return
	}
	if cfg == nil {
		a.locked, a.lockCfg, a.lockEntry, a.lockMsg = false, nil, "", ""
		a.scopeChanged()
		a.syncLight()
		a.logInfo("lock", "the passcode was removed: unlocked")
		a.invalidateWith(hal.RefreshFull)
		return
	}
	a.lockCfg, a.lockEntry, a.lockMsg = cfg, "", ""
	a.invalidate()
}

// Locked reports whether the passcode is being asked for.
func (a *App) Locked() bool { return a.lockShown() }

// keypadSpec describes one use of the passcode keypad.
type keypadSpec struct {
	id      string // prefix of the touch regions
	title   string
	entry   string
	digits  int    // dots to show; 0 = as many as were typed
	message string // line under the dots
	onDigit func(d string)
	onBack  func()
	onOK    func()
	cancel  func() // nil: no cancel button (lock screen)
}

// drawKeypad draws a title, the entry as dots, a message and the twelve keys.
// It fits both orientations.
func (a *App) drawKeypad(c gfx.Canvas, k keypadSpec) {
	key := min(a.w/5, a.h*11/100)
	gap := key / 4
	gridW := 3*key + 2*gap
	gridH := 4*key + 3*gap
	top := a.h*36/100 + (a.h*60/100-gridH)/2
	x0 := (a.w - gridW) / 2

	c.TextIn(image.Rect(0, a.h*8/100, a.w, a.h*8/100+90), k.title, fTitle, gfx.Black, gfx.Center)
	// the entry: one dot per digit, filled when typed
	n := k.digits
	if n == 0 {
		n = max(len(k.entry), lock.MinDigits)
	}
	dot, dgap := 36, 30
	dx := (a.w - (n*dot + (n-1)*dgap)) / 2
	dy := a.h * 20 / 100
	for i := 0; i < n; i++ {
		r := image.Rect(dx+i*(dot+dgap), dy, dx+i*(dot+dgap)+dot, dy+dot)
		c.RoundFill(r, dot/2, gfx.Black)
		if i >= len(k.entry) {
			c.RoundFill(r.Inset(lineW+1), dot/2-lineW-1, gfx.White)
		}
	}
	if k.message != "" {
		c.TextIn(image.Rect(margin, a.h*26/100, a.w-margin, a.h*26/100+60), k.message, fBody, gfx.Black, gfx.Center)
	}
	keys := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "del", "0", "ok"}
	for i, l := range keys {
		r := image.Rect(x0+(i%3)*(key+gap), top+(i/3)*(key+gap), x0+(i%3)*(key+gap)+key, top+(i/3)*(key+gap)+key)
		switch l {
		case "del":
			a.button(c, r, k.id+":del", T("删除"), btnNormal, k.onBack)
		case "ok":
			a.button(c, r, k.id+":ok", T("确定"), btnPrimary, k.onOK)
		default:
			a.button(c, r, k.id+":"+l, l, btnNormal, func() { k.onDigit(l) })
		}
	}
	if k.cancel != nil {
		a.button(c, image.Rect(margin, a.h*8/100, margin+180, a.h*8/100+80), k.id+":cancel", T("取消"), btnNormal, k.cancel)
	}
}

// waitText is the message while entries are refused after wrong passcodes.
func waitText(d time.Duration) string {
	if d > time.Minute {
		return fmt.Sprintf(T("输错次数过多，请在 %d 分钟后再试"), int((d+time.Minute-1)/time.Minute))
	}
	return fmt.Sprintf(T("输错次数过多，请在 %d 秒后再试"), int((d+time.Second-1)/time.Second))
}

// checkPasscode checks an entry against the stored passcode, with the wait
// after repeated wrong entries. msg is what to tell the user when it is not
// accepted.
func (a *App) checkPasscode(cfg *lock.Config, entry string) (ok bool, msg string) {
	now := time.Now()
	if d := lock.LoadAttempts(a.env.LockFile).Wait(now); d > 0 {
		return false, waitText(d)
	}
	if cfg.Check(entry) {
		lock.Succeeded(a.env.LockFile)
		return true, ""
	}
	at := lock.Failed(a.env.LockFile, now)
	a.logInfo("lock", "wrong passcode", "fails", at.Fails)
	if d := at.Wait(now); d > 0 {
		return false, waitText(d)
	}
	return false, T("密码不正确")
}

func (a *App) drawLock(c gfx.Canvas) {
	msg := a.lockMsg
	if d := lock.LoadAttempts(a.env.LockFile).Wait(time.Now()); d > 0 {
		msg = waitText(d)
	}
	submit := func() {
		if a.lockEntry == "" {
			return
		}
		ok, m := a.checkPasscode(a.lockCfg, a.lockEntry)
		a.lockEntry = ""
		if !ok {
			a.lockMsg = m
			a.invalidate()
			return
		}
		a.locked, a.lockMsg, a.lockCfg = false, "", nil
		a.markUnlocked()
		a.lastUse = time.Now()
		a.scopeChanged()
		a.logInfo("lock", "unlocked")
		a.syncLight()
		a.invalidateWith(hal.RefreshFull)
		a.refreshHardwareAsync()
		a.afterUnlock("unlock")
	}
	a.drawKeypad(c, keypadSpec{id: "lock", title: T("输入密码"), entry: a.lockEntry, digits: a.lockCfg.Digits, message: msg,
		onDigit: func(d string) {
			if len(a.lockEntry) >= a.lockCfg.Digits {
				return
			}
			a.lockEntry += d
			a.lockMsg = ""
			a.invalidate()
			if len(a.lockEntry) == a.lockCfg.Digits {
				submit() // the entry is complete: no need for "OK"
			}
		},
		onBack: func() {
			if a.lockEntry != "" {
				a.lockEntry = a.lockEntry[:len(a.lockEntry)-1]
				a.invalidate()
			}
		},
		onOK: submit,
	})
}

// ---- changing the passcode (settings) -------------------------------------------------------

// passcodeSet reports whether a passcode is set (for the settings page).
func (a *App) passcodeSet() bool {
	if a.env.LockFile == "" {
		return false
	}
	cfg, _ := lock.Load(a.env.LockFile)
	return cfg != nil
}

// askPasscode opens the keypad as a dialog. done gets the complete entry and
// returns a message to show (the dialog stays open) or "" (it closes).
func (a *App) askPasscode(title string, digits int, done func(entry string) string) {
	const id = "passcode"
	entry, msg := "", ""
	submit := func() {
		if len(entry) < lock.MinDigits {
			msg = fmt.Sprintf(T("至少 %d 位数字"), lock.MinDigits)
			a.invalidate()
			return
		}
		e := entry
		entry = ""
		if msg = done(e); msg == "" {
			a.closeOverlay(id)
		}
		a.invalidate()
	}
	a.closeOverlay(id)
	a.openOverlay(&overlay{id: id, onClose: func() {}, draw: func(c gfx.Canvas) {
		c.Fill(c.Rect, gfx.White)
		a.hit(c.Rect, id+":bg", func() {})
		a.drawKeypad(c, keypadSpec{id: id, title: title, entry: entry, digits: digits, message: msg,
			onDigit: func(d string) {
				limit := lock.MaxDigits
				if digits > 0 {
					limit = digits
				}
				if len(entry) >= limit {
					return
				}
				entry += d
				msg = ""
				a.invalidate()
				if digits > 0 && len(entry) == digits {
					submit()
				}
			},
			onBack: func() {
				if entry != "" {
					entry = entry[:len(entry)-1]
					a.invalidate()
				}
			},
			onOK:   submit,
			cancel: func() { a.closeOverlay(id) },
		})
	}})
}

// askNewPasscode asks for a new passcode twice and stores it.
func (a *App) askNewPasscode() {
	a.askPasscode(fmt.Sprintf(T("输入新密码（%d–%d 位数字）"), lock.MinDigits, lock.MaxDigits), 0, func(first string) string {
		// The second dialog is opened after this one has closed.
		a.Post(func() {
			a.askPasscode(T("再输入一次新密码"), len(first), func(second string) string {
				if second != first {
					a.Post(func() {
						a.askNewPasscode()
						a.Toast(T("两次输入不一致，请重新设置"))
					})
					return ""
				}
				if err := lock.Set(a.env.LockFile, first); err != nil {
					a.logError("lock", "cannot store the passcode", "error", err.Error())
					a.Post(func() { a.message("passcode-failed", T("密码没有保存"), err.Error()) })
					return ""
				}
				a.logInfo("lock", "passcode set", "digits", len(first))
				a.Toast(T("密码已设置，下次唤醒或开机时生效"))
				return ""
			})
		})
		return ""
	})
}

// changePasscode: settings > change (or set) the passcode.
// withPasscode runs fn once the screen passcode was entered: for actions
// that only the owner of the device should take. Without a passcode lock
// there is nothing to ask for.
func (a *App) withPasscode(title string, fn func()) {
	if a.env.LockFile == "" {
		fn()
		return
	}
	cfg, err := lock.Load(a.env.LockFile)
	if err != nil {
		a.logError("lock", "cannot read the passcode", "error", err.Error())
		a.Toast(T("无法读取密码锁，操作已取消"))
		return
	}
	if cfg == nil {
		fn()
		return
	}
	a.askPasscode(title, cfg.Digits, func(entry string) string {
		if ok, msg := a.checkPasscode(cfg, entry); !ok {
			return msg
		}
		a.Post(fn)
		return ""
	})
}

func (a *App) changePasscode() {
	cfg, err := lock.Load(a.env.LockFile)
	if err != nil || cfg == nil {
		a.askNewPasscode()
		return
	}
	a.askPasscode(T("输入当前密码"), cfg.Digits, func(entry string) string {
		if ok, msg := a.checkPasscode(cfg, entry); !ok {
			return msg
		}
		a.Post(a.askNewPasscode)
		return ""
	})
}

// removePasscode: settings > switch the lock off (asks for the passcode).
func (a *App) removePasscode() {
	cfg, err := lock.Load(a.env.LockFile)
	if err != nil || cfg == nil {
		return
	}
	a.askPasscode(T("输入当前密码以关闭密码锁"), cfg.Digits, func(entry string) string {
		if ok, msg := a.checkPasscode(cfg, entry); !ok {
			return msg
		}
		if err := lock.Clear(a.env.LockFile); err != nil {
			a.logError("lock", "cannot remove the passcode", "error", err.Error())
			return T("无法关闭：") + strings.TrimSpace(err.Error())
		}
		a.logInfo("lock", "passcode removed")
		a.Toast(T("密码锁已关闭"))
		return ""
	})
}
