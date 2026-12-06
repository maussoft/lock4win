//go:build windows

package ui

// The work window: it does a job on top of the main window, with its
// progress and a Stop button. When the job went well it shows where the
// result is, with Show in folder and Close; when it was stopped or went
// wrong it closes, and the page under it tells why.

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/maussoft/lock4win/internal/lock"
	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
)

func (a *App) work(j lock.Job, o lock.Options) error {
	verb, done := "Encrypting", "Encrypted"
	if j.Mode == lock.Decrypt {
		verb, done = "Decrypting", "Decrypted"
	}
	wnd := newModal(a.wnd, ui.OptsModal().Title(verb).Size(ui.Dpi(440, 160)))
	text := func(y, h int) *ui.Static {
		return ui.NewStatic(wnd, ui.OptsStatic().Position(ui.Dpi(20, y)).Size(ui.Dpi(400, h)).
			CtrlStyle(co.SS_LEFT|co.SS_NOPREFIX|co.SS_ENDELLIPSIS))
	}
	name := text(16, 20)
	file := text(40, 20)
	note := ui.NewStatic(wnd, ui.OptsStatic().Position(ui.Dpi(20, 40)).Size(ui.Dpi(400, 52)).
		CtrlStyle(co.SS_LEFT|co.SS_NOPREFIX))
	bar := ui.NewProgressBar(wnd, ui.OptsProgressBar().Position(ui.Dpi(20, 68)).Size(ui.Dpi(400, 16)))
	folder := ui.NewButton(wnd, ui.OptsButton().Text("Show in f&older").Position(ui.Dpi(196, 116)).Width(ui.DpiX(120)))
	// Esc and the close button stop the work; when it is done they close.
	stop := ui.NewButton(wnd, ui.OptsButton().Text("Stop").Position(ui.Dpi(324, 116)).Width(ui.DpiX(96)).
		CtrlId(uint16(co.ID_CANCEL)))

	msg := messageFont()
	font := createFont(&msg)
	defer deleteObject(font)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var (
		out      string
		err      error
		finished bool
	)
	var mu sync.Mutex
	current := ""
	var last time.Time
	o.File = func(n string) {
		mu.Lock()
		current = n
		mu.Unlock()
	}
	o.Progress = func(d, total int64) {
		if time.Since(last) < 50*time.Millisecond && d < total {
			return
		}
		last = time.Now()
		wnd.UiThread(func() {
			if total > 0 {
				bar.SetPos(int(d * 1000 / total))
			}
			mu.Lock()
			f := current
			mu.Unlock()
			file.Hwnd().SetWindowText(strings.ReplaceAll(f, "/", `\`))
		})
	}
	// Handling WM_CLOSE here replaces what Windigo does on it, so this
	// closes the window as Windigo would.
	shut := func() {
		a.wnd.Hwnd().EnableWindow(true)
		wnd.Hwnd().DestroyWindow()
	}
	closeOrStop := func() {
		if finished {
			shut()
			return
		}
		cancel()
		stop.Hwnd().EnableWindow(false)
	}

	wnd.On().WmCreate(func(_ ui.WmCreate) int {
		for _, c := range wnd.Hwnd().EnumChildWindows() {
			c.SendMessage(co.WM_SETFONT, win.WPARAM(font), 1)
		}
		themeWindow(wnd.Hwnd())
		name.Hwnd().SetWindowText(filepath.Base(j.Output()))
		vis(false, note, folder)
		bar.SetRange(0, 1000)
		go func() {
			run := lock.Run
			if a.demo {
				run = demoRun
			}
			o, e := run(ctx, j, o)
			wnd.UiThread(func() {
				out, err, finished = o, e, true
				if e != nil {
					shut()
					return
				}
				wnd.Hwnd().SetWindowText(done)
				name.Hwnd().SetWindowText(filepath.Base(out))
				note.Hwnd().SetWindowText(result(j, out))
				vis(false, file, bar)
				vis(true, note, folder)
				stop.SetText("Close")
				stop.Hwnd().EnableWindow(true)
				folder.Focus()
			})
		}()
		return 0
	})
	wnd.On().WmClose(closeOrStop)
	wnd.On().WmCommandAccelMenu(uint16(co.ID_CANCEL), closeOrStop)
	show := func() {
		if finished && err == nil && !a.demo {
			showInFolder(out)
		}
	}
	wnd.On().WmCommandAccelMenu(uint16(co.ID_OK), show)
	folder.On().BnClicked(show)
	wnd.ShowModal()
	if !finished {
		return context.Canceled
	}
	return err
}

// result says where the result is, and what to know about it.
func result(j lock.Job, out string) string {
	if j.Mode == lock.Decrypt {
		return "Extracted to this folder, next to the archive. The archive is still there."
	}
	if strings.HasSuffix(out, ".001") {
		return fmt.Sprintf("In parts, from %s on, next to the originals: keep them together. lock4win does not keep the password.", filepath.Base(out))
	}
	return "Next to the originals, which are still there. lock4win does not keep the password: without it the archive cannot be opened."
}
