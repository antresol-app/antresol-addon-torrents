//go:build darwin

package acquire

import (
	"syscall"
	"time"
)

// statCtime is the inode change time: link, unlink and rename move it.
func statCtime(st *syscall.Stat_t) time.Time {
	return time.Unix(int64(st.Ctimespec.Sec), int64(st.Ctimespec.Nsec))
}
