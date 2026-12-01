package nakamarun

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Quote quotes s for a YAML file (a port of yamlQuote in src/server_manager.go). A JSON string
// is a YAML double-quoted scalar with the same escapes, but YAML refuses a few characters that
// JSON leaves as they are (DEL, the C1 controls and the noncharacters U+FFFE and U+FFFF), so
// those go in as escapes too. U+FEFF (the byte order mark) is escaped as well: YAML 1.1
// readers count it as non-printable (Nakama 3.41's reader accepts it either way). Whatever s
// holds (quotes, newlines, '#', ": "), the result is one scalar.
func Quote(s string) string {
	j, _ := json.Marshal(s)
	var b strings.Builder
	for _, r := range string(j) {
		if r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == 0xfeff || r == 0xfffe || r == 0xffff {
			fmt.Fprintf(&b, `\u%04x`, r)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}
