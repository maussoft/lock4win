//go:build windows

package ui

// With --demo lock4win shows made up files and archives, for screenshots:
// Encrypt opens with a few files in the list, Decrypt with an archive, and
// the work window pretends to do the work. Nothing is read or written.

import (
	"context"
	"path/filepath"
	"time"

	"github.com/maussoft/lock4win/internal/lock"
)

const demoDir = `C:\Users\You\Documents`

var demoItems = []struct {
	name, size string
}{
	{"Taxes 2026", "4.2 MB"},
	{"Rental contract.pdf", "310 KB"},
	{"Passport scan.jpg", "1.8 MB"},
}

// demoFiles are the files the work window shows going by.
var demoFiles = []string{
	"Taxes 2026/Income statement.pdf",
	"Taxes 2026/Bank/Savings 2026.pdf",
	"Taxes 2026/Bank/Mortgage interest.pdf",
	"Taxes 2026/Receipts/Donations.pdf",
	"Rental contract.pdf",
	"Passport scan.jpg",
}

func (a *App) demoEncrypt() {
	a.showPage(pageEncrypt)
	if len(a.items) > 0 {
		return
	}
	for _, it := range demoItems {
		p := filepath.Join(demoDir, it.name)
		a.items = append(a.items, p)
		a.list.AddItem(it.name, it.size).SetData(p)
	}
	a.updateTitle()
	a.enableButtons()
	a.pw.Focus()
}

func (a *App) demoDecrypt() {
	a.archive = filepath.Join(demoDir, "Taxes 2026 (encrypted).7z")
	a.clearPasswords()
	a.showPage(pageDecrypt)
}

// demoJob is the job of the demo, in a folder that need not be there.
func demoJob(mode lock.Mode) lock.Job {
	if mode == lock.Decrypt {
		return lock.Job{Mode: lock.Decrypt, Dir: demoDir, Name: "Taxes 2026"}
	}
	return lock.Job{Mode: lock.Encrypt, Dir: demoDir, Name: "Documents (encrypted).7z"}
}

// demoRun pretends to do a job, in about three seconds.
func demoRun(ctx context.Context, j lock.Job, o lock.Options) (string, error) {
	const total = 6_500_000
	steps := 60
	for i := 0; i <= steps; i++ {
		if o.File != nil {
			o.File(demoFiles[i*len(demoFiles)/(steps+1)])
		}
		if o.Progress != nil {
			o.Progress(int64(total*i/steps), total)
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	out := filepath.Join(j.Dir, j.Name)
	if j.Mode == lock.Encrypt && o.Split > 0 && o.Split < total {
		out += ".001"
	}
	return out, nil
}
