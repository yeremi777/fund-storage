package ledger

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

const (
	pageWidth  = 842.0
	pageHeight = 595.0
	pageMargin = 28.0
	fontSize   = 7.0
	leading    = 9.0
	cellPad    = 2.0
	rowPad     = 3.0
	footerGap  = 14.0
)

// Helvetica advance widths per 1000 units for the characters from space to tilde.
var helveticaWidths = [95]int{
	278, 278, 355, 556, 556, 889, 667, 191, 333, 333, 389, 584, 278, 333, 278, 278,
	556, 556, 556, 556, 556, 556, 556, 556, 556, 556, 278, 278, 584, 584, 584, 556,
	1015, 667, 667, 722, 722, 667, 611, 778, 722, 278, 500, 667, 556, 833, 722, 778,
	667, 778, 722, 667, 611, 722, 667, 944, 667, 667, 611, 278, 278, 278, 469, 556,
	333, 556, 556, 500, 556, 556, 278, 556, 556, 222, 222, 500, 222, 833, 556, 556,
	556, 556, 333, 500, 278, 556, 500, 722, 500, 500, 500, 334, 260, 334, 584,
}

// Text that WinAnsi cannot show is replaced by a question mark.
func winAnsi(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 0x20 && r <= 0x7e) || (r >= 0xa0 && r <= 0xff) {
			b.WriteRune(r)
		} else if r == '\t' || r == '\n' || r == '\r' {
			b.WriteByte(' ')
		} else {
			b.WriteByte('?')
		}
	}
	return b.String()
}

func runeWidth(r rune) float64 {
	if r >= 0x20 && r <= 0x7e {
		return float64(helveticaWidths[r-0x20]) * fontSize / 1000
	}
	return 556 * fontSize / 1000
}

func textWidth(s string) float64 {
	var w float64
	for _, r := range s {
		w += runeWidth(r)
	}
	return w
}

// Words are packed greedily and a word wider than the line is cut at the width.
func wrap(text string, width float64) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(text) {
		for textWidth(word) > width {
			cut, used := 0, 0.0
			for _, r := range word {
				if used+runeWidth(r) > width && cut > 0 {
					break
				}
				used += runeWidth(r)
				cut += len(string(r))
			}
			if line != "" {
				lines, line = append(lines, line), ""
			}
			lines, word = append(lines, word[:cut]), word[cut:]
		}
		switch {
		case line == "":
			line = word
		case textWidth(line+" "+word) <= width:
			line += " " + word
		default:
			lines, line = append(lines, line), word
		}
	}
	return append(lines, line)
}

func literal(s string) string {
	var b strings.Builder
	b.WriteByte('(')
	for _, r := range s {
		switch {
		case r == '(' || r == ')' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x80:
			b.WriteRune(r)
		default:
			fmt.Fprintf(&b, "\\%03o", r)
		}
	}
	b.WriteByte(')')
	return b.String()
}

type page struct{ ops bytes.Buffer }

func (p *page) text(x, y float64, s string) {
	if s != "" {
		fmt.Fprintf(&p.ops, "BT /F1 %.1f Tf 1 0 0 1 %.2f %.2f Tm %s Tj ET\n", fontSize, x, y, literal(s))
	}
}

func (p *page) rule(y float64) {
	fmt.Fprintf(&p.ops, "0.8 G 0.4 w %.2f %.2f m %.2f %.2f l S 0 G\n", pageMargin, y, pageWidth-pageMargin, y)
}

type layout struct {
	pages []*page
	y     float64
	st    Statement
}

func (l *layout) newPage() {
	p := &page{}
	l.pages = append(l.pages, p)
	top := pageHeight - pageMargin
	fmt.Fprintf(&p.ops, "BT /F1 12 Tf 1 0 0 1 %.2f %.2f Tm %s Tj ET\n", pageMargin, top-12, literal(reportTitle))
	fields := l.st.fields()
	lines := [][]field{fields[:3], fields[3:4], fields[4:]}
	y := top - 26
	for _, line := range lines {
		var parts []string
		for _, f := range line {
			parts = append(parts, f.Label+": "+f.Cell.String())
		}
		p.text(pageMargin, y, winAnsi(strings.Join(parts, " | ")))
		y -= 11
	}
	headingHeight := leading + 2*rowPad
	fmt.Fprintf(&p.ops, "0.88 g %.2f %.2f %.2f %.2f re f 0 g\n", pageMargin, y-headingHeight+4, pageWidth-2*pageMargin, headingHeight)
	l.cells(p, y+4, columnTitles())
	l.y = y + 4 - headingHeight
}

func columnTitles() [][]string {
	var out [][]string
	for _, c := range columns {
		out = append(out, []string{c.Title})
	}
	return out
}

func (l *layout) cells(p *page, top float64, cells [][]string) {
	x := pageMargin
	for i, lines := range cells {
		for k, line := range lines {
			textX := x + cellPad
			if columns[i].Amount {
				textX = x + columns[i].Width - cellPad - textWidth(line)
			}
			p.text(textX, top-rowPad-fontSize-float64(k)*leading+1, line)
		}
		x += columns[i].Width
	}
}

func (l *layout) row(e Entry) {
	var cells [][]string
	height := 1
	for i, c := range e.cells() {
		text := winAnsi(c.String())
		if columns[i].Amount {
			cells = append(cells, []string{text})
			continue
		}
		cells = append(cells, wrap(text, columns[i].Width-2*cellPad))
		height = max(height, len(cells[i]))
	}
	h := float64(height)*leading + 2*rowPad
	if l.y-h < pageMargin+footerGap {
		l.newPage()
	}
	p := l.pages[len(l.pages)-1]
	l.cells(p, l.y, cells)
	l.y -= h
	p.rule(l.y)
}

func writePDF(st Statement) ([]byte, error) {
	l := &layout{st: st}
	l.newPage()
	for _, e := range st.Entries {
		l.row(e)
	}
	var objects []string
	kids := make([]string, len(l.pages))
	for i := range l.pages {
		kids[i] = strconv.Itoa(4+2*i) + " 0 R"
	}
	objects = append(objects,
		"<< /Type /Catalog /Pages 2 0 R >>",
		fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(l.pages)),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
	for i, p := range l.pages {
		p.text(pageMargin, pageMargin-fontSize, fmt.Sprintf("Page %d of %d", i+1, len(l.pages)))
		objects = append(objects,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %.0f %.0f] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", pageWidth, pageHeight, 5+2*i),
			fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", p.ops.Len()-1, strings.TrimSuffix(p.ops.String(), "\n")))
	}
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objects))
	for i, body := range objects {
		offsets[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, body)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return out.Bytes(), nil
}
