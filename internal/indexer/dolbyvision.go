package indexer

import "regexp"

// The names a release gives Dolby Vision and HDR10 by.
var (
	reDV  = regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}])(dv|dovi|dolby[ ._]?vision)([^\p{L}\p{N}]|$)`)
	reHDR = regexp.MustCompile(`(?i)(^|[^\p{L}\p{N}])(hdr(10(\+|plus)?)?|hlg)([^\p{L}\p{N}]|$)`)
)

// DolbyVisionOnly: the name says Dolby Vision and no HDR10/HLG, the mark of
// profile 5 (WEB-DL «2160p.DV»): its picture has no layer other screens
// show, so a player without Dolby Vision gets it green and purple (the
// core refuses to play it there). A «DV HDR» release (profile 8, 7) also
// plays as HDR10 and is not one.
func DolbyVisionOnly(title string) bool {
	return reDV.MatchString(title) && !reHDR.MatchString(title)
}

// dolbyVisionPenalty is what a DolbyVisionOnly release loses: about one
// resolution step, so an HDR10 or SDR copy of the same quality comes first
// while a much better one still wins.
const dolbyVisionPenalty = 15
