// Package caddy writes the Caddyfile of the servers on this machine and reads back what Caddy
// stored (spec §3.11, §5.4). The global options and the (nakama) snippet follow
// nakama/server-kit/caddy/Caddyfile; every value that comes from settings or the file system is
// checked (hosts) or quoted (paths) so nothing can add a directive or a placeholder.
package caddy

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

// ACME modes (store.HostConfig.Caddy.ACME).
const (
	ACMETLSALPN    = "tls-alpn"    // certificate through TLS-ALPN on the forwarded port 443
	ACMEDNSDuckDNS = "dns-duckdns" // alternate port: DNS-01 through the DuckDNS API (caddy-dns/duckdns build)
)

// TokenEnv is the environment variable that hands the DuckDNS token to Caddy on the
// alternate-port path. It never appears in the Caddyfile or on the command line.
const TokenEnv = "DUCKDNS_TOKEN"

// ErrBadValue is returned (wrapped) when a value cannot be written into a Caddyfile safely.
var ErrBadValue = errors.New("caddy: value not allowed in a Caddyfile")

// Quote returns s as a Caddyfile quoted token. Newlines, other control characters, '{' and
// '}' are refused, so a value can never open a block or a placeholder ({env.X}, {file.X}).
//
// Caddy's lexer unescapes only `\"` inside a quoted token and keeps every other backslash as
// it is (so Windows paths need no escaping). A double quote is therefore written as `\"`, and
// a backslash that would come right before a quote (or end the token) is refused: Caddy
// would read it as an escape.
func Quote(s string) (string, error) {
	for _, r := range s {
		if r == '{' || r == '}' || r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("%w: %q", ErrBadValue, s)
		}
	}
	if strings.HasSuffix(s, `\`) || strings.Contains(s, `\"`) {
		return "", fmt.Errorf("%w: a backslash before a quote: %q", ErrBadValue, s)
	}
	return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`, nil
}

// Site is one server's site.
type Site struct {
	ID        string // server id (comments and sorting)
	Host      string // public host name, must pass hostproto.ValidHost
	APIPort   int    // Nakama API port on 127.0.0.1
	PublicDir string // <root>/public/<id>, served at /.well-known/ikemen/
	// InboxPort, when not 0, is the host code join service on 127.0.0.1 that
	// /.well-known/ikemen/join/* goes to (only the site serving the creator's list).
	InboxPort int
}

// Options are the whole Caddyfile's inputs.
type Options struct {
	HTTPSPort  int    // the port Caddy listens on for HTTPS (8443)
	HTTPPort   int    // Caddy's HTTP port (8080, not forwarded)
	StorageDir string // <root>/caddy/data
	ACME       string // ACMETLSALPN or ACMEDNSDuckDNS
	Email      string // optional ACME account email
	// TestMode makes every site use Caddy's local CA (tls internal) instead of ACME.
	TestMode bool
	Sites    []Site
}

func checkPort(name string, p int) error {
	if p < 1 || p > 65535 {
		return fmt.Errorf("%w: %s port %d", ErrBadValue, name, p)
	}
	return nil
}

var emailOK = func(s string) bool {
	if len(s) > 254 || strings.Count(s, "@") != 1 {
		return false
	}
	for _, r := range s {
		if r <= ' ' || r >= 0x7f || strings.ContainsRune(`{}"\;#`, r) {
			return false
		}
	}
	return true
}

// Generate returns the Caddyfile for o. Sites are written in id order.
func Generate(o Options) ([]byte, error) {
	if err := checkPort("https", o.HTTPSPort); err != nil {
		return nil, err
	}
	if err := checkPort("http", o.HTTPPort); err != nil {
		return nil, err
	}
	if o.HTTPSPort == o.HTTPPort {
		return nil, fmt.Errorf("%w: the HTTP and HTTPS ports are the same", ErrBadValue)
	}
	switch o.ACME {
	case ACMETLSALPN, ACMEDNSDuckDNS:
	default:
		return nil, fmt.Errorf("%w: acme %q", ErrBadValue, o.ACME)
	}
	if o.Email != "" && !emailOK(o.Email) {
		return nil, fmt.Errorf("%w: email %q", ErrBadValue, o.Email)
	}
	storage, err := Quote(o.StorageDir)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(o.StorageDir) {
		return nil, fmt.Errorf("%w: storage folder must be absolute", ErrBadValue)
	}
	sites := append([]Site(nil), o.Sites...)
	sort.Slice(sites, func(i, j int) bool { return sites[i].ID < sites[j].ID })
	seen := map[string]bool{}
	var b strings.Builder
	b.WriteString(header)
	fmt.Fprintf(&b, "{\n\thttp_port %d\n\thttps_port %d\n\tadmin off\n\tstorage file_system %s\n", o.HTTPPort, o.HTTPSPort, storage)
	if o.Email != "" {
		fmt.Fprintf(&b, "\temail %s\n", o.Email)
	}
	b.WriteString(globalRest)
	b.WriteString(snippet)
	for _, s := range sites {
		if !hostproto.ValidServerID(s.ID) {
			return nil, fmt.Errorf("%w: server id %q", ErrBadValue, s.ID)
		}
		host := strings.ToLower(s.Host)
		if !hostproto.ValidHost(host) {
			return nil, fmt.Errorf("%w: host %q", ErrBadValue, s.Host)
		}
		if seen[host] {
			return nil, fmt.Errorf("%w: host %s is used by two servers", ErrBadValue, host)
		}
		seen[host] = true
		if err := checkPort("api", s.APIPort); err != nil {
			return nil, err
		}
		dir, err := Quote(s.PublicDir)
		if err != nil {
			return nil, err
		}
		if !filepath.IsAbs(s.PublicDir) {
			return nil, fmt.Errorf("%w: public folder must be absolute", ErrBadValue)
		}
		addr := host
		if o.ACME == ACMEDNSDuckDNS {
			addr = host + ":" + strconv.Itoa(o.HTTPSPort)
		}
		fmt.Fprintf(&b, "\n# Server %s\n%s {\n", s.ID, addr)
		switch {
		case o.TestMode:
			b.WriteString("\ttls internal\n")
		case o.ACME == ACMEDNSDuckDNS:
			fmt.Fprintf(&b, "\ttls {\n\t\tdns duckdns {env.%s}\n\t}\n", TokenEnv)
		}
		b.WriteString("\timport nakama\n")
		if s.InboxPort != 0 {
			if err := checkPort("inbox", s.InboxPort); err != nil {
				return nil, err
			}
			// Before the static files (Caddy also sorts handle blocks by path specificity).
			fmt.Fprintf(&b, "\thandle /.well-known/ikemen/join/* {\n\t\treverse_proxy 127.0.0.1:%d\n\t}\n", s.InboxPort)
		}
		fmt.Fprintf(&b, "\thandle_path /.well-known/ikemen/* {\n\t\troot * %s\n\t\theader Cache-Control \"max-age=300\"\n\t\tfile_server\n\t}\n\treverse_proxy 127.0.0.1:%d\n}\n", dir, s.APIPort)
	}
	return []byte(b.String()), nil
}

const header = `# Generated by ikemen-host each time Caddy starts: changes here are lost.
#
# Players' games connect to https://<public name>. The router forwards the public port to
# this computer's HTTPS port below, so Caddy runs without admin rights, and passes requests
# (and the game's WebSocket) to each server's Nakama, which listens on 127.0.0.1 only.
`

const globalRest = `	# The games use HTTPS only and the certificate check comes through the HTTPS port, so
	# nothing needs port 80.
	auto_https disable_redirects
	# ikemen-host never installs a CA into this computer's trust store.
	skip_install_trust
	cert_issuer acme {
		disable_http_challenge
	}
	# RSA keys: Let's Encrypt's RSA certificates chain to ISRG Root X1, which every player's
	# system trusts; its ECDSA ones need the newer ISRG Root X2.
	key_type rsa2048
	servers {
		# No HTTP/3: it would advertise UDP on the HTTPS port, which the router does not forward.
		protocols h1 h2
	}
}
`

// snippet is the (nakama) snippet of nakama/server-kit/caddy/Caddyfile, unchanged.
const snippet = `
# What every site does before passing a request on.
(nakama) {
	# Nakama's http_key lets a caller act as the server (the moderators'
	# RPCs). Only programs on this PC use it, and they call 127.0.0.1
	# directly, so refuse it from the internet even if it ever leaks. Nakama
	# reads it from the query string, parsed as leniently as {query.*} parses
	# it, and from Basic auth on RPC calls; the game signs in with Basic auth
	# on /v2/account and calls RPCs with its session (Bearer).
	@http_key expression ` + "`{query.http_key} != \"\"`" + `
	respond @http_key 403
	@rpc_basic {
		path /v2/rpc*
		header_regexp Authorization (?i)^\s*basic\s
	}
	respond @rpc_basic 403
}
`

// Cert describes a certificate Caddy obtained and stored.
type Cert struct {
	Path     string    // .../certificates/<issuer>/<host>/<host>.crt
	Issuer   string    // the issuer folder name (an ACME directory, or "local" for tls internal)
	IssuerCN string    // the issuing certificate's common name
	NotAfter time.Time // expiry
	// ACME is true when the certificate came from an ACME CA (Let's Encrypt or its staging),
	// which proves the CA reached this computer through the forwarded port. "local" (Caddy's
	// own CA, test mode) is not.
	ACME bool
}

// CertObtained looks for the certificate of host in Caddy's storage folder (dataDir =
// <root>/caddy/data): certificates/*/<host>/<host>.crt. ok is false when there is none yet.
// When several issuers hold one, the one that expires last is returned.
func CertObtained(dataDir, host string) (c Cert, ok bool, err error) {
	host = strings.ToLower(host)
	if !hostproto.ValidHost(host) {
		return Cert{}, false, fmt.Errorf("%w: host %q", ErrBadValue, host)
	}
	matches, err := filepath.Glob(filepath.Join(dataDir, "certificates", "*", host, host+".crt"))
	if err != nil {
		return Cert{}, false, err
	}
	for _, p := range matches {
		pem, err := os.ReadFile(p)
		if err != nil {
			return Cert{}, false, err
		}
		x, err := firstCert(pem)
		if err != nil {
			return Cert{}, false, fmt.Errorf("caddy: %s: %w", p, err)
		}
		issuer := filepath.Base(filepath.Dir(filepath.Dir(p)))
		cand := Cert{Path: p, Issuer: issuer, IssuerCN: x.Issuer.CommonName, NotAfter: x.NotAfter, ACME: issuer != "local"}
		if !ok || cand.NotAfter.After(c.NotAfter) {
			c, ok = cand, true
		}
	}
	return c, ok, nil
}

func firstCert(b []byte) (*x509.Certificate, error) {
	for {
		var blk *pem.Block
		blk, b = pem.Decode(b)
		if blk == nil {
			return nil, errors.New("no certificate")
		}
		if blk.Type == "CERTIFICATE" {
			return x509.ParseCertificate(blk.Bytes)
		}
	}
}

// LocalCARoot is where Caddy keeps the root certificate of its local CA (tls internal), which
// test clients trust.
func LocalCARoot(dataDir string) string {
	return filepath.Join(dataDir, "pki", "authorities", "local", "root.crt")
}

// Env returns the environment for the Caddy process: HOME and the XDG folders point into
// caddyDir (<root>/caddy) so Caddy writes nothing outside the data root. token is the DuckDNS
// token on the alternate-port path ("" otherwise). base is the inherited environment.
func Env(base []string, caddyDir, token string) []string {
	drop := map[string]bool{"HOME": true, "XDG_DATA_HOME": true, "XDG_CONFIG_HOME": true,
		"XDG_CACHE_HOME": true, "APPDATA": true, "LOCALAPPDATA": true, "USERPROFILE": true, TokenEnv: true}
	var env []string
	for _, kv := range base {
		k, _, _ := strings.Cut(kv, "=")
		if !drop[strings.ToUpper(k)] {
			env = append(env, kv)
		}
	}
	env = append(env,
		"HOME="+caddyDir,
		"XDG_DATA_HOME="+filepath.Join(caddyDir, "xdg-data"),
		"XDG_CONFIG_HOME="+filepath.Join(caddyDir, "xdg-config"),
		"XDG_CACHE_HOME="+filepath.Join(caddyDir, "xdg-cache"),
		"APPDATA="+filepath.Join(caddyDir, "appdata"),
		"LOCALAPPDATA="+filepath.Join(caddyDir, "appdata"),
		"USERPROFILE="+caddyDir,
	)
	if token != "" {
		env = append(env, TokenEnv+"="+token)
	}
	return env
}

// Args returns Caddy's command line for the Caddyfile at path.
func Args(path string) []string {
	return []string{"run", "--config", path, "--adapter", "caddyfile"}
}
