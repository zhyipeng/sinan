//go:build !windows

package kernel

import "os"

func renamePath(oldpath, newpath string) error {
	return os.Rename(oldpath, newpath)
}
