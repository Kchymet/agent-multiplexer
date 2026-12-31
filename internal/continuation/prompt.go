// Package continuation defines the exact host continuation vocabulary shared
// by the prompt producers and both goal observers.
package continuation

import "strings"

const (
	Restart       = "session restart"
	RestartPrompt = prefix + Restart + suffix
	prefix        = "You were interrupted ("
	suffix        = "). Re-read your goal and state, then continue from where you left off; don't redo finished work."
	Crash         = "runtime exited during a turn"
	Cancel        = "turn cancelled"
	Paused        = "assistant paused"
	Continue      = "assistant asked to continue"
	Killed        = "SIGKILL"
)

func Prompt(reason string) string {
	return prefix + reason + suffix
}

func IsPrompt(text string) bool {
	text = strings.TrimSpace(text)
	for _, reason := range []string{Restart, Crash, Cancel, Paused, Continue, Killed} {
		if text == Prompt(reason) {
			return true
		}
	}
	return false
}
