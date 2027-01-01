package pr

import "testing"

func TestParseRemote(t *testing.T) {
	for remote, want := range map[string]struct {
		name  string
		local bool
	}{
		"https://github.com/acme/widget.git":               {"github.com/acme/widget", false},
		"https://x-access-token:synthetic@github.com/a/b/": {"github.com/a/b", false},
		"ssh://git@github.com:22/acme/widget.git":          {"github.com/acme/widget", false},
		"git@github.com:acme/widget.git":                   {"github.com/acme/widget", false},
		"github.example.org:acme/widget":                   {"github.example.org/acme/widget", false},
		"/srv/git/origin.git":                              {"", true},
		"../origin.git":                                    {"", true},
		"file:///srv/git/origin.git":                       {"", true},
		"https://gitlab.example.org/group/sub/project.git": {"", false},
		"https://github.com/acme":                          {"", false},
		"git@github.com:widget":                            {"", false},
		"https://%zz":                                      {"", false},
	} {
		if name, local := parseRemote(remote); name != want.name || local != want.local {
			t.Errorf("parseRemote(%q) = %q, %v", remote, name, local)
		}
	}
}
