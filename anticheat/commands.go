// Rebuilds the commands a solver types from raw terminal traffic, so
// telemetry can show which command found a flag.

package anticheat

import (
	"strings"
	"sync"
)

// CommandTracker reconstructs terminal commands from typing and tab completion.
// Its zero value is ready to use.
type CommandTracker struct {
	mu          sync.Mutex
	buffer      []rune
	lastCommand string
	tabPending  bool
}

// SetFallbackCommand uses caller-provided context only if no terminal command
// has been observed.
func (tracker *CommandTracker) SetFallbackCommand(command string) {
	tracker.mu.Lock()
	defer tracker.mu.Unlock()

	if tracker.lastCommand != "" {
		return
	}

	if command = stripTerminalControlCodes(strings.TrimSpace(command)); command != "" {
		tracker.lastCommand = command
	}
}

func (tracker *CommandTracker) LastCommand() string {
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	return stripTerminalControlCodes(tracker.lastCommand)
}

func (tracker *CommandTracker) TrackInput(input string) {
	if input == "" {
		return
	}

	input = sanitizeCommandInput(input)

	if input == "" {
		return
	}

	tracker.mu.Lock()
	defer tracker.mu.Unlock()

	for _, r := range input {
		switch r {
		case '\t':
			tracker.tabPending = true

		case '\r', '\n':
			tracker.tabPending = false
			cmd := strings.TrimSpace(string(tracker.buffer))
			if cmd != "" {
				tracker.lastCommand = cmd
			}
			tracker.buffer = tracker.buffer[:0]

		case 0x08, 0x7f:
			tracker.tabPending = false
			if len(tracker.buffer) > 0 {
				tracker.buffer = tracker.buffer[:len(tracker.buffer)-1]
			}
		default:
			tracker.tabPending = false
			if r >= 0x20 {
				tracker.buffer = append(tracker.buffer, r)
			}
		}
	}
}

func (tracker *CommandTracker) TrackOutput(output string) {
	if output == "" {
		return
	}

	tracker.mu.Lock()
	defer tracker.mu.Unlock()

	if !tracker.tabPending {
		return
	}

	if strings.ContainsAny(output, "\r\n") {
		tracker.tabPending = false
		return
	}

	cleaned := stripTerminalControlCodes(output)

	if cleaned == "" {
		tracker.tabPending = false
		return
	}

	buf := string(tracker.buffer)

	if buf != "" {
		if idx := strings.Index(cleaned, buf); idx >= 0 {
			cleaned = cleaned[idx:]
		}
	}

	if strings.HasPrefix(cleaned, buf) {
		tracker.buffer = []rune(cleaned)
	} else {
		tracker.buffer = append(tracker.buffer, []rune(cleaned)...)
	}

	if cmd := strings.TrimSpace(string(tracker.buffer)); cmd != "" {
		tracker.lastCommand = cmd
	}

	tracker.tabPending = false
}

func sanitizeCommandInput(input string) string {
	if input == "" {
		return ""
	}

	var b strings.Builder
	b.Grow(len(input))

	for i := 0; i < len(input); i++ {
		ch := input[i]
		if ch == 0x1b {
			i++
			if i >= len(input) {
				break
			}
			next := input[i]
			switch next {
			case '[':
				for i+1 < len(input) {
					i++
					if input[i] >= 0x40 && input[i] <= 0x7E {
						break
					}
				}
			case ']':
				for i+1 < len(input) {
					i++
					if input[i] == 0x07 {
						break
					}
					if input[i] == 0x1b && i+1 < len(input) && input[i+1] == '\\' {
						i++
						break
					}
				}
			default:
				// swallow the escape and the following byte
			}
			continue
		}
		switch ch {
		case '\r', '\n', '\t', 0x08, 0x7f:
			b.WriteByte(ch)
		default:
			if ch < 0x20 {
				continue
			}
			b.WriteByte(ch)
		}
	}

	return b.String()
}

func stripTerminalControlCodes(input string) string {
	if input == "" {
		return ""
	}

	var b strings.Builder
	b.Grow(len(input))

	for i := 0; i < len(input); i++ {
		ch := input[i]
		if ch == 0x1b {
			i++
			if i >= len(input) {
				break
			}
			next := input[i]
			switch next {
			case '[':
				for i+1 < len(input) {
					i++
					if input[i] >= 0x40 && input[i] <= 0x7E {
						break
					}
				}
			case ']':
				for i+1 < len(input) {
					i++
					if input[i] == 0x07 {
						break
					}
					if input[i] == 0x1b && i+1 < len(input) && input[i+1] == '\\' {
						i++
						break
					}
				}
			default:
				// swallow the escape and the following byte
			}
			continue
		}
		if ch < 0x20 || ch == 0x7f {
			continue
		}
		b.WriteByte(ch)
	}

	return strings.TrimSpace(b.String())
}
