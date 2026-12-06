//go:build windows

package ui

import (
	"syscall"
	"unsafe"

	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/win"
	"golang.org/x/sys/windows"
)

// Win32 functions that windigo does not wrap, or not in the form needed.
var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	gdi32    = windows.NewLazySystemDLL("gdi32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	comctl32 = windows.NewLazySystemDLL("comctl32.dll")
	uxtheme  = windows.NewLazySystemDLL("uxtheme.dll")
	dwmapi   = windows.NewLazySystemDLL("dwmapi.dll")
	ntdll    = windows.NewLazySystemDLL("ntdll.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procSystemParametersInfoW = user32.NewProc("SystemParametersInfoW")
	procGetSysColor           = user32.NewProc("GetSysColor")
	procRedrawWindow          = user32.NewProc("RedrawWindow")
	procSetClassLongPtrW      = user32.NewProc("SetClassLongPtrW")
	procSetCursor             = user32.NewProc("SetCursor")
	procLoadCursorW           = user32.NewProc("LoadCursorW")
	procFindResourceW         = kernel32.NewProc("FindResourceW")
	procIsWindowEnabled       = user32.NewProc("IsWindowEnabled")
	procAppendMenuW           = user32.NewProc("AppendMenuW")
	procEnableMenuItem        = user32.NewProc("EnableMenuItem")
	procSetMenuInfo           = user32.NewProc("SetMenuInfo")
	procGetMenuBarInfo        = user32.NewProc("GetMenuBarInfo")
	procGetMenuItemInfoW      = user32.NewProc("GetMenuItemInfoW")
	procLoadImageW            = user32.NewProc("LoadImageW")
	procDrawIconEx            = user32.NewProc("DrawIconEx")
	procDestroyIcon           = user32.NewProc("DestroyIcon")
	procDrawTextW             = user32.NewProc("DrawTextW")
	procFillRect              = user32.NewProc("FillRect")
	procSelectObject          = gdi32.NewProc("SelectObject")
	procSetBkMode             = gdi32.NewProc("SetBkMode")
	procGetTextExtentPoint32W = gdi32.NewProc("GetTextExtentPoint32W")
	procOpenClipboard         = user32.NewProc("OpenClipboard")
	procEmptyClipboard        = user32.NewProc("EmptyClipboard")
	procSetClipboardData      = user32.NewProc("SetClipboardData")
	procCloseClipboard        = user32.NewProc("CloseClipboard")
	procGlobalAlloc           = kernel32.NewProc("GlobalAlloc")
	procGlobalLock            = kernel32.NewProc("GlobalLock")
	procGlobalUnlock          = kernel32.NewProc("GlobalUnlock")
	procGlobalFree            = kernel32.NewProc("GlobalFree")

	procCreateFontIndirectW = gdi32.NewProc("CreateFontIndirectW")
	procDeleteObject        = gdi32.NewProc("DeleteObject")
	procSetTextColor        = gdi32.NewProc("SetTextColor")
	procSetBkColor          = gdi32.NewProc("SetBkColor")
	procCreateSolidBrush    = gdi32.NewProc("CreateSolidBrush")

	procShellExecuteW = shell32.NewProc("ShellExecuteW")

	procSetWindowSubclass = comctl32.NewProc("SetWindowSubclass")
	procDefSubclassProc   = comctl32.NewProc("DefSubclassProc")

	procSetWindowTheme   = uxtheme.NewProc("SetWindowTheme")
	procDwmSetWindowAttr = dwmapi.NewProc("DwmSetWindowAttribute")
	procWineGetVersion   = ntdll.NewProc("wine_get_version")
)

func isWine() bool { return procWineGetVersion.Find() == nil }

const (
	wmNotify           = 0x004E
	wmSettingChange    = 0x001A
	spiNonClientMetric = 0x0029
	spiGetHighContrast = 0x0042
)

func utf16Ptr(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(s)
	return p
}

func boolArg(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}

func sysColor(index co.COLOR) uint32 {
	c, _, _ := procGetSysColor.Call(uintptr(index))
	return uint32(c)
}

// brushes caches one solid brush per colour; there are only a few.
var brushes = map[uint32]uintptr{}

func solidBrush(c uint32) uintptr {
	b, ok := brushes[c]
	if !ok {
		b, _, _ = procCreateSolidBrush.Call(uintptr(c))
		brushes[c] = b
	}
	return b
}

// logFont is LOGFONTW.
type logFont struct {
	Height, Width, Escapement, Orientation, Weight int32
	Italic, Underline, StrikeOut, CharSet          byte
	OutPrecision, ClipPrecision, Quality, Pitch    byte
	FaceName                                       [32]uint16
}

// nonClientMetrics is NONCLIENTMETRICSW.
type nonClientMetrics struct {
	size                                   uint32
	borderWidth, scrollWidth, scrollHeight int32
	captionWidth, captionHeight            int32
	captionFont                            logFont
	smCaptionWidth, smCaptionHeight        int32
	smCaptionFont                          logFont
	menuWidth, menuHeight                  int32
	menuFont, statusFont, messageFont      logFont
	paddedBorderWidth                      int32
}

// messageFont returns the font of message boxes.
func messageFont() logFont {
	var ncm nonClientMetrics
	ncm.size = uint32(unsafe.Sizeof(ncm))
	procSystemParametersInfoW.Call(spiNonClientMetric, uintptr(ncm.size), uintptr(unsafe.Pointer(&ncm)), 0)
	return ncm.messageFont
}

func createFont(lf *logFont) uintptr {
	h, _, _ := procCreateFontIndirectW.Call(uintptr(unsafe.Pointer(lf)))
	return h
}

func deleteObject(h uintptr) {
	if h != 0 {
		procDeleteObject.Call(h)
	}
}

// shellOpen opens a file or URL with its default application.
func shellOpen(owner win.HWND, target string) {
	procShellExecuteW.Call(uintptr(owner), uintptr(unsafe.Pointer(utf16Ptr("open"))),
		uintptr(unsafe.Pointer(utf16Ptr(target))), 0, 0, 1) // SW_SHOWNORMAL
}

// hasIcon reports whether the exe has its icon: a build without the
// resources has none, and windigo panics without it.
func hasIcon() bool {
	r, _, _ := procFindResourceW.Call(0, 1, 14) // RT_GROUP_ICON
	return r != 0
}

const idcHand = 32649

func loadCursor(id uintptr) uintptr {
	h, _, _ := procLoadCursorW.Call(0, id)
	return h
}

// copyText puts text on the clipboard. It is left out of the clipboard
// history and of the cloud clipboard, as password managers do.
func copyText(owner win.HWND, text string) bool {
	u, err := syscall.UTF16FromString(text)
	if err != nil {
		return false
	}
	if r, _, _ := procOpenClipboard.Call(uintptr(owner)); r == 0 {
		return false
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()
	if !setClipboard(cfUnicodeText, unsafe.Slice((*byte)(unsafe.Pointer(&u[0])), len(u)*2)) {
		return false
	}
	// "Do not keep this in the history and do not sync it": a DWORD 0
	// under these two registered formats.
	zero := []byte{0, 0, 0, 0}
	for _, name := range []string{"ExcludeClipboardContentFromMonitorProcessing", "CanIncludeInClipboardHistory", "CanUploadToCloudClipboard"} {
		if f := registerFormat(name); f != 0 {
			setClipboard(f, zero)
		}
	}
	return true
}

const cfUnicodeText = 13

var procRegisterClipboardFormatW = user32.NewProc("RegisterClipboardFormatW")

func registerFormat(name string) uintptr {
	r, _, _ := procRegisterClipboardFormatW.Call(uintptr(unsafe.Pointer(utf16Ptr(name))))
	return r
}

func setClipboard(format uintptr, data []byte) bool {
	h, _, _ := procGlobalAlloc.Call(0x0002, uintptr(len(data))) // GMEM_MOVEABLE
	if h == 0 {
		return false
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		procGlobalFree.Call(h)
		return false
	}
	// p is memory of Windows, not of Go (the cast keeps go vet quiet).
	copy(unsafe.Slice(*(**byte)(unsafe.Pointer(&p)), len(data)), data)
	procGlobalUnlock.Call(h)
	if r, _, _ := procSetClipboardData.Call(format, h); r == 0 {
		procGlobalFree.Call(h)
		return false
	}
	return true
}

const (
	mfString    = 0x0000
	mfGrayed    = 0x0001
	mfPopup     = 0x0010
	mfSeparator = 0x0800

	dtNoPrefix = 0x0800
	idcArrow   = 32512
	idcWait    = 32514
)

type sizeL struct{ cx, cy int32 }

func appendMenu(h win.HMENU, flags uintptr, id uintptr, text string) {
	var p *uint16
	if text != "" {
		p = utf16Ptr(text)
	}
	procAppendMenuW.Call(uintptr(h), flags, id, uintptr(unsafe.Pointer(p)))
}

func enableMenuItem(h win.HMENU, id uint16, on bool) {
	flags := uintptr(mfGrayed)
	if on {
		flags = 0
	}
	procEnableMenuItem.Call(uintptr(h), uintptr(id), flags) // MF_BYCOMMAND
}

func fillRect(hdc uintptr, rc *win.RECT, color uint32) {
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(rc)), solidBrush(color))
}

// drawText draws text in a rectangle and returns the height of the text.
func drawText(hdc uintptr, s string, rc *win.RECT, flags uintptr) int32 {
	u, _ := syscall.UTF16FromString(s)
	h, _, _ := procDrawTextW.Call(hdc, uintptr(unsafe.Pointer(&u[0])), ^uintptr(0), uintptr(unsafe.Pointer(rc)), flags)
	return int32(h)
}

func textWidth(hdc uintptr, s string) int32 {
	u, _ := syscall.UTF16FromString(s)
	var sz sizeL
	procGetTextExtentPoint32W.Call(hdc, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), uintptr(unsafe.Pointer(&sz)))
	return sz.cx
}

// waitCursor shows the hourglass until the returned function is called.
func waitCursor() func() {
	old, _, _ := procSetCursor.Call(loadCursor(idcWait))
	return func() { procSetCursor.Call(old) }
}
