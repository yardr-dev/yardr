package config

import (
	"fmt"
	"path/filepath"
	"strings"
)

// SessionName names the files of a crew member's session: of its line session
// where user is "", else of the session it keeps for that user. No two sessions
// share a name, also on a file system that takes a capital for the small
// letter: every byte but a small letter, a digit, ".", "-" and "_" is written
// as % and its number, and the @ between the two names is none of either.
func SessionName(member, user string) string {
	if user == "" {
		return coded(member)
	}
	return coded(member) + "@" + coded(user)
}

func coded(name string) string {
	var b strings.Builder
	for _, c := range []byte(name) {
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte(".-_", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02x", c)
		}
	}
	return b.String()
}

// LiveFile is where the session called name (SessionName) says what it is
// writing, in the yard at home (docs/api.md, "A crew member's text, live").
func LiveFile(home, name string) string { return filepath.Join(home, "live", name+".json") }
