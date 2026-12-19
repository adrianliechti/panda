// macOS key events as DOM key events (as in examples/desktop).

package main

import (
	"unicode"

	"github.com/adrianliechti/scout/browser"
)

// macOS modifier flags (NSEventModifierFlags).
const (
	macShift   = 1 << 17
	macControl = 1 << 18
	macOption  = 1 << 19
	macCommand = 1 << 20
)

// modifiers converts macOS modifier flags to scout's (CDP's) bit field:
// Alt 1, Ctrl 2, Meta 4, Shift 8.
func modifiers(flags uint64) int {
	m := 0
	if flags&macOption != 0 {
		m |= 1
	}
	if flags&macControl != 0 {
		m |= 2
	}
	if flags&macCommand != 0 {
		m |= 4
	}
	if flags&macShift != 0 {
		m |= 8
	}
	return m
}

// macNamedKeys are the keys that don't type text (or not only), by macOS
// virtual key code.
var macNamedKeys = map[int]browser.KeyInit{
	36:  {Key: "Enter", Code: "Enter", KeyCode: 13, Text: "\r"},
	76:  {Key: "Enter", Code: "NumpadEnter", KeyCode: 13, Text: "\r", Location: 3},
	48:  {Key: "Tab", Code: "Tab", KeyCode: 9},
	49:  {Key: " ", Code: "Space", KeyCode: 32, Text: " "},
	51:  {Key: "Backspace", Code: "Backspace", KeyCode: 8},
	53:  {Key: "Escape", Code: "Escape", KeyCode: 27},
	117: {Key: "Delete", Code: "Delete", KeyCode: 46},
	123: {Key: "ArrowLeft", Code: "ArrowLeft", KeyCode: 37},
	124: {Key: "ArrowRight", Code: "ArrowRight", KeyCode: 39},
	125: {Key: "ArrowDown", Code: "ArrowDown", KeyCode: 40},
	126: {Key: "ArrowUp", Code: "ArrowUp", KeyCode: 38},
	115: {Key: "Home", Code: "Home", KeyCode: 36},
	119: {Key: "End", Code: "End", KeyCode: 35},
	116: {Key: "PageUp", Code: "PageUp", KeyCode: 33},
	121: {Key: "PageDown", Code: "PageDown", KeyCode: 34},
}

// macCodes are the physical keys (KeyboardEvent.code) of the ANSI layout,
// by macOS virtual key code.
var macCodes = map[int]string{
	0: "KeyA", 1: "KeyS", 2: "KeyD", 3: "KeyF", 4: "KeyH", 5: "KeyG", 6: "KeyZ", 7: "KeyX",
	8: "KeyC", 9: "KeyV", 11: "KeyB", 12: "KeyQ", 13: "KeyW", 14: "KeyE", 15: "KeyR",
	16: "KeyY", 17: "KeyT", 18: "Digit1", 19: "Digit2", 20: "Digit3", 21: "Digit4",
	22: "Digit6", 23: "Digit5", 24: "Equal", 25: "Digit9", 26: "Digit7", 27: "Minus",
	28: "Digit8", 29: "Digit0", 30: "BracketRight", 31: "KeyO", 32: "KeyU",
	33: "BracketLeft", 34: "KeyI", 35: "KeyP", 37: "KeyL", 38: "KeyJ", 39: "Quote",
	40: "KeyK", 41: "Semicolon", 42: "Backslash", 43: "Comma", 44: "Slash", 45: "KeyN",
	46: "KeyM", 47: "Period", 50: "Backquote",
}

// macKey describes a macOS key event as a DOM one: keyCode is the event's
// virtual key code, chars the text it types and flags its modifier flags.
// It reports false for keys scout has no use for, such as dead keys.
func macKey(keyCode int, chars string, flags uint64) (browser.KeyInit, bool) {
	mods := modifiers(flags)
	if k, ok := macNamedKeys[keyCode]; ok {
		k.Modifiers = mods
		return k, true
	}
	r := []rune(chars)
	// Function keys and the like type characters of the private use area.
	if len(r) == 0 || r[0] < 0x20 || r[0] == 0x7f || (r[0] >= 0xf700 && r[0] <= 0xf8ff) {
		return browser.KeyInit{}, false
	}
	k := browser.KeyInit{Key: chars, Text: chars, Code: macCodes[keyCode], Modifiers: mods}
	switch c := k.Code; {
	case len(c) == 4 && c[:3] == "Key":
		k.KeyCode = int(c[3])
	case len(c) == 6 && c[:5] == "Digit":
		k.KeyCode = int(c[5])
	case len(r) == 1 && r[0] < 0x80 && unicode.IsLetter(r[0]):
		k.KeyCode = int(unicode.ToUpper(r[0]))
	}
	return k, true
}
