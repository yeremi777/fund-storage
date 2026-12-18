package ledger

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	xlsxType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	pdfType  = "application/pdf"
)

type sheetCell struct {
	Ref   string `xml:"r,attr"`
	Type  string `xml:"t,attr"`
	Style string `xml:"s,attr"`
	Value string `xml:"v"`
	Text  string `xml:"is>t"`
	Form  string `xml:"f"`
}

type sheet struct {
	Rows []struct {
		Cells []sheetCell `xml:"c"`
	} `xml:"sheetData>row"`
}

func (c sheetCell) isText() bool { return c.Type == "inlineStr" }

func (c sheetCell) text() string {
	if c.isText() {
		return c.Text
	}
	return c.Value
}

func readSheet(t *testing.T, data []byte) sheet {
	t.Helper()
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	var s sheet
	for _, f := range archive.File {
		names = append(names, f.Name)
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(f.Name, ".xml") || strings.HasSuffix(f.Name, ".rels") {
			decoder := xml.NewDecoder(bytes.NewReader(content))
			for {
				if _, err := decoder.Token(); err == io.EOF {
					break
				} else if err != nil {
					t.Fatalf("%s is not well-formed XML: %v", f.Name, err)
				}
			}
		}
		if f.Name == "xl/worksheets/sheet1.xml" {
			if err := xml.Unmarshal(content, &s); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, want := range []string{"[Content_Types].xml", "_rels/.rels", "xl/workbook.xml", "xl/_rels/workbook.xml.rels", "xl/styles.xml", "xl/worksheets/sheet1.xml"} {
		if !slices.Contains(names, want) {
			t.Fatalf("workbook lacks %s", want)
		}
	}
	return s
}

func (s sheet) rowTexts() [][]string {
	var out [][]string
	for _, row := range s.Rows {
		var texts []string
		for _, c := range row.Cells {
			texts = append(texts, c.text())
		}
		out = append(out, texts)
	}
	return out
}

func xlsxReport(t *testing.T, source *fakeSource, query string) (sheet, *httptest.ResponseRecorder) {
	t.Helper()
	w := get(newServer(source), "/api/v1/reports?format=xlsx"+query, "alice")
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	return readSheet(t, w.Body.Bytes()), w
}

func headerRow(t *testing.T, s sheet) int {
	t.Helper()
	for i, row := range s.Rows {
		if len(row.Cells) == len(columns) && row.Cells[0].text() == columns[0].Title {
			return i
		}
	}
	t.Fatal("no column heading row")
	return 0
}

func TestXLSXHasTheMediaTypeAndAFilename(t *testing.T) {
	_, w := xlsxReport(t, exampleSource(), "&as_of=2026-04-03")
	if w.Header().Get("Content-Type") != xlsxType || w.Header().Get("Content-Disposition") != `attachment; filename="fund-ledger-2026-04-03.xlsx"` ||
		w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("headers %v", w.Header())
	}
}

func TestXLSXRowsMatchTheAPI(t *testing.T) {
	source := exampleSource()
	const query = "&year=2026&month=4&member_id=" + alice
	s, _ := xlsxReport(t, source, query)
	api := decode(t, get(newServer(source), "/api/v1/ledger?"+query[1:], "alice"))
	header := headerRow(t, s)
	for i, c := range columns {
		if got := s.Rows[header].Cells[i]; got.text() != c.Title || !got.isText() {
			t.Fatalf("heading %d %+v", i, got)
		}
	}
	entries := api["entries"].([]any)
	if len(s.Rows)-header-1 != len(entries) {
		t.Fatalf("%d rows for %d entries", len(s.Rows)-header-1, len(entries))
	}
	for i, raw := range entries {
		entry, row := raw.(map[string]any), s.Rows[header+1+i].Cells
		for col, key := range map[int]string{0: "ledger_id", 1: "source_id", 3: "date", 4: "kind", 5: "member_id", 6: "member_name", 7: "description"} {
			want, _ := entry[key].(string)
			if row[col].text() != want || !row[col].isText() {
				t.Fatalf("row %d column %d: %+v want %q", i, col, row[col], want)
			}
		}
		if want := "2026-04-01 10:00:00"; i == 0 && row[2].text() != want {
			t.Fatalf("confirmed %q", row[2].text())
		}
		for col, key := range map[int]string{8: "inflow", 9: "outflow", 10: "balance"} {
			cell := row[col]
			if cell.isText() || cell.Style != "1" || cell.Value != strconv.FormatInt(int64(entry[key].(float64)), 10) {
				t.Fatalf("row %d %s: %+v", i, key, cell)
			}
		}
	}
}

func TestXLSXHeadingCarriesTheTotalsAsNumbers(t *testing.T) {
	s, _ := xlsxReport(t, exampleSource(), "&year=2026&month=4&member_id="+alice)
	want := map[string]struct {
		text    string
		numeric bool
	}{
		"Currency": {"IDR", false}, "Time zone": {"WIB (UTC+07:00)", false}, "Confirmed before": {"2026-04-10 12:00:00", false},
		"Filters":         {"year 2026, month 4, member " + alice, false},
		"Closing balance": {"290000", true}, "Filtered inflow": {"300000", true}, "Filtered outflow": {"50000", true},
	}
	seen := 0
	for _, row := range s.Rows[:headerRow(t, s)] {
		if len(row.Cells) != 2 {
			continue
		}
		if w, ok := want[row.Cells[0].text()]; ok {
			seen++
			if row.Cells[1].text() != w.text || row.Cells[1].isText() == w.numeric {
				t.Fatalf("%s: %+v", row.Cells[0].text(), row.Cells[1])
			}
		}
	}
	if seen != len(want) {
		t.Fatalf("%d of %d heading rows", seen, len(want))
	}
}

func TestXLSXKeepsUserTextLiteral(t *testing.T) {
	name := `=HYPERLINK("http://evil","x")`
	source := &fakeSource{at: at("2026-04-10T12:00:00+07:00"), entries: []Entry{
		{Seq: 1, SourceID: "s", ConfirmedAt: at("2026-04-01T10:00:00+07:00"), Date: day("2026-04-01"), Kind: KindDeposit, MemberID: ptr(alice), MemberName: &name, Description: "+1 <b>&\"'\x07", Inflow: 5},
	}}
	s, _ := xlsxReport(t, source, "")
	row := s.Rows[headerRow(t, s)+1].Cells
	if !row[6].isText() || row[6].text() != name || row[6].Form != "" {
		t.Fatalf("member %+v", row[6])
	}
	if !row[7].isText() || !strings.HasPrefix(row[7].text(), "+1 <b>&\"'") || row[7].Form != "" {
		t.Fatalf("description %+v", row[7])
	}
	for _, r := range s.Rows {
		for _, c := range r.Cells {
			if c.Form != "" {
				t.Fatalf("formula cell %+v", c)
			}
		}
	}
}

func TestXLSXEmptyResultKeepsHeadingsAndTotals(t *testing.T) {
	s, _ := xlsxReport(t, exampleSource(), "&year=2025")
	header := headerRow(t, s)
	if len(s.Rows) != header+1 {
		t.Fatalf("%d rows after the heading", len(s.Rows)-header-1)
	}
	found := false
	for _, row := range s.Rows[:header] {
		if len(row.Cells) == 2 && row.Cells[0].text() == "Closing balance" && row.Cells[1].text() == "290000" {
			found = true
		}
	}
	if !found {
		t.Fatal("closing balance missing")
	}
}
