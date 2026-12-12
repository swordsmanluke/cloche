//go:build windows

package docker

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// fileIdentity is the handle-based identity (volume serial number and file
// index) captured at Lstat time. The stdlib same-file check on an Lstat result cannot be
// used on Windows: Go loads that file ID lazily by re-opening the path at
// SameFile time, after any swap, so the check would compare the swapped file
// with itself.
type fileIdentity struct {
	volume    uint32
	indexHigh uint32
	indexLow  uint32
}

func handleInfo(h windows.Handle) (windows.ByHandleFileInformation, error) {
	var info windows.ByHandleFileInformation
	err := windows.GetFileInformationByHandle(h, &info)
	return info, err
}

// captureIdentity opens path without following a reparse point and records
// its volume serial number and file index. A reparse point (symlink,
// junction) is rejected.
func captureIdentity(path string, _ os.FileInfo) (fileIdentity, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return fileIdentity{}, err
	}
	h, err := windows.CreateFile(p, 0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return fileIdentity{}, err
	}
	defer windows.CloseHandle(h)
	info, err := handleInfo(h)
	if err != nil {
		return fileIdentity{}, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fileIdentity{}, errors.New("reparse point")
	}
	return fileIdentity{info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow}, nil
}

// matches reports whether the opened handle has the captured identity and is
// not a reparse point.
func (id fileIdentity) matches(f *os.File, _ os.FileInfo) bool {
	info, err := handleInfo(windows.Handle(f.Fd()))
	if err != nil || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return false
	}
	return id == fileIdentity{info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow}
}
