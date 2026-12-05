package api

import (
	"regexp"
	"strings"
	"testing"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// The host app's region choices come from the shared table, in Go and in the web UI.
func TestRegionsFromTable(t *testing.T) {
	if len(Regions) != len(hostproto.Regions) {
		t.Fatalf("api.Regions has %d regions, the table %d", len(Regions), len(hostproto.Regions))
	}
	for _, r := range hostproto.Regions {
		if Regions[r.ID] != r.Label {
			t.Errorf("api.Regions[%s] = %q, want %q", r.ID, Regions[r.ID], r.Label)
		}
	}
	src := webJS(t)["steps.js"]
	block := regexp.MustCompile(`(?s)export const REGIONS = \[(.*?)\];`).FindStringSubmatch(src)
	if block == nil {
		t.Fatal("steps.js: REGIONS not found")
	}
	var got []string
	for _, m := range regexp.MustCompile(`\['([^']*)', '([^']*)'\]`).FindAllStringSubmatch(block[1], -1) {
		got = append(got, m[1]+"="+m[2])
	}
	var want []string
	for _, r := range hostproto.Regions {
		want = append(want, r.ID+"="+r.Label)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("steps.js REGIONS = %v\nwant (hostproto.Regions order) %v", got, want)
	}
}
