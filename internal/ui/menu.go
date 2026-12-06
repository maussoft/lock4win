//go:build windows

package ui

import (
	"unsafe"

	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
)

// Menu and accelerator commands.
const (
	cmdOpenFile uint16 = 0x9000 + iota
	cmdOpenFolder
	cmdExit
	cmdHelp
	cmdUpdate
	cmdAbout
)

func buildMenu() win.HMENU {
	bar, _ := win.CreateMenu()
	popup := func(title string, items ...any) {
		m, _ := win.CreatePopupMenu()
		for i := 0; i < len(items); i++ {
			if id, ok := items[i].(uint16); ok {
				i++
				appendMenu(m, mfString, uintptr(id), items[i].(string))
			} else {
				appendMenu(m, mfSeparator, 0, "")
			}
		}
		appendMenu(bar, mfPopup, uintptr(m), title)
	}
	popup("&File",
		cmdOpenFile, "&Open File...\tCtrl+O",
		cmdOpenFolder, "Open &Folder...\tCtrl+Shift+O",
		nil,
		cmdExit, "E&xit")
	popup("&Help",
		cmdHelp, "View &Help\tF1",
		cmdUpdate, "Check for &Updates...",
		nil,
		cmdAbout, "&About "+appName)
	return bar
}

func accelerators() win.HACCEL {
	const (
		key   = co.ACCELF_VIRTKEY
		ctrl  = co.ACCELF_VIRTKEY | co.ACCELF_CONTROL
		shift = co.ACCELF_VIRTKEY | co.ACCELF_CONTROL | co.ACCELF_SHIFT
	)
	h, _ := win.CreateAcceleratorTable(
		win.ACCEL{FVirt: ctrl, Key: co.VK('O'), Cmd: cmdOpenFile},
		win.ACCEL{FVirt: shift, Key: co.VK('O'), Cmd: cmdOpenFolder},
		win.ACCEL{FVirt: ctrl, Key: co.VK('W'), Cmd: cmdExit},
		win.ACCEL{FVirt: key, Key: co.VK_F1, Cmd: cmdHelp},
	)
	return h
}

// menuEvents runs the commands of the menu and the keys.
func (a *App) menuEvents() {
	on := a.wnd.On()
	commands := map[uint16]func(){
		cmdOpenFile:   func() { a.open(false) },
		cmdOpenFolder: func() { a.open(true) },
		cmdExit:       func() { a.wnd.Hwnd().PostMessage(co.WM_CLOSE, 0, 0) },
		cmdHelp:       func() { shellOpen(a.wnd.Hwnd(), repoURL+"#readme") },
		cmdUpdate:     a.checkForUpdates,
		cmdAbout:      func() { showAbout(a) },
	}
	for id, fn := range commands {
		on.WmCommandAccelMenu(id, func() {
			// A key can ask for what its menu item does not offer now.
			if a.allowed(id) {
				fn()
			}
		})
	}
	on.WmInitMenuPopup(func(_ ui.WmInitMenuPopup) {
		for _, id := range []uint16{cmdOpenFile, cmdOpenFolder, cmdUpdate} {
			enableMenuItem(a.menu, id, a.allowed(id))
		}
	})
	a.menuBarEvents()
}

// allowed tells whether a command can run now: while a zip is written
// nothing new is opened, and lock4win is not updated.
func (a *App) allowed(id uint16) bool {
	switch id {
	case cmdOpenFile, cmdOpenFolder, cmdUpdate:
		return a.page != pageWork
	}
	return true
}

// ---- the menu bar in dark mode ----
//
// There is no dark menu bar in Windows: in dark mode it is painted here,
// through the undocumented messages that Windows sends to paint it. The
// menus that drop down from it are dark through the app mode set in
// initTheme. In light mode nothing is done here.

const (
	wmUahDrawMenu     = co.WM(0x0091)
	wmUahDrawMenuItem = co.WM(0x0092)
	objidMenu         = ^uintptr(2) // -3
)

type menuBarInfo struct {
	size    uint32
	bar     win.RECT
	menu    uintptr
	wnd     uintptr
	focused int32
}

// uahMenu and uahDrawMenuItem are the undocumented structures of the menu
// bar's paint messages (64 bit layout).
type uahMenu struct {
	menu  uintptr
	hdc   uintptr
	flags uint32
}

type uahDrawMenuItem struct {
	ctlType, ctlID, itemID, itemAction, itemState uint32
	hwndItem                                      uintptr
	hdc                                           uintptr
	rcItem                                        win.RECT
	itemData                                      uintptr
	um                                            uahMenu
	position                                      int32
}

func (a *App) menuBarEvents() {
	on := a.wnd.On()
	on.Wm(wmUahDrawMenu, func(p ui.Wm) uintptr {
		h := a.wnd.Hwnd()
		if !ownBar {
			return h.DefWindowProc(p.Msg, p.WParam, p.LParam)
		}
		um := *(**uahMenu)(unsafe.Pointer(&p.LParam))
		mbi := menuBarInfo{size: uint32(unsafe.Sizeof(menuBarInfo{}))}
		procGetMenuBarInfo.Call(uintptr(h), objidMenu, 0, uintptr(unsafe.Pointer(&mbi)))
		wr, _ := h.GetWindowRect()
		rc := mbi.bar
		win.OffsetRect(&rc, int(-wr.Left), int(-wr.Top))
		fillRect(um.hdc, &rc, colors.bar)
		return 1
	})
	on.Wm(wmUahDrawMenuItem, func(p ui.Wm) uintptr {
		h := a.wnd.Hwnd()
		if !ownBar {
			return h.DefWindowProc(p.Msg, p.WParam, p.LParam)
		}
		d := *(**uahDrawMenuItem)(unsafe.Pointer(&p.LParam))
		var text [128]uint16
		mii := struct {
			size, mask, fType, fState, id uint32
			subMenu, checked, unchecked   uintptr
			itemData                      uintptr
			typeData                      *uint16
			cch                           uint32
			bmpItem                       uintptr
		}{mask: 0x0040, typeData: &text[0], cch: uint32(len(text) - 1)} // MIIM_STRING
		mii.size = uint32(unsafe.Sizeof(mii))
		procGetMenuItemInfoW.Call(d.um.menu, uintptr(d.position), 1, uintptr(unsafe.Pointer(&mii)))
		bg, fg := colors.bar, colors.text
		if d.itemState&(0x0040|0x0001) != 0 { // ODS_HOTLIGHT, ODS_SELECTED
			bg = colors.barHot
		}
		if d.itemState&(0x0002|0x0004) != 0 { // ODS_GRAYED, ODS_DISABLED
			fg = colors.textDisabled
		}
		flags := uintptr(0x0001 | 0x0004 | 0x0020) // DT_CENTER|DT_VCENTER|DT_SINGLELINE
		if d.itemState&0x0100 != 0 {               // ODS_NOACCEL
			flags |= 0x00100000 // DT_HIDEPREFIX
		}
		fillRect(d.um.hdc, &d.rcItem, bg)
		procSetBkMode.Call(d.um.hdc, 1)
		procSetTextColor.Call(d.um.hdc, uintptr(fg))
		procDrawTextW.Call(d.um.hdc, uintptr(unsafe.Pointer(&text[0])), ^uintptr(0), uintptr(unsafe.Pointer(&d.rcItem)), flags)
		return 1
	})
	// The line between the menu bar and the window is not part of the bar
	// and stays light in dark mode; paint over it.
	for _, msg := range []co.WM{co.WM_NCPAINT, co.WM_NCACTIVATE} {
		on.Wm(msg, func(p ui.Wm) uintptr {
			h := a.wnd.Hwnd()
			r := h.DefWindowProc(p.Msg, p.WParam, p.LParam)
			if ownBar && !onWine {
				rc, _ := h.GetClientRect()
				h.ClientToScreenRc(&rc)
				wr, _ := h.GetWindowRect()
				line := win.RECT{Left: rc.Left - wr.Left, Right: rc.Right - wr.Left, Top: rc.Top - wr.Top - 1, Bottom: rc.Top - wr.Top}
				if hdc, err := h.GetWindowDC(); err == nil {
					fillRect(uintptr(hdc), &line, colors.bar)
					h.ReleaseDC(hdc)
				}
			}
			return r
		})
	}
}

// themeMenu gives the menu bar the background of the mode, for where the
// paint messages above do not exist (Wine), and has it drawn again.
func (a *App) themeMenu() {
	mi := struct {
		size, mask, style, cyMax uint32
		back                     uintptr
		helpID                   uint32
		data                     uintptr
	}{mask: 0x0002} // MIM_BACKGROUND
	mi.size = uint32(unsafe.Sizeof(mi))
	if ownBar {
		mi.back = solidBrush(colors.bar)
	}
	procSetMenuInfo.Call(uintptr(a.menu), uintptr(unsafe.Pointer(&mi)))
	h := a.wnd.Hwnd()
	h.DrawMenuBar()
	h.SetWindowPos(0, win.POINT{}, win.SIZE{}, co.SWP_NOMOVE|co.SWP_NOSIZE|co.SWP_NOZORDER|co.SWP_FRAMECHANGED)
}
