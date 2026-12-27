package find

// Which releases play while they download (Offer.Live), from what is known
// without starting anything: how many the search says share it, the bitrate,
// and the swarm of a torrent the engine already has.

import (
	"github.com/antresol-app/antresol-addon-torrents/internal/indexer"
	"github.com/antresol-app/antresol-addon-torrents/internal/torrent"
	"github.com/antresol-app/antresol/addonkit"
)

const (
	// liveSeeders is the fewest sharing a release the search must say for it
	// to start within seconds (indexer's streamSeeders: the fewest that count
	// fully for watching)
	liveSeeders = 10
	// liveMaxKbps is the most a release may need and still play while it
	// downloads over a home line
	liveMaxKbps = 20_000
)

// liveness is how torrent ih of the engine does: known false when the engine
// does not have it, well false when it cannot feed a player now, seeds those
// connected.
func (o *offers) liveness(ih string) (known, well bool, seeds int) {
	if ih == "" || o.d.Swarm == nil {
		return false, false, 0
	}
	st, ok := o.d.Swarm(ih)
	if !ok {
		return false, false, 0
	}
	switch st.Status {
	case torrent.StatusPaused, torrent.StatusWaitingSpace, torrent.StatusError:
		return true, false, 0
	}
	return true, st.Liveness != torrent.LivenessUnseen && st.Stalled == "", st.Seeds
}

// live says release r, offered as offer, plays while it downloads. A count
// not known is not live, nor is a 4K release of unknown bitrate.
func (o *offers) live(r indexer.ScoredRelease, offer addonkit.Offer) bool {
	if offer.BitrateKbps > liveMaxKbps || offer.BitrateKbps == 0 && resolutionClass(offer.Height) >= 2160 {
		return false
	}
	shared := r.Seeders >= liveSeeders
	if known, well, seeds := o.liveness(infoHash(r)); known {
		if !well {
			return false
		}
		shared = shared || seeds > 0
	}
	return shared
}
