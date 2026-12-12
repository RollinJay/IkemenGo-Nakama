// Package server is a small game server for a room: it speaks as much of
// Nakama's protocol as the IKEMEN GO fork, the mGBA and melonDS forks and
// Nakama Matchmaker use to sign in, chat, find each other and start a game,
// so that they play on it as on any server. It keeps everything in memory
// and needs no database: the room is gone when its host leaves.
//
// The server code of the games (their Lua modules: lobbies, channels) runs
// in it as it does in Nakama (lua.go). Ratings and tournaments, which need
// to be kept, are not for a room.
package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

type Options struct {
	Key   string   // the server key the games sign in with
	Title string   // the room's name
	Kinds []string // the games it is for (community_info)
	Logf  func(format string, args ...any)
}

const (
	node          = "room"
	tokenLife     = 12 * time.Hour
	maxUsers      = 1000
	maxUsersAt    = 24 // at one address of the internet
	maxClients    = 300
	maxClientsAt  = 32 // at one address of the internet
	maxClientsOf  = 8  // of one user
	maxChannels   = 32 // of one client
	maxTickets    = 8  // of one user
	maxAllTickets = 200
	maxProperties = 64 // of one ticket
	maxMatches    = 400
	maxMatchesOf  = 6   // that one user has a module make
	maxMatchesIn  = 16  // that one client is in
	messageRate   = 400 // a second, of one client: more wait
	matchInterval = 500 * time.Millisecond
)

type Server struct {
	opt    Options
	secret []byte
	http   *http.Server
	guests guestListener
	stop   chan struct{}
	once   sync.Once

	mu       sync.Mutex // everything below, and the Lua state
	devices  map[string]*user
	users    map[string]*user
	names    map[string]*user
	clients  map[string]*client
	channels map[string]map[*client]bool
	matches  map[string]*match
	tokens   map[string]string // matchmaker token -> match id
	tickets  []*ticket
	turn     int // the ticket to look at next
	lua      *luaHost
}

type user struct {
	id, name string
	display  string
	device   string
	from     string // the address it was made from; "" for one nearby
	seen     bool   // it was in the room
	made     time.Time
}

type presence struct {
	UserID    string `json:"user_id"`
	SessionID string `json:"session_id"`
	Username  string `json:"username"`
	Node      string `json:"node,omitempty"`
}

type client struct {
	s        *Server
	ws       *wsConn
	user     *user
	from     string // as a user's
	p        presence
	matches  map[string]*match
	channels map[string]bool
}

type obj = map[string]any

type ticket struct {
	id       string
	c        *client
	query    query
	min, max int
	multiple int
	strings  map[string]string
	numbers  map[string]float64
	fields   map[string]any
	added    time.Time
}

type match struct {
	id      string
	members []*client
	game    *luaMatch // nil: a relayed match
	owner   *user     // who had a module make it
	label   string
	created time.Time
}

func New(o Options) (*Server, error) {
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	s := &Server{opt: o, secret: make([]byte, 32), stop: make(chan struct{}),
		devices: map[string]*user{}, users: map[string]*user{}, names: map[string]*user{},
		clients: map[string]*client{}, channels: map[string]map[*client]bool{},
		matches: map[string]*match{}, tokens: map[string]string{}}
	if _, err := rand.Read(s.secret); err != nil {
		return nil, err
	}
	var err error
	if s.lua, err = newLuaHost(s); err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v2/account/authenticate/device", s.authenticate)
	mux.HandleFunc("POST /v2/account/session/refresh", s.refresh)
	mux.HandleFunc("GET /v2/account", s.signedIn(s.getAccount))
	mux.HandleFunc("PUT /v2/account", s.signedIn(s.putAccount))
	mux.HandleFunc("GET /v2/user", s.signedIn(s.getUsers))
	mux.HandleFunc("GET /v2/match", s.signedIn(s.getMatches))
	mux.HandleFunc("POST /v2/rpc/{id}", s.signedIn(s.postRPC))
	mux.HandleFunc("GET /ws", s.socket)
	mux.HandleFunc("GET /healthcheck", func(w http.ResponseWriter, _ *http.Request) { answer(w, obj{}) })
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { fail(w, 404, 5, "Not Found") })
	s.http = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: time.Minute, IdleTimeout: time.Minute, MaxHeaderBytes: 32 << 10}
	s.guests = guestListener{make(chan net.Conn), s.stop}
	go func() { _ = s.http.Serve(s.guests) }()
	return s, nil
}

// guestListener is where the guests' connections come in.
type guestListener struct {
	in   chan net.Conn
	stop chan struct{}
}

func (l guestListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.in:
		return c, nil
	case <-l.stop:
		return nil, net.ErrClosed
	}
}
func (l guestListener) Close() error   { return nil }
func (l guestListener) Addr() net.Addr { return &net.TCPAddr{} }

// Take answers on a guest's connection.
func (s *Server) Take(c net.Conn) {
	select {
	case s.guests.in <- c:
	case <-s.stop:
		_ = c.Close()
	}
}

// from is the internet address a request comes from, "" for one of this
// computer or its network: nobody there is told apart.
func from(r *http.Request) string {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
		return ""
	}
	return host
}

// locked runs f with the server to itself.
func (s *Server) locked(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
}

// newcomer makes room for one more user from an address, or not.
func (s *Server) newcomer(from string) bool {
	if from != "" {
		n := 0
		for _, u := range s.users {
			if u.from == from {
				n++
			}
		}
		if n >= maxUsersAt {
			return false
		}
	}
	if len(s.users) < maxUsers {
		return true
	}
	// The oldest that signed in and never came.
	var out *user
	for _, u := range s.users {
		if !u.seen && time.Since(u.made) > time.Minute && (out == nil || u.made.Before(out.made)) {
			out = u
		}
	}
	if out == nil {
		return false
	}
	delete(s.users, out.id)
	delete(s.devices, out.device)
	delete(s.names, strings.ToLower(out.name))
	return true
}

// Serve answers on l until Close.
func (s *Server) Serve(l net.Listener) error {
	go func() {
		t := time.NewTicker(matchInterval)
		defer t.Stop()
		for {
			select {
			case <-s.stop:
				return
			case <-t.C:
				s.locked(s.matchmake)
			}
		}
	}()
	return s.http.Serve(l)
}

func (s *Server) Close() {
	s.once.Do(func() {
		close(s.stop)
		s.mu.Lock()
		for _, c := range s.clients {
			c.ws.close()
		}
		s.mu.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = s.http.Shutdown(ctx)
	})
}

func newID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return uuidOf(b[:])
}

func uuidOf(b []byte) string {
	b = append([]byte(nil), b[:16]...)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// Requests.

func answer(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status, code int, text string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(obj{"code": code, "message": text, "error": text})
}

func readBody(w http.ResponseWriter, r *http.Request, v any) bool {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err == nil {
		err = json.Unmarshal(b, v)
	}
	if err != nil {
		fail(w, 400, 3, "The request is not valid")
	}
	return err == nil
}

func (s *Server) sign(u *user, life time.Duration, refresh bool) string {
	enc := base64.RawURLEncoding
	claims, _ := json.Marshal(obj{"uid": u.id, "usn": u.name, "exp": time.Now().Add(life).Unix(), "tid": newID(), "rt": refresh})
	head := enc.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`)) + "." + enc.EncodeToString(claims)
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(head))
	return head + "." + enc.EncodeToString(mac.Sum(nil))
}

func (s *Server) verify(token string, refresh bool) *user {
	i := strings.LastIndexByte(token, '.')
	if i < 0 {
		return nil
	}
	enc := base64.RawURLEncoding
	got, err := enc.DecodeString(token[i+1:])
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(token[:i]))
	if err != nil || !hmac.Equal(got, mac.Sum(nil)) {
		return nil
	}
	_, payload, _ := strings.Cut(token[:i], ".")
	b, err := enc.DecodeString(payload)
	var c struct {
		UID string `json:"uid"`
		Exp int64  `json:"exp"`
		RT  bool   `json:"rt"`
	}
	if err != nil || json.Unmarshal(b, &c) != nil || c.RT != refresh || time.Now().Unix() > c.Exp {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.users[c.UID]
}

func (s *Server) session(u *user, created bool) obj {
	return obj{"token": s.sign(u, tokenLife, false), "refresh_token": s.sign(u, 2*tokenLife, true), "created": created}
}

func (s *Server) keyOK(w http.ResponseWriter, r *http.Request) bool {
	key, _, _ := r.BasicAuth()
	if subtle.ConstantTimeCompare([]byte(key), []byte(s.opt.Key)) != 1 {
		fail(w, 401, 16, "Server key invalid")
		return false
	}
	return true
}

func badName(name string) bool {
	return name == "" || len(name) > 128 || !utf8.ValidString(name) || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) })
}

func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) {
	if !s.keyOK(w, r) {
		return
	}
	var body struct {
		ID string `json:"id"`
	}
	if !readBody(w, r, &body) {
		return
	}
	if len(body.ID) < 10 || len(body.ID) > 128 {
		fail(w, 400, 3, "Device ID invalid, must be 10-128 bytes.")
		return
	}
	name := r.URL.Query().Get("username")
	s.mu.Lock()
	defer s.mu.Unlock()
	u, created := s.devices[body.ID], false
	if u == nil {
		if !s.newcomer(from(r)) {
			fail(w, 429, 8, "The room is full.")
			return
		}
		// Nobody is kept out for their name: a taken one gets a number.
		u, created = &user{id: newID(), name: name, device: body.ID, from: from(r), made: time.Now()}, true
		if badName(name) {
			u.name = "player" + u.id[:6]
		}
		base := u.name
		for i := 2; s.names[strings.ToLower(u.name)] != nil; i++ {
			u.name = fmt.Sprint(base, "-", i)
		}
		s.devices[body.ID], s.users[u.id], s.names[strings.ToLower(u.name)] = u, u, u
	}
	answer(w, s.session(u, created))
}

func (s *Server) refresh(w http.ResponseWriter, r *http.Request) {
	if !s.keyOK(w, r) {
		return
	}
	var body struct {
		Token string `json:"token"`
	}
	if !readBody(w, r, &body) {
		return
	}
	u := s.verify(body.Token, true)
	if u == nil {
		fail(w, 401, 16, "Refresh token invalid or expired.")
		return
	}
	s.mu.Lock()
	out := s.session(u, false)
	s.mu.Unlock()
	answer(w, out)
}

func (s *Server) signedIn(do func(http.ResponseWriter, *http.Request, *user)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		u := (*user)(nil)
		if ok {
			u = s.verify(token, false)
		}
		if u == nil {
			fail(w, 401, 16, "Auth token invalid")
			return
		}
		do(w, r, u)
	}
}

func (u *user) describe() obj {
	return obj{"id": u.id, "username": u.name, "display_name": u.display, "metadata": "{}", "lang_tag": "en", "create_time": "2000-01-01T00:00:00Z"}
}

func (s *Server) getAccount(w http.ResponseWriter, _ *http.Request, u *user) {
	s.mu.Lock()
	out := obj{"user": u.describe(), "wallet": "{}", "devices": []any{}}
	s.mu.Unlock()
	answer(w, out)
}

func (s *Server) putAccount(w http.ResponseWriter, r *http.Request, u *user) {
	var body struct {
		Username string  `json:"username"`
		Display  *string `json:"display_name"`
	}
	if !readBody(w, r, &body) {
		return
	}
	if body.Display != nil {
		name := strings.TrimSpace(*body.Display)
		if n := utf8.RuneCountInString(name); badName(name) || n < 2 || n > 16 {
			fail(w, 400, 3, "Names have 2 to 16 characters")
			return
		}
		s.mu.Lock()
		u.display = name
		s.mu.Unlock()
	}
	if body.Username != "" {
		if badName(body.Username) {
			fail(w, 400, 3, "Username invalid, no control characters allowed.")
			return
		}
		s.mu.Lock()
		ok := s.rename(u, body.Username)
		s.mu.Unlock()
		if !ok {
			fail(w, 400, 3, "Username is already in use.")
			return
		}
	}
	answer(w, obj{})
}

func (s *Server) rename(u *user, name string) bool {
	if o := s.names[strings.ToLower(name)]; o != nil && o != u {
		return false
	}
	delete(s.names, strings.ToLower(u.name))
	u.name = name
	s.names[strings.ToLower(name)] = u
	return true
}

func (s *Server) getUsers(w http.ResponseWriter, r *http.Request, _ *user) {
	list := []any{}
	q := r.URL.Query()
	s.mu.Lock()
	for _, id := range q["ids"] {
		if u := s.users[id]; u != nil {
			list = append(list, u.describe())
		}
	}
	for _, name := range q["usernames"] {
		if u := s.names[strings.ToLower(name)]; u != nil {
			list = append(list, u.describe())
		}
	}
	s.mu.Unlock()
	answer(w, obj{"users": list})
}

func (s *Server) getMatches(w http.ResponseWriter, r *http.Request, _ *user) {
	q := r.URL.Query()
	if len(q.Get("query")) > maxQuery {
		fail(w, 400, 3, "The query is too long.")
		return
	}
	number := func(name string, missing int) int {
		if n, err := strconv.Atoi(q.Get(name)); err == nil {
			return n
		}
		return missing
	}
	var only *bool
	if b, err := strconv.ParseBool(q.Get("authoritative")); err == nil {
		only = &b
	}
	var list []obj
	s.locked(func() {
		list = s.listMatches(number("limit", 10), only, q.Get("label"), number("min_size", 0), number("max_size", maxUsers), q.Get("query"))
	})
	out := []any{}
	for _, m := range list {
		out = append(out, m)
	}
	answer(w, obj{"matches": out})
}

func (s *Server) listMatches(limit int, only *bool, label string, low, high int, text string) (out []obj) {
	q := parseQuery(text)
	if len(q) > maxTerms {
		return nil
	}
	ids := make([]string, 0, len(s.matches))
	for id := range s.matches {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		m := s.matches[id]
		n := len(m.members)
		if len(out) >= limit || n < low || n > high || only != nil && *only != (m.game != nil) || label != "" && label != m.label {
			continue
		}
		if len(q) > 0 {
			fields := obj{}
			var l obj
			if json.Unmarshal([]byte(m.label), &l) == nil {
				for k, v := range l {
					fields["label."+k] = v
				}
			}
			if !q.matches(fields) {
				continue
			}
		}
		out = append(out, m.describe())
	}
	return out
}

func (m *match) describe() obj {
	return obj{"match_id": m.id, "authoritative": m.game != nil, "label": m.label, "size": len(m.members)}
}

func (s *Server) postRPC(w http.ResponseWriter, r *http.Request, u *user) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		fail(w, 400, 3, "The request is not valid")
		return
	}
	payload := string(b)
	unwrap := r.URL.Query().Has("unwrap")
	if !unwrap && len(b) > 0 {
		_ = json.Unmarshal(b, &payload)
	}
	var out string
	var code int
	s.locked(func() { out, code, err = s.rpc(r.PathValue("id"), u, payload) })
	if err != nil {
		status, ok := map[int]int{3: 400, 5: 404, 6: 409, 7: 403, 8: 429, 9: 400, 12: 501, 16: 401}[code]
		if !ok {
			status = 500
		}
		fail(w, status, code, err.Error())
		return
	}
	if unwrap {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, out)
		return
	}
	answer(w, obj{"id": r.PathValue("id"), "payload": out})
}

func (s *Server) rpc(id string, u *user, payload string) (string, int, error) {
	id = strings.ToLower(id)
	if id == "community_info" {
		kinds := s.opt.Kinds
		if kinds == nil {
			kinds = []string{}
		}
		b, _ := json.Marshal(obj{"version": 1, "title": s.opt.Title, "message": "", "kinds": kinds})
		return string(b), 0, nil
	}
	return s.lua.rpc(id, u, payload)
}

// The realtime socket.

func (s *Server) socket(w http.ResponseWriter, r *http.Request) {
	u := s.verify(r.URL.Query().Get("token"), false)
	if u == nil {
		fail(w, 401, 16, "Missing or invalid token")
		return
	}
	c := &client{s: s, user: u, from: from(r), matches: map[string]*match{}, channels: map[string]bool{}}
	full := func() bool {
		own, here := 0, 0
		for _, o := range s.clients {
			if o.user == u {
				own++
			}
			if o.from == c.from && c.from != "" {
				here++
			}
		}
		return own >= maxClientsOf || here >= maxClientsAt || len(s.clients) >= maxClients
	}
	refused := false
	s.locked(func() { refused = full() })
	if refused {
		fail(w, 429, 8, "The room is full.")
		return
	}
	ws, err := wsUpgrade(w, r)
	if err != nil {
		return
	}
	defer ws.close()
	c.ws = ws
	s.locked(func() {
		if refused = full(); refused {
			return
		}
		u.seen = true
		c.p = presence{UserID: u.id, SessionID: newID(), Username: u.name, Node: node}
		s.clients[c.p.SessionID] = c
	})
	if refused {
		return
	}
	defer s.locked(c.leave)
	s.opt.Logf("%s came in", u.name)
	budget, last := float64(messageRate), time.Now()
	for {
		b, err := ws.read()
		if err != nil {
			break
		}
		now := time.Now()
		budget = min(budget+messageRate*now.Sub(last).Seconds(), messageRate) - 1
		last = now
		if budget < 0 {
			time.Sleep(time.Second / messageRate)
		}
		var m map[string]json.RawMessage
		if json.Unmarshal(b, &m) != nil {
			break
		}
		s.locked(func() { c.handle(m) })
	}
	s.opt.Logf("%s left", u.name)
}

func (c *client) send(m obj) {
	if b, err := json.Marshal(m); err == nil {
		c.ws.send(1, b)
	}
}

func (c *client) reply(cid string, m obj) {
	if cid != "" {
		m["cid"] = cid
	}
	c.send(m)
}

func (c *client) fail(cid string, code int, text string) {
	c.reply(cid, obj{"error": obj{"code": code, "message": text}})
}

// leave takes a client whose connection ended out of everything.
func (c *client) leave() {
	delete(c.s.clients, c.p.SessionID)
	c.s.dropTickets(func(t *ticket) bool { return t.c == c })
	for id := range c.channels {
		c.leaveChannel(id)
	}
	for _, m := range c.matches {
		c.leaveMatch(m)
	}
}

func (c *client) handle(m map[string]json.RawMessage) {
	var cid string
	_ = json.Unmarshal(m["cid"], &cid)
	delete(m, "cid")
	for name, raw := range m {
		var err error
		if raw, err = exactNames(raw); err != nil {
			c.fail(cid, 3, "The message is not valid.")
			return
		}
		if raw, err = c.s.lua.before(name, c, raw); err != nil {
			c.fail(cid, 7, err.Error())
			return
		}
		if raw == nil {
			c.fail(cid, 7, "The server refused this.")
			return
		}
		switch name {
		case "ping":
			c.reply(cid, obj{"pong": obj{}})
		case "match_create":
			c.matchCreate(cid, raw)
		case "match_join":
			c.matchJoin(cid, raw)
		case "match_leave":
			c.matchLeave(cid, raw)
		case "match_data_send":
			c.matchData(raw)
		case "matchmaker_add":
			c.matchmakerAdd(cid, raw)
		case "matchmaker_remove":
			c.matchmakerRemove(cid, raw)
		case "channel_join":
			c.channelJoin(cid, raw)
		case "channel_leave":
			var b struct {
				ID string `json:"channel_id"`
			}
			_ = json.Unmarshal(raw, &b)
			c.leaveChannel(b.ID)
			c.reply(cid, obj{})
		case "channel_message_send":
			c.channelMessage(cid, raw)
		case "rpc":
			c.socketRPC(cid, raw)
		case "status_follow":
			c.reply(cid, obj{"status": obj{"presences": []any{}}})
		case "status_unfollow", "status_update":
			c.reply(cid, obj{})
		default:
			c.fail(cid, 1, "Unrecognized message.")
		}
		return // an envelope carries one message
	}
}

// exactNames leaves the fields of a message that are spelled as Nakama's
// are. Go takes "QUERY" for "query" too, but the modules, which check the
// messages first, do not.
func exactNames(raw json.RawMessage) (json.RawMessage, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	for name := range m {
		if strings.ContainsFunc(name, func(r rune) bool { return r != '_' && (r < 'a' || r > 'z') }) {
			delete(m, name)
		}
	}
	return json.Marshal(m)
}

func (c *client) socketRPC(cid string, raw json.RawMessage) {
	var b struct {
		ID      string `json:"id"`
		Payload string `json:"payload"`
	}
	_ = json.Unmarshal(raw, &b)
	out, code, err := c.s.rpc(b.ID, c.user, b.Payload)
	if err != nil {
		c.fail(cid, code, err.Error())
		return
	}
	c.reply(cid, obj{"rpc": obj{"id": b.ID, "payload": out}})
}

// Chat rooms.

func (c *client) channelJoin(cid string, raw json.RawMessage) {
	var b struct {
		Target string `json:"target"`
		Type   int    `json:"type"`
	}
	if json.Unmarshal(raw, &b) != nil || b.Type != 1 || b.Target == "" || len(b.Target) > 64 {
		c.fail(cid, 3, "Only chat rooms can be joined here.")
		return
	}
	id := "2..." + b.Target
	s := c.s
	if !c.channels[id] {
		if len(c.channels) >= maxChannels {
			c.fail(cid, 3, "Too many chat rooms.")
			return
		}
		for o := range s.channels[id] {
			o.send(obj{"channel_presence_event": obj{"channel_id": id, "joins": []presence{c.p}, "room_name": b.Target}})
		}
		if s.channels[id] == nil {
			s.channels[id] = map[*client]bool{}
		}
		s.channels[id][c], c.channels[id] = true, true
	}
	list := []presence{}
	for o := range s.channels[id] {
		list = append(list, o.p)
	}
	c.reply(cid, obj{"channel": obj{"id": id, "room_name": b.Target, "presences": list, "self": c.p}})
}

func (c *client) leaveChannel(id string) {
	if !c.channels[id] {
		return
	}
	delete(c.channels, id)
	delete(c.s.channels[id], c)
	for o := range c.s.channels[id] {
		o.send(obj{"channel_presence_event": obj{"channel_id": id, "leaves": []presence{c.p}, "room_name": strings.TrimPrefix(id, "2...")}})
	}
	if len(c.s.channels[id]) == 0 {
		delete(c.s.channels, id)
	}
}

func (c *client) channelMessage(cid string, raw json.RawMessage) {
	var b struct {
		ID      string `json:"channel_id"`
		Content string `json:"content"`
	}
	if json.Unmarshal(raw, &b) != nil || !c.channels[b.ID] || len(b.Content) > 4096 || !json.Valid([]byte(b.Content)) {
		c.fail(cid, 3, "The message cannot be sent.")
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	room := strings.TrimPrefix(b.ID, "2...")
	m := obj{"channel_id": b.ID, "message_id": newID(), "code": 0, "username": c.p.Username, "create_time": now, "update_time": now, "persistent": false, "room_name": room}
	c.reply(cid, obj{"channel_message_ack": m})
	full := obj{"sender_id": c.p.UserID, "content": b.Content}
	for k, v := range m {
		full[k] = v
	}
	for o := range c.s.channels[b.ID] {
		o.send(obj{"channel_message": full})
	}
}

// Matches.

func (s *Server) newMatch() *match {
	m := &match{id: newID() + "." + node, created: time.Now()}
	s.matches[m.id] = m
	return m
}

func (c *client) matchCreate(cid string, raw json.RawMessage) {
	var b struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(raw, &b)
	if len(c.s.matches) >= maxMatches || len(c.matches) >= maxMatchesIn {
		c.fail(cid, 0, "The room has too many matches.")
		return
	}
	var m *match
	if b.Name != "" {
		// The same name is the same match, for whoever knows the name.
		sum := sha256.Sum256([]byte("match " + b.Name))
		id := uuidOf(sum[:]) + "."
		if m = c.s.matches[id]; m == nil {
			m = &match{id: id, created: time.Now()}
			c.s.matches[id] = m
		}
	} else {
		m = c.s.newMatch()
		m.id = strings.TrimSuffix(m.id, node)
		delete(c.s.matches, m.id+node)
		c.s.matches[m.id] = m
	}
	c.enter(cid, m, nil)
}

func (c *client) matchJoin(cid string, raw json.RawMessage) {
	var b struct {
		ID       string            `json:"match_id"`
		Token    string            `json:"token"`
		Metadata map[string]string `json:"metadata"`
	}
	if json.Unmarshal(raw, &b) != nil {
		c.fail(cid, 3, "The request is not valid.")
		return
	}
	if b.Token != "" {
		b.ID = c.s.tokens[b.Token]
	}
	m := c.s.matches[b.ID]
	if m == nil {
		c.fail(cid, 4, "Match not found")
		return
	}
	c.enter(cid, m, b.Metadata)
}

func (c *client) enter(cid string, m *match, metadata map[string]string) {
	joined := c.matches[m.id] != nil
	if !joined && len(c.matches) >= maxMatchesIn {
		c.fail(cid, 8, "You are in too many matches.")
		return
	}
	if !joined && m.game != nil {
		if reason, ok := m.game.mayJoin(c, metadata); !ok {
			c.fail(cid, 5, reason)
			return
		}
	}
	others := []presence{}
	for _, o := range m.members {
		if o != c {
			others = append(others, o.p)
		}
	}
	if !joined {
		m.members = append(m.members, c)
		c.matches[m.id] = m
	}
	d := m.describe()
	d["presences"], d["self"] = others, c.p
	c.reply(cid, obj{"match": d})
	if joined {
		return
	}
	for _, o := range m.members {
		if o != c {
			o.send(obj{"match_presence_event": obj{"match_id": m.id, "joins": []presence{c.p}}})
		}
	}
	if m.game != nil {
		m.game.joined(c)
	}
}

func (c *client) matchLeave(cid string, raw json.RawMessage) {
	var b struct {
		ID string `json:"match_id"`
	}
	_ = json.Unmarshal(raw, &b)
	if m := c.matches[b.ID]; m != nil {
		c.leaveMatch(m)
	}
	c.reply(cid, obj{})
}

func (c *client) leaveMatch(m *match) {
	delete(c.matches, m.id)
	for i, o := range m.members {
		if o == c {
			m.members = append(m.members[:i:i], m.members[i+1:]...)
			break
		}
	}
	for _, o := range m.members {
		o.send(obj{"match_presence_event": obj{"match_id": m.id, "leaves": []presence{c.p}}})
	}
	if m.game != nil {
		m.game.left(c)
	} else if len(m.members) == 0 {
		c.s.endMatch(m)
	}
}

func (s *Server) endMatch(m *match) {
	delete(s.matches, m.id)
	for token, id := range s.tokens {
		if id == m.id {
			delete(s.tokens, token)
		}
	}
	for _, c := range m.members {
		delete(c.matches, m.id)
	}
	m.members = nil
}

type number int64

func (n *number) UnmarshalJSON(b []byte) error {
	f, err := strconv.ParseFloat(strings.Trim(string(b), `"`), 64)
	*n = number(f)
	return err
}

func dataMessage(id string, op int64, data []byte, reliable bool, from *presence) obj {
	d := obj{"match_id": id, "op_code": strconv.FormatInt(op, 10), "data": base64.StdEncoding.EncodeToString(data), "reliable": reliable}
	if from != nil {
		d["presence"] = *from
	}
	return obj{"match_data": d}
}

func (c *client) matchData(raw json.RawMessage) {
	var b struct {
		ID        string     `json:"match_id"`
		Op        number     `json:"op_code"`
		Data      []byte     `json:"data"`
		Presences []presence `json:"presences"`
		Reliable  bool       `json:"reliable"`
	}
	if json.Unmarshal(raw, &b) != nil {
		return
	}
	m := c.matches[b.ID]
	if m == nil {
		return
	}
	if m.game != nil {
		m.game.message(c, int64(b.Op), b.Data, b.Reliable)
		return
	}
	out := dataMessage(m.id, int64(b.Op), b.Data, b.Reliable, &c.p)
	for _, o := range m.members {
		if o == c {
			continue
		}
		wanted := len(b.Presences) == 0
		for _, p := range b.Presences {
			wanted = wanted || p.SessionID == o.p.SessionID
		}
		if wanted {
			o.send(out)
		}
	}
}

// The matchmaker.

func (c *client) matchmakerAdd(cid string, raw json.RawMessage) {
	var b struct {
		Query    string             `json:"query"`
		Min      int                `json:"min_count"`
		Max      int                `json:"max_count"`
		Multiple int                `json:"count_multiple"`
		Strings  map[string]string  `json:"string_properties"`
		Numbers  map[string]float64 `json:"numeric_properties"`
	}
	if json.Unmarshal(raw, &b) != nil || b.Min < 2 || b.Max < b.Min || b.Max > 16 || len(b.Query) > maxQuery ||
		len(b.Strings)+len(b.Numbers) > maxProperties {
		c.fail(cid, 3, "The search is not valid.")
		return
	}
	for k, v := range b.Strings {
		if len(k) > 128 || len(v) > 4096 {
			c.fail(cid, 3, "The search is not valid.")
			return
		}
	}
	own := 0
	for _, t := range c.s.tickets {
		if t.c.user == c.user {
			own++
		}
	}
	if own >= maxTickets || len(c.s.tickets) >= maxAllTickets {
		c.fail(cid, 3, "Too many searches.")
		return
	}
	t := &ticket{id: newID(), c: c, min: b.Min, max: b.Max, multiple: max(b.Multiple, 1), strings: b.Strings, numbers: b.Numbers, fields: obj{}, added: time.Now()}
	// Friends in a room play each other wherever they are.
	t.query = parseQuery(b.Query).without("properties.region")
	if len(t.query) > maxTerms {
		c.fail(cid, 3, "The search is not valid.")
		return
	}
	for k, v := range b.Strings {
		t.fields["properties."+k] = v
	}
	for k, v := range b.Numbers {
		t.fields["properties."+k] = v
	}
	c.s.tickets = append(c.s.tickets, t)
	c.reply(cid, obj{"matchmaker_ticket": obj{"ticket": t.id}})
}

func (c *client) matchmakerRemove(cid string, raw json.RawMessage) {
	var b struct {
		Ticket string `json:"ticket"`
	}
	_ = json.Unmarshal(raw, &b)
	if c.s.dropTickets(func(t *ticket) bool { return t.c == c && t.id == b.Ticket }) == 0 {
		c.fail(cid, 3, "Matchmaker ticket not found.")
		return
	}
	c.reply(cid, obj{})
}

func (s *Server) dropTickets(which func(*ticket) bool) (n int) {
	kept := s.tickets[:0:0]
	for _, t := range s.tickets {
		if which(t) {
			n++
		} else {
			kept = append(kept, t)
		}
	}
	s.tickets = kept
	return n
}

// matchmake pairs the searches that fit each other, the oldest first. Those
// it has no time for have their turn the next time.
func (s *Server) matchmake() {
	until := time.Now().Add(20 * time.Millisecond)
	if s.turn >= len(s.tickets) {
		s.turn = 0
	}
	for n := len(s.tickets); n > 0 && s.turn < len(s.tickets) && len(s.matches) < maxMatches; n-- {
		if time.Now().After(until) {
			return
		}
		if group := s.groupOf(s.tickets[s.turn]); group != nil {
			s.start(group) // their tickets leave the list
		} else {
			s.turn++
		}
	}
	s.turn = 0
}

// groupOf are the searches that would play with t now, if there are enough.
func (s *Server) groupOf(t *ticket) []*ticket {
	group := []*ticket{t}
	for _, o := range s.tickets {
		if len(group) == t.max {
			break
		}
		fits := o != t
		for _, g := range group {
			fits = fits && g.c != o.c && g.query.matches(o.fields) && o.query.matches(g.fields)
		}
		if fits {
			group = append(group, o)
		}
	}
	// A full group starts at once; a smaller one that is allowed waits a
	// moment for more players.
	n := len(group)
	ok := n == t.max || n >= t.min && time.Since(t.added) > 15*time.Second
	for _, g := range group {
		ok = ok && n >= g.min && n <= g.max && n%g.multiple == 0
	}
	if !ok {
		return nil
	}
	return group
}

func (s *Server) start(group []*ticket) {
	in := map[*ticket]bool{}
	users := make([]obj, len(group))
	for i, t := range group {
		in[t] = true
		users[i] = obj{"presence": t.c.p, "string_properties": t.strings, "numeric_properties": t.numbers, "party_id": ""}
	}
	s.dropTickets(func(t *ticket) bool { return in[t] })
	id := s.lua.matched(group)
	token := ""
	if id == "" {
		m := s.newMatch()
		m.id = strings.TrimSuffix(m.id, node)
		delete(s.matches, m.id+node)
		s.matches[m.id] = m
		token = newID()
		s.tokens[token] = m.id
		time.AfterFunc(2*time.Minute, func() { // nobody came
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.matches[m.id] == m && len(m.members) == 0 {
				s.endMatch(m)
			}
		})
	}
	for i, t := range group {
		d := obj{"ticket": t.id, "users": users, "self": users[i]}
		if id != "" {
			d["match_id"] = id
		} else {
			d["token"] = token
		}
		t.c.send(obj{"matchmaker_matched": d})
	}
	s.opt.Logf("matched %d players", len(group))
}
