package angelia

import (
	"errors"
	"net"
	"net/http"
	"net/url"
)

// checkURL refuses a URL that would send the token in clear text over the
// network. It never echoes the URL, which may hold a secret.
func checkURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("the server URL must be http(s)://host[:port][/path], without user information")
	}
	if u.Scheme == "http" && u.Hostname() != "localhost" && !net.ParseIP(u.Hostname()).IsLoopback() {
		return nil, errors.New("refusing to send the token over http:// to a host that is not loopback; use https")
	}
	return u, nil
}

// bearer adds the token to every request. Redirects are not followed, so the
// token only ever reaches the configured URL.
type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func httpClient(token string) *http.Client {
	return &http.Client{
		Transport:     bearer(token),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
