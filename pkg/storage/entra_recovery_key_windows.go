package storage

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/jasonczech/apexload/pkg/internal/winfs"
	"golang.org/x/sys/windows"
)

func CreateOfflineRecoveryKeyFile(path string) (*os.File, error) {
	namePart := filepath.Base(path)
	if !filepath.IsLocal(namePart) || strings.Contains(namePart, ":") {
		return nil, errors.New("the recovery key must be a regular file name")
	}
	if err := winfs.ValidateLocalVolume(filepath.Dir(path)); err != nil {
		return nil, err
	}
	user, err := winfs.CurrentUserSID()
	if err != nil {
		return nil, err
	}
	// Set the protected ACL at creation so the file never inherits an
	// unrelated principal's permissions from the parent directory.
	descriptor, err := windows.SecurityDescriptorFromString("D:P(A;;FA;;;SY)(A;;FA;;;" + user + ")")
	if err != nil {
		return nil, err
	}
	attributes := windows.SecurityAttributes{SecurityDescriptor: descriptor}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	name, err := windows.UTF16PtrFromString(winfs.ExtendedPath(path))
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_WRITE|windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES, 0, &attributes, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	file := os.NewFile(uintptr(handle), path)
	if err := winfs.CheckPrivate(file, true); err != nil {
		return nil, errors.Join(err, file.Close(), os.Remove(path))
	}
	return file, nil
}

func SyncOfflineRecoveryKeyDirectory(path string) error {
	directory, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(winfs.SyncDir(directory), directory.Close())
}
