package ikemenmodules

// The ranked settings in Nakama's runtime.env are held to the limits
// ikemen-host puts on ranked_env (hostproto.RankedEnvMax), so a server whose
// runtime.env was written by hand, or by an older ikemen-host, cannot keep
// players' replays for years or fill its disk.

import (
	"fmt"
	"testing"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

const rankedEnvPrelude = `
ranked = require("ikemen_ranked")
local function ctx(env) return { env = env } end

-- Defaults.
check(ranked.claim_minutes(ctx({})) == 15, "claim default %s", tostring(ranked.claim_minutes(ctx({}))))
check(ranked.replay_days(ctx({})) == 30, "days default")
check(ranked.replay_max_bytes(ctx({})) == 16 * 1024 * 1024, "bytes default")
check(ranked.claim_minutes(nil) == 15, "nil context")

-- Values within the limits are kept.
check(ranked.claim_minutes(ctx({ IKEMEN_RANKED_CLAIM_MINUTES = "1440" })) == 1440, "claim at max")
check(ranked.replay_days(ctx({ IKEMEN_RANKED_REPLAY_DAYS = "7" })) == 7, "days 7")
check(ranked.replay_days(ctx({ IKEMEN_RANKED_REPLAY_DAYS = "0" })) == 0, "days 0")
check(ranked.replay_max_bytes(ctx({ IKEMEN_RANKED_REPLAY_MAX_BYTES = "1000" })) == 1000, "bytes 1000")

-- Values above them are held at the limit.
check(ranked.claim_minutes(ctx({ IKEMEN_RANKED_CLAIM_MINUTES = "1441" })) == ranked.MAX_CLAIM_MINUTES, "claim over")
check(ranked.claim_minutes(ctx({ IKEMEN_RANKED_CLAIM_MINUTES = "99999999" })) == 1440, "claim far over")
check(ranked.replay_days(ctx({ IKEMEN_RANKED_REPLAY_DAYS = "36500" })) == 365, "days over")
check(ranked.replay_max_bytes(ctx({ IKEMEN_RANKED_REPLAY_MAX_BYTES = "1099511627776" })) == 64 * 1024 * 1024, "bytes over")

-- Negative values are 0; text is the default.
check(ranked.claim_minutes(ctx({ IKEMEN_RANKED_CLAIM_MINUTES = "-5" })) == 0, "claim negative")
check(ranked.replay_days(ctx({ IKEMEN_RANKED_REPLAY_DAYS = "-1" })) == 0, "days negative")
check(ranked.replay_max_bytes(ctx({ IKEMEN_RANKED_REPLAY_MAX_BYTES = "-1" })) == 0, "bytes negative")
check(ranked.replay_days(ctx({ IKEMEN_RANKED_REPLAY_DAYS = "forever" })) == 30, "days text")
`

func TestRankedEnvLimits(t *testing.T) {
	h := newLuaHarness(t)
	h.run(t, rankedEnvPrelude)
	// The Lua limits are ikemen-host's.
	for name, key := range map[string]string{
		"MAX_CLAIM_MINUTES":    "IKEMEN_RANKED_CLAIM_MINUTES",
		"MAX_REPLAY_DAYS":      "IKEMEN_RANKED_REPLAY_DAYS",
		"MAX_REPLAY_MAX_BYTES": "IKEMEN_RANKED_REPLAY_MAX_BYTES",
	} {
		h.run(t, fmt.Sprintf(`check(ranked.%s == %d, "ranked.%s is %%s, ikemen-host's limit is %d", tostring(ranked.%s))`,
			name, hostproto.RankedEnvMax[key], name, hostproto.RankedEnvMax[key], name))
	}
}
