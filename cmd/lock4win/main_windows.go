// Command lock4win puts files and folders in a zip with a password, and
// takes the password off a zip, 7z or rar archive.
package main

import (
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"strings"

	"github.com/maussoft/lock4win/internal/ui"
	"github.com/rodrigocfd/windigo/co"
	wui "github.com/rodrigocfd/windigo/ui"
	"github.com/rodrigocfd/windigo/win"
)

// version is set at build time by release.sh (-ldflags -X main.version=...).
var version = "dev"

func main() {
	runtime.LockOSThread() // the Win32 GUI is single-threaded

	defer func() {
		if r := recover(); r != nil {
			wui.MsgError(nil, "lock4win", "lock4win crashed", fmt.Sprintf("%v\n\n%s", r, debug.Stack()))
			os.Exit(2)
		}
	}()

	// COM is needed for the file dialogs.
	win.CoInitializeEx(co.COINIT_APARTMENTTHREADED | co.COINIT_DISABLE_OLE1DDE)
	defer win.CoUninitialize()

	// The arguments are files: a drop on the exe or on its shortcut, or
	// "Send to". Options are not, and are skipped.
	var paths []string
	for _, a := range os.Args[1:] {
		if !strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "/") {
			paths = append(paths, a)
		}
	}
	os.Exit(ui.Run(version, paths))
}
