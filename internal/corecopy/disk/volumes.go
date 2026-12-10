// Code copied from the core by tools/corecopy.sh. DO NOT EDIT.

package disk

import (
	"path/filepath"
	"strings"
	"syscall"
)

// Volume is one file system that holds some of the library's folders: the
// folders on it and how full it is. A folder that is not there, or whose file
// system cannot be read, is a volume of its own with Away set and no use to
// show: it stays in the list so that what lies under it is never taken for
// what lies under another disk.
type Volume struct {
	Roots       []string
	Used, Total int64
	Away        bool
}

// Volumes groups the folders (each once) by the file system that holds it, in
// the order a file system's first folder came, with its use (as Stat counts
// it). A folder that cannot be read is an Away volume of its own.
func Volumes(roots []string) []Volume { return volumes(roots, deviceOf, nil) }

// deviceOf is the number of the file system holding path.
func deviceOf(path string) (uint64, error) {
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		return 0, err
	}
	return uint64(st.Dev), nil
}

// volumes is Volumes with the system calls given (tests); f is as in stat.
func volumes(roots []string, dev func(string) (uint64, error), f func(string) (int64, int64, error)) []Volume {
	var out []Volume
	at := map[uint64]int{}
	seen := map[string]bool{}
	for _, r := range roots {
		c := filepath.Clean(r)
		if r == "" || seen[c] {
			continue
		}
		seen[c] = true
		d, err := dev(r)
		if err != nil {
			out = append(out, Volume{Roots: []string{r}, Away: true})
			continue
		}
		if i, ok := at[d]; ok {
			out[i].Roots = append(out[i].Roots, r)
			continue
		}
		used, total, err := stat(r, f)
		if err != nil {
			out = append(out, Volume{Roots: []string{r}, Away: true})
			continue
		}
		at[d] = len(out)
		out = append(out, Volume{Roots: []string{r}, Used: used, Total: total})
	}
	return out
}

// Holds says whether path is at or under one of the volume's folders.
func (v Volume) Holds(path string) bool { return v.depth(path) > 0 }

// depth is how long the folder of the volume that holds path is (0: none),
// so that of two nested folders on two volumes the inner one wins.
func (v Volume) depth(path string) int {
	best := 0
	p := filepath.Clean(path)
	for _, r := range v.Roots {
		r = filepath.Clean(r)
		if (p == r || strings.HasPrefix(p, strings.TrimSuffix(r, string(filepath.Separator))+string(filepath.Separator))) && len(r) > best {
			best = len(r)
		}
	}
	return best
}

// VolumeOf is the index in vols of the volume whose folder holds path, the
// innermost folder first; -1 when none does.
func VolumeOf(vols []Volume, path string) int {
	at, best := -1, 0
	for i, v := range vols {
		if d := v.depth(path); d > best {
			at, best = i, d
		}
	}
	return at
}
