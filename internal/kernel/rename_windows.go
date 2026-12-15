//go:build windows

package kernel

import (
	"errors"
	"os"
	"syscall"
	"time"
)

const (
	winErrAccessDenied     syscall.Errno = 5
	winErrSharingViolation syscall.Errno = 32
	winErrLockViolation    syscall.Errno = 33
)

// renamePath retries transient Windows AV/indexer locks on freshly written plugin binaries.
func renamePath(oldpath, newpath string) error {
	var err error
	for attempt := 0; attempt < 20; attempt++ {
		err = os.Rename(oldpath, newpath)
		if err == nil {
			return nil
		}
		var errno syscall.Errno
		if !errors.As(err, &errno) || (errno != winErrAccessDenied && errno != winErrSharingViolation && errno != winErrLockViolation) {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return err
}
