package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ikemen-engine/Ikemen-GO/nakama/hostproto"
)

const defaultNakamaRequestTTL = 10 * time.Second

type NakamaConfig struct {
	Host      string
	Port      int
	ServerKey string
	UseTLS    bool
	Status    bool
	DeviceID  string
	Username  string
	Game      string
	GameBuild string
	Region    string
	// RegionLabel is the region's name from the server profile, "" when it
	// gives none (Status then uses the region table's).
	RegionLabel string
	RequestTTL  time.Duration
	// DeviceIDScope chooses the device id when DeviceID is empty
	// (nakamaDeviceIDFor): "" or "install" is the install's id, "server" one
	// derived for Host and Port; any other value is refused.
	DeviceIDScope string
}

// NakamaSession mirrors /v2/account/authenticate/* responses: only created,
// token and refresh_token are sent; identity and expiry live in the JWT claims.
type NakamaSession struct {
	Token        string `json:"token"`
	RefreshToken string `json:"refresh_token"`
	Created      bool   `json:"created"`
	Expires      int64  `json:"-"`
	Username     string `json:"-"`
	UserID       string `json:"-"`
}

// parseClaims fills UserID/Username/Expires from the session JWT payload.
func (s *NakamaSession) parseClaims() error {
	parts := strings.Split(s.Token, ".")
	if len(parts) != 3 {
		return errors.New("nakama session token is not a JWT")
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return fmt.Errorf("decode nakama session claims: %w", err)
	}
	var claims struct {
		UID string `json:"uid"`
		USN string `json:"usn"`
		Exp int64  `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return fmt.Errorf("decode nakama session claims: %w", err)
	}
	s.UserID, s.Username, s.Expires = claims.UID, claims.USN, claims.Exp
	return nil
}

// nakamaInt64 accepts both JSON numbers and strings: Nakama's JSON socket
// protocol (protojson) encodes int64 fields such as op_code as strings.
type nakamaInt64 int64

func (v *nakamaInt64) UnmarshalJSON(b []byte) error {
	text := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if text == "" || text == "null" {
		*v = 0
		return nil
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return err
	}
	*v = nakamaInt64(n)
	return nil
}

type NakamaMatchUser struct {
	Presence struct {
		UserID    string `json:"user_id"`
		SessionID string `json:"session_id"`
		Username  string `json:"username"`
		Node      string `json:"node"`
	} `json:"presence"`
	StringProperties  map[string]string  `json:"string_properties"`
	NumericProperties map[string]float64 `json:"numeric_properties"`
	// Properties merges both maps (the shape Lua and the runtime use).
	Properties map[string]any `json:"-"`
}

func (u *NakamaMatchUser) mergeProperties() {
	u.Properties = make(map[string]any, len(u.StringProperties)+len(u.NumericProperties))
	for k, v := range u.StringProperties {
		u.Properties[k] = v
	}
	for k, v := range u.NumericProperties {
		u.Properties[k] = v
	}
}

type NakamaMatchmakerMatched struct {
	Ticket  string            `json:"ticket"`
	Token   string            `json:"token"`
	MatchID string            `json:"match_id"`
	Users   []NakamaMatchUser `json:"users"`
	Self    NakamaMatchUser   `json:"self"`
}

// SessionMode is the mode of the session the matchmaker made: the first
// ticket's mode, except that two ranked tickets that differ in mode, game,
// build, set length or ranked generation (ranked_gen, which only a server
// with ikemen_match_rules.lua sets) get an unranked session, as the server decides
// (nakama/modules/ikemen_matchmaker.lua, matchmaker_matched). Such a pair
// can meet when the server checks only one ticket's query against the other
// (Nakama's matchmaker.rev_precision, false by default).
func (m *NakamaMatchmakerMatched) SessionMode() string {
	if m == nil || len(m.Users) == 0 {
		return "unranked"
	}
	prop := func(u NakamaMatchUser, key string) string {
		switch v := u.Properties[key].(type) {
		case nil:
			return ""
		case string:
			return v
		default:
			return fmt.Sprint(v)
		}
	}
	mode := prop(m.Users[0], "mode")
	if mode == "" {
		mode = "unranked"
	}
	if mode != "ranked" {
		return mode
	}
	if len(m.Users) != 2 {
		return "unranked"
	}
	for _, key := range []string{"mode", "game", "build", "ranked_best_of", "ranked_gen"} {
		if prop(m.Users[0], key) != prop(m.Users[1], key) {
			return "unranked"
		}
	}
	return "ranked"
}

// NakamaPairing records who this client plays in the current Nakama match and
// which side hosts the netplay session. Both peers must reach the same answer:
// matchmaker pairings use the matched users' order, which Nakama sends
// identically to every player, and lobby pairings name player1 as host.
type NakamaPairing struct {
	MatchID    string
	PeerUserID string
	Host       bool
	// Rules are a quick match's rules, from the two matched tickets
	// (quickMatchRulesOf): nil for a ranked session and a lobby pairing.
	Rules *NetplayMatchRules
	// PeerRank holds the rank_* properties the server wrote into the other
	// player's ranked ticket (rank_name, rank_level, rank_label,
	// rank_title, rank_tier, rank_step; nakama/modules/ikemen_matchmaker.lua)
	// for the screen that shows the opponent once found: nil when the
	// ticket has none (an unranked search, a lobby pairing, an older
	// server).
	PeerRank map[string]any
	// TestAI: the test AI levels the server wrote for the host and the
	// guest (-1: not a tester; netplay_testai.go), from the matched tickets
	// or the lobby's pairing. nil when neither is a tester (or the server
	// predates test AI).
	TestAI *[2]int
}

// testAILevels returns the pairing's test AI levels (host, guest; -1: not a
// tester).
func (p *NakamaPairing) testAILevels() [2]int {
	if p == nil || p.TestAI == nil {
		return [2]int{-1, -1}
	}
	return *p.TestAI
}

// selfTestAI and peerTestAI: the level the server wrote for this player and
// for the other one (-1: not a tester).
func (p *NakamaPairing) selfTestAI() int {
	v := p.testAILevels()
	if p != nil && p.Host {
		return v[0]
	}
	return v[1]
}

func (p *NakamaPairing) peerTestAI() int {
	v := p.testAILevels()
	if p != nil && p.Host {
		return v[1]
	}
	return v[0]
}

type NakamaMatchData struct {
	MatchID  string `json:"match_id"`
	Presence struct {
		UserID    string `json:"user_id"`
		SessionID string `json:"session_id"`
		Username  string `json:"username"`
	} `json:"presence"`
	OpCode     nakamaInt64 `json:"op_code"`
	Data       string      `json:"data"`
	Reliable   bool        `json:"reliable"`
	BinaryData []byte      `json:"-"`
}

type NakamaMatchmakerRequest struct {
	Mode                       string
	Elo                        int
	EloRange                   int
	Game                       string
	GameBuild                  string
	Region                     string
	MinCount                   int
	MaxCount                   int
	RankedBestOf               int
	RankedSwitchSides          bool
	RankedWinnerKeepsSelection bool
	// QuickMatchRules are the player's casual rules for an unranked search
	// (netplay_quickmatch.go); a rule not set is Any. Ranked tickets carry
	// the server's rules instead.
	QuickMatchRules NetplayMatchRules
	// RankedScope is whom a ranked search may be paired with: "near"
	// (players near this player's level, the server's window) or "open"
	// (any ranked player). Empty sends none: the server then uses EloRange,
	// as for an older game (nakama/modules/ikemen_matchmaker.lua).
	RankedScope string
	// RegionSearch is the player's REGION choice: "open" searches
	// worldwide from the start; anything else ("" or "priority") is MY
	// REGION FIRST (nakama_search.go).
	RegionSearch string
}

// normalizeRankedScope is scope as a ticket carries it: "open", "near", or
// "" (none) for anything else.
func normalizeRankedScope(scope string) string {
	switch strings.ToLower(strings.TrimSpace(scope)) {
	case "open":
		return "open"
	case "near":
		return "near"
	}
	return ""
}

type NakamaLobbyConfig struct {
	Name       string         `json:"name"`
	Game       string         `json:"game"`
	GameBuild  string         `json:"build"`
	Format     string         `json:"format"`
	Rules      map[string]any `json:"rules"`
	MaxPlayers int            `json:"max_players"`
	MaxGames   int            `json:"max_games,omitempty"`
	// Settings are the lobby settings (see nakama/README.md). Fields left
	// out take the lobby's defaults; Name, Format, MaxGames, MaxPlayers
	// (size) and Rules["rounds"] fill in settings that are not given here.
	Settings map[string]any `json:"settings,omitempty"`
}

type NakamaResultRequest struct {
	MatchID    string `json:"match_id"`
	OpponentID string `json:"opponent_id"`
	Game       string `json:"game"`
	Result     int    `json:"result"`
	ReplayHash string `json:"replay_hash,omitempty"`
}

// NakamaRankedClaim is a player's claim of a ranked set's winner
// (ikemen_submit_result): MatchID is the ranked session's match id, Set the
// set's number in the session (1 for the first) and Winner the winner's user
// id. The server rates a set once both players' claims agree.
type NakamaRankedClaim struct {
	MatchID string `json:"match_id"`
	Set     int    `json:"set"`
	Winner  string `json:"winner"`
}

// NakamaNotification is a notification the server sent (Nakama's realtime
// "notifications" message). Content is its content decoded (Nakama sends it
// as JSON text), with numbers as json.Number so that large ones stay exact;
// nil when the text is not a JSON object, which ContentText then holds. The
// ranked notifications are ikemen_ranked_settled and ikemen_ranked_disputed
// (nakama/README.md, Levels).
type NakamaNotification struct {
	ID          string         `json:"id"`
	Subject     string         `json:"subject"`
	ContentText string         `json:"content"`
	Content     map[string]any `json:"-"`
	Code        nakamaInt64    `json:"code"`
	SenderID    string         `json:"sender_id"`
	CreateTime  string         `json:"create_time"`
	Persistent  bool           `json:"persistent"`
}

// parseNakamaNotifications reads the body of a realtime "notifications"
// message: {"notifications": [...]}.
func parseNakamaNotifications(body json.RawMessage) ([]NakamaNotification, error) {
	var p struct {
		Notifications []NakamaNotification `json:"notifications"`
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("decode nakama notifications: %w", err)
	}
	for i := range p.Notifications {
		nt := &p.Notifications[i]
		if nt.ContentText == "" {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(nt.ContentText))
		dec.UseNumber()
		var content map[string]any
		if dec.Decode(&content) == nil {
			nt.Content = content
		}
	}
	return p.Notifications, nil
}

// luaPayload is the notification as the "notification" event's payload:
// id, subject, code, content (the decoded table, or the text when it is not
// a JSON object), sender_id, create_time and persistent.
func (nt NakamaNotification) luaPayload() map[string]any {
	var content any = nt.ContentText
	if nt.Content != nil {
		content = nt.Content
	}
	return map[string]any{
		"id":          nt.ID,
		"subject":     nt.Subject,
		"code":        int64(nt.Code),
		"content":     content,
		"sender_id":   nt.SenderID,
		"create_time": nt.CreateTime,
		"persistent":  nt.Persistent,
	}
}

// Replay streams kept: the streams of a Turns match (one per character
// change) that a spectator plays one after another, and those before them.
const nakamaReplayHistory = 16

const (
	nakamaReplayHeaderOp    uint32 = 0x494B_5210
	nakamaReplayChunkOp     uint32 = 0x494B_5211
	nakamaReplayEndOp       uint32 = 0x494B_5212
	nakamaReplayResetOp     uint32 = 0x494B_5213
	nakamaSignalOp          uint32 = 0x494B_5347
	nakamaLobbyPairingOp    uint32 = 0x494B_4C10
	nakamaLobbyResultOp     uint32 = 0x494B_4C11
	nakamaRematchChoiceOp   uint32 = 0x494B_5243
	nakamaRematchDecisionOp uint32 = 0x494B_5244
	nakamaRelayOp           uint32 = 0x494B_524C
)

type NakamaEvent struct {
	Type           string
	Matchmaker     *NakamaMatchmakerMatched
	MatchData      *NakamaMatchData
	MatchID        string
	MatchToken     string
	Ticket         string
	ChannelID      string
	ChannelMessage map[string]any
	Payload        any
	Error          error
	Raw            map[string]json.RawMessage
}

type NakamaClient struct {
	mu          sync.Mutex
	cfg         NakamaConfig
	session     *NakamaSession
	conn        net.Conn
	reader      *bufio.Reader
	writeMu     sync.Mutex
	writeQueue  chan []byte
	closed      chan struct{}
	closeOne    sync.Once
	cid         atomic.Uint64
	ticket      string
	matchID     string
	stunServers []string
	p2p         *NakamaP2P
	replay      *NakamaReplayBuffer
	lobbySeq    int64
	// pendingSignal holds a peer signal that arrived before StartP2P.
	pendingSignal   *P2PSignal
	pendingSignalAt time.Time
	// The relays P2P sessions fall back to (nakama_relay.go): by the cid of
	// the request joining one until the server answers, then by match id.
	// relayServer holds the id of every server relay this client asked to
	// join, whose messages are the relays' alone.
	relayMu      sync.Mutex
	relayByCID   map[string]*nakamaRelay
	relayByMatch map[string]*nakamaRelay
	relayGivenUp map[string]string // cid -> relay name of joins given up on
	relayServer  map[string]struct{}
	refreshMu    sync.Mutex
	pairing      *NakamaPairing
	lastError    string
	// connection: wired, wifi, mobile or "" (nakama_netkind.go).
	connection    string
	displayName   string // the online name as last read or set (nakama_account.go)
	replayPublish NakamaReplayPublish
	// Segment number of the last stream published (nextReplaySegment).
	replaySegment int32
	// The latest replay streams received, oldest first (n.replay is the last).
	replayHistory []*NakamaReplayBuffer
	// The session the matchmaker made last: its match id (filled in when
	// joined, when the matchmaker sent a token) and its mode.
	matchmadeID   string
	matchmadeMode string
	lobbyClientState
	// p2pStream: a netplay session's stream was opened on the P2P path
	// (OpenP2PStream); losing the server's connection then keeps the path
	// and the match (connectionLost).
	p2pStream bool
	// watchP2P runs the direct watch links of lobby matches: as a match's
	// host, to the members who watch it; as a member, to the host of the
	// match it watches (nakama_watch_p2p.go). It has its own lock.
	watchP2P *nakamaWatchP2P

	// The region search running (nakama_search.go), the adds it gave up on
	// (their tickets are removed once the server answers), the cids whose
	// replies are dropped, the server's region rules for this connection,
	// and the timer, clock and RPC it uses (fakes in tests).
	search      *nakamaSearch
	strayAdds   map[string]bool
	quietCIDs   map[string]bool
	regionRules *regionRules
	searchAfter func(time.Duration, func()) searchTimer
	searchNow   func() time.Time
	searchGo    func(func())
	regionRPC   func(context.Context) ([]byte, error)

	eventMu sync.RWMutex
	eventFn func(NakamaEvent)
}

func NewNakamaClient(cfg NakamaConfig) *NakamaClient {
	if cfg.Port == 0 {
		cfg.Port = 7350
	}
	if cfg.RequestTTL <= 0 {
		cfg.RequestTTL = 10 * time.Second
	}
	n := &NakamaClient{cfg: cfg, closed: make(chan struct{})}
	n.watchP2P = newNakamaWatchP2P(n)
	return n
}

// SetRegion changes the region of a connected client: another region of
// the same server (the same account). The next search uses it.
func (n *NakamaClient) SetRegion(region, label string) {
	n.mu.Lock()
	n.cfg.Region, n.cfg.RegionLabel = region, label
	n.mu.Unlock()
}

// hostPort is the server the client connects to.
func (n *NakamaClient) hostPort() (string, int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.cfg.Host, n.cfg.Port
}

// regionLabelOf is a region's name: label when given, else the region
// table's, else the id.
func regionLabelOf(region, label string) string {
	if label != "" {
		return label
	}
	if l := hostproto.RegionLabel(region); l != "" {
		return l
	}
	return region
}

func (n *NakamaClient) SetSTUNServers(servers []string) {
	n.mu.Lock()
	n.stunServers = append([]string(nil), servers...)
	n.mu.Unlock()
}

func (n *NakamaClient) SetEventHandler(fn func(NakamaEvent)) {
	n.eventMu.Lock()
	n.eventFn = fn
	n.eventMu.Unlock()
}

func (n *NakamaClient) emit(ev NakamaEvent) {
	if ev.Error != nil && (ev.Type == "error" || ev.Type == "p2p_error") {
		n.mu.Lock()
		n.lastError = ev.Error.Error()
		n.mu.Unlock()
	}
	n.eventMu.RLock()
	fn := n.eventFn
	n.eventMu.RUnlock()
	if fn != nil {
		fn(ev)
	}
}

func (n *NakamaClient) Session() *NakamaSession {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.session == nil {
		return nil
	}
	copy := *n.session
	return &copy
}

func (n *NakamaClient) IsConnected() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.conn != nil
}

func (n *NakamaClient) endpoint(scheme string) string {
	// JoinHostPort puts an IPv6 address (a server the player added) in
	// brackets.
	return scheme + "://" + net.JoinHostPort(n.cfg.Host, strconv.Itoa(n.cfg.Port))
}

func (n *NakamaClient) Authenticate(ctx context.Context) error {
	if strings.TrimSpace(n.cfg.ServerKey) == "" {
		return errors.New("nakama server key is empty")
	}
	if strings.TrimSpace(n.cfg.DeviceID) == "" {
		id, err := nakamaDeviceIDFor(NakamaServerProfile{Host: n.cfg.Host, Port: n.cfg.Port, DeviceIDScope: n.cfg.DeviceIDScope})
		if err != nil {
			return err
		}
		n.cfg.DeviceID = id
	}
	// The profile's username names a new account (Nakama reads it from the
	// query string; an existing account keeps its name). Usernames are
	// unique: when the name is taken, the account gets a generated one.
	status, respBody, err := n.authenticateDevice(ctx, n.cfg.Username)
	if err == nil && status == http.StatusConflict && n.cfg.Username != "" {
		status, respBody, err = n.authenticateDevice(ctx, "")
	}
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return nakamaHTTPError("authentication", status, respBody)
	}
	var session NakamaSession
	if err := json.Unmarshal(respBody, &session); err != nil {
		return fmt.Errorf("decode nakama session: %w", err)
	}
	if session.Token == "" {
		return errors.New("nakama authentication returned an empty session token")
	}
	if err := session.parseClaims(); err != nil {
		return err
	}
	n.mu.Lock()
	n.session = &session
	n.mu.Unlock()
	return nil
}

func (n *NakamaClient) authenticateDevice(ctx context.Context, username string) (int, []byte, error) {
	body, err := json.Marshal(map[string]string{"id": n.cfg.DeviceID})
	if err != nil {
		return 0, nil, err
	}
	params := url.Values{}
	params.Set("create", "true")
	if username != "" {
		params.Set("username", username)
	}
	ctx, cancel := context.WithTimeout(ctx, n.cfg.RequestTTL)
	defer cancel()
	scheme := "http"
	if n.cfg.UseTLS {
		scheme = "https"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		n.endpoint(scheme)+"/v2/account/authenticate/device?"+params.Encode(),
		strings.NewReader(string(body)))
	if err != nil {
		return 0, nil, err
	}
	req.SetBasicAuth(n.cfg.ServerKey, "")
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("nakama authentication request: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, respBody, nil
}

func (n *NakamaClient) Connect(ctx context.Context) error {
	if n.cfg.Host == "" {
		return errors.New("nakama host is empty")
	}
	if n.Session() == nil {
		if err := n.Authenticate(ctx); err != nil {
			return err
		}
	}
	if n.IsConnected() {
		return nil
	}

	addr := net.JoinHostPort(n.cfg.Host, strconv.Itoa(n.cfg.Port))
	dialer := &net.Dialer{Timeout: n.cfg.RequestTTL}
	var conn net.Conn
	var err error
	switch {
	case nakamaTestNet != nil:
		// Builds with -tags nakamatest only: test host names and test CA.
		conn, err = nakamaTestNet.dialTLS(ctx, addr, n.cfg.Host, n.cfg.UseTLS)
	case n.cfg.UseTLS:
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: n.cfg.Host, MinVersion: tls.VersionTLS12})
	default:
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("nakama socket dial: %w", err)
	}

	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		conn.Close()
		return fmt.Errorf("generate websocket key: %w", err)
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	scheme := "ws"
	if n.cfg.UseTLS {
		scheme = "wss"
	}
	q := url.Values{}
	q.Set("format", "json")
	q.Set("status", strconv.FormatBool(n.cfg.Status))
	q.Set("token", n.Session().Token)
	reqURL := fmt.Sprintf("%s://%s/ws?%s", scheme, addr, q.Encode())
	req, err := http.NewRequest(http.MethodGet, reqURL, nil)
	if err != nil {
		conn.Close()
		return err
	}
	req.Host = addr
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Sec-WebSocket-Key", key)
	req.Header.Set("Sec-WebSocket-Version", "13")
	if err := req.Write(conn); err != nil {
		conn.Close()
		return fmt.Errorf("websocket handshake write: %w", err)
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, req)
	if err != nil {
		conn.Close()
		return fmt.Errorf("websocket handshake response: %w", err)
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		resp.Body.Close()
		conn.Close()
		return fmt.Errorf("nakama websocket handshake failed: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	expected := websocketAccept(key)
	if !strings.EqualFold(resp.Header.Get("Sec-WebSocket-Accept"), expected) {
		conn.Close()
		return errors.New("nakama websocket handshake returned an invalid Sec-WebSocket-Accept")
	}
	resp.Body.Close()

	n.mu.Lock()
	n.conn = conn
	n.reader = reader
	n.regionRules = nil
	n.closed = make(chan struct{})
	n.writeQueue = make(chan []byte, 1024)
	n.closeOne = sync.Once{}
	n.mu.Unlock()

	n.mu.Lock()
	closed := n.closed
	queue := n.writeQueue
	n.mu.Unlock()
	go n.writeLoop(conn, closed, queue)
	go n.readLoop(conn, reader, closed)
	// Wired, Wi-Fi or mobile: the interface this connection leaves from.
	go n.detectConnectionType(conn.LocalAddr())
	return nil
}

func websocketAccept(key string) string {
	h := sha1.New()
	_, _ = h.Write([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

// Disconnect closes the realtime connection, the P2P path and the match.
func (n *NakamaClient) Disconnect() {
	n.disconnect(false)
}

// disconnect closes the realtime connection. With keepSession, a P2P path
// that a netplay session runs on is kept (connectionLost), and so is the
// match: the two games of the session decide on the match id in step
// (start.f_startOnlineP2P, the transport of a rollback match), so a game
// that alone lost its connection must see the one the other game sees. The
// session's end leaves the match (LeaveMatch).
func (n *NakamaClient) disconnect(keepSession bool) {
	n.mu.Lock()
	keep := keepSession && n.p2p != nil && n.p2pStream
	var p *NakamaP2P
	if !keep {
		p = n.p2p
		n.p2p = nil
		n.p2pStream = false
	}
	conn := n.conn
	closed := n.closed
	n.conn = nil
	n.reader = nil
	n.ticket = ""
	n.endSearchLocked()
	n.regionRules = nil
	if !keep {
		n.matchID = ""
	}
	replays := append([]*NakamaReplayBuffer(nil), n.replayHistory...)
	if n.replay != nil && len(replays) == 0 {
		replays = append(replays, n.replay)
	}
	n.mu.Unlock()
	// The server leaves the relayed matches with the connection; a session
	// on the relay then ends when the peer falls silent (p2pMux.keepalive).
	n.dropRelays(errors.New("the connection to the server ended"))
	if p != nil {
		p.Close()
	}
	// Watch links go with the connection: without it, the lobby that tells
	// who hosts and who watches is gone. A kept match keeps what the host
	// kept of its stream, for the links after a reconnect.
	n.watchP2P.closeAll(keep)
	if keep {
		log.Printf("Nakama: the connection to the server ended; the netplay session's P2P path and match are kept")
	}
	for _, replay := range replays {
		replay.Reset("client_disconnected")
	}
	if closed != nil {
		n.closeOne.Do(func() { close(closed) })
	}
	if conn != nil {
		// What the simulated network still holds of this connection goes
		// out before the close frame (netsim.go).
		netsimWSLink(netsimDirOut).drain()
		n.writeMu.Lock()
		_ = writeWebSocketFrame(conn, 0x8, nil)
		n.writeMu.Unlock()
		_ = conn.Close()
	}
}

// roomServers returns the STUN servers for a direct session: on a friends'
// room's server the room's alone, so that its players never learn each
// other's address on the internet.
func (n *NakamaClient) roomServers(servers []string) []string {
	n.mu.Lock()
	own := append([]string(nil), n.stunServers...)
	n.mu.Unlock()
	if st := currentRoom.state(); st.port != 0 {
		if host, port := n.hostPort(); host == "127.0.0.1" && port == st.port {
			return []string{st.stunServer()}
		}
	}
	for _, list := range [][]string{own, servers} {
		if s, ok := roomSTUNServer(list); ok {
			return []string{s}
		}
	}
	return servers
}

func (n *NakamaClient) StartP2P(localPort int, stunServers []string) error {
	n.mu.Lock()
	matchID := n.matchID
	if len(stunServers) == 0 {
		stunServers = append([]string(nil), n.stunServers...)
	}
	n.mu.Unlock()
	stunServers = n.roomServers(stunServers)
	if matchID == "" {
		return errors.New("cannot start P2P before joining a Nakama match")
	}
	n.StopP2P()
	publish := func(signal P2PSignal) error { return n.PublishSignal(signal) }
	p, err := newNakamaP2PFor(stunServers, matchID, localPort, publish)
	if err != nil && localPort != 0 {
		// The port only matters for players who forward it; another instance
		// on the same machine may already hold it.
		log.Printf("Nakama P2P could not bind UDP port %d (%v); using an ephemeral port", localPort, err)
		p, err = newNakamaP2PFor(stunServers, matchID, 0, publish)
	}
	if err != nil {
		return err
	}
	p.SetRelay(n)
	selfID := ""
	if session := n.Session(); session != nil {
		selfID = session.UserID
	}
	n.mu.Lock()
	peerID := ""
	if n.pairing != nil && (n.pairing.MatchID == "" || n.pairing.MatchID == matchID) {
		peerID = n.pairing.PeerUserID
	}
	p.SetPeer(selfID, peerID)
	n.p2p = p
	pending := n.pendingSignal
	if pending != nil && time.Since(n.pendingSignalAt) > 15*time.Second {
		pending = nil // stale: belongs to an earlier handshake
	}
	n.pendingSignal = nil
	n.mu.Unlock()
	if pending != nil {
		_ = p.HandleSignal(*pending)
	}
	go func() {
		if err := p.Start(context.Background(), stunServers); err != nil {
			n.emit(NakamaEvent{Type: "p2p_error", Error: err})
			return
		}
		n.emit(NakamaEvent{Type: "p2p_candidates", MatchID: matchID})
		if err := p.Wait(context.Background()); err != nil {
			n.emit(NakamaEvent{Type: "p2p_error", Error: err})
			return
		}
		n.emit(NakamaEvent{Type: "p2p_connected", MatchID: matchID})
		n.reportLink(p, matchID)
	}()
	return nil
}

func (n *NakamaClient) StopP2P() {
	n.mu.Lock()
	p := n.p2p
	n.p2p = nil
	n.p2pStream = false
	n.mu.Unlock()
	if p != nil {
		p.Close()
	}
}

func (n *NakamaClient) P2P() *NakamaP2P {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.p2p
}

// P2PReady reports whether the current Nakama P2P socket has completed its
// candidate exchange and UDP hole-punch handshake.
func (n *NakamaClient) P2PReady() bool {
	n.mu.Lock()
	p := n.p2p
	n.mu.Unlock()
	if p == nil {
		return false
	}
	select {
	case <-p.ready:
		return true
	default:
		return false
	}
}

// OpenP2PStream opens the netplay session stream over the P2P socket.
func (n *NakamaClient) OpenP2PStream() (net.Conn, error) {
	p := n.P2P()
	if p == nil {
		return nil, errors.New("nakama p2p connection is not started")
	}
	stream, err := p.OpenStream()
	if err == nil {
		n.mu.Lock()
		if n.p2p == p {
			n.p2pStream = true
		}
		n.mu.Unlock()
	}
	return stream, err
}

// P2PGameplayConn returns a new GGPO channel on the P2P socket and the peer
// address. The socket stays with the Nakama client; GGPO only closes its
// channel when the match ends.
func (n *NakamaClient) P2PGameplayConn() (net.PacketConn, *net.UDPAddr, error) {
	p := n.P2P()
	if p == nil {
		return nil, nil, errors.New("nakama p2p connection is not started")
	}
	return p.OpenGameplay()
}

// SetPairing records the peer and host role for a pairing made outside the
// matchmaker, such as a lobby pairing. matchID "" applies to the current match.
// The test AI levels of the pairing are the lobby's (its current pairing's
// player1_test_ai and player2_test_ai; player 1 hosts), from the newest
// lobby state of that match (SetPairingTestAI gives them from the state the
// scripts paired from).
func (n *NakamaClient) SetPairing(matchID, peerUserID string, host bool) {
	n.mu.Lock()
	n.pairing = &NakamaPairing{MatchID: matchID, PeerUserID: peerUserID, Host: host}
	if n.lobbyState != nil && n.lobbyStateMatch == matchID {
		n.pairing.TestAI = lobbyPairTestAI(n.lobbyState, peerUserID, host)
	}
	n.mu.Unlock()
}

// SetPairingTestAI sets the test AI levels of the current pairing (host,
// guest; -1: not a tester) to those of the lobby state the scripts made the
// pairing from, so that both games read the same values: the levels the
// lobby kept when the match started.
func (n *NakamaClient) SetPairingTestAI(levels [2]int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.pairing == nil {
		return
	}
	if levels[0] < 0 && levels[1] < 0 {
		n.pairing.TestAI = nil
		return
	}
	n.pairing.TestAI = &levels
}

// lobbyPairTestAI reads the test AI levels of a lobby state's current
// pairing (player 1 hosts) when the pairing is this one (the peer is the
// other player), nil when neither is a tester.
func lobbyPairTestAI(state map[string]any, peerUserID string, host bool) *[2]int {
	current, ok := state["current"].(map[string]any)
	if !ok {
		return nil
	}
	peerKey := "player1"
	if host {
		peerKey = "player2"
	}
	if peer, _ := current[peerKey].(string); peer == "" || peer != peerUserID {
		return nil
	}
	levels := [2]int{testAILevelOf(current["player1_test_ai"]), testAILevelOf(current["player2_test_ai"])}
	if levels[0] < 0 && levels[1] < 0 {
		return nil
	}
	return &levels
}

// testAILevelOf reads a test AI level the server wrote (a number, or a
// string in a ticket): 0 to 8, or -1.
func testAILevelOf(v any) int {
	switch x := v.(type) {
	case float64:
		if x == float64(int(x)) && x >= 0 && x <= testAIMaxLevel {
			return int(x)
		}
	case string:
		if n, err := strconv.Atoi(x); err == nil && n >= 0 && n <= testAIMaxLevel {
			return n
		}
	}
	return -1
}

// ticketTestAI is the test_ai level the server wrote into a matched user's
// ticket, or -1.
func ticketTestAI(u NakamaMatchUser) int {
	if v, ok := u.StringProperties["test_ai"]; ok {
		return testAILevelOf(v)
	}
	if u.Properties != nil {
		return testAILevelOf(u.Properties["test_ai"])
	}
	return -1
}

// Pairing returns the pairing for the current match, if one is known.
func (n *NakamaClient) Pairing() (NakamaPairing, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.pairing == nil || (n.pairing.MatchID != "" && n.pairing.MatchID != n.matchID) {
		return NakamaPairing{}, false
	}
	return *n.pairing, true
}

// NakamaStatus is a snapshot for UI polling.
type NakamaStatus struct {
	Connected   bool
	Matchmaking bool
	MatchID     string
	P2P         string
	Pairing     *NakamaPairing
	LastError   string
	// RTT is the last measured round trip to the server (see Ping); zero
	// until one has completed.
	RTT    time.Duration
	Region string
	// RegionLabel is the region's name: the profile's, else the region
	// table's (hostproto.RegionLabel), else the id.
	RegionLabel string
	// Game and GameBuild identify this client's content; lobbies of other
	// content refuse to let it join.
	Game      string
	GameBuild string
	// Connection is wired, wifi, mobile or "" (unknown).
	Connection string
	// P2PRTT is the round trip to the paired player over the P2P path; zero
	// until measured.
	P2PRTT time.Duration
	// P2PStage is the handshake's latest step ("direct", "extras" or
	// "relay", see NakamaP2P.punchLoop) and P2PRoute the path the session
	// runs over once connected ("direct", "ipv6" or "relay"). P2PError says
	// why the handshake failed, when known: "old_peer" (the other player's
	// game is an older version).
	P2PStage string
	P2PRoute string
	P2PError string
	// Slow is why this player's matches have more delay (NakamaP2P.SlowCause,
	// or the room's reason), "" when nothing on their side makes it so.
	Slow string
	// WatchLinks is the number of lobby members this client, as the host
	// of a match, sends the match's stream to directly (nakama_watch_p2p.go).
	WatchLinks int
	// SearchStage is the region stage a search is in ("own", "near",
	// "world"), "" without a region search or on a server without region
	// priority; SearchForced is the server runner's rule when it overrides
	// the player's choice ("only": every search worldwide; "off": the
	// player chose OPEN, which runs as MY REGION FIRST), else ""
	// (nakama_search.go). Under "off" SearchStage is no wider than the
	// server's clock allows.
	SearchStage  string
	SearchForced string
}

func (n *NakamaClient) Status() NakamaStatus {
	st := NakamaStatus{Connected: n.IsConnected(), P2P: "none"}
	n.mu.Lock()
	st.Matchmaking = n.ticket != "" || n.search != nil
	st.SearchStage, st.SearchForced = n.searchStatusLocked()
	st.MatchID = n.matchID
	st.LastError = n.lastError
	st.RTT = n.rtt
	st.Region = n.cfg.Region
	st.RegionLabel = regionLabelOf(n.cfg.Region, n.cfg.RegionLabel)
	st.Game = n.cfg.Game
	st.GameBuild = n.cfg.GameBuild
	st.Connection = n.connection
	p := n.p2p
	n.mu.Unlock()
	if pairing, ok := n.Pairing(); ok {
		st.Pairing = &pairing
	}
	if p != nil {
		st.P2P = p.State()
		st.P2PStage = p.Stage()
		st.P2PRoute = p.Route()
		st.Slow = p.SlowCause()
		if p.OldPeer() {
			st.P2PError = "old_peer"
		}
		if rtt, samples := p.RTT(); samples > 0 {
			st.P2PRTT = rtt
		}
	}
	if room := currentRoom.state(); room.InUse && room.Slow != "" {
		st.Slow = room.Slow
	}
	st.WatchLinks = n.watchP2P.HostLinks()
	return st
}

// ClearLastError forgets the last reported error, so a new attempt starts clean.
func (n *NakamaClient) ClearLastError() {
	n.mu.Lock()
	n.lastError = ""
	n.mu.Unlock()
}

// matchmakerPairing derives the pairing from a matchmaker result. Nakama sends
// the same user order to both players, so the first user hosts on both sides.
// Session ids are compared, not user ids, so one account on two clients works.
func matchmakerPairing(m *NakamaMatchmakerMatched) *NakamaPairing {
	if m == nil || len(m.Users) != 2 || m.Self.Presence.SessionID == "" {
		return nil
	}
	selfSession := m.Self.Presence.SessionID
	pairing := &NakamaPairing{MatchID: m.MatchID, Host: m.Users[0].Presence.SessionID == selfSession, Rules: quickMatchRulesOf(m)}
	for _, u := range m.Users {
		if u.Presence.SessionID != selfSession {
			pairing.PeerUserID = u.Presence.UserID
			pairing.PeerRank = rankProperties(u)
		}
	}
	// Test AI (netplay_testai.go): the first user hosts. Only the server's
	// matched hook, which makes the session match, checks the tickets'
	// test_ai values (nakama/modules/ikemen_matchmaker.lua); a match with
	// only a token was made without it (a ticket the hook refused, or one
	// that went around it), so its values are not read. A game that asked
	// for test AI then finds its claim is not the server's and refuses.
	if m.MatchID == "" {
		return pairing
	}
	if levels := [2]int{ticketTestAI(m.Users[0]), ticketTestAI(m.Users[1])}; levels[0] >= 0 || levels[1] >= 0 {
		pairing.TestAI = &levels
	}
	return pairing
}

// rankProperties returns the rank_* properties of a matched user's ticket,
// or nil when it has none.
func rankProperties(u NakamaMatchUser) map[string]any {
	var out map[string]any
	props := u.Properties
	if props == nil {
		u.mergeProperties()
		props = u.Properties
	}
	for k, v := range props {
		if strings.HasPrefix(k, "rank_") {
			if out == nil {
				out = map[string]any{}
			}
			out[k] = v
		}
	}
	return out
}

// ReplayBuffer returns the buffer of the latest replay stream received.
func (n *NakamaClient) ReplayBuffer() *NakamaReplayBuffer {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.replay == nil {
		n.replay = NewNakamaReplayBuffer()
	}
	return n.replay
}

// WatchReplayBuffer returns the stream a spectator starts from: the first
// stream of the match that the latest stream received belongs to (a Turns
// match publishes one stream per character change, and a member who starts
// watching late receives the earlier ones afterwards). Until that stream is
// here, it returns an empty buffer (no header).
func (n *NakamaClient) WatchReplayBuffer() *NakamaReplayBuffer {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.replay == nil {
		return NewNakamaReplayBuffer()
	}
	target := n.replay
	for {
		header := target.Header()
		if header == nil || header.Segment <= 0 {
			return target
		}
		prev := n.replaySegmentLocked(header.MatchInfo, header.Segment-1)
		if prev == nil {
			return NewNakamaReplayBuffer()
		}
		target = prev
	}
}

// replayBufferFor returns the buffer of the stream with the given id (the
// latest buffer for data without an id), or nil when its header has not
// arrived.
func (n *NakamaClient) replayBufferFor(stream string) *NakamaReplayBuffer {
	n.mu.Lock()
	defer n.mu.Unlock()
	if stream == "" {
		return n.replay
	}
	return n.replayStreamLocked(stream)
}

func (n *NakamaClient) replayStreamLocked(stream string) *NakamaReplayBuffer {
	for i := len(n.replayHistory) - 1; i >= 0; i-- {
		if n.replayHistory[i].Stream() == stream {
			return n.replayHistory[i]
		}
	}
	return nil
}

// replaySegmentLocked finds the stream numbered segment of the match that
// info describes.
func (n *NakamaClient) replaySegmentLocked(info json.RawMessage, segment int32) *NakamaReplayBuffer {
	for i := len(n.replayHistory) - 1; i >= 0; i-- {
		header := n.replayHistory[i].Header()
		if header != nil && header.Segment == segment && bytes.Equal(header.MatchInfo, info) {
			return n.replayHistory[i]
		}
	}
	return nil
}

// applyReplayHeader starts a new buffer for a new stream, so a spectator still
// playing an earlier stream keeps its own buffer. A header of a stream already
// buffered (a late watcher's catch-up repeats it) changes nothing.
func (n *NakamaClient) applyReplayHeader(header ReplayStreamHeader) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if header.Stream != "" && n.replayStreamLocked(header.Stream) != nil {
		return
	}
	buffer := NewNakamaReplayBuffer()
	buffer.ApplyHeader(header)
	n.replay = buffer
	n.replayHistory = append(n.replayHistory, buffer)
	if len(n.replayHistory) > nakamaReplayHistory {
		n.replayHistory = n.replayHistory[len(n.replayHistory)-nakamaReplayHistory:]
	}
}

// NextReplayBuffer returns the stream that follows prev in its match (the
// next character of a Turns match), or nil when it has not arrived.
func (n *NakamaClient) NextReplayBuffer(prev *NakamaReplayBuffer) *NakamaReplayBuffer {
	header := prev.Header()
	if header == nil {
		return nil
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.replaySegmentLocked(header.MatchInfo, header.Segment+1)
}

// nextReplaySegment numbers the stream that a rollback session publishes
// within its match: 0 in the match's first round, then one more for each
// further session of the same match (Turns character changes).
func (n *NakamaClient) nextReplaySegment(roundNo int32) int32 {
	n.mu.Lock()
	defer n.mu.Unlock()
	if roundNo <= 1 {
		n.replaySegment = 0
	} else {
		n.replaySegment++
	}
	return n.replaySegment
}

func (n *NakamaClient) nextCID() string {
	return fmt.Sprintf("ikemen-%d-%d", time.Now().UnixNano(), n.cid.Add(1))
}

func (n *NakamaClient) sendEnvelope(field string, payload any) error {
	return n.sendEnvelopeCID(n.nextCID(), field, payload)
}

func (n *NakamaClient) sendEnvelopeCID(cid, field string, payload any) error {
	n.mu.Lock()
	conn := n.conn
	n.mu.Unlock()
	if conn == nil {
		return errors.New("nakama socket is not connected")
	}
	env := map[string]any{
		"cid": cid,
		field: payload,
	}
	body, err := json.Marshal(env)
	if err != nil {
		return err
	}
	n.mu.Lock()
	queue := n.writeQueue
	closed := n.closed
	n.mu.Unlock()
	if queue == nil {
		return errors.New("nakama socket output queue is not initialized")
	}
	select {
	case queue <- body:
		return nil
	case <-closed:
		return io.ErrClosedPipe
	default:
		return errors.New("nakama socket output queue is full")
	}
}

func (n *NakamaClient) CurrentMatchID() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.matchID
}

func (n *NakamaClient) LeaveMatch() error {
	n.mu.Lock()
	matchID := n.matchID
	n.mu.Unlock()
	if matchID == "" {
		return nil
	}
	// Without a connection (it was lost while a netplay session kept the
	// match, connectionLost), the server has already taken the player out
	// of the match: only this client's state is left.
	if n.IsConnected() {
		if err := n.sendEnvelope("match_leave", map[string]any{"match_id": matchID}); err != nil {
			return err
		}
	}
	n.mu.Lock()
	n.matchID = ""
	if n.pairing != nil && (n.pairing.MatchID == "" || n.pairing.MatchID == matchID) {
		n.pairing = nil
	}
	n.resetLobbyLocked()
	n.clearReplaysLocked()
	n.mu.Unlock()
	n.watchP2P.closeAll(false)
	return nil
}

// clearReplaysLocked forgets the replay streams received: they belong to the
// Nakama match being left. Stream data from one lobby never serves another
// (both number their matches from 1), and a member who leaves and rejoins
// asks the lobby for the whole stream again.
func (n *NakamaClient) clearReplaysLocked() {
	for _, b := range n.replayHistory {
		b.Reset("match_left")
	}
	if n.replay != nil && len(n.replayHistory) == 0 {
		n.replay.Reset("match_left")
	}
	n.replayHistory = nil
	n.replay = nil
}

// Matchmake starts a matchmaker search. A search of a player with a region
// and without test AI runs the region stages (nakama_search.go): its first
// ticket goes out at once, and later ones replace it as the stages widen.
// Any other is one ticket, as before.
func (n *NakamaClient) Matchmake(req NakamaMatchmakerRequest) error {
	add, req, err := n.matchmakerAdd(req)
	if err != nil {
		return err
	}
	if req.Region == "" || testAITicketRequest() != "" {
		return n.sendEnvelope("matchmaker_add", add)
	}
	return n.startSearch(req, add)
}

// matchmakerAdd is the matchmaker_add payload of req, and req with its
// defaults filled in.
func (n *NakamaClient) matchmakerAdd(req NakamaMatchmakerRequest) (map[string]any, NakamaMatchmakerRequest, error) {
	if req.MinCount <= 0 {
		req.MinCount = 2
	}
	if req.MaxCount <= 0 {
		req.MaxCount = 2
	}
	if req.Game == "" {
		req.Game = n.cfg.Game
	}
	if req.GameBuild == "" {
		req.GameBuild = n.cfg.GameBuild
	}
	if req.Region == "" {
		req.Region = n.cfg.Region
	}
	if req.Mode == "" {
		req.Mode = "unranked"
	}
	// Test AI (netplay_testai.go) is never used in ranked play.
	testAI := testAITicketRequest()
	if testAI != "" && req.Mode == "ranked" {
		return nil, req, errTestAIRanked
	}
	bestOf := normalizeRankedBestOf(req.RankedBestOf)
	stringsProps := map[string]string{
		"game":                          req.Game,
		"build":                         req.GameBuild,
		"mode":                          req.Mode,
		"region":                        req.Region,
		"ranked_best_of":                strconv.Itoa(bestOf),
		"ranked_switch_sides":           strconv.FormatBool(req.RankedSwitchSides),
		"ranked_winner_keeps_selection": strconv.FormatBool(req.RankedWinnerKeepsSelection),
	}
	numericProps := map[string]float64{
		"elo":       float64(req.Elo),
		"elo_range": float64(req.EloRange),
	}
	queryParts := make([]string, 0, 4)
	for key, value := range stringsProps {
		if value != "" {
			queryParts = append(queryParts, "+properties."+key+":"+value)
		}
	}
	sort.Strings(queryParts)
	// This game applies the server's ranked match rules (netplay_rules.go).
	// Not in the query: a server with ikemen_match_rules.lua pairs ranked
	// tickets by it (ranked_gen), an older one ignores it.
	stringsProps["ranked_client"] = rankedClientGeneration
	if scope := normalizeRankedScope(req.RankedScope); req.Mode == "ranked" && scope != "" {
		// The matching scope; not in the query (the server's hook makes the
		// Elo window from it). elo_range stays as it is: an older server,
		// which ignores elo_scope, uses it.
		stringsProps["elo_scope"] = scope
	}
	if req.Mode != "ranked" {
		// The player's quick match rules (netplay_quickmatch.go); qm_client
		// says this game plays by them, and is in the query only of a
		// ticket with rules, which qm_rules marks (a server with
		// ikemen_matchmaker.lua keeps older games away from it).
		stringsProps["qm_client"] = quickMatchClientVersion
		props, query := quickMatchTicket(req.QuickMatchRules)
		for key, value := range props {
			numericProps[key] = value
		}
		if len(props) > 0 {
			stringsProps["qm_rules"] = quickMatchClientVersion
		}
		queryParts = append(queryParts, query...)
	}
	if testAI != "" {
		// Asks the server for test AI; the server writes test_ai and
		// test_pool for an account it allows and refuses the ticket
		// otherwise (nakama/modules/ikemen_test_ai.lua). Not in the query.
		stringsProps["test_ai_req"] = testAI
	}
	return map[string]any{
		"query":              strings.Join(queryParts, " "),
		"min_count":          req.MinCount,
		"max_count":          req.MaxCount,
		"count_multiple":     1,
		"string_properties":  stringsProps,
		"numeric_properties": numericProps,
	}, req, nil
}

func (n *NakamaClient) CancelMatchmaking() error {
	// A region search removes its live ticket, and the one it is adding
	// once the server answers (nakama_search.go).
	if n.cancelSearch() {
		return nil
	}
	n.mu.Lock()
	ticket := n.ticket
	n.mu.Unlock()
	if ticket == "" {
		return nil
	}
	if err := n.sendEnvelope("matchmaker_remove", map[string]any{"ticket": ticket}); err != nil {
		return err
	}
	// Nakama answers a matchmaker_remove with an empty envelope, not with
	// the matchmaker_remove the reader clears the ticket on. Kept, the ticket
	// was removed again by every later cancel (online.f_leave runs one before
	// each search), and the server's "Matchmaker ticket not found" arrived
	// during the next search, which then stopped at once.
	n.mu.Lock()
	if n.ticket == ticket {
		n.ticket = ""
	}
	n.mu.Unlock()
	return nil
}

func (n *NakamaClient) JoinMatch(matchID, token string) error {
	return n.JoinMatchWithMetadata(matchID, token, nil)
}

func (n *NakamaClient) JoinMatchWithMetadata(matchID, token string, metadata map[string]string) error {
	if matchID == "" && token == "" {
		return errors.New("nakama match id or token is required")
	}
	metadataCopy := make(map[string]string, len(metadata)+2)
	for key, value := range metadata {
		metadataCopy[key] = value
	}
	n.mu.Lock()
	if metadataCopy["game"] == "" {
		metadataCopy["game"] = n.cfg.Game
	}
	if metadataCopy["build"] == "" {
		metadataCopy["build"] = n.cfg.GameBuild
	}
	n.mu.Unlock()
	// Test AI (netplay_testai.go): the lobby checks the account.
	if testAI := testAITicketRequest(); testAI != "" {
		metadataCopy["test_ai"] = testAI
	} else {
		delete(metadataCopy, "test_ai")
	}
	payload := map[string]any{}
	if token != "" {
		payload["token"] = token
	} else {
		payload["match_id"] = matchID
	}
	if len(metadataCopy) > 0 {
		payload["metadata"] = metadataCopy
	}
	return n.sendEnvelope("match_join", payload)
}

func (n *NakamaClient) SendMatchData(opCode uint32, data []byte, reliable bool) error {
	n.mu.Lock()
	matchID := n.matchID
	n.mu.Unlock()
	if matchID == "" {
		return errors.New("nakama match is not joined")
	}
	return n.sendEnvelope("match_data_send", map[string]any{
		"match_id": matchID,
		"op_code":  opCode,
		"data":     data,
		"reliable": reliable,
	})
}

func (n *NakamaClient) ReportLobbyResult(winnerID, loserID string) error {
	winnerID = strings.TrimSpace(winnerID)
	loserID = strings.TrimSpace(loserID)
	if winnerID == "" || loserID == "" || winnerID == loserID {
		return errors.New("lobby result requires distinct winner and loser user ids")
	}
	n.mu.Lock()
	seq := n.lobbySeq
	n.mu.Unlock()
	body, err := json.Marshal(map[string]any{
		"kind":   "match_result",
		"winner": winnerID,
		"loser":  loserID,
		"seq":    seq,
	})
	if err != nil {
		return err
	}
	return n.SendMatchData(nakamaLobbyResultOp, body, true)
}

func (n *NakamaClient) JoinChat(target string, channelType int, persistence, hidden bool) error {
	if channelType <= 0 {
		channelType = 1
	}
	return n.sendEnvelope("channel_join", map[string]any{
		"target":      target,
		"type":        channelType,
		"persistence": persistence,
		"hidden":      hidden,
	})
}

func (n *NakamaClient) SendChat(channelID string, content map[string]string) error {
	if channelID == "" {
		return errors.New("nakama chat channel id is empty")
	}
	encoded, err := json.Marshal(content)
	if err != nil {
		return err
	}
	return n.sendEnvelope("channel_message_send", map[string]any{
		"channel_id": channelID,
		"content":    string(encoded),
	})
}

// freshSession refreshes the bearer token shortly before it expires. Nakama's
// default session.token_expiry_sec is 60, so HTTP calls made later in a play
// session (lobby creation, result submission, match listing) need this.
func (n *NakamaClient) freshSession(ctx context.Context) (*NakamaSession, error) {
	n.refreshMu.Lock()
	defer n.refreshMu.Unlock()
	session := n.Session()
	if session == nil {
		return nil, errors.New("nakama session is not established")
	}
	if session.Expires == 0 || time.Now().Add(30*time.Second).Unix() < session.Expires {
		return session, nil
	}
	body, _ := json.Marshal(map[string]string{"token": session.RefreshToken})
	scheme := "http"
	if n.cfg.UseTLS {
		scheme = "https"
	}
	ctx, cancel := context.WithTimeout(ctx, n.cfg.RequestTTL)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.endpoint(scheme)+"/v2/account/session/refresh", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(n.cfg.ServerKey, "")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("nakama session refresh: %w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// The refresh token itself expired: authenticate again with the device id.
		if err := n.Authenticate(ctx); err != nil {
			return nil, err
		}
		return n.Session(), nil
	}
	var refreshed NakamaSession
	if err := json.Unmarshal(respBody, &refreshed); err != nil {
		return nil, fmt.Errorf("decode refreshed nakama session: %w", err)
	}
	if err := refreshed.parseClaims(); err != nil {
		return nil, err
	}
	if refreshed.RefreshToken == "" {
		refreshed.RefreshToken = session.RefreshToken
	}
	n.mu.Lock()
	n.session = &refreshed
	n.mu.Unlock()
	copy := refreshed
	return &copy, nil
}

func (n *NakamaClient) CallRPC(ctx context.Context, id string, payload any) ([]byte, error) {
	if id == "" {
		return nil, errors.New("nakama rpc id is empty")
	}
	session, err := n.freshSession(ctx)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode nakama rpc %q: %w", id, err)
	}
	scheme := "http"
	if n.cfg.UseTLS {
		scheme = "https"
	}
	ctx, cancel := context.WithTimeout(ctx, n.cfg.RequestTTL)
	defer cancel()
	// ?unwrap: send/receive the raw JSON payload. Without it Nakama expects the
	// body to be a JSON *string* and wraps the reply as {"payload": "..."}.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		n.endpoint(scheme)+"/v2/rpc/"+url.PathEscape(id)+"?unwrap",
		strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+session.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("nakama rpc %q request: %w", id, err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Error() is the server's message ("No lobby has that room ID"), which
		// the lobby screens show as it is.
		return nil, newNakamaRPCError(id, resp.StatusCode, respBody)
	}
	return respBody, nil
}

func normalizeNakamaLobbyFormat(format string) string {
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "winner_stays_on", "winner_stays":
		return "winner_stays_on"
	case "round_robin":
		return "round_robin"
	case "bracket":
		return "bracket"
	default:
		return "queue"
	}
}

func normalizeNakamaLobbyMaxGames(maxGames int) int {
	if maxGames < 1 {
		return 3
	}
	if maxGames > 99 {
		return 99
	}
	return maxGames
}

func (n *NakamaClient) createLobbyRPC(ctx context.Context, cfg NakamaLobbyConfig) ([]byte, error) {
	if cfg.Game == "" {
		cfg.Game = n.cfg.Game
	}
	if cfg.GameBuild == "" {
		cfg.GameBuild = n.cfg.GameBuild
	}
	cfg.Format = normalizeNakamaLobbyFormat(cfg.Format)
	if cfg.MaxPlayers <= 0 || cfg.MaxPlayers > 8 {
		cfg.MaxPlayers = 8
	}
	if cfg.Rules == nil {
		cfg.Rules = map[string]any{}
	}
	if v, ok := cfg.Rules["max_games"]; ok {
		switch n := v.(type) {
		case int:
			cfg.MaxGames = n
		case int32:
			cfg.MaxGames = int(n)
		case int64:
			cfg.MaxGames = int(n)
		case float64:
			cfg.MaxGames = int(n)
		case json.Number:
			if parsed, err := n.Int64(); err == nil {
				cfg.MaxGames = int(parsed)
			}
		}
	}
	cfg.MaxGames = normalizeNakamaLobbyMaxGames(cfg.MaxGames)
	if _, ok := cfg.Rules["max_games"]; !ok {
		cfg.Rules["max_games"] = cfg.MaxGames
	}
	return n.CallRPC(ctx, "ikemen_lobby_create", cfg)
}

func (n *NakamaClient) CreateLobby(ctx context.Context, cfg NakamaLobbyConfig) (string, error) {
	body, err := n.createLobbyRPC(ctx, cfg)
	if err != nil {
		return "", err
	}
	var result struct {
		MatchID string `json:"match_id"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("decode lobby creation response: %w", err)
	}
	if result.MatchID == "" {
		return "", errors.New("lobby creation returned an empty match id")
	}
	return result.MatchID, nil
}

// RankedSession reports whether the joined match is a ranked session that
// the matchmaker made for this client.
func (n *NakamaClient) RankedSession() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.matchID != "" && n.matchmadeMode == "ranked" && n.matchmadeID == n.matchID
}

// SubmitRankedSet claims the winner of a ranked set (see NakamaRankedClaim).
func (n *NakamaClient) SubmitRankedSet(ctx context.Context, claim NakamaRankedClaim) ([]byte, error) {
	return n.CallRPC(ctx, "ikemen_submit_result", claim)
}

func (n *NakamaClient) SubmitResult(ctx context.Context, req NakamaResultRequest) ([]byte, error) {
	return n.CallRPC(ctx, "ikemen_submit_result", req)
}

func (n *NakamaClient) GetRating(ctx context.Context, game string) ([]byte, error) {
	if game == "" {
		game = n.cfg.Game
	}
	return n.CallRPC(ctx, "ikemen_get_rating", map[string]string{"game": game})
}

// NakamaLeaderboardRequest is the payload of ikemen_leaderboard: a page of
// the game's leaderboard, highest rating first (nakama/README.md,
// Leaderboards). Limit is 1 to 100; Cursor the cursor of the previous page,
// "" for the first.
type NakamaLeaderboardRequest struct {
	Game   string `json:"game"`
	Limit  int    `json:"limit"`
	Cursor string `json:"cursor,omitempty"`
}

// leaderboardRequest is the request for a page of game's leaderboard (the
// profile's game when empty), with limit clamped to what the server takes.
func (n *NakamaClient) leaderboardRequest(game string, limit int, cursor string) NakamaLeaderboardRequest {
	if game == "" {
		game = n.cfg.Game
	}
	if limit < 1 {
		limit = 10
	} else if limit > 100 {
		limit = 100
	}
	return NakamaLeaderboardRequest{Game: game, Limit: limit, Cursor: cursor}
}

// GetLeaderboard asks for a page of the game's leaderboard: {label, records,
// cursor, mine}, each record {rank, user_id, name, level, level_text, wins,
// losses, title}, with tier, tier_key, tier_index and division in a game
// with tiers.
func (n *NakamaClient) GetLeaderboard(ctx context.Context, game string, limit int, cursor string) ([]byte, error) {
	return n.CallRPC(ctx, "ikemen_leaderboard", n.leaderboardRequest(game, limit, cursor))
}

// GetRankingInfo asks how ranking works in the game (the profile's game
// when empty): ikemen_ranking_info's {system, system_name, rank_by, label,
// placement, levels, tiers, titles, matching} (nakama/README.md). A server
// without that RPC (older modules) answers with an error.
func (n *NakamaClient) GetRankingInfo(ctx context.Context, game string) ([]byte, error) {
	if game == "" {
		game = n.cfg.Game
	}
	return n.CallRPC(ctx, "ikemen_ranking_info", map[string]string{"game": game})
}

// CheckTestAI asks the server whether this account may use test AI
// (ikemen_test_ai): {enabled, allowed, user_id, max_level}. A server whose
// modules predate test AI answers with an error.
func (n *NakamaClient) CheckTestAI(ctx context.Context) ([]byte, error) {
	return n.CallRPC(ctx, "ikemen_test_ai", map[string]any{})
}

func (n *NakamaClient) ListMatches(ctx context.Context, authoritative bool, query, label string, minSize, maxSize, limit int) ([]map[string]any, error) {
	session, err := n.freshSession(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 100
	}
	params := url.Values{}
	params.Set("limit", strconv.Itoa(limit))
	params.Set("authoritative", strconv.FormatBool(authoritative))
	if query != "" {
		params.Set("query", query)
	}
	if label != "" {
		params.Set("label", label)
	}
	if minSize > 0 {
		params.Set("min_size", strconv.Itoa(minSize))
	}
	if maxSize > 0 {
		params.Set("max_size", strconv.Itoa(maxSize))
	}
	scheme := "http"
	if n.cfg.UseTLS {
		scheme = "https"
	}
	ctx, cancel := context.WithTimeout(ctx, n.cfg.RequestTTL)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, n.endpoint(scheme)+"/v2/match?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+session.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, nakamaHTTPError("match listing", resp.StatusCode, body)
	}
	var out struct {
		Matches []map[string]any `json:"matches"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	return out.Matches, nil
}

func (n *NakamaClient) writeLoop(conn net.Conn, closed <-chan struct{}, queue <-chan []byte) {
	for {
		select {
		case <-closed:
			return
		case payload := <-queue:
			if payload == nil {
				continue
			}
			if l := netsimWSLink(netsimDirOut); l != nil {
				// The simulated network sends it later, in order (netsim.go);
				// disconnect waits for it before it closes the connection.
				l.submitFrame(payload, func(b []byte) {
					n.writeMu.Lock()
					err := writeWebSocketFrame(conn, 0x1, b)
					n.writeMu.Unlock()
					if err != nil && n.isCurrentConn(conn) {
						log.Printf("Nakama websocket write (netsim): %v", err)
					}
				})
				continue
			}
			n.writeMu.Lock()
			err := writeWebSocketFrame(conn, 0x1, payload)
			n.writeMu.Unlock()
			if err != nil {
				n.emit(NakamaEvent{Type: "error", Error: fmt.Errorf("nakama websocket write: %w", err)})
				return
			}
		}
	}
}

// readLoop reads one connection's frames. It stops when that connection is
// closed or replaced (Reconnect), and only a failure of the current
// connection disconnects the client.
func (n *NakamaClient) readLoop(conn net.Conn, reader *bufio.Reader, closed <-chan struct{}) {
	for {
		select {
		case <-closed:
			return
		default:
		}
		frame, opcode, err := readWebSocketFrame(reader)
		if err != nil {
			if !n.isCurrentConn(conn) {
				return
			}
			log.Printf("Nakama websocket read failed: %v", err)
			n.emit(NakamaEvent{Type: "error", Error: err})
			n.connectionLost(conn)
			return
		}
		if !n.isCurrentConn(conn) {
			return
		}
		switch opcode {
		case 0x1:
			if len(frame) == 0 {
				break
			}
			if l := netsimWSLink(netsimDirIn); l != nil {
				// The simulated network delivers it later, in order and on
				// the link's goroutine, as it does every frame (netsim.go).
				l.submitFrame(frame, func(b []byte) {
					if n.isCurrentConn(conn) {
						n.handleJSON(b)
					}
				})
				break
			}
			n.handleJSON(frame)
		case 0x8:
			n.connectionLost(conn)
			return
		case 0x9:
			n.mu.Lock()
			conn := n.conn
			queue := n.writeQueue
			closed := n.closed
			n.mu.Unlock()
			if conn != nil && queue != nil {
				// A pong is a control frame and must not wait behind game/replay data.
				n.writeMu.Lock()
				_ = writeWebSocketFrame(conn, 0xA, frame)
				n.writeMu.Unlock()
				_ = closed
			}
		case 0xA:
		}
	}
}

func (n *NakamaClient) isCurrentConn(conn net.Conn) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.conn != nil && n.conn == conn
}

// connectionLost handles the end of the realtime connection that the client
// did not ask for (the server stopped, or the network failed): as
// Disconnect, except that a P2P path that a netplay session runs on is kept,
// with the match, so that the two games go on with their session without the
// server (the online scripts close the path and leave the match when the
// session ends, nakama.stopP2P and nakama.leaveMatch).
func (n *NakamaClient) connectionLost(conn net.Conn) {
	if !n.isCurrentConn(conn) {
		return
	}
	n.disconnect(true)
}

func (n *NakamaClient) handleJSON(data []byte) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		n.emit(NakamaEvent{Type: "error", Error: fmt.Errorf("decode nakama realtime message: %w", err)})
		return
	}
	// Messages about a P2P session's relay first: joining it must not make it
	// the client's match, and its datagrams are for the session, not Lua.
	if n.handleRelay(raw) {
		return
	}
	// Replies to a region search's own requests (nakama_search.go).
	if n.handleSearchReply(raw) {
		return
	}
	if v, ok := raw["matchmaker_ticket"]; ok {
		var p struct {
			Ticket string `json:"ticket"`
		}
		if json.Unmarshal(v, &p) == nil {
			n.mu.Lock()
			n.ticket = p.Ticket
			n.mu.Unlock()
			n.emit(NakamaEvent{Type: "matchmaker_ticket", Ticket: p.Ticket, Raw: raw})
		}
		return
	}
	if v, ok := raw["matchmaker_matched"]; ok {
		var matched NakamaMatchmakerMatched
		if err := json.Unmarshal(v, &matched); err != nil {
			n.emit(NakamaEvent{Type: "error", Error: err, Raw: raw})
			return
		}
		for i := range matched.Users {
			matched.Users[i].mergeProperties()
		}
		matched.Self.mergeProperties()
		n.searchMatched(matched.Ticket)
		n.mu.Lock()
		n.ticket = ""
		n.pairing = matchmakerPairing(&matched)
		n.matchmadeID, n.matchmadeMode = matched.MatchID, matched.SessionMode()
		n.mu.Unlock()
		n.emit(NakamaEvent{Type: "matchmaker_matched", Matchmaker: &matched, MatchID: matched.MatchID, MatchToken: matched.Token, Raw: raw})
		return
	}
	if v, ok := raw["match"]; ok {
		var p struct {
			MatchID string `json:"match_id"`
		}
		if json.Unmarshal(v, &p) == nil && p.MatchID != "" {
			n.mu.Lock()
			if n.lobbyStateMatch != p.MatchID {
				n.resetLobbyLocked()
			}
			if n.matchID != p.MatchID {
				n.clearReplaysLocked()
			}
			if n.matchmadeMode != "" && n.matchmadeID == "" {
				n.matchmadeID = p.MatchID
			}
			n.matchID = p.MatchID
			n.mu.Unlock()
			n.emit(NakamaEvent{Type: "match_joined", MatchID: p.MatchID, Raw: raw})
		}
		return
	}
	if _, ok := raw["pong"]; ok {
		n.applyPong(raw)
		return
	}
	if v, ok := raw["match_data"]; ok {
		var p NakamaMatchData
		if err := json.Unmarshal(v, &p); err != nil {
			n.emit(NakamaEvent{Type: "error", Error: err, Raw: raw})
			return
		}
		if p.Data != "" {
			decoded, err := base64.StdEncoding.DecodeString(p.Data)
			if err != nil {
				n.emit(NakamaEvent{Type: "error", Error: fmt.Errorf("decode Nakama match data: %w", err), Raw: raw})
				return
			}
			p.BinaryData = decoded
		}
		switch op := uint32(p.OpCode); op {
		case nakamaReplayHeaderOp, nakamaReplayChunkOp, nakamaReplayEndOp, nakamaReplayResetOp:
			payload, err := n.applyReplayMessage(op, p.BinaryData)
			if err != nil {
				n.emit(NakamaEvent{Type: "error", Error: err, Raw: raw})
				return
			}
			n.emit(NakamaEvent{Type: replayEventType(op), MatchID: p.MatchID, Payload: payload, MatchData: &p, Raw: raw})
			return
		case nakamaSignalOp:
			// Applied here, off the Lua thread, so the handshake does not wait on
			// the main-thread queue; signals that arrive before StartP2P are kept.
			// The server names the member who sent the message (the server
			// modules forward signals with their sender): a signal without
			// that name, or that names someone else as its sender, was forged
			// by another member of the match, and is dropped.
			var signal P2PSignal
			sender := p.Presence.UserID
			if err := json.Unmarshal(p.BinaryData, &signal); err == nil && sender != "" && (signal.From == "" || signal.From == sender) {
				signal.From = sender
				n.deliverSignal(signal)
			}
		case nakamaRematchDecisionOp:
			// Only the match handler decides (it broadcasts without a
			// sender): a decision another member sent, which the server
			// relays with that member as its sender, is forged and dropped.
			if !serverSentMatchData(&p) {
				log.Printf("Nakama: dropped a rematch decision sent by a match member")
				return
			}
			var decision map[string]any
			if err := json.Unmarshal(p.BinaryData, &decision); err != nil {
				n.emit(NakamaEvent{Type: "error", Error: fmt.Errorf("decode rematch decision: %w", err), Raw: raw})
				return
			}
			n.emit(NakamaEvent{Type: "rematch_decision", MatchID: p.MatchID, Payload: decision, MatchData: &p, Raw: raw})
			return
		}
		// Give Lua the decoded JSON body (lobby pairing/state etc.) instead of
		// base64 text only.
		var payload any
		if len(p.BinaryData) > 0 && json.Unmarshal(p.BinaryData, &payload) == nil {
			if m, ok := payload.(map[string]any); ok && uint32(p.OpCode) == nakamaLobbyPairingOp {
				if seq, ok := m["seq"].(float64); ok {
					n.mu.Lock()
					n.lobbySeq = int64(seq)
					n.mu.Unlock()
				}
			}
			n.applyLobbyMessage(p.MatchID, uint32(p.OpCode), payload)
		}
		n.emit(NakamaEvent{Type: "match_data", MatchData: &p, MatchID: p.MatchID, Payload: payload, Raw: raw})
		return
	}
	if v, ok := raw["matchmaker_remove"]; ok {
		_ = v
		n.mu.Lock()
		n.ticket = ""
		n.mu.Unlock()
		n.emit(NakamaEvent{Type: "matchmaker_removed", Raw: raw})
		return
	}
	if v, ok := raw["channel"]; ok {
		// Reply to channel_join.
		var p struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(v, &p) == nil {
			n.emit(NakamaEvent{Type: "channel_joined", ChannelID: p.ID, Raw: raw})
		}
		return
	}
	if v, ok := raw["error"]; ok {
		var p struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		_ = json.Unmarshal(v, &p)
		// Players see the server's message; the code goes to the log.
		log.Printf("Nakama: the server answered with error %d: %s", p.Code, p.Message)
		n.emit(NakamaEvent{Type: "error", Error: &NakamaServerError{Code: p.Code, Message: p.Message}, Raw: raw})
		return
	}
	if v, ok := raw["channel_message_ack"]; ok {
		n.emit(NakamaEvent{Type: "chat_ack", ChannelMessage: map[string]any{}, Raw: raw})
		_ = v
		return
	}
	if v, ok := raw["channel_message"]; ok {
		var msg map[string]any
		if json.Unmarshal(v, &msg) == nil {
			n.emit(NakamaEvent{Type: "chat_message", ChannelMessage: msg, Raw: raw})
		}
		return
	}
	if v, ok := raw["notifications"]; ok {
		// One "notification" event per notification, in the order sent.
		// A notification the client cannot read is logged, not reported
		// as the client's error: it says nothing about the connection.
		list, err := parseNakamaNotifications(v)
		if err != nil {
			log.Printf("Nakama: %v", err)
			return
		}
		for _, nt := range list {
			n.emit(NakamaEvent{Type: "notification", Payload: nt.luaPayload(), Raw: raw})
		}
		return
	}
	n.emit(NakamaEvent{Type: "realtime", Raw: raw})
}

// applyReplayMessage stores a replay stream message (op is its op code, body
// its JSON) in the buffer of its stream, whether the lobby relayed it or the
// match's host sent it over a watch link (nakama_watch_p2p.go): the buffers
// keep one copy of each stream and frame, so a message that comes both ways
// changes nothing the second time. It returns the decoded message.
func (n *NakamaClient) applyReplayMessage(op uint32, body []byte) (any, error) {
	switch op {
	case nakamaReplayHeaderOp:
		var header ReplayStreamHeader
		if err := json.Unmarshal(body, &header); err != nil {
			return nil, fmt.Errorf("decode replay header: %w", err)
		}
		n.applyReplayHeader(header)
		return header, nil
	case nakamaReplayChunkOp:
		var chunk ReplayStreamChunk
		if err := json.Unmarshal(body, &chunk); err != nil {
			return nil, fmt.Errorf("decode replay chunk: %w", err)
		}
		// Data of a stream whose header has not arrived is dropped; a lobby
		// sends a late watcher the whole stream again.
		if buffer := n.replayBufferFor(chunk.Stream); buffer != nil {
			if err := buffer.ApplyChunk(chunk); err != nil {
				return nil, fmt.Errorf("store replay chunk: %w", err)
			}
		}
		return chunk, nil
	case nakamaReplayEndOp:
		var end ReplayStreamEnd
		if err := json.Unmarshal(body, &end); err != nil {
			return nil, fmt.Errorf("decode replay end: %w", err)
		}
		if buffer := n.replayBufferFor(end.Stream); buffer != nil {
			buffer.ApplyEnd(end)
		}
		return end, nil
	case nakamaReplayResetOp:
		var reset ReplayStreamReset
		_ = json.Unmarshal(body, &reset)
		if buffer := n.replayBufferFor(reset.Stream); buffer != nil {
			buffer.ApplyReset(reset)
		}
		return reset, nil
	}
	return nil, fmt.Errorf("op code %#x is not a replay stream message", op)
}

// replayEventType names the event of a replay stream message's op code.
func replayEventType(op uint32) string {
	switch op {
	case nakamaReplayHeaderOp:
		return "replay_header"
	case nakamaReplayChunkOp:
		return "replay_chunk"
	case nakamaReplayEndOp:
		return "replay_end"
	case nakamaReplayResetOp:
		return "replay_reset"
	}
	return ""
}

func (n *NakamaClient) deliverSignal(signal P2PSignal) {
	if signal.To != "" {
		if session := n.Session(); session != nil && session.UserID != "" && signal.To != session.UserID {
			return // addressed to another member of the match
		}
	}
	if signal.Purpose != "" {
		// A watch link's signal (or one of a purpose this game does not
		// know, which nothing takes): never the pairing's session, nor the
		// slot that keeps the pairing peer's early signal.
		if signal.Purpose == p2pPurposeWatch {
			n.watchP2P.handleSignal(signal)
		}
		return
	}
	n.mu.Lock()
	p := n.p2p
	if p == nil {
		copy := signal
		n.pendingSignal = &copy
		n.pendingSignalAt = time.Now()
	}
	n.mu.Unlock()
	if p != nil {
		_ = p.HandleSignal(signal)
	}
}

// loadOrCreateNakamaDeviceID keeps one device id per install so the Nakama
// account (and its stored rating) survives restarts.
func loadOrCreateNakamaDeviceID() (string, error) {
	path := filepath.Join(sys.baseDir, "save", "nakama_device_id")
	if data, err := os.ReadFile(path); err == nil {
		if id := strings.TrimSpace(string(data)); len(id) >= 10 {
			return id, nil
		}
	}
	seed := make([]byte, 16)
	if _, err := rand.Read(seed); err != nil {
		return "", fmt.Errorf("generate device id: %w", err)
	}
	id := hex.EncodeToString(seed)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err == nil {
		_ = os.WriteFile(path, []byte(id+"\n"), 0600)
	}
	return id, nil
}

// nakamaDeviceIDFor is the device id the game signs in with on profile's
// server. Scope "install" (or unset, the shipped profiles' default) is the
// install's own id (loadOrCreateNakamaDeviceID), as always. Scope "server"
// is "s1" and 40 hex digits of HMAC-SHA256(install id,
// "ikemen-device/v1\x00" + lower(host) + ":" + port): stable for one
// server, different for every other host:port, and useless to sign in
// with anywhere else, so a listed server's operator cannot take over the
// player's accounts on other servers with it. Any other scope is refused
// rather than falling back to the install id.
func nakamaDeviceIDFor(profile NakamaServerProfile) (string, error) {
	switch profile.DeviceIDScope {
	case "", hostproto.DeviceIDScopeInstall:
		return loadOrCreateNakamaDeviceID()
	case hostproto.DeviceIDScopeServer:
	default:
		return "", fmt.Errorf("unknown device_id_scope %q", profile.DeviceIDScope)
	}
	install, err := loadOrCreateNakamaDeviceID()
	if err != nil {
		return "", err
	}
	port := profile.Port
	if port == 0 {
		port = 7350
	}
	return deriveNakamaDeviceID(install, profile.Host, port), nil
}

// deriveNakamaDeviceID is nakamaDeviceIDFor's "server" scope id.
func deriveNakamaDeviceID(installID, host string, port int) string {
	mac := hmac.New(sha256.New, []byte(installID))
	mac.Write([]byte("ikemen-device/v1\x00" + strings.ToLower(strings.TrimSpace(host)) + ":" + strconv.Itoa(port)))
	return "s1" + hex.EncodeToString(mac.Sum(nil))[:40]
}

func (n *NakamaClient) AttachReplaySink() {
	// The sink is attached by the rollback session when a match begins. This
	// method exists as a named integration point for the engine-side bridge.
}

func (n *NakamaClient) PublishSignal(payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return n.SendMatchData(nakamaSignalOp, data, true)
}

type nakamaReplaySink struct {
	client *NakamaClient
}

func (s *nakamaReplaySink) PublishReplayHeader(h ReplayStreamHeader) {
	if s == nil || s.client == nil {
		return
	}
	body, err := json.Marshal(h)
	if err != nil {
		log.Printf("Nakama replay header encode failed: %v", err)
		return
	}
	// The match's direct watchers get it too (nakama_watch_p2p.go); the
	// lobby keeps relaying it to the others and storing it for late ones.
	s.client.watchP2P.publish(nakamaReplayHeaderOp, body, h.Segment <= 0)
	if err := s.client.SendMatchData(nakamaReplayHeaderOp, body, true); err != nil {
		log.Printf("Nakama replay header send failed: %v", err)
	}
}

func (s *nakamaReplaySink) PublishReplayChunk(c ReplayStreamChunk) {
	if s == nil || s.client == nil {
		return
	}
	body, err := json.Marshal(c)
	if err != nil {
		log.Printf("Nakama replay chunk encode failed: %v", err)
		return
	}
	s.client.watchP2P.publish(nakamaReplayChunkOp, body, false)
	if err := s.client.SendMatchData(nakamaReplayChunkOp, body, false); err != nil {
		log.Printf("Nakama replay chunk send failed: %v", err)
	}
}

func (s *nakamaReplaySink) PublishReplayEnd(e ReplayStreamEnd) {
	if s == nil || s.client == nil {
		return
	}
	body, err := json.Marshal(e)
	if err != nil {
		return
	}
	s.client.watchP2P.publish(nakamaReplayEndOp, body, false)
	if err := s.client.SendMatchData(nakamaReplayEndOp, body, true); err != nil {
		log.Printf("Nakama replay end send failed: %v", err)
	}
}

func (s *nakamaReplaySink) ReplayStreamReset(reset ReplayStreamReset) {
	if s == nil || s.client == nil {
		return
	}
	body, _ := json.Marshal(reset)
	s.client.watchP2P.publish(nakamaReplayResetOp, body, false)
	if err := s.client.SendMatchData(nakamaReplayResetOp, body, true); err != nil {
		log.Printf("Nakama replay reset send failed: %v", err)
	}
}

// WebSocket framing ----------------------------------------------------------

func writeWebSocketFrame(w io.Writer, opcode byte, payload []byte) error {
	if w == nil {
		return errors.New("nil websocket writer")
	}
	var header [14]byte
	header[0] = 0x80 | opcode
	maskKey := [4]byte{}
	if _, err := rand.Read(maskKey[:]); err != nil {
		return err
	}
	maskBit := byte(0x80)
	plen := len(payload)
	idx := 2
	switch {
	case plen < 126:
		header[1] = maskBit | byte(plen)
	case plen <= 0xffff:
		header[1] = maskBit | 126
		binary.BigEndian.PutUint16(header[2:4], uint16(plen))
		idx = 4
	default:
		header[1] = maskBit | 127
		binary.BigEndian.PutUint64(header[2:10], uint64(plen))
		idx = 10
	}
	copy(header[idx:idx+4], maskKey[:])
	if _, err := w.Write(header[:idx+4]); err != nil {
		return err
	}
	masked := make([]byte, len(payload))
	for i, b := range payload {
		masked[i] = b ^ maskKey[i&3]
	}
	_, err := w.Write(masked)
	return err
}

func readWebSocketFrame(r *bufio.Reader) ([]byte, byte, error) {
	if r == nil {
		return nil, 0, io.ErrClosedPipe
	}
	var h [2]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, 0, err
	}
	fin := h[0]&0x80 != 0
	opcode := h[0] & 0x0f
	if !fin {
		return nil, 0, errors.New("fragmented websocket frames are not supported")
	}
	masked := h[1]&0x80 != 0
	plen := int64(h[1] & 0x7f)
	if plen == 126 {
		var b [2]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return nil, 0, err
		}
		plen = int64(binary.BigEndian.Uint16(b[:]))
	} else if plen == 127 {
		var b [8]byte
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return nil, 0, err
		}
		plen = int64(binary.BigEndian.Uint64(b[:]))
		if plen < 0 {
			return nil, 0, errors.New("invalid websocket payload length")
		}
	}
	if plen > 64<<20 {
		return nil, 0, errors.New("websocket frame exceeds 64 MiB")
	}
	var mask [4]byte
	if masked {
		if _, err := io.ReadFull(r, mask[:]); err != nil {
			return nil, 0, err
		}
	}
	payload := make([]byte, int(plen))
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, 0, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mask[i&3]
		}
	}
	return payload, opcode, nil
}

// serverSentMatchData reports whether match data came from the match handler
// itself: the server names no sender for its own broadcasts, and names the
// member for data a member sent.
func serverSentMatchData(p *NakamaMatchData) bool {
	return p.Presence.UserID == "" && p.Presence.SessionID == ""
}
