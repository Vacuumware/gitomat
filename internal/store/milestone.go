package store

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxMilestoneLen is the longest milestone value in characters.
const MaxMilestoneLen = 64

// CheckMilestone reports why m is not a valid milestone value: 1 to 64
// characters of valid UTF-8 without control characters or leading or trailing
// whitespace. Inner spaces are allowed so forge milestone titles fit unchanged.
func CheckMilestone(m string) error {
	switch {
	case m == "":
		return errors.New("milestone must not be empty")
	case !utf8.ValidString(m):
		return fmt.Errorf("milestone %q is not valid UTF-8", m)
	case utf8.RuneCountInString(m) > MaxMilestoneLen:
		return fmt.Errorf("milestone %q is longer than %d characters", m, MaxMilestoneLen)
	case strings.IndexFunc(m, unicode.IsControl) >= 0:
		return fmt.Errorf("milestone %q must not contain control characters", m)
	case strings.TrimFunc(m, unicode.IsSpace) != m:
		return fmt.Errorf("milestone %q must not start or end with whitespace", m)
	}
	return nil
}
