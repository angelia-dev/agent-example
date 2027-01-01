package testutil

import "testing"

func TestCheckMessages(t *testing.T) {
	const (
		ask  = `{"content":[{"type":"text","text":"go"}]}`
		use  = `{"content":[{"type":"tool_use","id":"a"},{"type":"tool_use","id":"b"}]}`
		a    = `{"type":"tool_result","tool_use_id":"a","content":[{"type":"text","text":"x"}]}`
		b    = `{"type":"tool_result","tool_use_id":"b","content":[{"type":"text","text":"x"}]}`
		none = `{"type":"tool_result","tool_use_id":"b","content":[{"type":"text","text":""}]}`
	)
	for messages, ok := range map[string]bool{
		ask: true,
		ask + "," + use + `,{"content":[` + a + "," + b + `]}`:           true,
		ask + "," + use + `,{"content":[` + a + `]}`:                     false,
		ask + "," + use + `,{"content":[` + a + "," + b + "," + b + `]}`: false,
		ask + "," + use + `,{"content":[` + a + "," + none + `]}`:        false,
		ask + "," + use:                            false,
		ask + "," + use + "," + ask:                false,
		`{"content":[{"type":"text","text":" "}]}`: false,
		`{"content":[]}`:                           false,
	} {
		if err := checkMessages([]byte(`{"messages":[` + messages + `]}`)); (err == nil) != ok {
			t.Errorf("%s: %v", messages, err)
		}
	}
}
