package loop

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
)

var (
	// What cannot, or must not, be part of a branch name component.
	unsafeRuns = regexp.MustCompile(`[^A-Za-z0-9._+-]+|\.{2,}`)
	hashSuffix = regexp.MustCompile(`-[0-9a-f]{8}$`)
)

// maxComponent keeps the branch name well under the limit of a file name.
const maxComponent = 128

// branch returns angelia/<watch>/<version>.
func branch(watch, version string) string {
	return "angelia/" + component(watch) + "/" + component(version)
}

// component makes raw usable in a branch name. An ordinary value is kept as it
// is. Any other one is encoded and gets a hash of the raw value, so two values
// never share a name: only encoded names end in such a hash.
func component(raw string) string {
	s := unsafeRuns.ReplaceAllString(raw, "-")
	if strings.HasPrefix(s, ".") {
		s = "-" + s[1:]
	}
	s = s[:min(len(s), maxComponent)]
	// git refuses a final "." and a final ".lock".
	if s == raw && s != "" && !strings.HasSuffix(s, ".") && !strings.HasSuffix(s, ".lock") && !hashSuffix.MatchString(s) {
		return s
	}
	sum := sha256.Sum256([]byte(raw))
	return s + "-" + hex.EncodeToString(sum[:4])
}
