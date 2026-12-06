package maildir

import "testing"

func TestValidPreferencesAcceptsOnlyKnownValues(t *testing.T) {
	good := DefaultPreferences()
	if !validPreferences(good) {
		t.Fatalf("defaults refused: %+v", good)
	}
	for _, seconds := range []int{0, 5, 10, 20, 30} {
		next := good
		next.UndoSendSeconds = seconds
		next.ComposeMode = ComposeModeExpanded
		if !validPreferences(next) {
			t.Fatalf("undo %d with expanded refused", seconds)
		}
	}
	cases := map[string]func(*Preferences){
		"remote images":    func(p *Preferences) { p.RemoteImages = "always" },
		"compose mode":     func(p *Preferences) { p.ComposeMode = "floating" },
		"empty mode":       func(p *Preferences) { p.ComposeMode = "" },
		"undo seven":       func(p *Preferences) { p.UndoSendSeconds = 7 },
		"undo negative":    func(p *Preferences) { p.UndoSendSeconds = -10 },
		"undo too long":    func(p *Preferences) { p.UndoSendSeconds = 3600 },
		"negative version": func(p *Preferences) { p.Version = -1 },
	}
	for name, change := range cases {
		next := good
		change(&next)
		if validPreferences(next) {
			t.Fatalf("%s accepted: %+v", name, next)
		}
	}
}
