package ui

import (
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"time"

	"readeros/internal/gfx"
	"readeros/internal/hal"
)

// The power-off picture.
//
// An e-ink panel keeps its last picture without power. What is painted right
// before the device powers off or reboots therefore stays on the screen
// while the device is off, and during the first seconds of the next boot,
// until something paints again. ReaderOS paints Env.PowerOffImage there.

const (
	powerOffMaxBytes = 8 << 20
	powerOffMaxSide  = 4096
)

// loadGrayPNG reads a PNG as an 8-bit gray image on white. The size limits
// keep a wrong file from eating the memory of a small device.
func loadGrayPNG(path string) (*image.Gray, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if st.Size() > powerOffMaxBytes {
		return nil, fmt.Errorf("%s: %d bytes, more than %d", path, st.Size(), powerOffMaxBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	cfg, err := png.DecodeConfig(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > powerOffMaxSide || cfg.Height > powerOffMaxSide {
		return nil, fmt.Errorf("%s: %dx%d pixels, more than %d on a side", path, cfg.Width, cfg.Height, powerOffMaxSide)
	}
	if _, err := f.Seek(0, 0); err != nil {
		return nil, err
	}
	img, err := png.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if g, ok := img.(*image.Gray); ok {
		return g, nil
	}
	b := img.Bounds()
	g := image.NewGray(b)
	draw.Draw(g, b, image.White, image.Point{}, draw.Src)
	draw.Draw(g, b, img, b.Min, draw.Over)
	return g, nil
}

// powerOffPicture returns the decoded picture, or nil when there is none (a
// plain screen with the product name is drawn instead).
func (a *App) powerOffPicture() *image.Gray {
	if a.powerOffTried {
		return a.powerOffImg
	}
	a.powerOffTried = true
	if a.env.PowerOffImage == "" {
		return nil
	}
	img, err := loadGrayPNG(a.env.PowerOffImage)
	if err != nil {
		a.logError("power", "power-off picture not usable", "error", err.Error())
		return nil
	}
	a.powerOffImg = img
	return img
}

func (a *App) drawPowerOff(c gfx.Canvas) { a.drawLogoPage(c) }

// drawLogoPage paints the picture of the power-off screen. The sleep screen
// shows the same page with a padlock on it.
func (a *App) drawLogoPage(c gfx.Canvas) {
	c.Clear(gfx.White)
	img := a.powerOffPicture()
	if img == nil {
		c.TextIn(image.Rect(0, a.h/2-60, a.w, a.h/2+60), "ReaderOS", fTitle+18, gfx.Black, gfx.Center)
		return
	}
	b := img.Bounds()
	if b.Dx() == a.w && b.Dy() == a.h {
		c.Blit(img, image.Point{}, b.Min, c.Rect)
		return
	}
	// Another size or a rotated screen: fit it, keeping the proportions.
	w, h := a.w, b.Dy()*a.w/b.Dx()
	if h > a.h {
		w, h = b.Dx()*a.h/b.Dy(), a.h
	}
	x, y := (a.w-w)/2, (a.h-h)/2
	c.BlitScaled(img, image.Rect(x, y, x+max(w, 1), y+max(h, 1)))
}

// powerOff paints the power-off picture and then asks the hardware service
// to power the device off ("shutdown") or to restart it ("reboot").
func (a *App) powerOff(action string) {
	hw := a.env.HW
	if hw == nil {
		a.logError("system", "system action failed", "action", action, "error", "no hardware service")
		a.message("action-failed", T("操作失败"), T("硬件服务未连接"))
		return
	}
	if a.poweringOff {
		return
	}
	seq := a.raisePowerOff()
	a.async(func() any {
		if action == "reboot" {
			return hw.Reboot()
		}
		return hw.Shutdown()
	}, func(res any) {
		if err, _ := res.(error); err != nil {
			a.logError("system", "system action failed", "action", action, "error", err.Error())
			if a.endPowerOff(seq) {
				a.message("action-failed", T("操作失败"), err.Error())
			}
			return
		}
		a.expirePowerOff(seq, action)
	})
}

// raisePowerOff saves the reading position and puts the picture on the panel.
func (a *App) raisePowerOff() int {
	a.rd.persist(a)
	a.powerOffPicture() // decode before the screen changes
	a.poweringOff = true
	a.powerOffSeq++
	a.scopeChanged()
	a.invalidateWith(hal.RefreshFull)
	a.flush() // the picture must be on the panel before the system goes down
	a.logInfo("system", "the power-off picture is on the panel")
	return a.powerOffSeq
}

// expirePowerOff: the power command returns while the system is still going
// down, and this process is ended on the way. If it is still here after a
// while, nothing happened: give the screen back.
func (a *App) expirePowerOff(seq int, action string) {
	time.AfterFunc(a.powerOffWait, func() {
		a.Post(func() {
			if a.endPowerOff(seq) {
				a.logError("system", "the device is still running", "action", action, "after", a.powerOffWait.String())
				a.message("action-failed", T("操作未完成"), T("设备仍在运行。"))
			}
		})
	})
}

// ShowPowerOffPicture paints the power-off picture for a shutdown that the
// UI did not start itself (for example "reboot" typed over SSH); the system
// tells the UI on its way down. Call it on the UI loop.
func (a *App) ShowPowerOffPicture() {
	if a.poweringOff {
		return
	}
	a.logInfo("power", "the system is going down")
	a.expirePowerOff(a.raisePowerOff(), "system shutdown")
}

// endPowerOff takes the power-off picture down again; false when it is not
// (or no longer) the one put up by the action with this sequence number.
func (a *App) endPowerOff(seq int) bool {
	if !a.poweringOff || seq != a.powerOffSeq {
		return false
	}
	a.poweringOff = false
	a.lastUse = time.Now()
	a.nextDown, a.prevDown = false, false // key releases were not seen meanwhile
	a.scopeChanged()
	a.invalidateWith(hal.RefreshFull)
	return true
}

// PoweringOff reports whether the power-off picture is on the screen.
func (a *App) PoweringOff() bool { return a.poweringOff }
