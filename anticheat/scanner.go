// Spots a session's flag in console output, even when it arrives split
// across several chunks.

package anticheat

import "strings"

// FlagScanner detects a flag even when it is split across terminal output chunks.
// Use one scanner per session and reset it when switching challenges. Calls
// must be serialized by the owner.
type FlagScanner struct {
	tail string
}

func (s *FlagScanner) Observe(expected, output string) bool {
	if expected == "" {
		s.Reset()
		return false
	}

	combined := s.tail + output
	found := strings.Contains(combined, expected)
	keep := len(expected) - 1

	if len(combined) > keep {
		combined = combined[len(combined)-keep:]
	}

	s.tail = combined
	return found
}

func (s *FlagScanner) Reset() { s.tail = "" }
