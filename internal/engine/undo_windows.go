package engine

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Open relative to a directory already resolved by os.Root. Excluding write
// and delete sharing keeps the checked object stable until we restore it.
func openUndoFile(dir *os.File, name string, create bool) (*os.File, error) {
	n, err := windows.NewNTUnicodeString(name)
	if err != nil {
		return nil, err
	}
	attr := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(dir.Fd()), ObjectName: n, Attributes: windows.OBJ_CASE_INSENSITIVE}
	attr.Length = uint32(unsafe.Sizeof(attr))
	access := uint32(windows.FILE_GENERIC_READ | windows.DELETE)
	disposition := uint32(windows.FILE_OPEN)
	if create {
		access |= windows.FILE_GENERIC_WRITE
		disposition = windows.FILE_CREATE
	}
	var handle windows.Handle
	var ios windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&handle, access, &attr, &ios, nil, windows.FILE_ATTRIBUTE_NORMAL, windows.FILE_SHARE_READ, disposition, windows.FILE_OPEN_REPARSE_POINT|windows.FILE_NON_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
	runtime.KeepAlive(dir)
	if err != nil {
		return nil, undoSystemError(err)
	}
	file := os.NewFile(uintptr(handle), name)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		file.Close()
		return nil, err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		file.Close()
		return nil, errors.New("cannot undo through a file symlink or reparse point")
	}
	return file, nil
}

// Walk an absolute directory from its drive root. Hold each parent while
// opening the next component, so replacing a directory with a junction can
// never redirect an admitted edit or create missing parents elsewhere.
func absoluteChangeDir(path string, create bool) (*os.File, error) {
	root := filepath.VolumeName(path) + string(filepath.Separator)
	dir, err := os.Open(root)
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(strings.TrimPrefix(path, root), string(filepath.Separator)) {
		if part == "" {
			continue
		}
		n, err := windows.NewNTUnicodeString(part)
		if err != nil {
			dir.Close()
			return nil, err
		}
		attr := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(dir.Fd()), ObjectName: n, Attributes: windows.OBJ_CASE_INSENSITIVE}
		attr.Length = uint32(unsafe.Sizeof(attr))
		var handle windows.Handle
		var ios windows.IO_STATUS_BLOCK
		disposition := uint32(windows.FILE_OPEN)
		if create {
			disposition = windows.FILE_OPEN_IF
		}
		err = windows.NtCreateFile(&handle, windows.FILE_TRAVERSE|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE, &attr, &ios, nil, windows.FILE_ATTRIBUTE_DIRECTORY, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, disposition, windows.FILE_OPEN_REPARSE_POINT|windows.FILE_DIRECTORY_FILE|windows.FILE_SYNCHRONOUS_IO_NONALERT, 0, 0)
		dir.Close()
		if err != nil {
			return nil, undoSystemError(err)
		}
		dir = os.NewFile(uintptr(handle), part)
		var info windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
			dir.Close()
			return nil, err
		}
		if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			dir.Close()
			return nil, errors.New("use the real directory path instead of a symlink or junction")
		}
	}
	return dir, nil
}

func undoSystemError(err error) error {
	var s windows.NTStatus
	if errors.As(err, &s) {
		return s.Errno()
	}
	return err
}

// Move the exact checked handle, without ever replacing the destination. An
// editor that recreates the destination during restore keeps its own file.
func renameUndoFile(file, dir *os.File, name string) error {
	units, err := windows.UTF16FromString(name)
	if err != nil {
		return err
	}
	type renameInfo struct {
		Replace   uint32
		Directory windows.Handle
		Length    uint32
		Name      [1]uint16
	}
	var layout renameInfo
	n := (len(units) - 1) * 2
	data := make([]byte, int(unsafe.Offsetof(layout.Name))+n)
	info := (*renameInfo)(unsafe.Pointer(&data[0]))
	info.Directory = windows.Handle(dir.Fd())
	info.Length = uint32(n)
	copy(unsafe.Slice(&info.Name[0], n/2), units)
	var ios windows.IO_STATUS_BLOCK
	err = windows.NtSetInformationFile(windows.Handle(file.Fd()), &ios, &data[0], uint32(len(data)), windows.FileRenameInformation)
	runtime.KeepAlive(dir)
	runtime.KeepAlive(file)
	return undoSystemError(err)
}

func deleteUndoFile(file *os.File) error {
	return setUndoDisposition(file, true)
}

func setUndoDisposition(file *os.File, remove bool) error {
	var dispose byte
	if remove {
		dispose = 1
	}
	var ios windows.IO_STATUS_BLOCK
	err := windows.NtSetInformationFile(windows.Handle(file.Fd()), &ios, &dispose, 1, windows.FileDispositionInformation)
	runtime.KeepAlive(file)
	return undoSystemError(err)
}
