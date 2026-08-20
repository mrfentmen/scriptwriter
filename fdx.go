package main

import (
	"strconv"
	"strings"
)

// Final Draft (FDX) export.
//
// FDX is XML; the two things that matter for interoperability are the
// element types and the structure. Paragraph Type values are the standard
// Final Draft codes: 1 Scene Heading, 2 Action, 3 Character, 4 Dialogue,
// 5 Parenthetical, 6 Transition. Line classification mirrors format.go so
// the FDX layout matches the .txt and PDF exports. It is a view over the raw
// text — nothing is dropped.

func xmlEscape(s string) string {
	r := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		`"`, "&quot;",
		"'", "&apos;",
	)
	return r.Replace(s)
}

// lineType classifies one line using the same heuristics as format.go.
// Returns the FDX paragraph type code.
func lineType(trimmed, next string) int {
	switch {
	case sceneHeadingRe.MatchString(trimmed):
		return 1 // Scene Heading
	case transitionRe.MatchString(trimmed):
		return 6 // Transition
	case parenRe.MatchString(trimmed):
		return 5 // Parenthetical
	case looksLikeCharacterCue(trimmed, next):
		return 3 // Character
	default:
		return 2 // Action
	}
}

// formatForFDX renders a script as Final Draft XML.
func formatForFDX(script *Script) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="no" ?>` + "\n")
	b.WriteString(`<FinalDraft DocumentType="Script" Template="No" Version="1">` + "\n")

	title := strings.TrimSpace(script.Title)
	if title != "" {
		b.WriteString("  <Title>\n    <Content>\n")
		b.WriteString(`      <Paragraph Type="Title">` + "\n")
		b.WriteString(`        <Text>` + xmlEscape(title) + `</Text>` + "\n")
		b.WriteString("      </Paragraph>\n")
		b.WriteString("    </Content>\n  </Title>\n")
	}
	if logline := strings.TrimSpace(script.Logline); logline != "" {
		b.WriteString("  <Notes>\n")
		b.WriteString("    <Note>\n")
		b.WriteString("      <Text>" + xmlEscape(logline) + `</Text>` + "\n")
		b.WriteString("    </Note>\n  </Notes>\n")
	}

	b.WriteString("  <Content>\n")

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

		typ := lineType(trimmed, next)
		if typ == 3 { // Character
			inSpeech = true
		} else if typ == 1 || typ == 6 {
			inSpeech = false
		} else if inSpeech && typ == 2 {
			// After a character cue, non-parenthetical text is dialogue.
			typ = 4 // Dialogue
		}

		b.WriteString(`    <Paragraph Type="` + strconv.Itoa(typ) + `">` + "\n")
		b.WriteString("      <Text>" + xmlEscape(trimmed) + `</Text>` + "\n")
		b.WriteString("    </Paragraph>\n")
	}
	b.WriteString("  </Content>\n")
	b.WriteString("</FinalDraft>\n")
	return []byte(b.String())
}
