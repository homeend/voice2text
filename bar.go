package main

import "slices"

// The bar is a small button on the screen that shows what the app is doing. It starts, stops
// and cancels a dictation without taking the focus from the window that gets the text.

// barPositions are the places on the screen for it.
var barPositions = []string{"bottom", "bottom-left", "bottom-right", "left", "right", "top", "top-left", "top-right"}

// barView is what the bar should look like.
type barView struct {
	State    state
	Show     bool
	Position string
}

func (c Config) barView(s state) barView {
	return barView{s, c.Bar == "always" || c.Bar == "active" && s != stateIdle, c.BarPosition}
}

func (c Config) validBar() bool {
	return slices.Contains([]string{"always", "active", "never"}, c.Bar) && slices.Contains(barPositions, c.BarPosition)
}

// barActions are what can be done in each state, in the order of the buttons.
func barActions(s state) []event {
	switch s {
	case stateRecording:
		return []event{keyStop, keyCancel}
	case stateWorking:
		return []event{keyCancel}
	}
	return []event{keyStart}
}
