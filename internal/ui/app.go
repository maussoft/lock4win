//go:build windows

// Package ui is the window of lock4win. It has four pages: the drop page
// that asks for something to convert, the password page, the progress of
// the work and the result.
package ui

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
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

// minPassword is the shortest password lock4win puts on a zip. AES does
// not make a short password hard to guess.
const minPassword = 8

const (
	pageDrop = iota
	pagePassword
	pageWork
	pageDone
)

// checkBox is a check box with a label. In dark mode the label is a
// separate text: a themed check box draws its text black.
type checkBox struct {
	box   *ui.CheckBox
	label *ui.Static // nil in light mode
}

// App is the window and what it knows.
type App struct {
	version string

	wnd        *ui.Main
	title      *ui.Static
	subtitle   *ui.Static
	dropHint   *ui.Static
	openFile   *ui.Button
	openFolder *ui.Button
	pwLabel    *ui.Static
	pw         *ui.Edit
	generate   *ui.Button
	pw2Label   *ui.Static
	pw2        *ui.Edit
	show       checkBox
	compatible checkBox
	message    *ui.Static
	progress   *ui.ProgressBar
	status     *ui.Static
	main       *ui.Button // the default button: Encrypt, Decrypt, Show in folder
	other      *ui.Button // Cancel, Back

	titleFont uintptr

	page      int
	jobs      []lock.Job
	job       int      // the job being done or asked for
	outputs   []string // the zips that were written
	password  string   // of the last decrypt that worked, tried on the next
	generated bool     // the password was generated and copied
	bad       bool     // message is an error
	cancel    context.CancelFunc
	closing   bool // close the window when the work stops
}

// Run shows the window until it is closed. paths are the files from the
// command line, which is how a drop on the exe or a "Send to" arrives.
func Run(version string, paths []string) int {
	initTheme()
	a := &App{version: version}
	o := ui.OptsMain().
		Title(appName).
		ClassName(appName).
		Size(ui.Dpi(520, 330)).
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

func (a *App) build() {
	w := a.wnd
	static := func(x, y, cx, cy int, style co.SS) *ui.Static {
		return ui.NewStatic(w, ui.OptsStatic().Position(ui.Dpi(x, y)).Size(ui.Dpi(cx, cy)).
			CtrlStyle(co.SS_LEFT|co.SS_NOPREFIX|style))
	}
	a.title = static(24, 16, 472, 32, 0)
	a.subtitle = static(24, 52, 472, 44, 0)

	a.dropHint = static(24, 104, 472, 110, co.SS_CENTER|co.SS_CENTERIMAGE|co.SS_SUNKEN)
	a.openFile = ui.NewButton(w, ui.OptsButton().Text("Open &file...").Position(ui.Dpi(24, 226)).Width(ui.DpiX(110)))
	a.openFolder = ui.NewButton(w, ui.OptsButton().Text("Open f&older...").Position(ui.Dpi(142, 226)).Width(ui.DpiX(110)))

	// The order of creation is the order of Tab, and a label comes right
	// before its field, so that Alt and its letter go to the field.
	label := func(x, y int) *ui.Static {
		return ui.NewStatic(w, ui.OptsStatic().Position(ui.Dpi(x, y)).Size(ui.Dpi(100, 20)).CtrlStyle(co.SS_LEFT))
	}
	a.pwLabel = label(24, 111)
	a.pw = ui.NewEdit(w, ui.OptsEdit().Position(ui.Dpi(124, 107)).Width(ui.DpiX(270)).
		CtrlStyle(co.ES_AUTOHSCROLL|co.ES_PASSWORD))
	a.pw2Label = label(24, 143)
	a.pw2 = ui.NewEdit(w, ui.OptsEdit().Position(ui.Dpi(124, 139)).Width(ui.DpiX(270)).
		CtrlStyle(co.ES_AUTOHSCROLL|co.ES_PASSWORD))
	a.generate = ui.NewButton(w, ui.OptsButton().Text("&Generate").Position(ui.Dpi(404, 106)).Width(ui.DpiX(92)))
	a.show = a.newCheckBox("&Show the password", 124, 170, 270)
	a.compatible = a.newCheckBox("&Compatible: Explorer opens it without another app, but the encryption is weak", 24, 198, 472)
	a.message = static(24, 230, 472, 36, 0)

	a.progress = ui.NewProgressBar(w, ui.OptsProgressBar().Position(ui.Dpi(24, 110)).Size(ui.Dpi(472, 20)))
	a.status = static(24, 140, 472, 60, 0)

	// The ids make Enter the main button and Esc the other one.
	a.main = ui.NewButton(w, ui.OptsButton().Position(ui.Dpi(296, 282)).Width(ui.DpiX(96)).
		CtrlId(uint16(co.ID_OK)).CtrlStyle(co.BS_DEFPUSHBUTTON))
	a.other = ui.NewButton(w, ui.OptsButton().Position(ui.Dpi(400, 282)).Width(ui.DpiX(96)).
		CtrlId(uint16(co.ID_CANCEL)))
}

func (a *App) newCheckBox(text string, x, y, cx int) checkBox {
	if !darkMode {
		return checkBox{box: ui.NewCheckBox(a.wnd, ui.OptsCheckBox().Text(text).Position(ui.Dpi(x, y)).Size(ui.Dpi(cx, 20)))}
	}
	c := checkBox{
		box: ui.NewCheckBox(a.wnd, ui.OptsCheckBox().Position(ui.Dpi(x, y)).Size(ui.Dpi(18, 20))),
		label: ui.NewStatic(a.wnd, ui.OptsStatic().Text(text).Position(ui.Dpi(x+19, y+2)).Size(ui.Dpi(cx-19, 18)).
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

func vis(on bool, ctrls ...interface{ Hwnd() win.HWND }) {
	for _, c := range ctrls {
		if on {
			c.Hwnd().ShowWindow(co.SW_SHOW)
		} else {
			c.Hwnd().ShowWindow(co.SW_HIDE)
		}
	}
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
		a.dropHint.Hwnd().SetWindowText("Drop files, a folder or an archive here")
		a.pwLabel.Hwnd().SetWindowText("&Password:")
		a.pw2Label.Hwnd().SetWindowText("&Repeat:")
		winsh.DragAcceptFiles(a.wnd.Hwnd(), true)
		themeWindow(a.wnd.Hwnd())
		if len(paths) > 0 {
			a.drop(paths)
		} else {
			a.showPage(pageDrop)
		}
		return 0
	})
	on.WmDestroy(func() { deleteObject(a.titleFont) })
	on.WmDropFiles(func(p ui.WmDropFiles) {
		files, _ := p.HDrop().DragQueryFile()
		p.HDrop().DragFinish()
		if a.page != pageWork && len(files) > 0 {
			a.wnd.Hwnd().SetForegroundWindow()
			a.drop(files)
		}
	})
	on.WmCtlColorStatic(func(p ui.WmCtlColor) win.HBRUSH {
		back, text := colors.dialog, colors.text
		switch p.HwndControl() {
		case a.subtitle.Hwnd(), a.status.Hwnd():
			text = colors.dim
		case a.dropHint.Hwnd():
			back, text = colors.field, colors.dim
		case a.message.Hwnd():
			if a.bad {
				text = colors.bad
			} else if a.compatible.box.IsChecked() {
				back, text = colors.warnBack, colors.warnText
			} else {
				text = colors.dim
			}
		}
		procSetTextColor.Call(uintptr(p.Hdc()), uintptr(text))
		procSetBkColor.Call(uintptr(p.Hdc()), uintptr(back))
		return win.HBRUSH(solidBrush(back))
	})
	on.Wm(co.WM(dmGetDefId), func(_ ui.Wm) uintptr {
		if a.page == pagePassword || a.page == pageDone {
			return dcHasDefId<<16 | uintptr(co.ID_OK)
		}
		return 0
	})
	on.Wm(co.WM(wmSettingChange), func(p ui.Wm) uintptr {
		if p.LParam != 0 && windows.UTF16PtrToString(*(**uint16)(unsafe.Pointer(&p.LParam))) == "ImmersiveColorSet" && loadTheme() {
			procSetClassLongPtrW.Call(uintptr(a.wnd.Hwnd()), ^uintptr(9), solidBrush(colors.dialog)) // GCLP_HBRBACKGROUND (-10)
			themeWindow(a.wnd.Hwnd())
		}
		return 0
	})
	on.WmClose(func() {
		if a.page == pageWork {
			a.closing = true
			a.cancel()
			return
		}
		a.wnd.Hwnd().DestroyWindow()
	})

	a.openFile.On().BnClicked(func() {
		if paths := openDialog(a.wnd.Hwnd(), false); len(paths) > 0 {
			a.drop(paths)
		}
	})
	a.openFolder.On().BnClicked(func() {
		if paths := openDialog(a.wnd.Hwnd(), true); len(paths) > 0 {
			a.drop(paths)
		}
	})
	a.generate.On().BnClicked(a.onGenerate)
	a.show.box.On().BnClicked(func() { a.showPassword(a.show.box.IsChecked()) })
	a.compatible.box.On().BnClicked(func() { a.setMessage(a.hint(), false) })
	a.pw.On().EnChange(func() { a.clearBad() })
	a.pw2.On().EnChange(func() { a.clearBad() })
	a.main.On().BnClicked(a.onMain)
	a.other.On().BnClicked(a.onOther)
}

// drop plans what to do with what was dropped or opened.
func (a *App) drop(paths []string) {
	jobs, err := lock.Plan(paths)
	if err != nil {
		ui.MsgError(a.wnd, appName, "Cannot convert this", err.Error())
		return
	}
	a.jobs, a.job, a.outputs = jobs, 0, nil
	a.password, a.generated = "", false
	a.pw.SetText("")
	a.pw2.SetText("")
	a.askPassword("")
}

func (a *App) showPage(page int) {
	a.page = page
	encrypt := page == pagePassword && a.jobs[a.job].Mode == lock.Encrypt
	vis(page == pageDrop, a.dropHint, a.openFile, a.openFolder)
	vis(page == pagePassword, a.pwLabel, a.pw, a.message)
	vis(encrypt, a.generate, a.pw2Label, a.pw2)
	a.show.visible(page == pagePassword)
	a.compatible.visible(encrypt)
	vis(page == pageWork || page == pageDone, a.status)
	vis(page == pageWork, a.progress)
	vis(page == pagePassword || page == pageDone, a.main)
	vis(page != pageDrop, a.other)
	a.other.Hwnd().EnableWindow(true)

	switch page {
	case pageDrop:
		a.setTitle("Encrypt or decrypt",
			"Files and folders go into a zip with a password. An archive with a password (zip, 7z, rar) becomes a zip without one.")
		a.openFile.Focus()
	case pagePassword:
		a.main.SetText(map[bool]string{true: "&Encrypt", false: "&Decrypt"}[encrypt])
		a.other.SetText("Cancel")
		a.pw.Focus()
	case pageWork:
		a.other.SetText("Cancel")
		a.progress.SetMarquee(false)
		a.progress.SetRange(0, 1000)
		a.progress.SetPos(0)
		a.progress.SetState(co.PBST_NORMAL)
	case pageDone:
		a.main.SetText("Show in &folder")
		a.other.SetText("&Back")
		a.main.Focus()
	}
}

func (a *App) setTitle(title, sub string) {
	a.title.Hwnd().SetWindowText(title)
	a.subtitle.Hwnd().SetWindowText(sub)
}

// describe tells what a job reads and writes, for the subtitle.
func describe(j lock.Job) string {
	var what string
	in := j.Inputs[0]
	switch {
	case len(j.Inputs) > 1:
		what = fmt.Sprintf("%d items", len(j.Inputs))
	case in.Dir:
		what = "the folder " + filepath.Base(in.Path)
	case j.Mode == lock.Encrypt && in.Format != lock.Plain:
		what = "the contents of " + filepath.Base(in.Path)
	default:
		what = filepath.Base(in.Path)
	}
	return fmt.Sprintf("From %s to %s, next to it.", what, filepath.Base(j.Output()))
}

// askPassword shows the password page for the current job, with a
// message when the last try went wrong.
func (a *App) askPassword(bad string) {
	j := a.jobs[a.job]
	title := "Encrypt"
	if j.Mode == lock.Decrypt {
		title = "Decrypt"
		if len(a.jobs) > 1 {
			title = fmt.Sprintf("Decrypt %d of %d", a.job+1, len(a.jobs))
		}
	}
	a.setTitle(title, describe(j))
	a.showPage(pagePassword)
	if bad != "" {
		a.setMessage(bad, true)
		a.pw.SetSelection(0, -1)
	} else {
		a.setMessage(a.hint(), false)
	}
}

// hint is the message under the password when nothing is wrong.
func (a *App) hint() string {
	if a.page != pagePassword || a.jobs[a.job].Mode == lock.Decrypt {
		return ""
	}
	if a.compatible.box.IsChecked() {
		return "The old zip encryption is easy to break. Use it only when the other side cannot install an app, and send the password another way."
	}
	return "AES-256. Explorer cannot open it with the password: the other side needs lock4win or 7-Zip. Send the password another way than the zip."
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

func (a *App) onMain() {
	switch a.page {
	case pagePassword:
		a.start()
	case pageDone:
		if len(a.outputs) > 0 {
			showInFolder(a.outputs[len(a.outputs)-1])
		}
	}
}

func (a *App) onOther() {
	switch a.page {
	case pageWork:
		a.cancel()
		a.other.Hwnd().EnableWindow(false)
	default:
		a.jobs = nil
		a.pw.SetText("")
		a.pw2.SetText("")
		a.showPage(pageDrop)
	}
}

// start checks the password and does the current job.
func (a *App) start() {
	j := a.jobs[a.job]
	pw := a.pw.Text()
	if j.Mode == lock.Encrypt {
		switch {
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
	} else if pw == "" {
		a.setMessage("Type the password of the archive.", true)
		return
	}
	a.run(pw)
}

// run does the current job with the password, on its own goroutine.
func (a *App) run(pw string) {
	j := a.jobs[a.job]
	opts := lock.Options{Password: pw, Compatible: j.Mode == lock.Encrypt && a.compatible.box.IsChecked()}
	verb := map[lock.Mode]string{lock.Encrypt: "Encrypting", lock.Decrypt: "Decrypting"}[j.Mode]
	a.setTitle(verb, describe(j))
	a.status.Hwnd().SetWindowText("")
	a.showPage(pageWork)
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	opts.Progress = func(done, total int64) {
		a.wnd.UiThread(func() {
			if total > 0 {
				a.progress.SetPos(int(done * 1000 / total))
			}
			a.status.Hwnd().SetWindowText(fmt.Sprintf("%s of %s", size(done), size(total)))
		})
	}
	go func() {
		out, err := lock.Run(ctx, j, opts)
		cancel()
		a.wnd.UiThread(func() { a.finished(pw, out, err) })
	}()
}

// finished goes on after a job: to the next one, to the password page
// when the password was wrong, or to the result.
func (a *App) finished(pw, out string, err error) {
	if a.closing {
		a.wnd.Hwnd().DestroyWindow()
		return
	}
	j := a.jobs[a.job]
	switch {
	case errors.Is(err, context.Canceled):
		a.askPassword("Stopped. Nothing was written.")
		return
	case errors.Is(err, lock.ErrWrongPassword):
		a.password = ""
		a.askPassword("The password is wrong, or the archive is damaged.")
		return
	case err != nil:
		a.setTitle("Not done", describe(j))
		a.status.Hwnd().SetWindowText(err.Error() + "\r\n\r\nNothing was written.")
		a.showPage(pageDone)
		vis(len(a.outputs) > 0, a.main)
		return
	}
	a.outputs = append(a.outputs, out)
	if j.Mode == lock.Decrypt {
		a.password = pw
	}
	if a.job+1 < len(a.jobs) {
		a.job++
		// Archives that come together often have the same password.
		if a.password != "" {
			a.run(a.password)
		} else {
			a.askPassword("")
		}
		return
	}
	a.done()
}

func (a *App) done() {
	var names []string
	for _, o := range a.outputs {
		names = append(names, filepath.Base(o))
	}
	body := "Written next to the original: " + strings.Join(names, ", ") + "."
	if a.jobs[0].Mode == lock.Encrypt {
		body += "\r\n\r\nThe original is still there. lock4win does not keep the password: without it the zip cannot be opened."
		a.setTitle("Encrypted", "")
	} else {
		body += "\r\n\r\nExplorer opens it like any zip. The original is still there."
		a.setTitle("Decrypted", "")
	}
	a.status.Hwnd().SetWindowText(body)
	a.pw.SetText("")
	a.pw2.SetText("")
	a.showPage(pageDone)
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
func openDialog(owner win.HWND, folder bool) []string {
	rel := win.NewOleReleaser()
	defer rel.Release()
	var dlg *winsh.IFileOpenDialog
	if err := win.CoCreateInstance(rel, &cosh.CLSID_FileOpenDialog, nil, co.CLSCTX_INPROC_SERVER, &dlg); err != nil {
		return nil
	}
	opts, _ := dlg.GetOptions()
	opts |= cosh.FOS_FORCEFILESYSTEM | cosh.FOS_FILEMUSTEXIST
	if folder {
		opts |= cosh.FOS_PICKFOLDERS
		dlg.SetTitle("Open a folder to encrypt")
	} else {
		opts |= cosh.FOS_ALLOWMULTISELECT
		dlg.SetTitle("Open files to encrypt, or an archive to decrypt")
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
