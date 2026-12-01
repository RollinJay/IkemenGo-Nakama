package supervisor

import (
	"bytes"
	"sort"
	"strings"
	"sync"

	"github.com/ikemen-engine/Ikemen-GO/nakama/host/internal/safehttp"
)

// Redacted replaces every known secret value in logs.
const Redacted = "[redacted]"

// minSecretLen: shorter values are not redacted (they would match ordinary text).
const minSecretLen = 8

// Redactor replaces known secret values and URL queries in text. It is shared by every log
// writer and safe for concurrent use; SetSecrets swaps the list.
type Redactor struct {
	mu      sync.RWMutex
	secrets []string // longest first
	maxLen  int
}

// SetSecrets replaces the list of secret values. Values shorter than 8 characters are ignored.
func (r *Redactor) SetSecrets(secrets []string) {
	seen := map[string]bool{}
	var list []string
	maxLen := 0
	for _, s := range secrets {
		if len(s) < minSecretLen || seen[s] {
			continue
		}
		seen[s] = true
		list = append(list, s)
		if len(s) > maxLen {
			maxLen = len(s)
		}
	}
	sort.Slice(list, func(i, j int) bool { return len(list[i]) > len(list[j]) })
	r.mu.Lock()
	r.secrets, r.maxLen = list, maxLen
	r.mu.Unlock()
}

// MaxLen is the length of the longest secret.
func (r *Redactor) MaxLen() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.maxLen
}

// Redact returns s with every secret replaced by [redacted] and every URL's query, fragment
// and user info removed.
func (r *Redactor) Redact(s string) string {
	r.mu.RLock()
	for _, sec := range r.secrets {
		if strings.Contains(s, sec) {
			s = strings.ReplaceAll(s, sec, Redacted)
		}
	}
	r.mu.RUnlock()
	return safehttp.StripQueries(s)
}

// maxLine is the longest line a lineWriter holds before it passes part of it on.
const maxLine = 64 << 10

// lineWriter splits what it is given into lines, redacts each whole line and hands it to emit
// (without the newline). Because secrets never hold a newline, a secret split across two Write
// calls is still found. A line longer than maxLine is passed on in pieces, always keeping back
// enough bytes that a secret not yet complete is never passed on in part.
type lineWriter struct {
	mu   sync.Mutex
	r    *Redactor
	buf  []byte
	emit func(line string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			w.buf = append(w.buf, p...)
			break
		}
		w.buf = append(w.buf, p[:i]...)
		p = p[i+1:]
		w.emitLine(string(w.buf))
		w.buf = w.buf[:0]
	}
	if len(w.buf) > maxLine {
		// Redact what is complete, then keep back the tail where a secret may have begun.
		text := w.r.Redact(string(w.buf))
		keep := w.r.MaxLen()
		if keep > 0 {
			keep--
		}
		if keep > len(text) {
			keep = len(text)
		}
		w.emit(strings.TrimRight(text[:len(text)-keep], "\r"))
		w.buf = append(w.buf[:0], text[len(text)-keep:]...)
	}
	return n, nil
}

func (w *lineWriter) emitLine(line string) {
	w.emit(w.r.Redact(strings.TrimRight(line, "\r")))
}

// Flush passes on a last line without a newline.
func (w *lineWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.buf) > 0 {
		w.emitLine(string(w.buf))
		w.buf = w.buf[:0]
	}
}
