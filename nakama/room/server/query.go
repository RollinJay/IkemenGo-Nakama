package server

import (
	"strconv"
	"strings"
)

// The matchmaker's and the match list's queries, in the part of Nakama's
// language that the games use: terms "+field:value" (must match), "-field:
// value" (must not) and "field:value" (one of those must, when there is no
// "+" term), where a value may be a comparison (>=3) or a pattern (a*).
// Regular expressions, which no game uses, match nothing.

type queryTerm struct {
	sign  byte // '+', '-' or 0
	field string
	value string
}

type query []queryTerm

// What a query may be at most, as everyone waits while one is looked at.
const (
	maxQuery   = 4096 // bytes
	maxTerms   = 64
	maxPattern = 128 // of a pattern, and of what it is compared with
)

func parseQuery(text string) (q query) {
	var words []string
	var word strings.Builder
	quoted, escaped := false, false
	for _, r := range text {
		switch {
		case escaped:
			word.WriteRune(r)
			escaped = false
		case r == '\\':
			escaped = true
		case r == '"':
			quoted = !quoted
		case r == ' ' && !quoted:
			words = append(words, word.String())
			word.Reset()
		default:
			word.WriteRune(r)
		}
	}
	for _, w := range append(words, word.String()) {
		if w == "" || w == "*" {
			continue
		}
		var t queryTerm
		if w[0] == '+' || w[0] == '-' {
			t.sign, w = w[0], w[1:]
		}
		t.field, t.value, _ = strings.Cut(w, ":")
		if i := strings.LastIndexByte(t.value, '^'); i > 0 {
			t.value = t.value[:i] // how much it counts: every match counts alike here
		}
		q = append(q, t)
	}
	return q
}

func (t queryTerm) matches(fields map[string]any) bool {
	v, ok := fields[t.field]
	if !ok {
		return false
	}
	var text string
	var number float64
	isNumber := false
	switch v := v.(type) {
	case string:
		text = v
	case float64:
		number, isNumber = v, true
		text = strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		text = "F"
		if v {
			text = "T"
		}
		if strings.EqualFold(t.value, strconv.FormatBool(v)) {
			return true
		}
	default:
		return false
	}
	for _, op := range []string{">=", "<=", ">", "<"} {
		rest, ok := strings.CutPrefix(t.value, op)
		if !ok {
			continue
		}
		n, err := strconv.ParseFloat(rest, 64)
		if err != nil || !isNumber {
			return false
		}
		switch op {
		case ">=":
			return number >= n
		case "<=":
			return number <= n
		case ">":
			return number > n
		}
		return number < n
	}
	if isNumber {
		n, err := strconv.ParseFloat(t.value, 64)
		return err == nil && n == number
	}
	if strings.ContainsAny(t.value, "*?") {
		if len(t.value) > maxPattern || len(text) > maxPattern {
			return false
		}
		return wildcard(t.value, text)
	}
	return text == t.value
}

// wildcard matches a pattern: * is any text, ? any letter.
func wildcard(pattern, text string) bool {
	p, i, star, mark := 0, 0, -1, 0
	for i < len(text) {
		switch {
		case p < len(pattern) && pattern[p] == '*':
			star, mark = p, i
			p++
		case p < len(pattern) && (pattern[p] == '?' || pattern[p] == text[i]):
			p++
			i++
		case star >= 0:
			mark++
			p, i = star+1, mark
		default:
			return false
		}
	}
	return strings.Trim(pattern[p:], "*") == ""
}

func (q query) matches(fields map[string]any) bool {
	must, should, any := false, false, false
	for _, t := range q {
		m := t.matches(fields)
		switch t.sign {
		case '+':
			must = true
			if !m {
				return false
			}
		case '-':
			if m {
				return false
			}
		default:
			should = true
			any = any || m
		}
	}
	return must || !should || any
}

// without leaves out the terms on fields that begin so.
func (q query) without(prefix string) (out query) {
	for _, t := range q {
		if !strings.HasPrefix(t.field, prefix) {
			out = append(out, t)
		}
	}
	return out
}
