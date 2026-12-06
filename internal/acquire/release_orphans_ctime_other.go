//go:build !linux && !darwin

package acquire

import (
	"syscall"
	"time"
)

// statCtime: where the change time is not read, nothing is old enough (the
// orphan pass removes nothing).
func statCtime(*syscall.Stat_t) time.Time { return time.Time{} }
