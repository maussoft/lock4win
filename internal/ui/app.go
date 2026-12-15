//go:build windows

// Package ui is the window of lock4win. It starts with a choice, Encrypt or
// Decrypt; a drop makes that choice by itself. Then one page has all that
// is needed for it, and the work runs in a window of its own on top.
package ui

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/maussoft/lock4win/internal/lock"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
	"github.com/rodrigocfd/windigo/x/cosh"
	"github.com/rodrigocfd/windigo/x/winsh"
	"golang.org/x/sys/windows"
)

const appName = "lock4win"

// minPassword is the shortest password lock4win encrypts with. AES does
// not make a short password hard to guess.
const minPassword = 8

// splits are the sizes of the parts that an archive can be split in, each
// four times the one before, up to 4 GiB. 0 is not split.
var splits = []struct {
	text string
	size int64
}{
	{"Off", 0},
	{"1 MiB", 1 << 20},
	{"4 MiB", 4 << 20},
	{"16 MiB", 16 << 20},
	{"64 MiB", 64 << 20},
	{"256 MiB", 256 << 20},
	{"1 GiB", 1 << 30},
	{"4 GiB", 4 << 30},
}

const (
	pageStart = iota
	pageEncrypt
	pageDecrypt
)

const listId = 2001

// checkBox is a check box with a label. In dark mode the label is a
// separate text: a themed check box draws its text black.
type checkBox struct {
	box   *ui.CheckBox
	label *ui.Static // nil in light mode
}

// App is the window and what it knows.
type App struct {
	version string
	demo    bool // made up files, and nothing is read or written

	wnd       *ui.Main
	menu      win.HMENU
	title     *ui.Static
	encrypt   *ui.Button // the command links of the start page
	decrypt   *ui.Button
	dropHint  *ui.Static
	list      *ui.ListView
	addFiles  *ui.Button
	addFolder *ui.Button
	remove    *ui.Button
	pwLabel   *ui.Static
	pw        *ui.Edit
	generate  *ui.Button
	pw2Label  *ui.Static
	pw2       *ui.Edit
	show      checkBox
	splitLbl  *ui.Static
	split     *ui.ComboBox
	message   *ui.Static
	action    *ui.Button // Encrypt or Decrypt
	cancel    *ui.Button

	titleFont uintptr

	page      int
	items     []string // to encrypt
	archive   string   // to decrypt
	generated bool     // the password was generated and copied
	bad       bool     // message is an error
}

// Run shows the window until it is closed. paths are the files from the
// command line, which is how a drop on the exe or a "Send to" arrives.
func Run(version string, paths []string, demo bool) int {
	initTheme()
	a := &App{version: version, demo: demo}
	a.menu = buildMenu()
	title := appName
	if demo {
		title += " - demo, nothing is read or written"
		paths = nil
	}
	o := ui.OptsMain().
		Title(title).
		ClassName(appName).
		Menu(a.menu).
		AccelTable(accelerators()).
		Size(ui.Dpi(520, 440)).
		Style(co.WS_CAPTION | co.WS_SYSMENU | co.WS_CLIPCHILDREN | co.WS_BORDER | co.WS_MINIMIZEBOX).
		ClassBrush(win.HBRUSH(solidBrush(colors.dialog)))
	if hasIcon() {
		o.ClassIconId(1)
	}
	a.wnd = ui.NewMain(o)
	a.build()
	a.events(paths)
	return a.wnd.RunAsMain()
}

const (
	bsCommandLink = co.BS(0x000E) // BS_COMMANDLINK
	bcmSetNote    = co.WM(0x1609) // BCM_SETNOTE
)

func (a *App) build() {
	w := a.wnd
	static := func(x, y, cx, cy int, style co.SS) *ui.Static {
		return ui.NewStatic(w, ui.OptsStatic().Position(ui.Dpi(x, y)).Size(ui.Dpi(cx, cy)).
			CtrlStyle(co.SS_LEFT|co.SS_NOPREFIX|style))
	}
	a.title = static(24, 16, 472, 30, co.SS_ENDELLIPSIS)

	// The order of creation is the order of Tab, and a label comes right
	// before its field, so that Alt and its letter go to the field.
	link := func(text string, y int) *ui.Button {
		return ui.NewButton(w, ui.OptsButton().Text(text).Position(ui.Dpi(24, y)).Width(ui.DpiX(472)).Height(ui.DpiY(70)).
			CtrlStyle(bsCommandLink))
	}
	a.encrypt = link("&Encrypt", 64)
	a.decrypt = link("&Decrypt", 144)
	a.dropHint = static(24, 236, 472, 20, 0)

	a.list = ui.NewListView(w, ui.OptsListView().CtrlId(listId).Position(ui.Dpi(24, 56)).Size(ui.Dpi(364, 150)).
		CtrlStyle(co.LVS_REPORT|co.LVS_SHOWSELALWAYS|co.LVS_NOSORTHEADER).
		CtrlExStyle(co.LVS_EX_FULLROWSELECT|co.LVS_EX_DOUBLEBUFFER))
	button := func(text string, y int) *ui.Button {
		return ui.NewButton(w, ui.OptsButton().Text(text).Position(ui.Dpi(400, y)).Width(ui.DpiX(96)))
	}
	a.addFiles = button("Add &files...", 55)
	a.addFolder = button("Add f&older...", 87)
	a.remove = button("&Remove", 119)

	label := func() *ui.Static {
		return ui.NewStatic(w, ui.OptsStatic().Size(ui.Dpi(100, 20)).CtrlStyle(co.SS_LEFT))
	}
	field := func() *ui.Edit {
		return ui.NewEdit(w, ui.OptsEdit().Width(ui.DpiX(264)).CtrlStyle(co.ES_AUTOHSCROLL|co.ES_PASSWORD))
	}
	a.pwLabel = label()
	a.pw = field()
	a.generate = ui.NewButton(w, ui.OptsButton().Text("&Generate").Width(ui.DpiX(96)))
	a.pw2Label = label()
	a.pw2 = field()
	a.show = a.newCheckBox("&Show the password", 264)
	a.splitLbl = label()
	var texts []string
	for _, s := range splits {
		texts = append(texts, s.text)
	}
	a.split = ui.NewComboBox(w, ui.OptsComboBox().Width(ui.DpiX(120)).
		Texts(texts...).Select(0).CtrlStyle(co.CBS_DROPDOWNLIST))
	a.message = static(24, 0, 472, 36, 0)

	// The ids make Enter the action and Esc Cancel.
	a.action = ui.NewButton(w, ui.OptsButton().Position(ui.Dpi(296, 372)).Width(ui.DpiX(96)).
		CtrlId(uint16(co.ID_OK)).CtrlStyle(co.BS_DEFPUSHBUTTON))
	a.cancel = ui.NewButton(w, ui.OptsButton().Text("Cancel").Position(ui.Dpi(400, 372)).Width(ui.DpiX(96)).
		CtrlId(uint16(co.ID_CANCEL)))
}

func (a *App) newCheckBox(text string, cx int) checkBox {
	if !darkMode {
		return checkBox{box: ui.NewCheckBox(a.wnd, ui.OptsCheckBox().Text(text).Size(ui.Dpi(cx, 20)))}
	}
	c := checkBox{
		box: ui.NewCheckBox(a.wnd, ui.OptsCheckBox().Size(ui.Dpi(18, 20))),
		label: ui.NewStatic(a.wnd, ui.OptsStatic().Text(text).Size(ui.Dpi(cx-19, 18)).
			CtrlStyle(co.SS_LEFT|co.SS_NOTIFY)),
	}
	c.label.On().StnClicked(func() {
		if r, _, _ := procIsWindowEnabled.Call(uintptr(c.box.Hwnd())); r != 0 {
			c.box.SetCheckAndTrigger(!c.box.IsChecked())
		}
	})
	return c
}

func (c checkBox) visible(on bool) {
	vis(on, c.box)
	if c.label != nil {
		vis(on, c.label)
	}
}

func (c checkBox) move(x, y int) {
	move(c.box, x, y)
	if c.label != nil {
		move(c.label, x+19, y+2)
	}
}

func vis(on bool, ctrls ...interface{ Hwnd() win.HWND }) {
	for _, c := range ctrls {
		if on {
			c.Hwnd().ShowWindow(co.SW_SHOW)
		} else {
			c.Hwnd().ShowWindow(co.SW_HIDE)
		}
	}
}

// move puts a control at x, y (in 96 DPI units).
func move(c interface{ Hwnd() win.HWND }, x, y int) {
	px, py := ui.Dpi(x, y)
	c.Hwnd().SetWindowPos(0, win.POINT{X: int32(px), Y: int32(py)}, win.SIZE{},
		co.SWP_NOSIZE|co.SWP_NOZORDER|co.SWP_NOACTIVATE)
}

const (
	dmGetDefId  = 0x0400 // DM_GETDEFID
	dcHasDefId  = 0x534B
	emSetPwChar = 0x00CC // EM_SETPASSWORDCHAR
	pwChar      = 0x25CF // ●
)

func (a *App) events(paths []string) {
	on := a.wnd.On()
	on.WmCreate(func(_ ui.WmCreate) int {
		lf := messageFont()
		lf.Height = lf.Height * 3 / 2
		lf.Weight = 600
		a.titleFont = createFont(&lf)
		a.title.Hwnd().SendMessage(co.WM_SETFONT, win.WPARAM(a.titleFont), 1)
		a.encrypt.Hwnd().SendMessage(bcmSetNote, 0, win.LPARAM(unsafe.Pointer(utf16Ptr("Put files and folders in a 7z archive with a password"))))
		a.decrypt.Hwnd().SendMessage(bcmSetNote, 0, win.LPARAM(unsafe.Pointer(utf16Ptr("Extract an archive with a password to a folder"))))
		a.dropHint.Hwnd().SetWindowText("Or drop files, folders or an archive on this window.")
		a.pwLabel.Hwnd().SetWindowText("&Password:")
		a.pw2Label.Hwnd().SetWindowText("Re&peat:")
		a.splitLbl.Hwnd().SetWindowText("Spli&t:")
		a.list.AddCol("Name", ui.DpiX(250))
		a.list.AddCol("Size", ui.DpiX(90)).SetJustification(co.HDF_RIGHT)
		winsh.DragAcceptFiles(a.wnd.Hwnd(), true)
		themeWindow(a.wnd.Hwnd())
		a.themeMenu()
		a.showPage(pageStart)
		if len(paths) > 0 {
			a.drop(paths)
		}
		return 0
	})
	on.WmDestroy(func() { deleteObject(a.titleFont) })
	on.WmDropFiles(func(p ui.WmDropFiles) {
		files, _ := p.HDrop().DragQueryFile()
		p.HDrop().DragFinish()
		if len(files) > 0 {
			a.wnd.Hwnd().SetForegroundWindow()
			a.drop(files)
		}
	})
	on.WmCtlColorStatic(func(p ui.WmCtlColor) win.HBRUSH {
		back, text := colors.dialog, colors.text
		switch p.HwndControl() {
		case a.dropHint.Hwnd():
			text = colors.dim
		case a.message.Hwnd():
			if a.bad {
				text = colors.bad
			} else {
				text = colors.dim
			}
		}
		procSetTextColor.Call(uintptr(p.Hdc()), uintptr(text))
		procSetBkColor.Call(uintptr(p.Hdc()), uintptr(back))
		return win.HBRUSH(solidBrush(back))
	})
	// The password fields: dark in dark mode, as in psr4win.
	on.WmCtlColorEdit(func(p ui.WmCtlColor) win.HBRUSH {
		if !darkMode {
			return win.HBRUSH(a.wnd.Hwnd().DefWindowProc(co.WM_CTLCOLOREDIT, win.WPARAM(p.Hdc()), win.LPARAM(p.HwndControl())))
		}
		procSetTextColor.Call(uintptr(p.Hdc()), uintptr(colors.text))
		procSetBkColor.Call(uintptr(p.Hdc()), uintptr(colors.field))
		return win.HBRUSH(solidBrush(colors.field))
	})
	on.Wm(co.WM(dmGetDefId), func(_ ui.Wm) uintptr {
		if a.page != pageStart {
			return dcHasDefId<<16 | uintptr(co.ID_OK)
		}
		return 0
	})
	on.Wm(co.WM(wmSettingChange), func(p ui.Wm) uintptr {
		if p.LParam != 0 && windows.UTF16PtrToString(*(**uint16)(unsafe.Pointer(&p.LParam))) == "ImmersiveColorSet" && loadTheme() {
			procSetClassLongPtrW.Call(uintptr(a.wnd.Hwnd()), ^uintptr(9), solidBrush(colors.dialog)) // GCLP_HBRBACKGROUND (-10)
			themeWindow(a.wnd.Hwnd())
			a.themeMenu()
		}
		return 0
	})
	// The empty list says what to do.
	on.WmNotify(listId, co.LVN_GETEMPTYMARKUP, func(p unsafe.Pointer) uintptr {
		m := (*struct {
			hdr    win.NMHDR
			flags  uint32
			markup [2084]uint16
		})(p)
		m.flags = 1 // EMF_CENTERED
		copy(m.markup[:len(m.markup)-1], windows.StringToUTF16("Drop files or folders here"))
		return 1
	})

	a.menuEvents()
	a.encrypt.On().BnClicked(func() {
		if a.demo {
			a.demoEncrypt()
			return
		}
		a.showPage(pageEncrypt)
	})
	a.decrypt.On().BnClicked(func() {
		if a.demo {
			a.demoDecrypt()
			return
		}
		if paths := openDialog(a.wnd.Hwnd(), false, false); len(paths) > 0 {
			a.drop(paths)
		}
	})
	a.addFiles.On().BnClicked(func() { a.open(false) })
	a.addFolder.On().BnClicked(func() { a.open(true) })
	a.remove.On().BnClicked(a.removeSelected)
	a.list.On().LvnItemChanged(func(_ *win.NMLISTVIEW) { a.enableButtons() })
	a.list.On().LvnKeyDown(func(p *win.NMLVKEYDOWN) {
		if p.WVKey == co.VK_DELETE {
			a.removeSelected()
		}
	})
	a.generate.On().BnClicked(a.onGenerate)
	a.show.box.On().BnClicked(func() { a.showPassword(a.show.box.IsChecked()) })
	a.pw.On().EnChange(func() { a.clearBad() })
	a.pw2.On().EnChange(func() { a.clearBad() })
	a.action.On().BnClicked(a.start)
	a.cancel.On().BnClicked(func() {
		if a.page != pageStart {
			a.reset()
		}
	})
}

// showPage shows a page and puts the shared fields where they go on it.
func (a *App) showPage(page int) {
	a.page = page
	enc, dec := page == pageEncrypt, page == pageDecrypt
	vis(page == pageStart, a.encrypt, a.decrypt, a.dropHint)
	vis(enc, a.list, a.addFiles, a.addFolder, a.remove, a.generate, a.pw2Label, a.pw2, a.splitLbl, a.split)
	vis(enc || dec, a.pwLabel, a.pw, a.message, a.action, a.cancel)
	a.show.visible(enc || dec)
	y := 64 // the first row of fields
	if enc {
		y = 222
	}
	move(a.pwLabel, 24, y+4)
	move(a.pw, 124, y)
	move(a.generate, 400, y-1)
	move(a.pw2Label, 24, y+36)
	move(a.pw2, 124, y+32)
	if enc {
		a.show.move(124, y+62)
		move(a.splitLbl, 24, y+98)
		move(a.split, 124, y+94)
		move(a.message, 24, y+128)
	} else {
		a.show.move(124, y+30)
		move(a.message, 24, y+62)
	}
	// Each page has the height it needs, with the buttons at the bottom.
	height := map[int]int{pageStart: 290, pageEncrypt: 440, pageDecrypt: 220}[page]
	a.setClientHeight(height)
	move(a.action, 296, height-48)
	move(a.cancel, 400, height-48)
	switch page {
	case pageStart:
		a.title.Hwnd().SetWindowText("What do you want to do?")
		a.encrypt.Focus()
	case pageEncrypt:
		a.action.SetText("&Encrypt")
		a.updateTitle()
		a.setMessage(a.hint(), false)
		if len(a.items) == 0 {
			a.addFiles.Focus()
		} else {
			a.pw.Focus()
		}
	case pageDecrypt:
		a.action.SetText("&Decrypt")
		a.updateTitle()
		a.setMessage(a.hint(), false)
		a.pw.Focus()
	}
	a.enableButtons()
}

// setClientHeight makes the inside of the window h high (96 DPI units).
func (a *App) setClientHeight(h int) {
	hw := a.wnd.Hwnd()
	wr, _ := hw.GetWindowRect()
	cr, _ := hw.GetClientRect()
	frame := (wr.Bottom - wr.Top) - (cr.Bottom - cr.Top)
	hw.SetWindowPos(0, win.POINT{}, win.SIZE{Cx: wr.Right - wr.Left, Cy: int32(ui.DpiY(h)) + frame},
		co.SWP_NOMOVE|co.SWP_NOZORDER|co.SWP_NOACTIVATE)
}

// reset goes back to the start, with nothing loaded.
func (a *App) reset() {
	a.items, a.archive = nil, ""
	a.list.DeleteAllItems()
	a.clearPasswords()
	a.split.SelectIndex(0)
	a.showPage(pageStart)
}

func (a *App) clearPasswords() {
	a.pw.SetText("")
	a.pw2.SetText("")
	a.generated = false
	a.showPassword(false)
}

// updateTitle names what will be written, or what will be decrypted.
func (a *App) updateTitle() {
	t := "Encrypt"
	switch a.page {
	case pageEncrypt:
		if a.demo && len(a.items) > 0 {
			t = fmt.Sprintf("Encrypt to \u201c%s\u201d", demoJob(lock.Encrypt).Name)
		} else if j, err := lock.EncryptJob(a.items); err == nil {
			t = fmt.Sprintf("Encrypt to \u201c%s\u201d", filepath.Base(j.Output()))
		}
	case pageDecrypt:
		t = fmt.Sprintf("Decrypt \u201c%s\u201d", filepath.Base(a.archive))
	}
	a.title.Hwnd().SetWindowText(t)
}

func (a *App) enableButtons() {
	sel := a.list.SelectedItemCount() > 0
	a.remove.Hwnd().EnableWindow(sel)
	a.action.Hwnd().EnableWindow(a.page == pageDecrypt || len(a.items) > 0)
}

// open asks for files or a folder: to add to what is encrypted, or for
// the archive to decrypt.
func (a *App) open(folder bool) {
	if a.demo {
		return
	}
	multi := a.page != pageDecrypt
	if paths := openDialog(a.wnd.Hwnd(), folder, multi); len(paths) > 0 {
		a.drop(paths)
	}
}

// drop takes what was dropped or opened. On the start page it chooses the
// page; on the Encrypt page it is added; on the Decrypt page it is the
// archive, in the place of the one there was.
func (a *App) drop(paths []string) {
	if a.demo {
		return
	}
	switch a.page {
	case pageStart:
		mode, err := lock.Detect(paths)
		if err != nil {
			a.refuse(err)
			return
		}
		if mode == lock.Decrypt {
			a.setArchive(paths)
			return
		}
		a.showPage(pageEncrypt)
		a.add(paths)
	case pageEncrypt:
		a.add(paths)
	case pageDecrypt:
		a.setArchive(paths)
	}
}

func (a *App) refuse(err error) {
	msg := err.Error()
	if errors.Is(err, lock.ErrOneArchive) {
		msg = "Decrypt one archive at a time. Files and folders to encrypt can go together."
	}
	slog.Error("Cannot open this", "text", msg)
	ui.MsgError(a.wnd, appName, "Cannot open this", msg)
}

func (a *App) setArchive(paths []string) {
	if len(paths) > 1 {
		a.refuse(lock.ErrOneArchive)
		return
	}
	if _, err := lock.DecryptJob(paths[0]); err != nil {
		a.refuse(err)
		return
	}
	a.archive = paths[0]
	a.clearPasswords()
	a.showPage(pageDecrypt)
}

// add puts files and folders in the list, each once.
func (a *App) add(paths []string) {
	for _, p := range paths {
		dup := false
		for _, have := range a.items {
			if strings.EqualFold(have, p) {
				dup = true
			}
		}
		st, err := os.Stat(p)
		if dup || err != nil {
			continue
		}
		a.items = append(a.items, p)
		item := a.list.AddItem(filepath.Base(p), "")
		item.SetData(p)
		if st.IsDir() {
			a.folderSize(p)
		} else {
			item.SetText(1, size(st.Size()))
		}
	}
	a.updateTitle()
	a.enableButtons()
	a.pw.Focus()
}

// folderSize adds up the files in a folder, on its own goroutine, and
// shows it in the list when done.
func (a *App) folderSize(path string) {
	go func() {
		var n int64
		filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
			if err == nil && d.Type().IsRegular() {
				if info, err := d.Info(); err == nil {
					n += info.Size()
				}
			}
			return nil
		})
		a.wnd.UiThread(func() {
			for _, item := range a.list.Items() {
				if p, _ := item.Data().(string); p == path {
					item.SetText(1, size(n))
				}
			}
		})
	}()
}

func (a *App) removeSelected() {
	for _, item := range a.list.SelectedItems() {
		p, _ := item.Data().(string)
		for i, have := range a.items {
			if have == p {
				a.items = append(a.items[:i], a.items[i+1:]...)
				break
			}
		}
	}
	a.list.DeleteSelectedItems()
	a.updateTitle()
	a.enableButtons()
}

func (a *App) splitSize() int64 {
	i := a.split.SelectedIndex()
	if i < 0 || i >= len(splits) {
		return 0
	}
	return splits[i].size
}

// hint is the message under the fields when nothing is wrong.
func (a *App) hint() string {
	if a.page == pageDecrypt {
		return "Extracted to a folder next to the archive."
	}
	return "Next to the originals. Also the names of the files are encrypted. It opens with the password in lock4win and 7-Zip."
}

func (a *App) setMessage(text string, bad bool) {
	a.bad = bad
	a.message.Hwnd().SetWindowText(text)
	a.message.Hwnd().InvalidateRect(nil, true)
}

func (a *App) clearBad() {
	if a.bad {
		a.setMessage(a.hint(), false)
	}
	if a.generated && a.pw.Text() != a.pw2.Text() {
		a.generated = false
	}
}

func (a *App) showPassword(on bool) {
	ch := win.WPARAM(pwChar)
	if on {
		ch = 0
	}
	for _, e := range []*ui.Edit{a.pw, a.pw2} {
		e.Hwnd().SendMessage(co.WM(emSetPwChar), ch, 0)
		e.Hwnd().InvalidateRect(nil, true)
	}
	if a.show.box.IsChecked() != on {
		a.show.box.SetCheck(on)
	}
}

// onGenerate makes a password of 24 letters and digits that cannot be
// mixed up (no 0 and O, no 1 and l), in groups of four, and copies it.
func (a *App) onGenerate() {
	const alphabet = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, 24)
	rand.Read(b)
	var sb strings.Builder
	for i, c := range b {
		if i > 0 && i%4 == 0 {
			sb.WriteByte('-')
		}
		// 256 is not a multiple of 55: the first letters come a little
		// more often, which costs less than half a bit of the 138.
		sb.WriteByte(alphabet[int(c)%len(alphabet)])
	}
	pw := sb.String()
	a.pw.SetText(pw)
	a.pw2.SetText(pw)
	a.showPassword(true)
	a.generated = true
	if copyText(a.wnd.Hwnd(), pw) {
		a.setMessage("Copied to the clipboard. Keep it in your password manager before you go on: lock4win does not keep it.", false)
	} else {
		a.setMessage("Keep the password in your password manager before you go on: lock4win does not keep it.", false)
	}
}

// start checks the fields and does the work in the work window. When it
// is done the window goes back to the start; when it stopped or went
// wrong, back to the page, as it was.
func (a *App) start() {
	pw := a.pw.Text()
	var j lock.Job
	var err error
	o := lock.Options{Password: pw}
	switch a.page {
	case pageEncrypt:
		switch {
		case len(a.items) == 0:
			return
		case len([]rune(pw)) < minPassword:
			a.setMessage(fmt.Sprintf("The password needs %d characters at least. Generate makes a strong one.", minPassword), true)
			a.pw.Focus()
			return
		case pw != a.pw2.Text():
			a.setMessage("The two passwords are not the same.", true)
			a.pw2.Focus()
			a.pw2.SetSelection(0, -1)
			return
		}
		j, err = lock.EncryptJob(a.items)
		o.Split = a.splitSize()
		if a.demo {
			j, err = demoJob(lock.Encrypt), nil
		}
	case pageDecrypt:
		j, err = lock.DecryptJob(a.archive)
		if a.demo {
			j, err = demoJob(lock.Decrypt), nil
		}
	default:
		return
	}
	if err == nil {
		begin := time.Now()
		err = a.work(j, o)
		slog.Info("job", "decrypt", a.page == pageDecrypt, "split", o.Split, "ms", time.Since(begin).Milliseconds(), "err", err)
		if err == nil {
			a.reset()
			return
		}
	}
	switch {
	case errors.Is(err, context.Canceled):
		a.setMessage("Stopped. Nothing was written.", true)
	case errors.Is(err, lock.ErrWrongPassword):
		a.setMessage("The password is wrong, or the archive is damaged.", true)
		a.pw.Focus()
		a.pw.SetSelection(0, -1)
	default:
		a.setMessage(err.Error()+" Nothing was written.", true)
	}
}

// size is a number of bytes for people.
func size(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}

// showInFolder opens the folder of path in Explorer, with the file
// selected.
func showInFolder(path string) {
	root, err := windows.GetSystemWindowsDirectory()
	if err != nil {
		return
	}
	exe := filepath.Join(root, "explorer.exe")
	cmd := exec.Command(exe)
	// Explorer parses its own command line: the path is quoted as a whole.
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `explorer.exe /select,"` + path + `"`}
	cmd.Start()
}

// openDialog asks for files, or for a folder.
func openDialog(owner win.HWND, folder, multi bool) []string {
	rel := win.NewOleReleaser()
	defer rel.Release()
	var dlg *winsh.IFileOpenDialog
	if err := win.CoCreateInstance(rel, &cosh.CLSID_FileOpenDialog, nil, co.CLSCTX_INPROC_SERVER, &dlg); err != nil {
		return nil
	}
	opts, _ := dlg.GetOptions()
	opts |= cosh.FOS_FORCEFILESYSTEM | cosh.FOS_FILEMUSTEXIST
	switch {
	case folder:
		opts |= cosh.FOS_PICKFOLDERS
		if multi {
			opts |= cosh.FOS_ALLOWMULTISELECT
		}
		dlg.SetTitle("Add folders to encrypt")
	case multi:
		opts |= cosh.FOS_ALLOWMULTISELECT
		dlg.SetTitle("Open files to encrypt, or an archive to decrypt")
	default:
		dlg.SetTitle("Open an archive to decrypt")
	}
	dlg.SetOptions(opts)
	if ok, _ := dlg.Show(owner); !ok {
		return nil
	}
	items, err := dlg.GetResults(rel)
	if err != nil {
		return nil
	}
	paths, _ := items.EnumDisplayNames(cosh.SIGDN_FILESYSPATH)
	return paths
}
