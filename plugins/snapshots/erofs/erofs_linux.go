/*
   Copyright The containerd Authors.

   Licensed under the Apache License, Version 2.0 (the "License");
   you may not use this file except in compliance with the License.
   You may obtain a copy of the License at

       http://www.apache.org/licenses/LICENSE-2.0

   Unless required by applicable law or agreed to in writing, software
   distributed under the License is distributed on an "AS IS" BASIS,
   WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
   See the License for the specific language governing permissions and
   limitations under the License.
*/

package erofs

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/containerd/continuity/fs"
	"github.com/containerd/log"
	"github.com/containerd/plugin"
	"golang.org/x/sys/unix"

	"github.com/containerd/containerd/v2/core/mount"
	"github.com/containerd/containerd/v2/internal/erofsutils"
)

// supportsFileBackedErofs reports whether the running kernel can mount erofs
// images directly from a regular file (CONFIG_EROFS_FS_BACKED_BY_FILE, since
// 6.12) -- in which case layer mounts need no loop device at all. Probed by
// mounting a garbage regular file: a kernel with the feature opens the file
// and rejects the bad superblock with EINVAL; one without it rejects the
// non-block source with ENOTBLK before ever reading it. Only EINVAL claims
// support, so any unexpected failure (EPERM in a locked-down namespace, a
// future errno change) degrades to loop mounts rather than to broken ones.
func supportsFileBackedErofs(root string) bool {
	probe := filepath.Join(root, ".file-backed-probe")
	if err := os.WriteFile(probe, make([]byte, 4096), 0600); err != nil {
		return false
	}
	defer os.Remove(probe)
	target := filepath.Join(root, ".file-backed-probe-mnt")
	if err := os.Mkdir(target, 0700); err != nil {
		return false
	}
	defer os.Remove(target)
	err := unix.Mount(probe, target, "erofs", unix.MS_RDONLY, "")
	if err == nil {
		// Cannot happen for a zeroed file; never leave a probe mounted.
		_ = unix.Unmount(target, 0)
		return true
	}
	return err == unix.EINVAL
}

// defaultWritableSize is set to 0 for Linux to match the default behavior of
// other snapshotters available on Linux.
const defaultWritableSize = 0

// check if EROFS kernel filesystem is registered or not
func FindErofs() bool {
	fs, err := os.ReadFile("/proc/filesystems")
	if err != nil {
		return false
	}
	return bytes.Contains(fs, []byte("\terofs\n"))
}

func checkCompatibility(root string) error {
	supportsDType, err := fs.SupportsDType(root)
	if err != nil {
		return err
	}
	if !supportsDType {
		return fmt.Errorf("%s does not support d_type. If the backing filesystem is xfs, please reformat with ftype=1 to enable d_type support", root)
	}

	if !FindErofs() {
		return fmt.Errorf("EROFS unsupported, please `modprobe erofs`: %w", plugin.ErrSkipPlugin)
	}

	return nil
}

func setImmutable(path string, enable bool) error {
	//nolint:revive,staticcheck	// silence "don't use ALL_CAPS in Go names; use CamelCase"
	const (
		FS_IMMUTABLE_FL = 0x10
	)
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("failed to open: %w", err)
	}
	defer f.Close()

	oldattr, err := unix.IoctlGetInt(int(f.Fd()), unix.FS_IOC_GETFLAGS)
	if err != nil {
		return fmt.Errorf("error getting inode flags: %w", err)
	}
	newattr := oldattr | FS_IMMUTABLE_FL
	if !enable {
		newattr ^= FS_IMMUTABLE_FL
	}
	if newattr == oldattr {
		return nil
	}
	return unix.IoctlSetPointerInt(int(f.Fd()), unix.FS_IOC_SETFLAGS, newattr)
}

func cleanupUpper(upper string) error {
	if err := mount.UnmountAll(upper, 0); err != nil {
		return fmt.Errorf("failed to unmount EROFS mount on %v: %w", upper, err)
	}
	return nil
}

func convertDirToErofs(ctx context.Context, layerBlob, upperDir string) error {
	err := erofsutils.ConvertErofs(ctx, layerBlob, upperDir, nil)
	if err != nil {
		return err
	}

	// Remove all sub-directories in the overlayfs upperdir.  Leave the
	// overlayfs upperdir itself since it's used for Lchown.
	fd, err := os.Open(upperDir)
	if err != nil {
		return err
	}
	defer fd.Close()

	dirs, err := fd.Readdirnames(0)
	if err != nil {
		return err
	}

	for _, d := range dirs {
		dir := filepath.Join(upperDir, d)
		if err := os.RemoveAll(dir); err != nil {
			log.G(ctx).WithError(err).WithField("path", dir).Warn("failed to remove directory")
		}
	}
	return nil
}

func getParentOwnership(parentPath string) (uid, gid int, err error) {
	st, err := os.Stat(parentPath)
	if err != nil {
		return -1, -1, fmt.Errorf("failed to stat parent: %w", err)
	}

	stat := st.Sys().(*syscall.Stat_t)
	return int(stat.Uid), int(stat.Gid), nil
}
