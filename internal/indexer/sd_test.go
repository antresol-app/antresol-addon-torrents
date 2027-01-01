package indexer

import (
	"testing"

	"github.com/antresol-app/antresol-addon-torrents/internal/corecopy/release"
)

func TestStandardDefinition(t *testing.T) {
	for title, want := range map[string]bool{
		"Hannibal S01 (2013) BDRip-AVC":                 true,
		"Film (2019) HDRip":                             true,
		"Film (1999) DVDRip":                            true,
		"Film (2019) BDRip 1080p":                       false,
		"Film (2019) BDRip 720p":                        false,
		"[Group] Show - 01 (BDRip HEVC 10bit FLAC)":     false,
		"Film (2019) WEB-DL":                            false,
		"Film (2019) BDRemux":                           false,
		"Show / Season 1 / Episodes 1-13 [2013, BDRip]": true,
	} {
		if got := StandardDefinition(release.Parse(title)); got != want {
			t.Errorf("%s: %v", title, got)
		}
	}
}
