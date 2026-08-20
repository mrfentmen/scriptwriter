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
	pdfMargin = 72.0 // 1in
	pdfLineH  = 12.0 // 12pt leading
	pdfCharW  = 7.2  // Courier 12pt advance width (600/1000 em)
)

// pdfPage is a physical page size. Letter is the US default (8.5x11in);
// A4 is the ISO standard (210x297mm). Characters per line and lines per
// page derive from the page dimensions, so either size lays out correctly.
type pdfPage struct {
	Name string
	W, H float64
}

var (
	pdfLetter = pdfPage{Name: "letter", W: 612.0, H: 792.0}
	pdfA4     = pdfPage{Name: "a4", W: 595.28, H: 841.89}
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
func contentStream(lines []string, firstLineY float64) string {
	var b strings.Builder
	b.WriteString("BT\n/F1 12 Tf\n")
	fmt.Fprintf(&b, "%.1f %.1f Td\n", pdfMargin, firstLineY)
	for i, ln := range lines {
		if i > 0 {
			b.WriteString("0 -12 Td\n")
		}
		b.WriteString("(" + pdfEscape(pdfSanitize(ln)) + ") Tj\n")
	}
	b.WriteString("ET\n")
	return b.String()
}

// center pads a line to the page width so it reads as centered in a
// monospace PDF.
func center(line string, width int) string {
	if len(line) >= width {
		return line
	}
	return strings.Repeat(" ", (width-len(line))/2) + line
}

// chunk splits a block into pages of at most linesPerPage lines.
func chunk(block []string, linesPerPage int) [][]string {
	var pages [][]string
	if len(block) == 0 {
		return [][]string{{}}
	}
	for i := 0; i < len(block); i += linesPerPage {
		end := i + linesPerPage
		if end > len(block) {
			end = len(block)
		}
		pages = append(pages, block[i:end])
	}
	return pages
}

// formatScriptPDF renders a script as a multi-page PDF on Letter (8.5x11in),
// the US screenplay default.
func formatScriptPDF(script *Script) []byte {
	return formatScriptPDFSize(script, pdfLetter)
}

// formatScriptPDFSize renders a script as a multi-page PDF at the given page
// size. When the script has any title-page metadata (title, byline, contact,
// logline), a centered title page is emitted first and the script starts on a
// fresh page. Otherwise the title leads page one. Content is the same
// formatted layout as the .txt export, re-wrapped to the page width.
func formatScriptPDFSize(script *Script, page pdfPage) []byte {
	title := strings.ToUpper(strings.TrimSpace(script.Title))
	byline := strings.TrimSpace(script.Byline)
	contact := strings.TrimSpace(script.Contact)
	logline := strings.TrimSpace(script.Logline)

	charsPerLine := int((page.W - 2*pdfMargin) / pdfCharW)
	linesPerPage := int((page.H - 2*pdfMargin) / pdfLineH)
	firstLineY := page.H - pdfMargin

	// Title-page block.
	titleBlock := []string{}
	if title != "" {
		titleBlock = append(titleBlock, "")
		titleBlock = append(titleBlock, center(title, charsPerLine))
		if byline != "" {
			titleBlock = append(titleBlock, center(byline, charsPerLine))
		}
		if contact != "" {
			titleBlock = append(titleBlock, center(contact, charsPerLine))
		}
		if logline != "" {
			titleBlock = append(titleBlock, "")
			titleBlock = append(titleBlock, wrapLine(logline, charsPerLine)...)
		}
		titleBlock = append(titleBlock, "")
	}

	raw := formatForTxt(script.Content)
	var contentLines []string
	for _, ln := range strings.Split(raw, "\n") {
		contentLines = append(contentLines, wrapLine(ln, charsPerLine)...)
	}
	for len(contentLines) > 0 && contentLines[len(contentLines)-1] == "" {
		contentLines = contentLines[:len(contentLines)-1]
	}

	pages := [][]string{}
	if len(titleBlock) > 0 {
		pages = append(pages, chunk(titleBlock, linesPerPage)...)
	}
	if len(contentLines) > 0 {
		pages = append(pages, chunk(contentLines, linesPerPage)...)
	}
	if len(pages) == 0 {
		pages = [][]string{{}}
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
			page.W, page.H, contentStart+len(pages), contentStart+i))
	}
	// content streams
	for _, p := range pages {
		stream := contentStream(p, firstLineY)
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
