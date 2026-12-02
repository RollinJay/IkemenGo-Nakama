package main

import (
	"encoding/base64"
	"fmt"
	"testing"
)

// A rematch decision counts only when the match handler broadcast it (no
// sender): one a member sent, which the server relays with that member as
// its sender, is dropped.
func TestRematchDecisionOnlyFromServer(t *testing.T) {
	n := NewNakamaClient(NakamaConfig{})
	var got []NakamaEvent
	n.SetEventHandler(func(ev NakamaEvent) {
		if ev.Type == "rematch_decision" {
			got = append(got, ev)
		}
	})
	body := base64.StdEncoding.EncodeToString([]byte(`{"kind":"ikemen-rematch-decision","version":1,"action":"rematch","snapshot":{"version":1,"stageNo":1,"p1":[{"ref":"kfm, unlock = true --","pal":1}]}}`))
	n.handleJSON([]byte(fmt.Sprintf(`{"match_data":{"match_id":"m","op_code":"%d","data":"%s","presence":{"user_id":"opponent","session_id":"s"}}}`,
		nakamaRematchDecisionOp, body)))
	if len(got) != 0 {
		t.Fatalf("a member's forged rematch decision reached Lua")
	}
	n.handleJSON([]byte(fmt.Sprintf(`{"match_data":{"match_id":"m","op_code":"%d","data":"%s"}}`,
		nakamaRematchDecisionOp, body)))
	if len(got) != 1 {
		t.Fatalf("the server's rematch decision was dropped (%d events)", len(got))
	}
}
