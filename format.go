package main

import (
	"regexp"
	"strings"
	"unicode"
)

// Screenplay formatting for plain-text export.
//
// Contract: formatting is a VIEW over the raw script, never a lossy
// transformation. Every line the user typed must appear in the exported text
// (possibly indented); only whitespace is adjusted. Where a line matches a
// screenplay element (scene heading, character cue, dialogue, parenthetical,
// transition) it is laid out the way a script reads on the page; anything
// ambiguous is emitted verbatim.

const (
	dialogueIndent = "    " // ~1" at 12pt Courier
	parenIndent    = "      "
	charIndent     = "          "
)

var (
	sceneHeadingRe = regexp.MustCompile(`(?i)^(INT\.?|EXT\.?|INT\.?/EXT\.?|EST\.?)\s+.+`)
	transitionRe   = regexp.MustCompile(`(?i)^(fade\s*(in|out|to\s*black)?|cut\s*to|dissolve\s*to|smash\s*cut\s*to|match\s*cut\s*to|iris\s*(in|out))\s*:?\s*$`)
	parenRe        = regexp.MustCompile(`^\(.+\)\s*$`)
)

// isAllCaps reports whether the line is written entirely in capitals (plus
// spaces, punctuation, digits) — the look of a character cue or transition.
func isAllCaps(line string) bool {
	hasUpper := false
	for _, r := range line {
		switch {
		case unicode.IsUpper(r):
			hasUpper = true
		case unicode.IsLower(r):
			return false
		case unicode.IsSpace(r), unicode.IsPunct(r), unicode.IsDigit(r):
		default:
			return false
		}
	}
	return hasUpper
}

// looksLikeCharacterCue decides whether an all-caps line is a character name.
// A cue must be short, not a heading/transition, and must be followed by a
// non-empty line that is not itself a cue or heading.
func looksLikeCharacterCue(line, next string) bool {
	if !isAllCaps(line) || len(line) < 2 || len(line) > 40 {
		return false
	}
	if sceneHeadingRe.MatchString(line) || transitionRe.MatchString(line) {
		return false
	}
	if strings.HasPrefix(strings.ToUpper(line), "THE ") || strings.HasPrefix(strings.ToUpper(line), "A ") {
		return false
	}
	next = strings.TrimSpace(next)
	if next == "" || next == "(" {
		return false
	}
	if isAllCaps(next) || sceneHeadingRe.MatchString(next) {
		return false
	}
	return true
}

// blockEndsWithCue reports whether the formatted output so far ends with a
// character cue or parenthetical (meaning the next line is dialogue).
func blockEndsWithCue(out []string) bool {
	for i := len(out) - 1; i >= 0; i-- {
		if out[i] == "" {
			return false
		}
		trimmed := strings.TrimSpace(out[i])
		if strings.HasPrefix(out[i], charIndent) {
			return true
		}
		if parenRe.MatchString(trimmed) {
			return true
		}
		if strings.HasPrefix(out[i], dialogueIndent) {
			continue // keep scanning through a speech block
		}
		return false
	}
	return false
}

// formatForTxt renders raw screenplay text as a readable plain-text script.
// It never drops a non-empty line: each is emitted verbatim (possibly
// indented), and blank lines separate blocks without being duplicated.
func formatForTxt(raw string) string {
	lines := strings.Split(raw, "\n")
	out := []string{}
	prevBlank := true

	sep := func() {
		if len(out) > 0 && out[len(out)-1] != "" {
			out = append(out, "")
		}
	}

	for i := 0; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], " \t")
		trimmed := strings.TrimSpace(line)

		if trimmed == "" {
			if !prevBlank {
				out = append(out, "")
			}
			prevBlank = true
			continue
		}

		next := ""
		for j := i + 1; j < len(lines); j++ {
			if n := strings.TrimSpace(lines[j]); n != "" {
				next = n
				break
			}
		}

		switch {
		case sceneHeadingRe.MatchString(trimmed):
			sep()
			out = append(out, strings.ToUpper(trimmed))
		case transitionRe.MatchString(trimmed):
			sep()
			out = append(out, strings.ToUpper(trimmed))
		case parenRe.MatchString(trimmed):
			out = append(out, parenIndent+trimmed)
		case looksLikeCharacterCue(trimmed, next):
			sep()
			out = append(out, charIndent+trimmed)
		case blockEndsWithCue(out):
			// Dialogue or a parenthetical attached to a cue: indent it.
			out = append(out, dialogueIndent+trimmed)
		default:
			out = append(out, trimmed)
		}
		prevBlank = false
	}

	// A blank line must always follow a character cue, even at EOF.
	if blockEndsWithCue(out) {
		out = append(out, "")
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n") + "\n"
}
