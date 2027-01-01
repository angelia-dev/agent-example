package angelia

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// Problem is an RFC 9457 error of the API or of a tool.
type Problem struct {
	Status        int    `json:"status"`
	Title         string `json:"title"`
	Detail        string `json:"detail"`
	RequiredScope string `json:"required_scope"`
	OldestSeq     *int64 `json:"oldest_seq"`
}

func (p *Problem) Error() string {
	switch {
	case p.Status == http.StatusForbidden && p.RequiredScope != "":
		return fmt.Sprintf("the token needs the %s scope", p.RequiredScope)
	case p.Status == http.StatusGone && p.OldestSeq != nil:
		return fmt.Sprintf("the consumer cursor fell behind retention: the oldest event kept is oldest_seq=%d. "+
			"Events before it are lost. To accept the gap, acknowledge oldest_seq-1 yourself", *p.OldestSeq)
	}
	return fmt.Sprintf("angelia answered %d %s: %s", p.Status, p.Title, p.Detail)
}

// parseProblem reads a problem document. A body that is not one gives a
// problem with the fallback status and the start of the text.
func parseProblem(body []byte, status int) *Problem {
	p := &Problem{}
	if err := json.Unmarshal(body, p); err != nil || (p.Status == 0 && p.Title == "") {
		p = &Problem{Status: status, Detail: string(body[:min(len(body), 200)])}
	}
	return p
}
