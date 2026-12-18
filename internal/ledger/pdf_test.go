package ledger

import (
	"bytes"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

var (
	showPattern   = regexp.MustCompile(`\(((?:\\.|[^\\)])*)\) Tj`)
	escapePattern = regexp.MustCompile(`\\([0-7]{3}|.)`)
	xrefPattern   = regexp.MustCompile(`(?s)xref\n0 (\d+)\n(.*?)trailer`)
)

// The text of each page in drawing order, after the structure of the file is checked.
func readPDF(t *testing.T, data []byte) [][]string {
	t.Helper()
	if !bytes.HasPrefix(data, []byte("%PDF-1.4\n")) || !bytes.HasSuffix(data, []byte("%%EOF\n")) {
		t.Fatalf("file does not start with a PDF header and end with EOF")
	}
	xref := xrefPattern.FindSubmatch(data)
	if xref == nil {
		t.Fatal("no cross-reference table")
	}
	count, _ := strconv.Atoi(string(xref[1]))
	entries := strings.Split(strings.TrimSuffix(string(xref[2]), "\n"), "\n")
	if len(entries) != count {
		t.Fatalf("%d xref entries for %d objects", len(entries), count)
	}
	for i, entry := range entries[1:] {
		offset, err := strconv.Atoi(entry[:10])
		if err != nil || len(entry) != 19 || !bytes.HasPrefix(data[offset:], []byte(fmt.Sprintf("%d 0 obj\n", i+1))) {
			t.Fatalf("xref entry %d %q does not point at its object", i+1, entry)
		}
	}
	startxref := regexp.MustCompile(`startxref\n(\d+)\n`).FindSubmatch(data)
	if startxref == nil || !bytes.HasPrefix(data[atoi(startxref[1]):], []byte("xref\n")) {
		t.Fatal("startxref does not point at the table")
	}
	var pages [][]string
	for _, stream := range regexp.MustCompile(`(?s)stream\n(.*?)\nendstream`).FindAllSubmatch(data, -1) {
		var texts []string
		for _, m := range showPattern.FindAllSubmatch(stream[1], -1) {
			texts = append(texts, unescape(m[1]))
		}
		pages = append(pages, texts)
	}
	if got := bytes.Count(data, []byte("/Type /Page ")); got != len(pages) || !bytes.Contains(data, []byte(fmt.Sprintf("/Count %d", len(pages)))) {
		t.Fatalf("%d page objects for %d content streams", got, len(pages))
	}
	return pages
}

func atoi(b []byte) int {
	n, _ := strconv.Atoi(string(b))
	return n
}

func unescape(raw []byte) string {
	return escapePattern.ReplaceAllStringFunc(string(raw), func(m string) string {
		if len(m) == 4 {
			n, _ := strconv.ParseUint(m[1:], 8, 8)
			return string(rune(n))
		}
		return m[1:]
	})
}

func pdfReport(t *testing.T, source *fakeSource, query string) ([][]string, []byte, http.Header) {
	t.Helper()
	w := get(newServer(source), "/api/v1/reports?format=pdf"+query, "alice")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	return readPDF(t, w.Body.Bytes()), w.Body.Bytes(), w.Header()
}

func squash(s string) string { return strings.Join(strings.Fields(s), "") }

// A page splits into its heading, the entry text and the footer.
func splitPage(t *testing.T, texts []string) (heading, body []string, footer string) {
	t.Helper()
	first := slices.Index(texts, columns[0].Title)
	if first < 0 || len(texts) < first+len(columns)+1 {
		t.Fatalf("page has no column headings: %q", texts)
	}
	for i, c := range columns {
		if texts[first+i] != c.Title {
			t.Fatalf("column %d heading %q", i, texts[first+i])
		}
	}
	return texts[:first], texts[first+len(columns) : len(texts)-1], texts[len(texts)-1]
}

func manyEntries(n int) []Entry {
	entries := []Entry{deposit(1, alice, "2026-03-01T10:00:00+07:00", "2026-03-01", 1000000000)}
	for i := 0; i < n; i++ {
		confirmed := time.Date(2026, 3, 2, 10, 0, 0, 0, wib).Add(time.Duration(i) * time.Minute).Format(time.RFC3339)
		switch i % 3 {
		case 0:
			e := deposit(int64(i+2), alice, confirmed, "2026-03-02", int64(1000+i))
			e.SourceID = fmt.Sprintf("a1b2c3d4-0000-4000-8000-%012d", i)
			e.Description = "Deposit by bank transfer, " + strings.Repeat("a long description ", 1+i%5)
			entries = append(entries, e)
		case 1:
			e := expense(int64(i), confirmed, "2026-03-02", int64(100+i))
			e.SourceID = fmt.Sprintf("b1b2c3d4-0000-4000-8000-%012d", i)
			entries = append(entries, e)
		default:
			e := refund(int64(i), alice, confirmed, "2026-03-02", int64(10+i))
			e.SourceID = fmt.Sprintf("c1b2c3d4-0000-4000-8000-%012d", i)
			entries = append(entries, e)
		}
	}
	return entries
}

func TestPDFHasTheMediaTypeAndAFilename(t *testing.T) {
	_, _, header := pdfReport(t, exampleSource(), "&as_of=2026-04-03")
	if header.Get("Content-Type") != pdfType || header.Get("Content-Disposition") != `attachment; filename="fund-ledger-2026-04-03.pdf"` {
		t.Fatalf("headers %v", header)
	}
}

func TestPDFUsesTheHelveticaCoreFont(t *testing.T) {
	_, data, _ := pdfReport(t, exampleSource(), "")
	if !bytes.Contains(data, []byte("/BaseFont /Helvetica")) || !bytes.Contains(data, []byte("/Encoding /WinAnsiEncoding")) {
		t.Fatal("font is not the Helvetica core font")
	}
}

func TestPDFRowsMatchTheAPI(t *testing.T) {
	source := exampleSource()
	pages, _, _ := pdfReport(t, source, "&year=2026&month=4&member_id="+alice)
	if len(pages) != 1 {
		t.Fatalf("%d pages", len(pages))
	}
	heading, body, footer := splitPage(t, pages[0])
	headingText := strings.Join(heading, "\n")
	for _, want := range []string{reportTitle, "Currency: IDR", "Time zone: WIB (UTC+07:00)", "Confirmed before: 2026-04-10 12:00:00",
		"Filters: year 2026, month 4, member " + alice, "Closing balance: 290,000", "Filtered inflow: 300,000", "Filtered outflow: 50,000"} {
		if !strings.Contains(headingText, want) {
			t.Fatalf("heading lacks %q:\n%s", want, headingText)
		}
	}
	if footer != "Page 1 of 1" {
		t.Fatalf("footer %q", footer)
	}
	api := decode(t, get(newServer(source), "/api/v1/ledger?year=2026&month=4&member_id="+alice, "alice"))
	var want []string
	for _, raw := range api["entries"].([]any) {
		e := raw.(map[string]any)
		want = append(want, e["ledger_id"].(string), e["source_id"].(string), "2026-04-0"+map[string]string{"deposit": "1 10:00:00", "refund": "4 10:00:00"}[e["kind"].(string)],
			e["date"].(string), e["kind"].(string), e["member_id"].(string), e["member_name"].(string), e["description"].(string),
			formatIDR(int64(e["inflow"].(float64))), formatIDR(int64(e["outflow"].(float64))), formatIDR(int64(e["balance"].(float64))))
	}
	if got, expected := squash(strings.Join(body, "")), squash(strings.Join(want, "")); got != expected {
		t.Fatalf("body %q\nwant %q", got, expected)
	}
}

func TestPDFRepeatsHeadingsOnEveryPageAndKeepsRowsWhole(t *testing.T) {
	source := &fakeSource{entries: manyEntries(150), at: at("2026-04-10T12:00:00+07:00")}
	pages, _, _ := pdfReport(t, source, "")
	if len(pages) < 3 {
		t.Fatalf("%d pages", len(pages))
	}
	st := Build(source.entries, source.at, Filter{})
	var rows []string
	for _, e := range st.Entries {
		var cells []string
		for _, c := range e.cells() {
			cells = append(cells, c.String())
		}
		rows = append(rows, squash(strings.Join(cells, "")))
	}
	next := 0
	for i, texts := range pages {
		heading, body, footer := splitPage(t, texts)
		if heading[0] != reportTitle || !strings.Contains(strings.Join(heading, "\n"), "Closing balance: "+formatIDR(st.Closing)) {
			t.Fatalf("page %d heading %q", i+1, heading)
		}
		if footer != fmt.Sprintf("Page %d of %d", i+1, len(pages)) {
			t.Fatalf("page %d footer %q", i+1, footer)
		}
		rest := squash(strings.Join(body, ""))
		for rest != "" {
			if next == len(rows) || !strings.HasPrefix(rest, rows[next]) {
				t.Fatalf("page %d holds a split, repeated or unknown row near %.80q", i+1, rest)
			}
			rest, next = strings.TrimPrefix(rest, rows[next]), next+1
		}
	}
	if next != len(rows) {
		t.Fatalf("%d of %d rows in the file", next, len(rows))
	}
}

func TestPDFAmountsAreWholeTextRuns(t *testing.T) {
	source := &fakeSource{entries: manyEntries(60), at: at("2026-04-10T12:00:00+07:00")}
	pages, _, _ := pdfReport(t, source, "")
	var runs []string
	for _, p := range pages {
		runs = append(runs, p...)
	}
	for _, e := range Build(source.entries, source.at, Filter{}).Entries {
		for _, amount := range []int64{e.Inflow, e.Outflow, e.Balance} {
			if !slices.Contains(runs, formatIDR(amount)) {
				t.Fatalf("amount %d is not one text run", amount)
			}
		}
	}
}

func TestPDFEmptyResultKeepsHeadingsAndTotals(t *testing.T) {
	pages, _, _ := pdfReport(t, exampleSource(), "&year=2025")
	if len(pages) != 1 {
		t.Fatalf("%d pages", len(pages))
	}
	heading, body, footer := splitPage(t, pages[0])
	if len(body) != 0 || footer != "Page 1 of 1" || !strings.Contains(strings.Join(heading, "\n"), "Closing balance: 290,000") {
		t.Fatalf("heading %q body %q footer %q", heading, body, footer)
	}
}

func TestPDFTextSurvivesEscapingAndEncoding(t *testing.T) {
	name := `Zoë (A\B) 日本`
	source := &fakeSource{at: at("2026-04-10T12:00:00+07:00"), entries: []Entry{
		{Seq: 1, SourceID: "s", ConfirmedAt: at("2026-04-01T10:00:00+07:00"), Date: day("2026-04-01"), Kind: KindDeposit, MemberID: ptr(alice), MemberName: &name, Description: "x", Inflow: 5},
	}}
	pages, _, _ := pdfReport(t, source, "")
	_, body, _ := splitPage(t, pages[0])
	if !slices.Contains(body, `Zoë (A\B) ??`) {
		t.Fatalf("body %q", body)
	}
}

func TestColumnTitlesFitTheirColumns(t *testing.T) {
	for _, c := range columns {
		if textWidth(c.Title) > c.Width-2*cellPad {
			t.Errorf("%q needs %.1f points in a column of %.1f", c.Title, textWidth(c.Title), c.Width)
		}
	}
	var total float64
	for _, c := range columns {
		total += c.Width
	}
	if total > pageWidth-2*pageMargin {
		t.Errorf("columns need %.1f points of %.1f", total, pageWidth-2*pageMargin)
	}
}

func TestWrapBreaksLongWordsAndKeepsShortLines(t *testing.T) {
	width := 25 * 7 * 0.556
	if got := wrap("short text", width); !slices.Equal(got, []string{"short text"}) {
		t.Fatalf("%q", got)
	}
	long := strings.Repeat("a", 100)
	lines := wrap(long, width)
	if len(lines) < 3 || strings.Join(lines, "") != long {
		t.Fatalf("%q", lines)
	}
	for _, l := range lines {
		if textWidth(l) > width {
			t.Fatalf("line %q is %.1f wide", l, textWidth(l))
		}
	}
	if got := wrap("one two three four five six seven eight nine ten", width); len(got) < 2 || strings.Join(got, " ") != "one two three four five six seven eight nine ten" {
		t.Fatalf("%q", got)
	}
	if got := wrap("", width); len(got) != 1 || got[0] != "" {
		t.Fatalf("%q", got)
	}
}

func TestPDFRowsStayAboveTheFooter(t *testing.T) {
	source := &fakeSource{entries: manyEntries(150), at: at("2026-04-10T12:00:00+07:00")}
	_, data, _ := pdfReport(t, source, "")
	position := regexp.MustCompile(`1 0 0 1 ([\d.]+) ([\d.]+) Tm`)
	for i, stream := range regexp.MustCompile(`(?s)stream\n(.*?)\nendstream`).FindAllSubmatch(data, -1) {
		marks := position.FindAllSubmatch(stream[1], -1)
		for _, m := range marks[:len(marks)-1] {
			x, _ := strconv.ParseFloat(string(m[1]), 64)
			y, _ := strconv.ParseFloat(string(m[2]), 64)
			if y < pageMargin+footerGap || x < pageMargin || x > pageWidth-pageMargin {
				t.Fatalf("page %d draws text at %.2f, %.2f outside the body area", i+1, x, y)
			}
		}
	}
}
