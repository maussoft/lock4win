//go:build windows

package ui

// Light and dark mode, as in the other programs of the series. The window
// follows the "app mode" of Windows (Settings > Personalization > Colors),
// also when it changes while the program runs.
//
// LOCK4WIN_THEME=dark (or light) overrides the system setting, which
// helps to try the dark look under Wine.

import (
	"os"
	"syscall"
	"unsafe"

	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/win"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// palette holds the colours of one mode (COLORREF, 0x00BBGGRR).
type palette struct {
	text         uint32
	textDisabled uint32 // menu items that cannot be chosen now
	dim          uint32 // text that matters less
	dialog       uint32 // the background of the window
	field        uint32 // the lists and the log
	accent       uint32 // links
	bad          uint32 // a wrong password
	bar          uint32 // the menu bar, painted here in dark mode
	barHot       uint32 // the menu bar item under the mouse
}

var (
	lightPalette = palette{
		accent: 0x00C06700, // #0067C0
		bad:    0x001C2BC4, // #C42B1C
	}
	darkPalette = palette{
		text:         0x00FFFFFF,
		textDisabled: 0x006D6D6D,
		bar:          0x00202020,
		barHot:       0x003D3D3D,
		dim:          0x00A0A0A0,
		dialog:       0x00202020,
		field:        0x002D2D2D,
		accent:       0x00FFCD60, // #60CDFF
		bad:          0x00A499FF, // #FF99A4
	}
	darkMode bool
	colors   palette
	// ownBar tells that the menu bar is painted here, which is in dark mode.
	ownBar bool
)

// Undocumented uxtheme exports, by ordinal (0 when missing).
var (
	uxAllowDarkModeForWindow uintptr // 133
	uxSetPreferredAppMode    uintptr // 135
	uxRefreshImmersivePolicy uintptr // 104
	uxFlushMenuThemes        uintptr // 136
)

var onWine = isWine()

func initTheme() {
	if !onWine {
		if _, _, build := windows.RtlGetNtVersionNumbers(); build&0xffff >= 17763 {
			if h, err := windows.LoadLibraryEx("uxtheme.dll", 0, windows.LOAD_LIBRARY_SEARCH_SYSTEM32); err == nil {
				get := func(ord uintptr) uintptr {
					p, _ := windows.GetProcAddressByOrdinal(h, ord)
					return p
				}
				uxAllowDarkModeForWindow = get(133)
				uxSetPreferredAppMode = get(135)
				uxRefreshImmersivePolicy = get(104)
				uxFlushMenuThemes = get(136)
				if uxSetPreferredAppMode != 0 {
					syscall.SyscallN(uxSetPreferredAppMode, 1) // AllowDark: follow the system
				}
			}
		}
	}
	darkMode = !systemDark() // so that loadTheme sees a change
	loadTheme()
}

// systemDark reports whether Windows apps should be dark. With a High
// Contrast theme the app stays light, which uses the system colours.
func systemDark() bool {
	switch os.Getenv("LOCK4WIN_THEME") {
	case "dark":
		return true
	case "light":
		return false
	}
	if highContrast() {
		return false
	}
	k, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("AppsUseLightTheme")
	return err == nil && v == 0
}

func highContrast() bool {
	type highContrast struct {
		size, flags uint32
		scheme      uintptr
	}
	hc := highContrast{size: uint32(unsafe.Sizeof(highContrast{}))}
	r, _, _ := procSystemParametersInfoW.Call(spiGetHighContrast, uintptr(hc.size), uintptr(unsafe.Pointer(&hc)), 0)
	return r != 0 && hc.flags&1 != 0
}

// loadTheme reads the system mode into darkMode and colors; it reports
// whether the mode changed.
func loadTheme() bool {
	if uxRefreshImmersivePolicy != 0 {
		syscall.SyscallN(uxRefreshImmersivePolicy)
	}
	dark := systemDark()
	changed := dark != darkMode
	darkMode = dark
	if dark {
		colors = darkPalette
	} else {
		colors = lightPalette
		colors.text = sysColor(co.COLOR_WINDOWTEXT)
		colors.textDisabled = sysColor(co.COLOR_GRAYTEXT)
		colors.bar = sysColor(co.COLOR_MENUBAR)
		colors.dim = sysColor(co.COLOR_GRAYTEXT)
		colors.dialog = sysColor(co.COLOR_BTNFACE)
		colors.field = sysColor(co.COLOR_WINDOW)
	}
	ownBar = dark
	if changed && uxFlushMenuThemes != 0 {
		syscall.SyscallN(uxFlushMenuThemes)
	}
	return changed
}

func setTheme(h win.HWND, name string) {
	var p *uint16
	if name != "" {
		p = utf16Ptr(name)
	}
	procSetWindowTheme.Call(uintptr(h), uintptr(unsafe.Pointer(p)), 0)
}

func allowDark(h win.HWND) {
	if uxAllowDarkModeForWindow != 0 {
		syscall.SyscallN(uxAllowDarkModeForWindow, uintptr(h), boolArg(darkMode))
	}
}

// themeFrame makes the title bar of a window dark or light.
func themeFrame(h win.HWND) {
	v := uint32(boolArg(darkMode))
	allowDark(h)
	if r, _, _ := procDwmSetWindowAttr.Call(uintptr(h), 20, uintptr(unsafe.Pointer(&v)), 4); r != 0 { // DWMWA_USE_IMMERSIVE_DARK_MODE
		procDwmSetWindowAttr.Call(uintptr(h), 19, uintptr(unsafe.Pointer(&v)), 4) // before Windows 10 20H1
	}
}

// themeControl gives a control the look of the current mode.
func themeControl(h win.HWND) {
	cls, _ := h.GetClassName()
	name := ""
	switch cls {
	case "Button", "ScrollBar":
		name = "DarkMode_Explorer"
	case "Edit":
		name = "DarkMode_CFD" // the dark frame of the file dialogs
	case "SysListView32":
		themeListView(h)
		return
	default:
		return
	}
	if !darkMode {
		name = "Explorer"
	}
	allowDark(h)
	setTheme(h, name)
	h.SendMessage(co.WM_THEMECHANGED, 0, 0)
}

// themeWindow themes a window and its controls.
func themeWindow(h win.HWND) {
	themeFrame(h)
	if darkMode || uxAllowDarkModeForWindow != 0 {
		for _, c := range h.EnumChildWindows() {
			themeControl(c)
		}
	}
	procRedrawWindow.Call(uintptr(h), 0, 0, 0x0001|0x0004|0x0080|0x0400) // RDW_INVALIDATE|RDW_ERASE|RDW_ALLCHILDREN|RDW_FRAME
}

func listHeader(list win.HWND) win.HWND {
	h, _ := list.SendMessage(co.LVM_GETHEADER, 0, 0)
	return win.HWND(h)
}

// themeListView gives a list (and its header and scrollbars) the look of
// the file list of Explorer in the current mode.
func themeListView(h win.HWND) {
	header := listHeader(h)
	bg, fg := uintptr(sysColor(co.COLOR_WINDOW)), uintptr(sysColor(co.COLOR_WINDOWTEXT))
	allowDark(h)
	if darkMode {
		if uxAllowDarkModeForWindow != 0 {
			setTheme(h, "ItemsView")
		} else {
			setTheme(h, "DarkMode_ItemsView")
		}
		if header != 0 {
			setTheme(header, "DarkMode_ItemsView")
		}
		bg, fg = uintptr(colors.field), uintptr(colors.text)
	} else {
		setTheme(h, "Explorer")
		if header != 0 {
			setTheme(header, "")
		}
	}
	h.SendMessage(co.LVM_SETBKCOLOR, 0, win.LPARAM(bg))
	h.SendMessage(co.LVM_SETTEXTBKCOLOR, 0, win.LPARAM(bg))
	h.SendMessage(co.LVM_SETTEXTCOLOR, 0, win.LPARAM(fg))
	subclassOnce(h)
}

// The subclass of a list colours the text of its header: the dark theme of
// the header keeps black text.
var (
	subclassed     = map[win.HWND]bool{}
	listSubclassCb = syscall.NewCallback(listSubclassProc)
)

const nmCustomDraw = ^uint32(12 - 1) // NM_CUSTOMDRAW (-12)

func subclassOnce(h win.HWND) {
	if subclassed[h] {
		return
	}
	subclassed[h] = true
	procSetWindowSubclass.Call(uintptr(h), listSubclassCb, 0x4934, 0) // id "I4"
}

func listSubclassProc(hwnd, msg, wParam, lParam, id, ref uintptr) uintptr {
	if darkMode && !onWine && uint32(msg) == wmNotify {
		// lParam points to the notification (the cast keeps go vet quiet).
		hdr := *(**win.NMHDR)(unsafe.Pointer(&lParam))
		if hdr.HWndFrom == listHeader(win.HWND(hwnd)) && uint32(hdr.Code) == nmCustomDraw {
			cd := *(**win.NMCUSTOMDRAW)(unsafe.Pointer(&lParam))
			switch cd.DwDrawStage {
			case co.CDDS_PREPAINT:
				return uintptr(co.CDRF_NOTIFYITEMDRAW)
			case co.CDDS_ITEMPREPAINT:
				procSetTextColor.Call(uintptr(cd.Hdc), uintptr(colors.text))
				return uintptr(co.CDRF_DODEFAULT)
			}
		}
	}
	r, _, _ := procDefSubclassProc.Call(hwnd, msg, wParam, lParam)
	return r
}
