//go:build linux || darwin || freebsd

package cmd

import "golang.org/x/sys/unix"

// diskFree returns the space that is available in dir.
func diskFree(dir string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	//nolint:gosec,unconvert // the types differ by system; root's reserve can make it negative
	return uint64(max(int64(st.Bavail), 0)) * uint64(st.Bsize), nil
}
