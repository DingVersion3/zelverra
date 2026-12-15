package rules

import (
	"strings"

	"github.com/DingVersion3/zelverra/internal/sources"
)

// ContainsWord reports whether phrase appears in text as a whole word or
// phrase, ignoring case: "java" matches "Java developer" but not
// "JavaScript".
//
// STUB: a plain case-insensitive substring match until the matching task
// lands.
func ContainsWord(text, phrase string) bool {
	phrase = strings.TrimSpace(phrase)
	return phrase != "" && strings.Contains(strings.ToLower(text), strings.ToLower(phrase))
}

// LevelOf reads a seniority level from a title's words ("Senior", "Jr.",
// "Engineer II"). known is false when the title names no level.
//
// STUB: knows no levels until the matching task lands.
func LevelOf(title string) (level Level, known bool) {
	return "", false
}

// Fits reports whether a posting has a work mode and location the user
// accepts. modes are the accepted work modes (empty: any); places are where
// the user can work onsite or hybrid (empty: anywhere); remoteFrom limits
// where a remote job may be based (empty: anywhere). A posting fits if any
// one of its work modes and locations does. A posting that gives no work
// mode or no location is not filtered on what it leaves out.
//
// STUB: accepts every posting until the matching task lands.
func Fits(p Posting, modes []sources.WorkMode, places, remoteFrom []string) bool {
	return true
}
