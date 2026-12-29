package find

import (
	"context"
	"testing"
)

// A release's size reads as everywhere else, in decimal units: else one the
// «До 10 ГБ» limit leaves out would be shown as smaller than 10.
func TestSizeTextIsDecimal(t *testing.T) {
	for n, want := range map[int64]string{
		10_500_000_000: "10,5 ГБ",
		12_300_000_000: "12,3 ГБ",
		700_000_000:    "700 МБ",
		999:            "999 Б",
	} {
		if got := sizeIn(context.Background(), n); got != want {
			t.Errorf("sizeIn(%d) = %q, want %q", n, got, want)
		}
	}
}
