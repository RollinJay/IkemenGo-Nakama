package hostproto

import (
	"bytes"
	"compress/flate"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode"
)

// Prefixes of the copy-paste codes.
const (
	PrefixInvite = "IKH1-INV-"
	PrefixReply  = "IKH1-REP-"
)

// MaxCodeInflated is the most bytes a code's envelope JSON may inflate to.
const MaxCodeInflated = 64 << 10

// maxCodeChars bounds the text DecodeCode looks at (base64 of a deflated
// 64 KiB, with room for incompressible data).
const maxCodeChars = 128 << 10

func codePrefix(k Kind) (string, bool) {
	switch k {
	case KindInvite:
		return PrefixInvite, true
	case KindReply:
		return PrefixReply, true
	}
	return "", false
}

// EncodeCode makes the copy-paste code of an invite or reply envelope:
// the prefix of its kind + base64url (no padding) of the raw DEFLATE
// (level 9) of its JSON.
func EncodeCode(e Envelope) (string, error) {
	prefix, ok := codePrefix(e.Format)
	if !ok {
		return "", fmt.Errorf("%w: only invites and replies have codes, not %q", ErrBadEnvelope, e.Format)
	}
	if _, _, err := e.check(); err != nil {
		return "", err
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return "", err
	}
	if len(raw) > MaxCodeInflated {
		return "", fmt.Errorf("%w: the envelope is more than %d bytes", ErrBadEnvelope, MaxCodeInflated)
	}
	var buf bytes.Buffer
	w, err := flate.NewWriter(&buf, flate.BestCompression)
	if err != nil {
		return "", err
	}
	if _, err := w.Write(raw); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	return prefix + b64.EncodeToString(buf.Bytes()), nil
}

// DecodeCode reads a code made by EncodeCode. It drops all whitespace (line
// breaks from chat apps) and a surrounding "<...>", inflates at most
// MaxCodeInflated bytes, and checks the envelope's shape and that its kind
// matches the prefix. It verifies no signature.
func DecodeCode(s string) (Envelope, error) {
	if len(s) > maxCodeChars {
		return Envelope{}, fmt.Errorf("%w: the code is too long", ErrBadEnvelope)
	}
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
	if len(s) >= 2 && s[0] == '<' && s[len(s)-1] == '>' {
		s = s[1 : len(s)-1]
	}
	var kind Kind
	var body string
	switch {
	case strings.HasPrefix(s, PrefixInvite):
		kind, body = KindInvite, s[len(PrefixInvite):]
	case strings.HasPrefix(s, PrefixReply):
		kind, body = KindReply, s[len(PrefixReply):]
	default:
		return Envelope{}, fmt.Errorf("%w: not an %s or %s code", ErrBadEnvelope, PrefixInvite, PrefixReply)
	}
	deflated, err := b64.DecodeString(body)
	if err != nil {
		return Envelope{}, fmt.Errorf("%w: the code is damaged (base64)", ErrBadEnvelope)
	}
	r := flate.NewReader(bytes.NewReader(deflated))
	defer r.Close()
	raw, err := io.ReadAll(io.LimitReader(r, MaxCodeInflated+1))
	if err != nil {
		return Envelope{}, fmt.Errorf("%w: the code is damaged (deflate)", ErrBadEnvelope)
	}
	if len(raw) > MaxCodeInflated {
		return Envelope{}, fmt.Errorf("%w: the code inflates to more than %d bytes", ErrBadEnvelope, MaxCodeInflated)
	}
	e, err := UnmarshalEnvelope(raw)
	if err != nil {
		return Envelope{}, err
	}
	if e.Format != kind {
		return Envelope{}, fmt.Errorf("%w: the code's prefix says %q but it holds %q", ErrWrongKind, kind, e.Format)
	}
	return e, nil
}
