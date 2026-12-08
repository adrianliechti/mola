// Package size reads and writes sizes of memory and disks, in units of
// 1024: 8G is 8 GiB.
package size

import (
	"fmt"
	"strconv"
	"strings"
)

// Parse reads a size with its unit: K, M, G or T, for KiB, MiB, GiB or TiB,
// as in 8G, 8GB or 8GiB, in any case.
func Parse(s string) (int64, error) {
	t := strings.ToUpper(strings.TrimSpace(s))
	t = strings.TrimSuffix(strings.TrimSuffix(t, "B"), "I")
	i := strings.IndexAny(t, "KMGT")
	if i < 0 || i != len(t)-1 {
		return 0, fmt.Errorf("%q is not a size such as 8G or 512M", s)
	}
	shift := 10 * uint(1+strings.IndexByte("KMGT", t[i]))
	n, err := strconv.ParseInt(strings.TrimSpace(t[:i]), 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%q is not a size such as 8G or 512M", s)
	}
	if n > 1<<(63-shift)-1 {
		return 0, fmt.Errorf("%q is too large", s)
	}
	return n << shift, nil
}

// Format writes a size in the largest unit that it is a whole number of,
// as in 8 GiB.
func Format(n int64) string {
	for _, u := range []struct {
		shift uint
		name  string
	}{{40, "TiB"}, {30, "GiB"}, {20, "MiB"}, {10, "KiB"}} {
		if n != 0 && n%(1<<u.shift) == 0 {
			return fmt.Sprintf("%d %s", n>>u.shift, u.name)
		}
	}
	return fmt.Sprintf("%d bytes", n)
}
