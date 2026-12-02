package hostproto

import (
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var (
	gameIDRe     = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
	buildRe      = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	regionIDRe   = regexp.MustCompile(`^[a-z0-9-]{1,16}$`)
	serverIDRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	inviteIDRe   = regexp.MustCompile(`^(?:inv|hc)_[a-z0-9]{1,32}$`) // hc_: minted for a host code
	listIDRe     = regexp.MustCompile(`^lst_[a-z0-9]{1,32}$`)
	versionRe    = regexp.MustCompile(`^[0-9]{1,4}\.[0-9]{1,4}\.[0-9]{1,4}$`)
	appVersionRe = regexp.MustCompile(`^[0-9A-Za-z.+-]{1,32}$`)
	digestRe     = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	hexSHA256Re  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	commitRe     = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
	repoRe       = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,100}/[A-Za-z0-9_.-]{1,100}$`)
	envDigitsRe  = regexp.MustCompile(`^[0-9]{1,10}$`) // nakamarun refuses more (spec §3.11)
	// replyKeyRe is the server key rule for replies (§3.4); list entries
	// accept any key an existing server may already use (entryKeyRe).
	replyKeyRe = regexp.MustCompile(`^[A-Za-z0-9]{16,64}$`)
	entryKeyRe = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]{1,128}$`)
	labelRe    = regexp.MustCompile(`^[A-Za-z0-9-]{1,63}$`)
)

// ValidGameID tells whether s is a game id: ^[a-z0-9_]{1,32}$.
func ValidGameID(s string) bool { return gameIDRe.MatchString(s) }

// ValidBuild tells whether s is a build string: ^[A-Za-z0-9._-]{1,64}$.
func ValidBuild(s string) bool { return buildRe.MatchString(s) }

// ValidRegionID tells whether s is a region id: ^[a-z0-9-]{1,16}$.
func ValidRegionID(s string) bool { return regionIDRe.MatchString(s) }

// ValidServerID tells whether s is a server id: ^[a-z0-9][a-z0-9-]{0,31}$.
func ValidServerID(s string) bool { return serverIDRe.MatchString(s) }

// ValidHost tells whether s is a DNS host name fit to be written into
// configuration files: at most 253 characters, at least two labels of
// letters, digits and inner hyphens (1 to 63 each), not an IP literal and
// not ending in an all-numeric label.
func ValidHost(s string) bool {
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return false
	}
	labels := strings.Split(s, ".")
	if len(labels) < 2 {
		return false
	}
	for _, l := range labels {
		if !labelRe.MatchString(l) || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
	}
	last := labels[len(labels)-1]
	if strings.Trim(last, "0123456789") == "" {
		return false
	}
	return true
}

// validText checks a short text shown to players and people (§3.4):
// printable ASCII (0x20-0x7E, which also rules out control and bidi
// characters and is what game fonts draw), min to max characters, no
// leading or trailing space and no two spaces in a row.
func validText(field, s string, min, max int) error {
	if len(s) < min || len(s) > max {
		return fmt.Errorf("%s: %d characters (%d to %d)", field, len(s), min, max)
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return fmt.Errorf("%s: only printable ASCII characters are allowed", field)
		}
	}
	if s != strings.TrimSpace(s) {
		return fmt.Errorf("%s: leading or trailing space", field)
	}
	if strings.Contains(s, "  ") {
		return fmt.Errorf("%s: two spaces in a row", field)
	}
	return nil
}

// validPort tells whether port is 443 or in 1024-65535.
func validPort(port int) bool {
	return port == 443 || (port >= 1024 && port <= 65535)
}

// UnusualPort tells whether a valid public port is other than 443 (the
// UI flags these).
func UnusualPort(port int) bool { return port != 443 }

// validHTTPSURL checks the static rules of URLs named by invites, lists
// and settings (the dial-time address rules are safehttp's): https, a
// host passing ValidHost, port 443 or 1024-65535, no user info and no
// fragment.
func validHTTPSURL(field, s string) error {
	if len(s) > 2048 {
		return fmt.Errorf("%s: URL longer than 2048 characters", field)
	}
	u, err := url.Parse(s)
	if err != nil {
		return fmt.Errorf("%s: not a URL", field)
	}
	if u.Scheme != "https" {
		return fmt.Errorf("%s: must be an https URL", field)
	}
	if u.Opaque != "" || u.User != nil || u.Fragment != "" || strings.Contains(s, "#") {
		return fmt.Errorf("%s: user info, fragments and opaque URLs are not allowed", field)
	}
	if !ValidHost(u.Hostname()) {
		return fmt.Errorf("%s: the host must be a DNS name", field)
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || !validPort(n) {
			return fmt.Errorf("%s: port must be 443 or 1024-65535", field)
		}
	}
	return nil
}

// validURLs checks a list of min to max distinct https URLs.
func validURLs(field string, urls []string, min, max int) error {
	if len(urls) < min || len(urls) > max {
		return fmt.Errorf("%s: %d URLs (%d to %d)", field, len(urls), min, max)
	}
	seen := map[string]bool{}
	for i, u := range urls {
		if err := validHTTPSURL(fmt.Sprintf("%s[%d]", field, i), u); err != nil {
			return err
		}
		if seen[u] {
			return fmt.Errorf("%s: %s listed twice", field, u)
		}
		seen[u] = true
	}
	return nil
}

// validKeys checks a list of min to max distinct public keys.
func validKeys(field string, keys []string, min, max int) error {
	if len(keys) < min || len(keys) > max {
		return fmt.Errorf("%s: %d keys (%d to %d)", field, len(keys), min, max)
	}
	if _, err := ParsePublicKeys(keys); err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	return nil
}

// validHostPort checks a STUN server "host:port": a DNS name or an IP
// address and a port 1-65535.
func validHostPort(field, s string) error {
	host, port, ok := strings.Cut(s, ":")
	if strings.HasPrefix(s, "[") {
		end := strings.Index(s, "]:")
		if end < 0 {
			return fmt.Errorf("%s: %q is not host:port", field, s)
		}
		host, port, ok = s[1:end], s[end+2:], true
		if a, err := netip.ParseAddr(host); err != nil || !a.Is6() {
			return fmt.Errorf("%s: %q is not host:port", field, s)
		}
	} else if !ok || strings.Contains(port, ":") {
		return fmt.Errorf("%s: %q is not host:port", field, s)
	} else if _, err := netip.ParseAddr(host); err != nil && !ValidHost(host) {
		return fmt.Errorf("%s: %q is not host:port", field, s)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
		return fmt.Errorf("%s: %q has no valid port", field, s)
	}
	return nil
}

// checkV checks a payload's v: 1 is the only version this package knows.
func checkV(what string, v int) error {
	switch {
	case v == 1:
		return nil
	case v > 1:
		return fmt.Errorf("%s: v %d is newer than this program knows (1); update it", what, v)
	}
	return fmt.Errorf("%s: v must be 1, not %d", what, v)
}
