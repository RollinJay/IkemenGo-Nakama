package hostproto

// The region table: the one list of matchmaking regions that the engine, the
// host app and the tests share. It is game-neutral on purpose, so any game
// built on this fork can reuse it.
//
// Ids never change: released clients, host codes and signed lists already
// carry them. Only the default labels may change, because list entries and
// host codes store their own region_label.
//
// Two copies exist outside Go, each checked by a test: the Lua table in
// nakama/modules/ikemen_regions.lua (the server needs the neighbours and the
// labels) and REGIONS in nakama/host/web/js/steps.js (the host app's web UI).

// Region is one matchmaking region.
type Region struct {
	ID     string // a region id (^[a-z0-9-]{1,16}$, at most 8 characters here)
	Label  string // the default label shown to players
	Covers string // the main countries or areas, "" when the label says it
	// Neighbours are the regions searched after the own region and before
	// worldwide, as written. NearbyRegions closes them symmetrically.
	Neighbours []string
}

// Regions lists the regions in help and picker order.
var Regions = []Region{
	{"us-west", "NA West", "Western US and Canada", []string{"us-east", "latam", "oce"}},
	{"us-east", "NA East", "Eastern US and Canada", []string{"us-west", "latam", "eu"}},
	{"latam", "Central America", "Mexico, Central America, Caribbean", []string{"us-east", "us-west", "sa"}},
	{"sa", "South America", "", []string{"latam", "us-east"}},
	{"eu", "Europe", "", []string{"me", "af", "us-east"}},
	{"me", "Middle East", "Gulf, Saudi Arabia, Levant", []string{"eu", "sas", "af"}},
	{"af", "Africa", "", []string{"eu", "me"}},
	{"sas", "South Asia", "Pakistan, India, Bangladesh", []string{"me", "sea"}},
	{"sea", "Southeast Asia", "Philippines, Indonesia, Thailand, Malaysia, Singapore, Vietnam", []string{"asia", "sas", "oce"}},
	{"asia", "East Asia", "Japan, Korea, China, Taiwan, Hong Kong", []string{"sea", "oce", "us-west"}},
	{"oce", "Oceania", "Australia, New Zealand, Polynesia, Pacific islands", []string{"sea", "us-west", "asia"}},
}

// RegionByID finds a region of the table.
func RegionByID(id string) (Region, bool) {
	for _, r := range Regions {
		if r.ID == id {
			return r, true
		}
	}
	return Region{}, false
}

// RegionLabel is the default label of a table region, "" for a custom id.
func RegionLabel(id string) string {
	r, _ := RegionByID(id)
	return r.Label
}

// RegionIDs lists the table's ids in table order.
func RegionIDs() []string {
	out := make([]string, len(Regions))
	for i, r := range Regions {
		out[i] = r.ID
	}
	return out
}

// NearbyRegions lists the regions searched after id's own region: the
// symmetric closure of Neighbours (k is nearby when id lists k or k lists id),
// in table order, never id itself. A custom id has none (nil).
//
// The closure is a decision: pairing is mutual, so a one-sided edge (sa lists
// us-east, but us-east does not list sa) would never pair before worldwide.
// To revert, return the region's own Neighbours here and in the Lua twin
// (ikemen_regions.lua) and update their tests.
func NearbyRegions(id string) []string {
	self, ok := RegionByID(id)
	if !ok {
		return nil
	}
	near := map[string]bool{}
	for _, n := range self.Neighbours {
		near[n] = true
	}
	for _, r := range Regions {
		for _, n := range r.Neighbours {
			if n == id {
				near[r.ID] = true
			}
		}
	}
	var out []string
	for _, r := range Regions {
		if r.ID != id && near[r.ID] {
			out = append(out, r.ID)
		}
	}
	return out
}

// NearbyByPreference lists the same regions as NearbyRegions, in the
// order to fall back to: id's own neighbours as written first, then the
// regions that list id. Empty for a custom id.
func NearbyByPreference(id string) []string {
	self, ok := RegionByID(id)
	if !ok {
		return nil
	}
	seen := map[string]bool{id: true}
	var out []string
	for _, n := range self.Neighbours {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	for _, n := range NearbyRegions(id) {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

// RegionKey turns a region id into a property-safe key ("us-west" ->
// "us_west"). Region ids match ^[a-z0-9-]+$ and never hold "_", so the mapping
// is one-to-one.
func RegionKey(id string) string {
	b := []byte(id)
	for i, c := range b {
		if c == '-' {
			b[i] = '_'
		}
	}
	return string(b)
}
