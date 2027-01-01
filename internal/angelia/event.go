// Package angelia talks to an Angelia instance: the MCP tools the agent uses
// and the REST call that creates its consumer.
package angelia

import (
	"bytes"
	"encoding/json"
)

// TypePublished is the CloudEvents type of a new release.
const TypePublished = "dev.angelia.release.published.v1"

// Record is one item of events_since.
type Record struct {
	Seq   int64 `json:"seq"`
	Event Event `json:"event"`
}

// Event is the part of the CloudEvents envelope the agent reads. Every string
// in it comes from upstream and is untrusted.
type Event struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Subject string `json:"subject"`
	Data    Data   `json:"data"`
	// Raw is the envelope as received, for the model.
	Raw json.RawMessage `json:"-"`
}

// UnmarshalJSON reads the fields and keeps the envelope.
func (e *Event) UnmarshalJSON(b []byte) error {
	type fields Event
	if err := json.Unmarshal(b, (*fields)(e)); err != nil {
		return err
	}
	e.Raw = bytes.Clone(b)
	return nil
}

// Data is the part of the release data the agent reads.
type Data struct {
	Source  string  `json:"source"`
	Package string  `json:"package"`
	Version string  `json:"version"`
	PURL    *string `json:"purl"`
	URLs    URLs    `json:"urls"`
	Watch   Watch   `json:"watch"`
	Notes   *Notes  `json:"notes"`
}

// Notes are the release notes of an event, null when Angelia has none.
type Notes struct {
	Body      string `json:"body"`
	Truncated bool   `json:"truncated"`
}

// URLs are the links of a release. Each one can be null.
type URLs struct {
	Release    *string `json:"release"`
	Changelog  *string `json:"changelog"`
	Artifact   *string `json:"artifact"`
	Repository *string `json:"repository"`
}

// Watch names the watch that produced the event.
type Watch struct {
	Name string `json:"name"`
}

// Page is the result of events_since.
type Page struct {
	Items     []Record `json:"items"`
	NextAfter int64    `json:"next_after"`
	HasMore   bool     `json:"has_more"`
}
