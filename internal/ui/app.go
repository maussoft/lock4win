//go:build windows

// Package ui is the window of lock4win: one screen with what was dropped,
// the password and the button that does the work.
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

// checkBox is a check box with a label. In dark mode the label is a
// separate text: a themed check box draws its text black.
type checkBox struct {
	box   *ui.CheckBox
	label *ui.Static // nil in light mode
}

// App is the window and what it knows. It is one screen: until something
// is dropped only the drop hint; after that what was dropped, the password
// and the button that does the work, with its progress and its result
// under it. A new drop takes the place of the last one.
type App struct {
	version string

	wnd        *ui.Main
	menu       win.HMENU
	title      *ui.Static // what was dropped
	subtitle   *ui.Static // what it becomes
	dropHint   *ui.Static // all there is before something is dropped
	pwLabel    *ui.Static
	pw         *ui.Edit
	generate   *ui.Button
	pw2Label   *ui.Static
	pw2        *ui.Edit
	show       checkBox
	splitLabel *ui.Static
	split      *ui.ComboBox
	message    *ui.Static // a hint, what went wrong, or what was written
	progress   *ui.ProgressBar
	folder     *ui.Button // Show in folder, once something was written
	main       *ui.Button // Encrypt or Decrypt, and Stop while working

	titleFont uintptr

	jobs      []lock.Job
	job       int      // the job being done, or the next one
	outputs   []string // what was written
	generated bool     // the password was generated and copied
	bad       bool     // message is an error
	working   bool
	cancel    context.CancelFunc
	closing   bool // close the window when the work stops
}

// Run shows the window until it is closed. paths are the files from the
// command line, which is how a drop on the exe or a "Send to" arrives.
func Run(version string, paths []string) int {
	initTheme()
	a := &App{version: version}
	a.menu = buildMenu()
	o := ui.OptsMain().
		Title(appName).
		ClassName(appName).
		Menu(a.menu).
		AccelTable(accelerators()).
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
	a.title = static(24, 16, 472, 30, co.SS_ENDELLIPSIS)
	a.subtitle = static(24, 48, 472, 20, co.SS_ENDELLIPSIS)

	// The whole window, in the middle of it. A drop on it goes to the
	// window, which accepts files.
	a.dropHint = static(0, 0, 520, 330, co.SS_CENTER|co.SS_CENTERIMAGE)

	// The order of creation is the order of Tab, and a label comes right
	// before its field, so that Alt and its letter go to the field.
	label := func(x, y int) *ui.Static {
		return ui.NewStatic(w, ui.OptsStatic().Position(ui.Dpi(x, y)).Size(ui.Dpi(100, 20)).CtrlStyle(co.SS_LEFT))
	}
	a.pwLabel = label(24, 92)
	a.pw = ui.NewEdit(w, ui.OptsEdit().Position(ui.Dpi(124, 88)).Width(ui.DpiX(270)).
		CtrlStyle(co.ES_AUTOHSCROLL|co.ES_PASSWORD))
	a.pw2Label = label(24, 124)
	a.pw2 = ui.NewEdit(w, ui.OptsEdit().Position(ui.Dpi(124, 120)).Width(ui.DpiX(270)).
		CtrlStyle(co.ES_AUTOHSCROLL|co.ES_PASSWORD))
	a.generate = ui.NewButton(w, ui.OptsButton().Text("&Generate").Position(ui.Dpi(404, 87)).Width(ui.DpiX(92)))
	a.show = a.newCheckBox("&Show the password", 124, 150, 270)
	a.splitLabel = label(24, 184)
	var texts []string
	for _, s := range splits {
		texts = append(texts, s.text)
	}
	a.split = ui.NewComboBox(w, ui.OptsComboBox().Position(ui.Dpi(124, 180)).Width(ui.DpiX(120)).
		Texts(texts...).Select(0).CtrlStyle(co.CBS_DROPDOWNLIST))
	a.message = static(24, 216, 472, 48, 0)
	a.progress = ui.NewProgressBar(w, ui.OptsProgressBar().Position(ui.Dpi(24, 248)).Size(ui.Dpi(472, 16)))

	a.folder = ui.NewButton(w, ui.OptsButton().Text("Show in f&older").Position(ui.Dpi(24, 282)).Width(ui.DpiX(120)))
	// The id makes Enter this button.
	a.main = ui.NewButton(w, ui.OptsButton().Position(ui.Dpi(400, 282)).Width(ui.DpiX(96)).
		CtrlId(uint16(co.ID_OK)).CtrlStyle(co.BS_DEFPUSHBUTTON))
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

func (c checkBox) enable(on bool) {
	c.box.Hwnd().EnableWindow(on)
	if c.label != nil {
		c.label.Hwnd().EnableWindow(on)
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

func enable(on bool, ctrls ...interface{ Hwnd() win.HWND }) {
	for _, c := range ctrls {
		c.Hwnd().EnableWindow(on)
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
		a.splitLabel.Hwnd().SetWindowText("Spli&t:")
		winsh.DragAcceptFiles(a.wnd.Hwnd(), true)
		themeWindow(a.wnd.Hwnd())
		a.themeMenu()
		a.layout()
		if len(paths) > 0 {
			a.drop(paths)
		}
		return 0
	})
	on.WmDestroy(func() { deleteObject(a.titleFont) })
	on.WmDropFiles(func(p ui.WmDropFiles) {
		files, _ := p.HDrop().DragQueryFile()
		p.HDrop().DragFinish()
		if !a.working && len(files) > 0 {
			a.wnd.Hwnd().SetForegroundWindow()
			a.drop(files)
		}
	})
	on.WmCtlColorStatic(func(p ui.WmCtlColor) win.HBRUSH {
		back, text := colors.dialog, colors.text
		switch p.HwndControl() {
		case a.subtitle.Hwnd(), a.dropHint.Hwnd():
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
		if a.jobs != nil {
			return dcHasDefId<<16 | uintptr(co.ID_OK)
		}
		return 0
	})
	// Esc stops the work.
	on.WmCommandAccelMenu(uint16(co.ID_CANCEL), func() {
		if a.working {
			a.stop()
		}
	})
	on.Wm(co.WM(wmSettingChange), func(p ui.Wm) uintptr {
		if p.LParam != 0 && windows.UTF16PtrToString(*(**uint16)(unsafe.Pointer(&p.LParam))) == "ImmersiveColorSet" && loadTheme() {
			procSetClassLongPtrW.Call(uintptr(a.wnd.Hwnd()), ^uintptr(9), solidBrush(colors.dialog)) // GCLP_HBRBACKGROUND (-10)
			themeWindow(a.wnd.Hwnd())
			a.themeMenu()
		}
		return 0
	})
	on.WmClose(func() {
		if a.working {
			a.closing = true
			a.cancel()
			return
		}
		a.wnd.Hwnd().DestroyWindow()
	})

	a.menuEvents()
	a.generate.On().BnClicked(a.onGenerate)
	a.show.box.On().BnClicked(func() { a.showPassword(a.show.box.IsChecked()) })
	a.pw.On().EnChange(func() { a.clearBad() })
	a.pw2.On().EnChange(func() { a.clearBad() })
	a.split.On().CbnSelChange(func() { a.describe() })
	a.folder.On().BnClicked(func() {
		if len(a.outputs) > 0 {
			showInFolder(a.outputs[len(a.outputs)-1])
		}
	})
	a.main.On().BnClicked(func() {
		if a.working {
			a.stop()
		} else {
			a.start()
		}
	})
}

// open asks for files, or for a folder, and plans what to do with them.
func (a *App) open(folder bool) {
	if paths := openDialog(a.wnd.Hwnd(), folder); len(paths) > 0 {
		a.drop(paths)
	}
}

// drop plans what to do with what was dropped or opened, in the place of
// what was there.
func (a *App) drop(paths []string) {
	jobs, err := lock.Plan(paths)
	if err != nil {
		ui.MsgError(a.wnd, appName, "Cannot convert this", err.Error())
		return
	}
	a.jobs, a.job, a.outputs = jobs, 0, nil
	a.generated = false
	a.pw.SetText("")
	a.pw2.SetText("")
	a.showPassword(false)
	a.describe()
	a.setMessage(a.hint(), false)
	a.layout()
	a.pw.Focus()
}

// encrypting tells whether what is loaded is encrypted (or decrypted).
func (a *App) encrypting() bool {
	return a.jobs != nil && a.jobs[0].Mode == lock.Encrypt
}

// layout shows the controls for what is loaded and what is going on.
func (a *App) layout() {
	loaded := a.jobs != nil
	enc := a.encrypting()
	vis(!loaded, a.dropHint)
	vis(loaded, a.title, a.subtitle, a.pwLabel, a.pw, a.message, a.main)
	vis(enc, a.generate, a.pw2Label, a.pw2, a.splitLabel, a.split)
	a.show.visible(loaded)
	vis(a.working, a.progress)
	vis(loaded && len(a.outputs) > 0 && !a.working, a.folder)

	idle := !a.working
	enable(idle, a.pw, a.pw2, a.generate, a.split, a.pwLabel, a.pw2Label, a.splitLabel)
	a.show.enable(idle)
	switch {
	case a.working:
		a.main.SetText("Stop")
	case enc:
		a.main.SetText("&Encrypt")
	default:
		a.main.SetText("&Decrypt")
	}
}

// describe shows what is loaded and what it becomes.
func (a *App) describe() {
	if a.jobs == nil {
		return
	}
	j := a.jobs[a.job]
	in := j.Inputs[0]
	title := filepath.Base(in.Path)
	switch {
	case len(a.jobs) > 1:
		title = fmt.Sprintf("%d archives", len(a.jobs))
	case len(j.Inputs) > 1:
		title = fmt.Sprintf("%d items from %s", len(j.Inputs), filepath.Base(j.Dir))
	}
	out := filepath.Base(j.Output())
	var sub string
	switch {
	case len(a.jobs) > 1:
		sub = fmt.Sprintf("Each becomes a zip without a password, next to it. Now: %s.", filepath.Base(in.Path))
	case j.Mode == lock.Decrypt:
		sub = "Becomes " + out + " without a password, next to it."
	case a.splitSize() > 0:
		sub = fmt.Sprintf("Becomes %s.001 and on, in parts of %s, next to it.", out, splits[a.split.SelectedIndex()].text)
	default:
		sub = "Becomes " + out + " with a password, next to it."
	}
	a.title.Hwnd().SetWindowText(title)
	a.subtitle.Hwnd().SetWindowText(sub)
}

func (a *App) splitSize() int64 {
	i := a.split.SelectedIndex()
	if i < 0 || i >= len(splits) {
		return 0
	}
	return splits[i].size
}

// hint is the message under the password when nothing is wrong.
func (a *App) hint() string {
	if !a.encrypting() {
		return "Type the password of the archive."
	}
	return "7z with AES-256: also the names of the files are encrypted. It opens in lock4win and 7-Zip. Send the password another way than the archive."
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

// start checks the password and does the jobs from the current one.
func (a *App) start() {
	if a.jobs == nil {
		return
	}
	pw := a.pw.Text()
	if a.encrypting() {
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
		a.pw.Focus()
		return
	}
	if a.job >= len(a.jobs) {
		a.job = 0 // all done before: again, to new names
	}
	a.run(pw)
}

func (a *App) stop() {
	if a.cancel != nil {
		a.cancel()
	}
	a.main.Hwnd().EnableWindow(false)
}

// run does the current job with the password, on its own goroutine.
func (a *App) run(pw string) {
	j := a.jobs[a.job]
	opts := lock.Options{Password: pw, Split: a.splitSize()}
	a.working = true
	a.describe()
	a.progress.SetRange(0, 1000)
	a.progress.SetPos(0)
	a.setMessage("", false)
	a.layout()
	a.main.Hwnd().EnableWindow(true)
	a.main.Focus()
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	verb := map[lock.Mode]string{lock.Encrypt: "Encrypting", lock.Decrypt: "Decrypting"}[j.Mode]
	opts.Progress = func(done, total int64) {
		a.wnd.UiThread(func() {
			if total > 0 {
				a.progress.SetPos(int(done * 1000 / total))
			}
			a.setMessage(fmt.Sprintf("%s: %s of %s", verb, size(done), size(total)), false)
		})
	}
	go func() {
		out, err := lock.Run(ctx, j, opts)
		cancel()
		a.wnd.UiThread(func() { a.finished(pw, out, err) })
	}()
}

// finished goes on after a job: to the next one with the same password,
// or it tells what happened.
func (a *App) finished(pw, out string, err error) {
	if a.closing {
		a.wnd.Hwnd().DestroyWindow()
		return
	}
	a.working = false
	a.main.Hwnd().EnableWindow(true)
	defer a.layout()
	switch {
	case errors.Is(err, context.Canceled):
		a.setMessage("Stopped. Nothing was written.", true)
		return
	case errors.Is(err, lock.ErrWrongPassword):
		name := ""
		if len(a.jobs) > 1 {
			name = " of " + filepath.Base(a.jobs[a.job].Inputs[0].Path)
		}
		a.setMessage("The password"+name+" is wrong, or the archive is damaged.", true)
		a.pw.Focus()
		a.pw.SetSelection(0, -1)
		return
	case err != nil:
		a.setMessage(err.Error()+" Nothing was written.", true)
		return
	}
	a.outputs = append(a.outputs, out)
	a.job++
	if a.job < len(a.jobs) {
		// Archives that come together often have the same password.
		a.run(pw)
		return
	}
	a.done()
}

// done tells what was written. What was dropped stays, and another drop
// takes its place.
func (a *App) done() {
	var names []string
	for _, o := range a.outputs {
		names = append(names, filepath.Base(o))
	}
	msg := "Written next to the original: " + strings.Join(names, ", ") + "."
	if a.encrypting() {
		if strings.HasSuffix(a.outputs[0], ".001") {
			msg = "Written in parts next to the original, from " + names[0] + " on: keep them together."
		}
		msg += " Without the password it cannot be opened: lock4win does not keep it."
	} else {
		msg += " Explorer opens it like any zip."
	}
	a.setMessage(msg, false)
	a.pw.SetText("")
	a.pw2.SetText("")
	a.showPassword(false)
	a.folder.Focus()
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
