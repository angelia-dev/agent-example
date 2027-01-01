package pr

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/angelia-dev/agent-example/internal/angelia"
)

// Limits in runes. With them the body stays under GitHub's limit of 65536
// characters.
const (
	maxSummary = 10000
	maxCell    = 2000
	maxTicks   = 10 // a longer run of backticks is shortened
)

var ticks = regexp.MustCompile("`{11,}")

// bounded makes untrusted text safe to put in code: no control character, no
// working mention, no long run of backticks and at most limit runes.
func bounded(s string, limit int) string {
	s = ticks.ReplaceAllString(defuse(clean(s)), strings.Repeat("`", maxTicks))
	if r := []rune(s); len(r) > limit {
		s = string(r[:limit]) + "\n[cut]"
	}
	return s
}

const warning = "> [!WARNING]\n" +
	"> A language model wrote this change from untrusted upstream data. Review every line before you merge."

// Body renders the pull request body. Everything from the event and from the
// model is shown as code, where Markdown, HTML, mentions, issue references and
// closing keywords have no effect.
func Body(e angelia.Event, summary string, files []string) string {
	var b strings.Builder
	// The marker stays first: Find looks for it there.
	fmt.Fprintf(&b, "%s\n\n%s\n\n## Release\n\n| Field | Value |\n| --- | --- |\n", marker(e.ID), warning)
	d := e.Data
	for _, row := range []struct {
		name  string
		value *string
	}{
		{"watch", &d.Watch.Name},
		{"package", &d.Package},
		{"version", &d.Version},
		{"subject", &e.Subject},
		{"purl", d.PURL},
		{"release", d.URLs.Release},
		{"changelog", d.URLs.Changelog},
		{"artifact", d.URLs.Artifact},
		{"repository", d.URLs.Repository},
	} {
		value := ""
		if row.value != nil {
			value = cell(*row.value)
		}
		fmt.Fprintf(&b, "| %s | %s |\n", row.name, value)
	}
	fmt.Fprintf(&b, "\n## Summary from the model\n\n%s\n\n## Changed files\n\n%s\n",
		fence(bounded(summary, maxSummary)), fence(bounded(strings.Join(files, "\n"), maxSummary)))
	return b.String()
}

// Line makes untrusted text safe for a title or a commit subject: one line, no
// control characters, no working mention or issue reference, at most 100 characters.
func Line(s string) string {
	s = strings.Join(strings.Fields(clean(s)), " ")
	if r := []rune(s); len(r) > 100 {
		s = string(r[:100])
	}
	// A "#" would make "fixes #1" close an issue from a commit message.
	return strings.ReplaceAll(defuse(s), "#", "#\u200b")
}

// clean drops control and format characters (bidirectional overrides among
// them) but keeps line breaks and tabs.
func clean(s string) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, "?"), "\r", "\n")
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			return -1
		}
		return r
	}, s)
}

// defuse puts a zero width space after each @, so no mention works.
func defuse(s string) string { return strings.ReplaceAll(s, "@", "@\u200b") }

// backticks returns the longest run of backticks in s.
func backticks(s string) int {
	longest, n := 0, 0
	for _, r := range s {
		if r != '`' {
			n = 0
			continue
		}
		n++
		longest = max(longest, n)
	}
	return longest
}

// cell renders untrusted text as a code span in a table cell.
func cell(s string) string {
	s = strings.Join(strings.Fields(bounded(s, maxCell)), " ")
	if s == "" {
		return ""
	}
	// A pipe ends a cell even inside code, unless a backslash escapes it. A
	// backslash before it would escape that backslash, so drop those.
	parts := strings.Split(s, "|")
	for i := range parts[:len(parts)-1] {
		parts[i] = strings.TrimRight(parts[i], `\`)
	}
	s = strings.Join(parts, `\|`)
	q := strings.Repeat("`", backticks(s)+1)
	return q + " " + s + " " + q
}

// fence puts bounded text in a code block that its content cannot close.
func fence(s string) string {
	q := strings.Repeat("`", max(3, backticks(s)+1))
	return q + "text\n" + s + "\n" + q
}
