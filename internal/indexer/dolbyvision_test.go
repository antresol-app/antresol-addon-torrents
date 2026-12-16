package indexer

import "testing"

func TestDolbyVisionOnly(t *testing.T) {
	for title, want := range map[string]bool{
		"Дом дракона.S01.WEB-DL.2160p.DV":                         true,
		"House.of.the.Dragon.S01E01.2160p.WEB-DL.DoVi.x265":       true,
		"Дюна (2021) WEB-DL 2160p Dolby Vision":                   true,
		"Dune.2021.2160p.UHD.BluRay.DV.HDR10.x265":                false,
		"Dune.2021.2160p.WEB-DL.DV.HDR.H.265":                     false,
		"Dune [2021, WEB-DL 2160p, HDR10+, Dolby Vision]":         false,
		"Dune.2021.2160p.WEB-DL.HDR10.x265":                       false,
		"Dune.2021.1080p.DVDRip":                                  false,
		"Dune.2021.DVD9":                                          false,
		"Dune 2021 1080p WEB-DL":                                  false,
		"The.Last.of.Us.S01.2160p.HMAX.WEB-DL.DDP5.1.DV.HLG.H265": false,
	} {
		if got := DolbyVisionOnly(title); got != want {
			t.Errorf("%q: %v, want %v", title, got, want)
		}
	}
}

// A Dolby Vision only release comes after an HDR10 one of the same
// quality, and says why.
func TestScoreRanksDolbyVisionOnlyDown(t *testing.T) {
	want := Wanted{Titles: []string{"Дом дракона", "House of the Dragon"}, Kind: "series", Season: 1, Episode: 1}
	p := DefaultPrefs()
	p.MaxHeight = 2160
	dv, reasons := score("Дом дракона.S01.WEB-DL.2160p.DV", 50, 60*gb, want, p)
	hdr, _ := score("Дом дракона.S01.WEB-DL.2160p.HDR10", 50, 60*gb, want, p)
	if dv == Excluded || dv != hdr-dolbyVisionPenalty {
		t.Fatalf("dv %d, hdr %d", dv, hdr)
	}
	found := false
	for _, r := range reasons {
		found = found || r == "только Dolby Vision: не на всех экранах"
	}
	if !found {
		t.Fatalf("%v", reasons)
	}
}
