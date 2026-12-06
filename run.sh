#!/bin/bash
#
# go install github.com/tc-hib/go-winres@latest
# sudo apt install wine
#
# Cross compiles lock4win.exe for Windows and runs it with Wine:
#
#   ./run.sh
#   ./run.sh ~/Documents/report.pdf     # as if it was dropped on the exe
#
#   ./run.sh --demo                     # made up files, for screenshots
#
# Arguments are passed to the program. LOCK4WIN_THEME=dark shows the dark
# colours.
set -e
cd "$(dirname "$0")"

# Check the dependencies.
missing=
command -v go >/dev/null || missing="$missing go"
command -v wine >/dev/null || missing="$missing wine"
winres=$(command -v go-winres || echo ~/go/bin/go-winres)
[ -x "$winres" ] || missing="$missing go-winres"
if [ -n "$missing" ]; then
	echo "missing:$missing" >&2
	echo "install with: sudo apt install golang wine" >&2
	echo "              go install github.com/tc-hib/go-winres@latest" >&2
	exit 1
fi

# Build the exe with icon, manifest and version info.
"$winres" make --arch amd64 --out cmd/lock4win/rsrc
GOOS=windows GOARCH=amd64 go build -ldflags="-H windowsgui" -o lock4win.exe ./cmd/lock4win

# Run it. Paths from Linux become paths that Wine understands.
args=()
for a in "$@"; do
	if [ -e "$a" ]; then
		args+=("$(winepath -w "$a" 2>/dev/null)")
	else
		args+=("$a")
	fi
done
exec wine lock4win.exe "${args[@]}"
