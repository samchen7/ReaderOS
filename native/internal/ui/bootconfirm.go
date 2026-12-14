package ui

import (
	"image"
	"time"

	"readeros/internal/gfx"
	"readeros/internal/hal"
)

// Two ways back to the device's own system that do not depend on anything
// else working:
//
//   - The boot confirmation. On the first boot with ReaderOS as the boot
//     interface a person has to answer a question on the screen. Only somebody
//     who can read the screen finds the two buttons, in two different places,
//     that keep ReaderOS; touches on a screen that shows something else do
//     not. Without the answer the boot gate gives the device back to its own
//     interface.
//   - Both page keys held down for a few seconds. It works on a screen that
//     shows nothing useful at all.

// BootConfirm values reported in State.
const (
	BootPending  = "pending"
	BootKept     = "kept"
	BootDeclined = "declined"
)

func (a *App) openBootConfirm() {
	a.bootConfirm, a.bootStep = BootPending, 0
	const id = "boot-confirm"
	a.openOverlay(&overlay{id: id, onClose: func() {}, onKey: func(hal.Key) bool { return true }, draw: func(c gfx.Canvas) {
		c.Fill(c.Rect, gfx.White)
		a.hit(c.Rect, id+":backdrop", func() {})
		y := 120
		c.TextIn(image.Rect(margin, y, a.w-margin, y+80), T("ReaderOS 现在是开机界面"), fTitle, gfx.Black, gfx.Left)
		y += 120
		if a.bootConfirm == BootDeclined {
			c.Paragraph(margin, y, a.w-2*margin, T("正在回到设备的原厂系统，请稍候。"), fBody, gfx.Black, 4)
			return
		}
		y = c.Paragraph(margin, y, a.w-2*margin, T("这是 ReaderOS 第一次作为开机界面启动。如果你能看清这段文字，并且触摸有反应，请确认保留。"), fBody, gfx.Black, 6) + 16
		y = c.Paragraph(margin, y, a.w-2*margin, T("5 分钟内没有确认，设备会自动回到原厂系统，ReaderOS 不再在开机时启动。"), fBody, gfx.Black, 6) + 16
		c.Paragraph(margin, y, a.w-2*margin, T("任何时候同时按住两个翻页键 5 秒，也会回到原厂系统。"), fSmall, gfx.Dark, 4)
		half := (a.w - 2*margin - 24) / 2
		if a.bootStep == 0 {
			// first button: lower left
			a.button(c, image.Rect(margin, a.h-520, margin+half, a.h-520+rowH), id+":keep", T("保留 ReaderOS"), btnPrimary, func() {
				a.bootStep = 1
				a.invalidate()
			})
		} else {
			// second button: somewhere else, so that two touches on one spot do not confirm
			c.TextIn(image.Rect(margin, a.h-760, a.w-margin, a.h-700), T("请再点一次确认："), fBody, gfx.Black, gfx.Right)
			a.button(c, image.Rect(a.w-margin-half, a.h-680, a.w-margin, a.h-680+rowH), id+":keep2", T("确认保留"), btnPrimary, func() {
				a.bootConfirm = BootKept
				a.logInfo("system", "boot confirmed on the screen")
				a.closeOverlay(id)
				a.syncLight() // the passcode screen may be what comes next
			})
		}
		a.button(c, image.Rect(margin, a.h-260, a.w-margin, a.h-260+rowH), id+":stock", T("回到原厂系统"), btnNormal, func() {
			a.leaveToStock("boot confirmation declined")
		})
	}})
}

// leaveToStock stops ReaderOS and gives the device back to its own interface,
// now and at every later boot.
func (a *App) leaveToStock(why string) {
	a.logInfo("system", "returning to the device's own system", "reason", why)
	a.bootConfirm = BootDeclined
	a.invalidate()
	a.systemAction("stock")
}

// trackChord watches the two page keys: held down together for chordHold they
// return the device to its own system.
func (a *App) trackChord(k hal.Key, down bool) {
	switch k {
	case hal.KeyNext:
		a.nextDown = down
	case hal.KeyPrev:
		a.prevDown = down
	default:
		return
	}
	a.chordSeq++
	if !a.nextDown || !a.prevDown {
		return
	}
	seq := a.chordSeq
	time.AfterFunc(a.chordHold, func() {
		a.Post(func() {
			if a.chordSeq == seq && a.nextDown && a.prevDown && a.bootConfirm != BootDeclined {
				a.leaveToStock("both page keys held")
			}
		})
	})
}
