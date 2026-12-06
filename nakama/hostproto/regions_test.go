package hostproto

import (
	"os"
	"strings"
	"testing"
)

func TestRegionTable(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range Regions {
		if !regionIDRe.MatchString(r.ID) || len(r.ID) > 8 {
			t.Errorf("region id %q: not a valid id of at most 8 characters (the lobby keeps 8)", r.ID)
		}
		if seen[r.ID] {
			t.Errorf("region %q listed twice", r.ID)
		}
		seen[r.ID] = true
		if strings.TrimSpace(r.Label) == "" || len(r.Label) > 32 {
			t.Errorf("region %q: label %q must be 1-32 characters", r.ID, r.Label)
		}
		if len(r.Neighbours) == 0 {
			t.Errorf("region %q has no neighbours", r.ID)
		}
	}
	for _, r := range Regions {
		dup := map[string]bool{}
		for _, n := range r.Neighbours {
			if n == r.ID {
				t.Errorf("region %q lists itself", r.ID)
			}
			if !seen[n] {
				t.Errorf("region %q: unknown neighbour %q", r.ID, n)
			}
			if dup[n] {
				t.Errorf("region %q lists %q twice", r.ID, n)
			}
			dup[n] = true
		}
	}
	// Today's released clients all send us-west: that id must stay.
	if _, ok := RegionByID("us-west"); !ok {
		t.Fatal("us-west is missing")
	}
	if got := RegionLabel("us-west"); got != "NA West" {
		t.Errorf("us-west label = %q", got)
	}
	if got := RegionLabel("mars"); got != "" {
		t.Errorf("custom id label = %q, want empty", got)
	}
	if got := strings.Join(RegionIDs(), ","); got != "us-west,us-east,latam,sa,eu,me,af,sas,sea,asia,oce" {
		t.Errorf("RegionIDs = %s", got)
	}
}

func TestNearbyRegionsSymmetric(t *testing.T) {
	for _, a := range Regions {
		near := NearbyRegions(a.ID)
		for _, n := range a.Neighbours {
			if !contains(near, n) {
				t.Errorf("NearbyRegions(%s) misses its neighbour %s", a.ID, n)
			}
		}
		for _, b := range near {
			if b == a.ID {
				t.Errorf("NearbyRegions(%s) holds itself", a.ID)
			}
			if !contains(NearbyRegions(b), a.ID) {
				t.Errorf("NearbyRegions not symmetric: %s has %s but not the reverse", a.ID, b)
			}
		}
	}
	// The two one-sided edges of the table are closed.
	if !contains(NearbyRegions("us-east"), "sa") || !contains(NearbyRegions("sa"), "us-east") {
		t.Error("us-east and sa are not nearby both ways")
	}
	if !contains(NearbyRegions("us-west"), "asia") || !contains(NearbyRegions("asia"), "us-west") {
		t.Error("us-west and asia are not nearby both ways")
	}
	if got := strings.Join(NearbyRegions("us-west"), ","); got != "us-east,latam,asia,oce" {
		t.Errorf("NearbyRegions(us-west) = %s (table order)", got)
	}
	if NearbyRegions("mars") != nil || NearbyRegions("") != nil {
		t.Error("a custom region has nearby regions")
	}
}

func TestRegionKey(t *testing.T) {
	keys := map[string]string{}
	for _, r := range Regions {
		k := RegionKey(r.ID)
		if strings.Contains(k, "-") {
			t.Errorf("RegionKey(%s) = %s holds a hyphen", r.ID, k)
		}
		if prev, ok := keys[k]; ok {
			t.Errorf("RegionKey collision: %s and %s", prev, r.ID)
		}
		keys[k] = r.ID
	}
	if RegionKey("us-west") != "us_west" || RegionKey("eu") != "eu" {
		t.Error("RegionKey mapping")
	}
}

// The table is shared by every game built on this fork.
func TestRegionTableGameNeutral(t *testing.T) {
	data, err := os.ReadFile("regions.go")
	if err != nil {
		t.Fatal(err)
	}
	low := strings.ToLower(string(data))
	for _, name := range []string{"hdbz", "dbz", "dragon", "yata", "mugen", "hyper"} {
		if strings.Contains(low, name) {
			t.Errorf("regions.go names a game (%q)", name)
		}
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func TestNearbyByPreference(t *testing.T) {
	for _, r := range Regions {
		pref := NearbyByPreference(r.ID)
		near := NearbyRegions(r.ID)
		if len(pref) != len(near) {
			t.Errorf("NearbyByPreference(%s) = %v, NearbyRegions = %v", r.ID, pref, near)
		}
		for i, n := range r.Neighbours {
			if i >= len(pref) || pref[i] != n {
				t.Errorf("NearbyByPreference(%s) = %v: neighbour %d should be %s", r.ID, pref, i, n)
			}
		}
		for _, n := range near {
			if !contains(pref, n) {
				t.Errorf("NearbyByPreference(%s) misses %s", r.ID, n)
			}
		}
	}
	if got := strings.Join(NearbyByPreference("asia"), ","); got != "sea,oce,us-west" {
		t.Errorf("NearbyByPreference(asia) = %s", got)
	}
	if got := strings.Join(NearbyByPreference("us-east"), ","); got != "us-west,latam,eu,sa" {
		t.Errorf("NearbyByPreference(us-east) = %s", got)
	}
	if NearbyByPreference("custom") != nil {
		t.Error("a custom id has no nearby regions")
	}
}
