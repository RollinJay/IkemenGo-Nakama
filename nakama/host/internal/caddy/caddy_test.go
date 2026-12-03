package caddy

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"flag"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("%s differs from the golden file (run with -update to see):\n%s", name, got)
	}
}

func sites() []Site {
	return []Site{
		{ID: "mygame-sa", Host: "mygame-sa.example.org", APIPort: 7360, PublicDir: "/data/ikemen-host/public/mygame-sa", InboxPort: 7381},
		{ID: "mygame-us-west", Host: "Play.Example.org", APIPort: 7350, PublicDir: `/data/ikemen host/public/my "game"`},
	}
}

func TestGenerateGolden(t *testing.T) {
	cases := []struct {
		name string
		o    Options
	}{
		{"tls-alpn.Caddyfile", Options{HTTPSPort: 8443, HTTPPort: 8080, StorageDir: "/data/ikemen-host/caddy/data",
			ACME: ACMETLSALPN, Email: "admin@example.org", Sites: sites()}},
		{"dns-duckdns.Caddyfile", Options{HTTPSPort: 8444, HTTPPort: 8081, StorageDir: "/data/ikemen-host/caddy/data",
			ACME: ACMEDNSDuckDNS, Sites: sites()[:1]}},
		{"test-mode.Caddyfile", Options{HTTPSPort: 18443, HTTPPort: 18080, StorageDir: "/data/ikemen-host/caddy/data",
			ACME: ACMEDNSDuckDNS, TestMode: true, Sites: []Site{{ID: "creator", Host: "creator.ikemen.test", APIPort: 17350,
				PublicDir: "/data/Jöß 測試/ikemen-host/public/creator", InboxPort: 17381}}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if !filepath.IsAbs(c.o.StorageDir) {
				t.Skip("POSIX paths in the golden cases")
			}
			b, err := Generate(c.o)
			if err != nil {
				t.Fatal(err)
			}
			golden(t, c.name, b)
			// Secrets never go into the file: the DuckDNS token is a runtime placeholder.
			if c.o.ACME == ACMEDNSDuckDNS && !c.o.TestMode && !strings.Contains(string(b), "{env.DUCKDNS_TOKEN}") {
				t.Error("the DNS-01 site does not read the token from the environment")
			}
			// No child gets a log file: Caddy logs to stderr (no log/output directive).
			if strings.Contains(string(b), "output file") || strings.Contains(string(b), "\tlog") {
				t.Error("the Caddyfile gives Caddy a log file")
			}
		})
	}
}

func TestQuote(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"/data/ikemen-host/public/x", `"/data/ikemen-host/public/x"`, true},
		{`C:\Users\me\ikemen-host`, `"C:\Users\me\ikemen-host"`, true},
		{`a "quoted" name`, `"a \"quoted\" name"`, true},
		{"with space and # hash", `"with space and # hash"`, true},
		{"{env.SECRET}", "", false},
		{"a}b", "", false},
		{"a{b", "", false},
		{"line\nbreak", "", false},
		{"carriage\rreturn", "", false},
		{"tab\there", "", false},
		{"nul\x00", "", false},
		{"del\x7f", "", false},
		{`ends with \`, "", false},
		{`back\"quote`, "", false},
	}
	for _, c := range cases {
		got, err := Quote(c.in)
		if c.ok != (err == nil) {
			t.Errorf("Quote(%q): err %v, want ok=%v", c.in, err, c.ok)
			continue
		}
		if err != nil && !errors.Is(err, ErrBadValue) {
			t.Errorf("Quote(%q): %v is not ErrBadValue", c.in, err)
		}
		if got != c.want {
			t.Errorf("Quote(%q) = %s, want %s", c.in, got, c.want)
		}
	}
}

// abs makes a POSIX test path absolute on this OS (a drive letter on Windows).
func abs(p string) string {
	if runtime.GOOS == "windows" {
		return `C:` + filepath.FromSlash(p)
	}
	return p
}

func TestGenerateRefuses(t *testing.T) {
	base := func() Options {
		return Options{HTTPSPort: 8443, HTTPPort: 8080, StorageDir: abs("/data/caddy/data"), ACME: ACMETLSALPN,
			Sites: []Site{{ID: "a", Host: "a.example.org", APIPort: 7350, PublicDir: abs("/data/public/a")}}}
	}
	cases := []struct {
		name string
		mod  func(*Options)
	}{
		{"host with a brace", func(o *Options) { o.Sites[0].Host = "a.example.org {" }},
		{"host with a newline", func(o *Options) { o.Sites[0].Host = "a.example.org\nimport x" }},
		{"host with a space", func(o *Options) { o.Sites[0].Host = "a.example.org b.example.org" }},
		{"host with a port", func(o *Options) { o.Sites[0].Host = "a.example.org:443" }},
		{"bad server id", func(o *Options) { o.Sites[0].ID = "A B" }},
		{"public dir placeholder", func(o *Options) { o.Sites[0].PublicDir = "/data/{env.X}" }},
		{"public dir newline", func(o *Options) { o.Sites[0].PublicDir = "/data/x\n}" }},
		{"relative public dir", func(o *Options) { o.Sites[0].PublicDir = "public/a" }},
		{"storage placeholder", func(o *Options) { o.StorageDir = "/data/{file./etc/passwd}" }},
		{"same host twice", func(o *Options) {
			o.Sites = append(o.Sites, Site{ID: "b", Host: "A.example.org", APIPort: 7360, PublicDir: abs("/data/public/b")})
		}},
		{"bad acme", func(o *Options) { o.ACME = "http-01" }},
		{"bad email", func(o *Options) { o.Email = "x@y}\n" }},
		{"bad port", func(o *Options) { o.HTTPSPort = 0 }},
		{"same ports", func(o *Options) { o.HTTPPort = o.HTTPSPort }},
		{"bad api port", func(o *Options) { o.Sites[0].APIPort = 70000 }},
	}
	if _, err := Generate(base()); err != nil {
		t.Fatalf("base options: %v", err)
	}
	for _, c := range cases {
		o := base()
		c.mod(&o)
		if _, err := Generate(o); !errors.Is(err, ErrBadValue) {
			t.Errorf("%s: got %v, want ErrBadValue", c.name, err)
		}
	}
}

func writeCert(t *testing.T, path, issuerCN string, notAfter time.Time) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: issuerCN},
		NotBefore: notAfter.Add(-90 * 24 * time.Hour), NotAfter: notAfter}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCertObtained(t *testing.T) {
	data := t.TempDir()
	host := "play.example.org"
	if _, ok, err := CertObtained(data, host); ok || err != nil {
		t.Fatalf("empty storage: ok=%v err=%v", ok, err)
	}
	soon := time.Now().Add(30 * 24 * time.Hour).Truncate(time.Second).UTC()
	later := soon.Add(30 * 24 * time.Hour)
	writeCert(t, filepath.Join(data, "certificates", "local", host, host+".crt"), "Caddy Local Authority", soon)
	c, ok, err := CertObtained(data, host)
	if err != nil || !ok || c.ACME || c.Issuer != "local" || !c.NotAfter.Equal(soon) {
		t.Fatalf("local certificate: %+v ok=%v err=%v", c, ok, err)
	}
	writeCert(t, filepath.Join(data, "certificates", "acme-v02.api.letsencrypt.org-directory", host, host+".crt"), "R11", later)
	c, ok, err = CertObtained(data, strings.ToUpper(host))
	if err != nil || !ok || !c.ACME || c.IssuerCN != "R11" || !c.NotAfter.Equal(later) {
		t.Fatalf("ACME certificate: %+v ok=%v err=%v", c, ok, err)
	}
	if _, _, err := CertObtained(data, "../etc"); !errors.Is(err, ErrBadValue) {
		t.Errorf("a path as host: %v", err)
	}
	other := "other.example.org"
	if err := os.MkdirAll(filepath.Join(data, "certificates", "local", other), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "certificates", "local", other, other+".crt"), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := CertObtained(data, other); err == nil {
		t.Error("a broken certificate file was accepted")
	}
}

func TestEnv(t *testing.T) {
	base := []string{"PATH=/usr/bin", "HOME=/home/someone", "XDG_DATA_HOME=/x", "DUCKDNS_TOKEN=old", "LANG=C"}
	dir := abs("/data/caddy")
	env := Env(base, dir, "tok-123")
	joined := "\n" + strings.Join(env, "\n") + "\n"
	for _, want := range []string{"\nPATH=/usr/bin\n", "\nLANG=C\n", "\nHOME=" + dir + "\n", "\nXDG_DATA_HOME=" + filepath.Join(dir, "xdg-data") + "\n",
		"\nXDG_CONFIG_HOME=" + filepath.Join(dir, "xdg-config") + "\n", "\nDUCKDNS_TOKEN=tok-123\n"} {
		if !strings.Contains(joined, want) {
			t.Errorf("env lacks %q: %v", strings.TrimSpace(want), env)
		}
	}
	for _, bad := range []string{"/home/someone", "DUCKDNS_TOKEN=old", "XDG_DATA_HOME=/x\n"} {
		if strings.Contains(joined, bad) {
			t.Errorf("env keeps %q", bad)
		}
	}
	if strings.Contains(strings.Join(Env(base, dir, ""), "\n"), "DUCKDNS_TOKEN") {
		t.Error("a token variable without a token")
	}
	if args := strings.Join(Args("/data/caddy/Caddyfile"), " "); args != "run --config /data/caddy/Caddyfile --adapter caddyfile" {
		t.Errorf("args: %s", args)
	}
}
