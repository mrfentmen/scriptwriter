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

// htmlEscape escapes text for safe embedding in HTML output.
func htmlEscape(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&#39;",
	)
	return r.Replace(s)
}

// classifyLine returns the screenplay element kind for one trimmed line
// given the next non-empty line, using the same heuristics as formatForTxt.
// Returns "heading", "transition", "cue", "paren", "dialogue", or "action".
func classifyLine(trimmed, next string) string {
	switch {
	case sceneHeadingRe.MatchString(trimmed):
		return "heading"
	case transitionRe.MatchString(trimmed):
		return "transition"
	case parenRe.MatchString(trimmed):
		return "paren"
	case looksLikeCharacterCue(trimmed, next):
		return "cue"
	default:
		return "action"
	}
}

// formatForHTML renders a script as a self-contained, print-friendly HTML
// page with the same layout as the .txt export: scene headings and
// transitions uppercase, character cues and dialogue indented. It is a view
// over the raw text — every line appears, nothing is dropped.
func formatForHTML(script *Script) string {
	title := strings.TrimSpace(script.Title)
	if title == "" {
		title = "Untitled Script"
	}
	byline := strings.TrimSpace(script.Byline)
	contact := strings.TrimSpace(script.Contact)

	var b strings.Builder
	b.WriteString("<!doctype html>\n<html lang=\"en\">\n<head>\n")
	b.WriteString("\t<meta charset=\"UTF-8\">\n")
	b.WriteString("\t<meta name=\"viewport\" content=\"width=device-width, initial-scale=1.0\">\n")
	b.WriteString("\t<title>" + htmlEscape(title) + "</title>\n")
	b.WriteString("\t<style>\n")
	b.WriteString("\t\tbody {font-family: Courier, monospace; margin: 0; padding: 2rem; background: #fff; color: #000; line-height: 1.4;}\n")
	b.WriteString("\t\t.screenplay {max-width: 720px; margin: 0 auto;}\n")
	b.WriteString("\t\t.title {text-align: center; text-transform: uppercase; font-weight: bold; font-size: 1.3rem; margin-bottom: 0.25rem;}\n")
	b.WriteString("\t\t.byline, .contact {text-align: center; margin: 0.1rem 0;}\n")
	b.WriteString("\t\t.heading {text-transform: uppercase; font-weight: bold; margin: 1.2rem 0 0.5rem;}\n")
	b.WriteString("\t\t.transition {text-transform: uppercase; text-align: right; font-weight: bold; margin: 1rem 0;}\n")
	b.WriteString("\t\t.cue {text-transform: uppercase; text-align: center; font-weight: bold; margin: 1rem 0 0.1rem;}\n")
	b.WriteString("\t\t.dialogue {margin: 0.1rem 3.5rem;}\n")
	b.WriteString("\t\t.paren {margin: 0.1rem 3rem; font-style: italic;}\n")
	b.WriteString("\t\t.action {margin: 0.4rem 0;}\n")
	b.WriteString("\t\t.pagebreak {page-break-before: always;}\n")
	b.WriteString("\t\t@media print {body {padding: 0;}}\n")
	b.WriteString("\t</style>\n</head>\n<body>\n")
	b.WriteString("\t<div class=\"screenplay\">\n")
	b.WriteString("\t\t<div class=\"title\">" + htmlEscape(title) + "</div>\n")
	if byline != "" {
		b.WriteString("\t\t<div class=\"byline\">" + htmlEscape(byline) + "</div>\n")
	}
	if contact != "" {
		b.WriteString("\t\t<div class=\"contact\">" + htmlEscape(contact) + "</div>\n")
	}
	b.WriteString("\t\t<div class=\"content\">\n")

	lines := strings.Split(script.Content, "\n")
	inSpeech := false
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" {
			inSpeech = false
			continue
		}
		next := ""
		for j := i + 1; j < len(lines); j++ {
			if n := strings.TrimSpace(lines[j]); n != "" {
				next = n
				break
			}
		}
		kind := classifyLine(trimmed, next)
		if kind == "cue" {
			inSpeech = true
		} else if kind == "heading" || kind == "transition" {
			inSpeech = false
		} else if inSpeech && kind == "action" {
			// After a cue, non-parenthetical text is dialogue.
			kind = "dialogue"
		}
		switch kind {
		case "heading":
			b.WriteString("\t\t\t<p class=\"heading\">" + htmlEscape(strings.ToUpper(trimmed)) + "</p>\n")
		case "transition":
			b.WriteString("\t\t\t<p class=\"transition\">" + htmlEscape(strings.ToUpper(trimmed)) + "</p>\n")
		case "cue":
			b.WriteString("\t\t\t<p class=\"cue\">" + htmlEscape(strings.ToUpper(trimmed)) + "</p>\n")
		case "paren":
			b.WriteString("\t\t\t<p class=\"paren\">" + htmlEscape(trimmed) + "</p>\n")
		case "dialogue":
			b.WriteString("\t\t\t<p class=\"dialogue\">" + htmlEscape(trimmed) + "</p>\n")
		default:
			b.WriteString("\t\t\t<p class=\"action\">" + htmlEscape(trimmed) + "</p>\n")
		}
	}

	b.WriteString("\t\t</div>\n\t</div>\n</body>\n</html>\n")
	return b.String()
}
