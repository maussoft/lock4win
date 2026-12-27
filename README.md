# lock4win

Puts a password on files and folders, and takes it off an archive. Encrypt
puts files and folders in a 7z archive with a password, next to them.
Decrypt extracts a zip, 7z or rar archive with a password to a folder next
to it. That is all it does. Written in Go with
[Windigo](https://github.com/rodrigocfd/windigo).

Explorer of Windows 11 opens zip, 7z, rar and tar archives, and makes zip,
7z and tar archives, but not with a password. lock4win does only that part,
and leaves the rest to Explorer.

![lock4win encrypting a file](screenshot.png)

## Using it

lock4win starts with a choice: Encrypt or Decrypt. Dropping something on
the window, on `lock4win.exe` or on its shortcut, or choosing Send to,
lock4win on it, makes that choice: one archive with a password is
decrypted, anything else is encrypted.

- **Encrypt** has a list of files and folders: drop them on the window, or
  use Add files and Add folder. Remove takes out what is selected (also the
  Delete key). Type the password twice, or let Generate make a strong one
  and copy it to the clipboard. Split cuts the archive in parts of 1 MiB up
  to 4 GiB (`.7z.001`, `.7z.002` and on), for mail or a file system with a
  limit; it is off unless you choose a size. The title says what the
  archive will be called: after what is in it when that is one thing, for
  example `Taxes 2026 (encrypted).7z`, or after the folder the things are
  in.
- **Decrypt** is for one archive at a time. The title names it; type its
  password. It is extracted to a folder called after the archive, for
  example `Taxes 2026`. When everything in the archive is in one folder,
  that folder is not repeated inside. An archive without a password is
  extracted as well.

The work runs in a window of its own, with its progress and Stop. When it
is done that window says where the result is, with Show in folder, and
lock4win goes back to the start. When it is stopped or goes wrong, as with
a wrong password, it goes back to the page as it was, and says why.

The original is never changed or deleted, and nothing is ever overwritten:
when the name is taken, the new archive or folder gets a number, as in
`Taxes 2026 (encrypted 2).7z` or `Taxes 2026 (2)`. It is written under a
temporary name next to it first, so when something goes wrong or you stop,
nothing is left.

## Menu and keys

| Menu                       | Key          |                                                  |
| -------------------------- | ------------ | ------------------------------------------------ |
| File, Open...              | Ctrl+O       | files to encrypt, or the archive to decrypt      |
| File, Open Folder...       | Ctrl+Shift+O | a folder to encrypt                              |
| File, Exit                 | Ctrl+W       |                                                  |
| Help, View Help            | F1           | this page                                        |
| Help, Check for Updates... |              | installs a newer release, or opens its page      |
| Help, About lock4win       |              | the version                                      |

Enter is Encrypt or Decrypt, and Esc is Cancel, back to the start; in the
work window Esc is Stop. Check for Updates is never done by itself; in a
portable copy it opens the download page instead of installing.

## The encryption

lock4win writes a 7z archive with AES-256, as 7-Zip makes it with "Encrypt
file names" on: the names of the files are encrypted too, so without the
password nobody sees what is in it. Explorer cannot open it with the
password: the other side needs lock4win, 7-Zip, NanaZip or WinRAR. On macOS
[The Unarchiver](https://theunarchiver.com/) or Keka opens it.

lock4win does not make zips with a password: the old zip encryption
(ZipCrypto), which Explorer opens, is easy to break, and AES zips do not
encrypt the names. It does take the password off a zip that another
program made.

Things to know:

- Send the password another way than the archive: not in the same mail.
- lock4win does not keep the password. Without it the archive cannot be opened,
  and lock4win cannot help.
- A password needs 8 characters at least. Generate makes one of 24 letters
  and digits, in groups of four.
- A generated password that is copied is kept out of the clipboard history
  of Windows and out of the cloud clipboard.

## What it reads

| Archive                      | With a password                        | Without one |
| ---------------------------- | -------------------------------------- | ----------- |
| zip                          | AES (128, 192, 256), ZipCrypto         | yes         |
| 7z                           | AES-256, also with the names encrypted | yes         |
| 7z in parts (`.7z.001`)      | yes                                    | yes         |
| rar 4 and 5, also in parts   | yes, but not tested yet                | yes         |

Folders, also empty ones, are kept. Links (symbolic links, junctions) are
not followed and not packed. A name in an archive that tries to reach
outside of the folder it is extracted to (`../`, `C:\`) loses that part.

A wrong password on a zip with AES or a rar 5 archive is noticed right
away. With the old zip encryption, 7z and rar 4 it is noticed while the
contents are unpacked; those formats cannot tell a wrong password from a
damaged archive.

## Install

Download `lock4win-<version>-amd64.msi` from the
[releases](https://github.com/maussoft/lock4win/releases) and run it. It
installs `lock4win.exe` in `%LOCALAPPDATA%\Programs\lock4win` and adds a
shortcut to the Start menu and to Send to. It installs for the current user
only, so it does not need admin rights. Newer versions replace older ones.

To use it without installing, download `lock4win-<version>-amd64.exe` and
run it from anywhere, or drop files on it. For Windows on ARM there is
`lock4win-<version>-arm64.exe`, a native build that is only available as a
portable exe.

Each release has a `SHA256SUMS` file. To check a download, compare its hash
with the one listed there, for example in PowerShell:

    Get-FileHash lock4win-<version>-amd64.exe

### Code signing

The installer and the exes are signed with a Certum code signing certificate
issued to Maussoft B.V. To check, right-click the file in Explorer, choose
Properties and open the "Digital Signatures" tab. SmartScreen may still warn
about a new release until enough people have downloaded it ("More info", "Run
anyway"). Do not run a file that is not signed by Maussoft B.V.

It runs on 64-bit Windows 10 and 11.

## Data

lock4win keeps no settings and no passwords. The only network access is
the update check you start yourself.

lock4win keeps no log. When you record a problem in bugs4win, lock4win sends to
it what you do and what it does, with pictures of its windows, until you stop the
recording. What you type in password boxes is left out.

## Build (on Linux)

Install the tools once:

    sudo apt install jq wixl msitools wine 7zip
    go install github.com/tc-hib/go-winres@latest

    go test ./...
    ./run.sh
    ./run.sh ~/Documents/Taxes     # as if the folder was dropped on it

`run.sh` builds `lock4win.exe` and runs it with Wine. `./run.sh --demo`
opens it with made up files and archives, for screenshots: the work is
pretended, and nothing is read or written.
`LOCK4WIN_THEME=dark ./run.sh` shows the dark colours.

`./screenshot.sh` makes the picture in this readme, with `--demo`
in Wine and the title bar of Windows 11 drawn around it.

`go test ./...` tests the conversions on any platform, against the full
7-Zip that is installed on the computer (`7zz` or `7z`, from the `7zip`
package; not `7za`): that 7-Zip extracts what lock4win writes, whole and
split, with the names hidden and a wrong password refused, and that
lock4win reads the zip and 7z archives that 7-Zip makes with a password.
Without 7-Zip the tests fail. lock4win itself does not run 7-Zip or come
with it: it reads and writes 7z with
[unxed/sevenzip](https://github.com/unxed/sevenzip), in Go. There is no
test with rar archives yet: no free program makes them.

The icon is `winres/icon.svg`. After changing it, run `go run ./tools/genicon`
(needs Inkscape) to render the PNG files next to it.

## Release

    ./release.sh          # 0.1.0 -> 0.1.1 (build, the default)
    ./release.sh minor    # 0.1.1 -> 0.2.0
    ./release.sh major    # 0.2.0 -> 1.0.0
    ./release.sh msi      # only build the MSI of the current version

`release.sh` needs a clean working tree. It raises the version in
`winres/winres.json`, runs the tests, builds `dist/lock4win-<version>-amd64.msi`,
the portable `dist/lock4win-<version>-amd64.exe` and
`dist/lock4win-<version>-arm64.exe` and `dist/SHA256SUMS`, commits and
pushes the version bump and creates the GitHub release with those four
files. The installer is defined in `installer/lock4win.wxs`. It signs with
[ssctl](https://github.com/mevdschee/simplysign-go); run `ssctl login`
first.

## Layout

- `internal/lock`: the conversions, without a user interface and tested on
  any platform. `detect.go` finds out what was dropped and whether it has a
  password, `source.go` reads files and folders, zip, 7z and rar,
  `convert.go` plans what to do with a drop and writes the archive,
  `volumes.go` the parts of a split archive.
- `internal/ui`: the window. `app.go` the start page and the
  Encrypt and Decrypt pages, `work.go` the work window, `demo.go` what
  `--demo` makes up, `menu.go` the menu and its keys, `about.go` the About window and
  the update check, `theme.go` light and dark, `api.go` the Win32
  functions that Windigo does not wrap, and the clipboard.
- `internal/update`: asks GitHub for the latest release and downloads its
  MSI.
- `cmd/lock4win`: the program.
- `tools/genicon`, `tools/mkico`: the icon.

## License

MIT, see [LICENSE](LICENSE).
