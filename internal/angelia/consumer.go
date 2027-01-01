package angelia

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// ValidName reports whether s can be the name of a watch or a consumer.
func ValidName(s string) bool { return namePattern.MatchString(s) }

type consumerWrite struct {
	Filter struct {
		Watch []string `json:"watch,omitempty"`
		Type  []string `json:"type"`
	} `json:"filter"`
	Start string `json:"start"`
}

// PutConsumer creates or updates the consumer for new releases of the watches
// (all watches when none is named). start is "latest" or "earliest" and counts
// only when the consumer is created: this never moves a cursor. It returns the
// Angelia-Change header: created, updated or unchanged.
func PutConsumer(ctx context.Context, server, token, name, start string, watches []string) (string, error) {
	u, err := checkURL(server)
	if err != nil {
		return "", err
	}
	for _, n := range append([]string{name}, watches...) {
		if !ValidName(n) {
			return "", fmt.Errorf("invalid consumer or watch name %q", n)
		}
	}
	w := consumerWrite{Start: start}
	w.Filter.Watch = watches
	w.Filter.Type = []string{"release.published"}
	body, err := json.Marshal(w)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPut,
		strings.TrimSuffix(u.String(), "/")+"/v1/consumers/"+name, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := httpClient(token).Do(req)
	if err != nil {
		return "", fmt.Errorf("put consumer: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		return "", parseProblem(b, resp.StatusCode)
	}
	return resp.Header.Get("Angelia-Change"), nil
}
