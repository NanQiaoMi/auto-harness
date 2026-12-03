package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NanQiaoMi/auto-harness/executor"
)

func writeDocFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func runDocument(t *testing.T, tool *Tool, args string) Result {
	t.Helper()
	res, err := tool.Execute(context.Background(), "call", json.RawMessage(args), nil)
	if err != nil {
		t.Fatalf("document execute: %v", err)
	}
	return res
}

func installFakeBinaryOnly(t *testing.T, name, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

func testDocumentPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 220, G: 30, B: 30, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const minimalPDF = "%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\ntrailer\n<< /Root 1 0 R >>\n%%EOF\n"

func TestDocumentExtractPDFWithPdftotext(t *testing.T) {
	requirePOSIXShell(t, "pdftotext")
	t.Setenv("PATH", t.TempDir())
	installFakeBinary(t, "pdftotext", "#!/bin/sh\nprintf 'Revenue 48000 USD\\nRegion North\\n'\n")
	dir := t.TempDir()
	writeDocFile(t, dir, "report.pdf", []byte(minimalPDF))
	tool := NewDocumentTool(executor.NewLocal(dir), dir)

	res := runDocument(t, tool, `{"path":"report.pdf"}`)
	if res.IsError {
		t.Fatalf("extract failed: %s", res.Content)
	}
	for _, want := range []string{"[document] report.pdf (PDF)", "Revenue 48000 USD", "Region North"} {
		if !strings.Contains(res.Content, want) {
			t.Fatalf("content = %q, want %q", res.Content, want)
		}
	}
}

func TestDocumentExtractPDFWithMutoolFallback(t *testing.T) {
	requirePOSIXShell(t, "mutool")
	installFakeBinaryOnly(t, "mutool", `#!/bin/sh
if [ "$1" = "draw" ] && [ "$3" = "-F" ] && [ "$4" = "txt" ]; then
  printf 'Mutool extracted text\n'
  exit 0
fi
exit 1
`)
	dir := t.TempDir()
	writeDocFile(t, dir, "report.pdf", []byte(minimalPDF))
	tool := NewDocumentTool(executor.NewLocal(dir), dir)

	res := runDocument(t, tool, `{"path":"report.pdf"}`)
	if res.IsError || !strings.Contains(res.Content, "Mutool extracted text") {
		t.Fatalf("mutool extract = %#v", res)
	}
}

func TestDocumentReportsMissingPDFTools(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	dir := t.TempDir()
	writeDocFile(t, dir, "report.pdf", []byte(minimalPDF))
	tool := NewDocumentTool(executor.NewLocal(dir), dir)

	res := runDocument(t, tool, `{"path":"report.pdf"}`)
	if !res.IsError || !strings.Contains(res.Content, "install poppler") {
		t.Fatalf("missing backend = %#v", res)
	}
	res = runDocument(t, tool, `{"path":"report.pdf","action":"render"}`)
	if !res.IsError || !strings.Contains(res.Content, "no PDF renderer") {
		t.Fatalf("missing renderer = %#v", res)
	}
}

func TestDocumentEmptyPDFTextMentionsOCR(t *testing.T) {
	requirePOSIXShell(t, "pdftotext")
	t.Setenv("PATH", t.TempDir())
	installFakeBinary(t, "pdftotext", "#!/bin/sh\nprintf ''\n")
	dir := t.TempDir()
	writeDocFile(t, dir, "scan.pdf", []byte(minimalPDF))
	tool := NewDocumentTool(executor.NewLocal(dir), dir)

	res := runDocument(t, tool, `{"path":"scan.pdf"}`)
	if res.IsError || !strings.Contains(res.Content, "OCR") {
		t.Fatalf("empty extraction = %#v", res)
	}
}

func TestDocumentRenderPDFPages(t *testing.T) {
	requirePOSIXShell(t, "pdftoppm")
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "page.png")
	if err := os.WriteFile(pngPath, testDocumentPNG(t), 0o644); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(dir, "args.log")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> %q
out=""
for arg in "$@"; do out="$arg"; done
/bin/cp %q "$out.png"
`, logPath, pngPath)
	installFakeBinary(t, "pdftoppm", script)
	writeDocFile(t, dir, "report.pdf", []byte(minimalPDF))
	tool := NewDocumentTool(executor.NewLocal(dir), dir)

	res := runDocument(t, tool, `{"path":"report.pdf","action":"render","pages":"1-2","dpi":10}`)
	if res.IsError {
		t.Fatalf("render failed: %s", res.Content)
	}
	if len(res.Images) != 2 {
		t.Fatalf("images = %d, want 2", len(res.Images))
	}
	if res.Images[0].Width != 2 || res.Images[0].Height != 2 {
		t.Fatalf("image = %dx%d", res.Images[0].Width, res.Images[0].Height)
	}
	if !strings.Contains(res.Content, "page(s) 1, 2") {
		t.Fatalf("content = %q", res.Content)
	}
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "-r 72") {
		t.Fatalf("dpi was not clamped to 72: %q", data)
	}
}

func TestDocumentRenderWithMutool(t *testing.T) {
	requirePOSIXShell(t, "mutool")
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "page.png")
	if err := os.WriteFile(pngPath, testDocumentPNG(t), 0o644); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf(`#!/bin/sh
prev=""
out=""
for arg in "$@"; do
  if [ "$prev" = "-o" ]; then out="$arg"; fi
  prev="$arg"
done
/bin/cp %q "$out"
`, pngPath)
	installFakeBinaryOnly(t, "mutool", script)
	writeDocFile(t, dir, "report.pdf", []byte(minimalPDF))
	tool := NewDocumentTool(executor.NewLocal(dir), dir)

	res := runDocument(t, tool, `{"path":"report.pdf","action":"render"}`)
	if res.IsError || len(res.Images) != 1 {
		t.Fatalf("mutool render = %#v", res)
	}
}

func TestDocumentRejectsBadInputs(t *testing.T) {
	dir := t.TempDir()
	tool := NewDocumentTool(executor.NewLocal(dir), dir)
	writeDocFile(t, dir, "legacy.doc", []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1, 0, 0})
	writeDocFile(t, dir, "plain.bin", []byte("hello"))
	writeDocFile(t, dir, "report.pdf", []byte(minimalPDF))

	cases := []struct {
		args string
		want string
	}{
		{`{"path":"legacy.doc"}`, "legacy Office"},
		{`{"path":"plain.bin"}`, "unsupported document format"},
		{`{"path":"../escape.pdf"}`, "outside"},
		{`{"path":"report.pdf","action":"bogus"}`, "unknown action"},
		{`{"path":"report.pdf","action":"render","pages":"0"}`, "invalid page"},
		{`{"path":"report.pdf","action":"render","pages":"1-9"}`, "at most 8 pages"},
	}
	for _, tc := range cases {
		res := runDocument(t, tool, tc.args)
		if !res.IsError || !strings.Contains(res.Content, tc.want) {
			t.Errorf("%s = %#v, want error containing %q", tc.args, res, tc.want)
		}
	}
}

func TestParseDocumentPages(t *testing.T) {
	pages, err := parseDocumentPages("")
	if err != nil || len(pages) != 1 || pages[0] != 1 {
		t.Fatalf("default pages = %v, %v", pages, err)
	}
	pages, err = parseDocumentPages("3,1-2,2")
	if err != nil || fmt.Sprint(pages) != "[1 2 3]" {
		t.Fatalf("pages = %v, %v", pages, err)
	}
	for _, bad := range []string{"0", "-1", "2-1", "abc", "1-9"} {
		if _, err := parseDocumentPages(bad); err == nil {
			t.Errorf("parseDocumentPages(%q) succeeded", bad)
		}
	}
}

// zipBytes builds a zip fixture from path -> content.
func zipBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer := zip.NewWriter(&buf)
	for name, content := range files {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDocumentExtractDOCX(t *testing.T) {
	dir := t.TempDir()
	document := `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
		`<w:p><w:r><w:t>Project Atlas</w:t></w:r><w:r><w:t xml:space="preserve"> approved</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t>Budget: 12500 EUR</w:t></w:r></w:p>` +
		`</w:body></w:document>`
	writeDocFile(t, dir, "memo.docx", zipBytes(t, map[string]string{"word/document.xml": document}))
	tool := NewDocumentTool(executor.NewLocal(dir), dir)

	res := runDocument(t, tool, `{"path":"memo.docx"}`)
	if res.IsError {
		t.Fatalf("docx extract: %s", res.Content)
	}
	for _, want := range []string{"[document] memo.docx (DOCX)", "Project Atlas approved", "Budget: 12500 EUR"} {
		if !strings.Contains(res.Content, want) {
			t.Fatalf("content = %q, want %q", res.Content, want)
		}
	}
}

func TestDocumentExtractPPTXInSlideOrder(t *testing.T) {
	dir := t.TempDir()
	slide := func(text string) string {
		return `<p:sld xmlns:p="p" xmlns:a="a"><p:cSld><p:spTree><p:sp><p:txBody>` +
			`<a:p><a:r><a:t>` + text + `</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`
	}
	writeDocFile(t, dir, "deck.pptx", zipBytes(t, map[string]string{
		"ppt/slides/slide2.xml": slide("Second slide"),
		"ppt/slides/slide1.xml": slide("First slide"),
	}))
	tool := NewDocumentTool(executor.NewLocal(dir), dir)

	res := runDocument(t, tool, `{"path":"deck.pptx"}`)
	if res.IsError {
		t.Fatalf("pptx extract: %s", res.Content)
	}
	first := strings.Index(res.Content, "First slide")
	second := strings.Index(res.Content, "Second slide")
	if first < 0 || second < 0 || first > second {
		t.Fatalf("slide order wrong: %q", res.Content)
	}
}

func TestDocumentExtractXLSX(t *testing.T) {
	dir := t.TempDir()
	sharedStrings := `<sst xmlns="x"><si><t>Region</t></si><si><t>North</t></si></sst>`
	sheet := `<worksheet xmlns="x"><sheetData>` +
		`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1"><v>42</v></c><c r="C1" t="inlineStr"><is><t>Inline</t></is></c></row>` +
		`<row r="2"><c r="A2" t="s"><v>1</v></c></row>` +
		`</sheetData></worksheet>`
	writeDocFile(t, dir, "book.xlsx", zipBytes(t, map[string]string{
		"xl/workbook.xml":          `<workbook xmlns="x"/>`,
		"xl/sharedStrings.xml":     sharedStrings,
		"xl/worksheets/sheet1.xml": sheet,
	}))
	tool := NewDocumentTool(executor.NewLocal(dir), dir)

	res := runDocument(t, tool, `{"path":"book.xlsx"}`)
	if res.IsError {
		t.Fatalf("xlsx extract: %s", res.Content)
	}
	for _, want := range []string{"Region\t42\tInline", "North"} {
		if !strings.Contains(res.Content, want) {
			t.Fatalf("content = %q, want %q", res.Content, want)
		}
	}
}

func TestDocsCoreFixturesStayExtractable(t *testing.T) {
	memo, err := os.ReadFile(filepath.Join("..", "evals", "docs-core", "ooxml-extract", "workspace", "memo.docx"))
	if err != nil {
		t.Fatal(err)
	}
	kind, err := documentKind(memo)
	if err != nil || kind != "docx" {
		t.Fatalf("memo kind = %q, %v", kind, err)
	}
	text, err := extractOOXML(memo, kind)
	if err != nil {
		t.Fatalf("memo extraction: %v", err)
	}
	for _, want := range []string{"Project Atlas", "12500 EUR", "Grace Hopper", "2026-06-30"} {
		if !strings.Contains(text, want) {
			t.Fatalf("memo text = %q, want %q", text, want)
		}
	}

	report, err := os.ReadFile(filepath.Join("..", "evals", "docs-core", "pdf-extract", "workspace", "report.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	if kind, err := documentKind(report); err != nil || kind != "pdf" {
		t.Fatalf("report kind = %q, %v", kind, err)
	}
}

func TestDocumentRejectsNonOfficeZipAndRendersPDFOnly(t *testing.T) {
	dir := t.TempDir()
	writeDocFile(t, dir, "bundle.zip", zipBytes(t, map[string]string{"notes.txt": "hello"}))
	writeDocFile(t, dir, "memo.docx", zipBytes(t, map[string]string{
		"word/document.xml": `<w:document xmlns:w="w"><w:body><w:p><w:r><w:t>Hi</w:t></w:r></w:p></w:body></w:document>`,
	}))
	tool := NewDocumentTool(executor.NewLocal(dir), dir)

	res := runDocument(t, tool, `{"path":"bundle.zip"}`)
	if !res.IsError || !strings.Contains(res.Content, "not a DOCX") {
		t.Fatalf("non-office zip = %#v", res)
	}
	res = runDocument(t, tool, `{"path":"memo.docx","action":"render"}`)
	if !res.IsError || !strings.Contains(res.Content, "render supports PDF only") {
		t.Fatalf("docx render = %#v", res)
	}
}

// TestDocumentToolHonoursReadRoots keeps the two readers on one rule: a
// read-only root is readable by every read-only tool, and a document
// outside the roots is refused with the same message as the read tool.
func TestDocumentToolHonoursReadRoots(t *testing.T) {
	workspace := t.TempDir()
	skillRoot := t.TempDir()
	skillDir := filepath.Join(skillRoot, "quarterly")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	document := `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` +
		`<w:p><w:r><w:t>Quarterly result</w:t></w:r></w:p>` +
		`</w:body></w:document>`
	docPath := writeDocFile(t, skillDir, "memo.docx",
		zipBytes(t, map[string]string{"word/document.xml": document}))

	confined := NewDocumentTool(executor.NewLocal(workspace), workspace)
	res := runDocument(t, confined, pathArgs(docPath))
	if !res.IsError || !strings.Contains(res.Content, "outside") {
		t.Fatalf("document without roots = %+v", res)
	}

	allowed := NewDocumentToolWithReadRoots(executor.NewLocal(workspace), workspace, []string{skillRoot})
	res = runDocument(t, allowed, pathArgs(docPath))
	if res.IsError {
		t.Fatalf("document with roots = %s", res.Content)
	}
	if !strings.Contains(res.Content, "Quarterly result") {
		t.Fatalf("document content = %q", res.Content)
	}
}
