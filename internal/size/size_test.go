package size

import "testing"

func TestParse(t *testing.T) {
	for s, want := range map[string]int64{
		"8G": 8 << 30, "8g": 8 << 30, "8GB": 8 << 30, "8GiB": 8 << 30, " 8 gib ": 8 << 30,
		"512M": 512 << 20, "64K": 64 << 10, "1T": 1 << 40, "0M": 0,
	} {
		if got, err := Parse(s); err != nil || got != want {
			t.Errorf("Parse(%q) = %d, %v, want %d", s, got, err, want)
		}
	}
	for _, s := range []string{"", "8", "8B", "G", "-1G", "1.5G", "8X", "8GG", "8 G B", "9000000000T"} {
		if got, err := Parse(s); err == nil {
			t.Errorf("Parse(%q) = %d", s, got)
		}
	}
}

func TestFormat(t *testing.T) {
	for n, want := range map[int64]string{
		8 << 30: "8 GiB", 1 << 40: "1 TiB", 1536 << 20: "1536 MiB", 64 << 10: "64 KiB", 1000: "1000 bytes", 0: "0 bytes",
	} {
		if got := Format(n); got != want {
			t.Errorf("Format(%d) = %q, want %q", n, got, want)
		}
	}
}
