package main

import (
	"fmt"
	"strings"
)

// Minimal screenplay PDF export.
//
// Deliberately dependency-free: Courier is one of the PDF base-14 fonts, so
// no font embedding or third-party library is needed. Output is written
// uncompressed so the text stays directly readable (and testable), and it
// renders the same formatted layout the .txt export produces: 8.5x11",
// 1-inch margins, 12pt Courier, 65 characters per line, 54 lines per page.
// The .txt export remains the canonical durable copy (Vow #9); PDF is a
// presentation format and, for non-Latin-1 characters, an approximation.

const (
	pdfPageW         = 612.0  // 8.5in
	pdfPageH         = 792.0  // 11in
	pdfMargin        = 72.0   // 1in
	pdfLineH         = 12.0   // 12pt leading
	pdfCharW         = 7.2    // Courier 12pt advance width (600/1000 em)
	pdfCharsPerLine  = 65     // (612 - 144) / 7.2
	pdfLinesPerPage  = 54     // (792 - 144) / 12
	pdfFirstLineY    = 720.0  // 792 - 72
)

// pdfEscape escapes PDF literal-string special characters.
func pdfEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `(`, `\(`)
	s = strings.ReplaceAll(s, `)`, `\)`)
	return s
}

// pdfSanitize maps characters outside Courier's standard encoding to '?' so
// the file never contains bytes that break a PDF reader.
func pdfSanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r > 0xFF {
			b.WriteByte('?')
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// wrapLine hard-wraps a line to at most width characters, preserving the
// text exactly (splitting mid-word when necessary).
func wrapLine(line string, width int) []string {
	if len(line) <= width {
		return []string{line}
	}
	out := []string{}
	for len(line) > width {
		out = append(out, line[:width])
		line = line[width:]
	}
	return append(out, line)
}

// contentStream renders one page's lines as a PDF content stream.
func contentStream(lines []string) string {
	var b strings.Builder
	b.WriteString("BT\n/F1 12 Tf\n")
	fmt.Fprintf(&b, "%.1f %.1f Td\n", pdfMargin, pdfFirstLineY)
	for i, ln := range lines {
		if i > 0 {
			b.WriteString("0 -12 Td\n")
		}
		b.WriteString("(" + pdfEscape(pdfSanitize(ln)) + ") Tj\n")
	}
	b.WriteString("ET\n")
	return b.String()
}

// formatScriptPDF renders a script as a multi-page PDF. The title is shown
// on the first page; content is the same formatted layout as the .txt
// export.
func formatScriptPDF(script *Script) []byte {
	title := strings.ToUpper(strings.TrimSpace(script.Title))
	raw := formatForTxt(script.Content)

	var wrapped []string
	if title != "" {
		wrapped = append(wrapped, title, "")
	}
	for _, ln := range strings.Split(raw, "\n") {
		wrapped = append(wrapped, wrapLine(ln, pdfCharsPerLine)...)
	}
	for len(wrapped) > 0 && wrapped[len(wrapped)-1] == "" {
		wrapped = wrapped[:len(wrapped)-1]
	}

	var pages [][]string
	if len(wrapped) == 0 {
		pages = [][]string{{}}
	} else {
		for i := 0; i < len(wrapped); i += pdfLinesPerPage {
			end := i + pdfLinesPerPage
			if end > len(wrapped) {
				end = len(wrapped)
			}
			pages = append(pages, wrapped[i:end])
		}
	}

	var sb strings.Builder
	sb.WriteString("%PDF-1.4\n")
	offsets := []int{}
	writeObj := func(body string) {
		offsets = append(offsets, sb.Len())
		fmt.Fprintf(&sb, "%d 0 obj\n%s\nendobj\n", len(offsets), body)
	}

	// 1: catalog
	writeObj("<< /Type /Catalog /Pages 2 0 R >>")
	// 2: pages tree
	kids := make([]string, len(pages))
	for i := range pages {
		kids[i] = fmt.Sprintf("%d 0 R", 3+i)
	}
	writeObj(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(pages)))
	// 3..3+N-1: page objects; content streams follow the page objects; font last.
	contentStart := 3 + len(pages)
	for i := range pages {
		writeObj(fmt.Sprintf(
			"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.0f %.0f]"+
				" /Resources << /Font << /F1 %d 0 R >> >> /Contents %d 0 R >>",
			pdfPageW, pdfPageH, contentStart+len(pages), contentStart+i))
	}
	// content streams
	for _, p := range pages {
		stream := contentStream(p)
		writeObj(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream))
	}
	// font
	writeObj("<< /Type /Font /Subtype /Type1 /BaseFont /Courier >>")

	// xref table
	xrefOffset := sb.Len()
	sb.WriteString("xref\n")
	fmt.Fprintf(&sb, "0 %d\n", len(offsets)+1)
	sb.WriteString("0000000000 65535 f \n")
	for _, off := range offsets {
		fmt.Fprintf(&sb, "%010d 00000 n \n", off)
	}
	sb.WriteString("trailer\n")
	fmt.Fprintf(&sb, "<< /Size %d /Root 1 0 R >>\n", len(offsets)+1)
	sb.WriteString("startxref\n")
	fmt.Fprintf(&sb, "%d\n%%%%EOF\n", xrefOffset)

	return []byte(sb.String())
}
