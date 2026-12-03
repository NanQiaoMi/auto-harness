package tools

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/llm"
)

const (
	documentMaxFileBytes   = 64 << 20
	documentMaxText        = 100_000
	documentDefaultDPI     = 110
	documentMinDPI         = 72
	documentMaxDPI         = 200
	documentMaxRenderPages = 8
	documentMaxImageBytes  = 20 << 20
	documentMaxPageNumber  = 10_000
	ooxmlMaxPartBytes      = 8 << 20
	ooxmlMaxTotalBytes     = 32 << 20
)

// DocumentPromptRules is the static guidance shared by the document
// tool. It is added to the system prompt only when the tool is active.
const DocumentPromptRules = `## Reading documents
- Use document with action "extract" for PDF, DOCX, PPTX and XLSX text before answering questions about them.
- Use action "render" when layout, charts, signatures or scanned pages matter: PDF pages come back as images you can inspect directly.
- Extract first and render only the pages you need; rendering is bounded and larger page counts cost tokens.
- If a PDF tool is missing, report the install hint from the error instead of guessing the document's content.
- Scanned PDFs need OCR, which this tool does not perform; say so rather than inventing text.`

// NewDocumentTool returns the document inspection tool.
func NewDocumentTool(ex executor.Executor, root string) *Tool {
	return newDocumentTool(ex, root, "", "")
}

// NewDocumentToolWithReadRoots returns the document tool with extra
// read-only roots.
//
// The tool only reads, so it takes the same roots as the read tool: a
// skill that ships a PDF reference is as reachable as one with a
// markdown file beside its SKILL.md.
func NewDocumentToolWithReadRoots(ex executor.Executor, root string, readRoots []string) *Tool {
	return newDocumentToolWithRoots(ex, root, "", "", readRoots)
}

// newDocumentTool builds the tool. Empty backend names mean automatic
// selection; tests force a backend to exercise the fallbacks.
func newDocumentTool(ex executor.Executor, root, textBackend, renderBackend string) *Tool {
	return newDocumentToolWithRoots(ex, root, textBackend, renderBackend, nil)
}

func newDocumentToolWithRoots(ex executor.Executor, root, textBackend, renderBackend string, readRoots []string) *Tool {
	if ex == nil {
		ex = executor.NewLocal(root)
	}
	d := &documentRunner{ex: ex, textBackend: textBackend, renderBackend: renderBackend}
	return &Tool{
		Name:          "document",
		Label:         "Inspect Document",
		Description:   "Extract text from PDF, DOCX, PPTX and XLSX files, or render PDF pages as images for visual inspection. PDF support uses pdftotext/mutool and pdftoppm/mutool when installed; Office files are read directly.",
		PromptSnippet: "document: extract text or render PDF pages",
		PromptGuidelines: []string{
			"Use action \"extract\" first for any PDF or Office document.",
			"Use action \"render\" when layout or page images matter; name only the pages you need.",
			"Check the returned format line before trusting an empty extraction: a scanned PDF may need OCR.",
		},
		ReadOnly: true,
		Timeout:  90 * time.Second,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Absolute or workspace-relative path of the document",
				},
				"action": map[string]any{
					"type":        "string",
					"enum":        []string{"extract", "render"},
					"description": "extract text (default) or render PDF pages as images",
				},
				"pages": map[string]any{
					"type":        "string",
					"description": "Render only: 1-based pages such as \"1-3,5\" (default \"1\", at most 8 pages)",
				},
				"dpi": map[string]any{
					"type":        "integer",
					"minimum":     documentMinDPI,
					"maximum":     documentMaxDPI,
					"description": "Render only: image resolution (default 110)",
				},
			},
			"required": []string{"path"},
		},
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(Update)) (Result, error) {
			var params struct {
				Path   string `json:"path"`
				Action string `json:"action"`
				Pages  string `json:"pages"`
				DPI    int    `json:"dpi"`
			}
			if err := decodeArgs(args, &params); err != nil {
				return Result{Content: err.Error(), IsError: true}, nil
			}
			action := strings.TrimSpace(params.Action)
			if action == "" {
				action = "extract"
			}
			if action != "extract" && action != "render" {
				return Result{Content: fmt.Sprintf("document: unknown action %q (use extract or render)", action), IsError: true}, nil
			}
			path, err := resolveToolPathWithReadRoots(root, params.Path, ex, readRoots)
			if err != nil {
				return Result{Content: err.Error(), IsError: true}, nil
			}
			if info, statErr := ex.Stat(ctx, path); statErr == nil && info.Size > documentMaxFileBytes {
				return Result{Content: fmt.Sprintf("document: %s exceeds %d bytes", filepath.Base(path), documentMaxFileBytes), IsError: true}, nil
			}
			data, err := ex.ReadFile(ctx, path)
			if err != nil {
				return Result{Content: fmt.Sprintf("document: read %s: %v", path, err), IsError: true}, nil
			}
			if len(data) > documentMaxFileBytes {
				return Result{Content: fmt.Sprintf("document: %s exceeds %d bytes", filepath.Base(path), documentMaxFileBytes), IsError: true}, nil
			}
			if action == "render" {
				return d.render(ctx, path, data, params.Pages, params.DPI)
			}
			return d.extract(ctx, path, data)
		},
	}
}

type documentRunner struct {
	ex            executor.Executor
	textBackend   string
	renderBackend string
}

func (d *documentRunner) extract(ctx context.Context, path string, data []byte) (Result, error) {
	kind, err := documentKind(data)
	if err != nil {
		return Result{Content: fmt.Sprintf("document: %s: %v", filepath.Base(path), err), IsError: true}, nil
	}
	var text, format string
	switch kind {
	case "pdf":
		text, err = d.pdfText(ctx, path)
		format = "PDF"
	case "docx", "pptx", "xlsx":
		text, err = extractOOXML(data, kind)
		format = strings.ToUpper(kind)
	default:
		err = fmt.Errorf("unsupported document format")
	}
	if err != nil {
		return Result{Content: fmt.Sprintf("document: %s: %v", filepath.Base(path), err), IsError: true}, nil
	}
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	if text == "" {
		text = "(no extractable text; a scanned PDF needs OCR)"
	}
	if len(text) > documentMaxText {
		text = TruncateUTF8(text, documentMaxText) +
			fmt.Sprintf("\n... [truncated, %d bytes total]", len(text))
	}
	return Result{Content: fmt.Sprintf("[document] %s (%s)\n%s", filepath.Base(path), format, text)}, nil
}

func (d *documentRunner) render(ctx context.Context, path string, data []byte, pagesSpec string, dpi int) (Result, error) {
	kind, err := documentKind(data)
	if err != nil {
		return Result{Content: fmt.Sprintf("document: %s: %v", filepath.Base(path), err), IsError: true}, nil
	}
	if kind != "pdf" {
		return Result{Content: fmt.Sprintf("document: render supports PDF only; use extract for %s", strings.ToUpper(kind)), IsError: true}, nil
	}
	pages, err := parseDocumentPages(pagesSpec)
	if err != nil {
		return Result{Content: "document: " + err.Error(), IsError: true}, nil
	}
	if dpi == 0 {
		dpi = documentDefaultDPI
	}
	if dpi < documentMinDPI {
		dpi = documentMinDPI
	}
	if dpi > documentMaxDPI {
		dpi = documentMaxDPI
	}

	backend, err := d.renderBackendName(ctx)
	if err != nil {
		return Result{Content: "document: " + err.Error(), IsError: true}, nil
	}
	dir, cleanup, err := d.tempDir(ctx)
	if err != nil {
		return Result{Content: "document: " + err.Error(), IsError: true}, nil
	}
	defer cleanup()

	var images []llm.Image
	var total int
	for _, page := range pages {
		prefix := filepath.Join(dir, "page-"+strconv.Itoa(page))
		if err := d.renderPage(ctx, backend, path, prefix, page, dpi); err != nil {
			return Result{Content: "document: " + err.Error(), IsError: true}, nil
		}
		imagePath := prefix + ".png"
		raw, err := d.ex.ReadFile(ctx, imagePath)
		if err != nil {
			return Result{Content: fmt.Sprintf("document: read rendered page %d: %v", page, err), IsError: true}, nil
		}
		total += len(raw)
		if total > documentMaxImageBytes {
			return Result{Content: fmt.Sprintf(
				"document: rendered pages exceed %d bytes; render fewer pages or lower dpi",
				documentMaxImageBytes), IsError: true}, nil
		}
		img, err := llm.ImageFromBytes(raw, "image/png", fmt.Sprintf("page %d", page))
		if err != nil {
			return Result{Content: fmt.Sprintf("document: page %d: %v", page, err), IsError: true}, nil
		}
		images = append(images, img)
	}
	labels := make([]string, 0, len(pages))
	for _, page := range pages {
		labels = append(labels, strconv.Itoa(page))
	}
	return Result{
		Content: fmt.Sprintf("Rendered page(s) %s from %s at %d dpi.",
			strings.Join(labels, ", "), filepath.Base(path), dpi),
		Images: images,
	}, nil
}

func (d *documentRunner) renderPage(ctx context.Context, backend, pdfPath, prefix string, page, dpi int) error {
	pageText := strconv.Itoa(page)
	dpiText := strconv.Itoa(dpi)
	var argv []string
	switch backend {
	case "pdftoppm":
		argv = []string{"pdftoppm", "-q", "-png", "-r", dpiText, "-f", pageText, "-l", pageText, "-singlefile", pdfPath, prefix}
	case "mutool":
		argv = []string{"mutool", "draw", "-q", "-F", "png", "-r", dpiText, "-o", prefix + ".png", pdfPath, pageText}
	default:
		return fmt.Errorf("unknown render backend %q", backend)
	}
	res, err := d.runArgv(ctx, argv)
	if err != nil {
		return err
	}
	if res.ExitCode == 127 {
		return fmt.Errorf("%s is not installed; %s", backend, documentInstallHint())
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("%s failed on page %d (exit %d): %s",
			backend, page, res.ExitCode, truncateDocumentOutput(res.Output))
	}
	return nil
}

func (d *documentRunner) pdfText(ctx context.Context, path string) (string, error) {
	backend := d.textBackend
	if backend == "" {
		backend = d.pickTextBackend(ctx)
	}
	if backend == "" {
		return "", fmt.Errorf("no PDF text extractor found; %s", documentInstallHint())
	}
	var argv []string
	switch backend {
	case "pdftotext":
		argv = []string{"pdftotext", "-q", "-enc", "UTF-8", path, "-"}
	case "mutool":
		argv = []string{"mutool", "draw", "-q", "-F", "txt", path}
	default:
		return "", fmt.Errorf("unknown text backend %q", backend)
	}
	res, err := d.runArgv(ctx, argv)
	if err != nil {
		return "", err
	}
	if res.ExitCode == 127 {
		return "", fmt.Errorf("%s is not installed; %s", backend, documentInstallHint())
	}
	if res.ExitCode != 0 {
		return "", fmt.Errorf("%s failed (exit %d): %s",
			backend, res.ExitCode, truncateDocumentOutput(res.Output))
	}
	return res.Output, nil
}

func (d *documentRunner) pickTextBackend(ctx context.Context) string {
	if d.textBackend != "" {
		return d.textBackend
	}
	for _, name := range []string{"pdftotext", "mutool"} {
		if d.hasBinary(ctx, name) {
			return name
		}
	}
	return ""
}

func (d *documentRunner) renderBackendName(ctx context.Context) (string, error) {
	if d.renderBackend != "" {
		return d.renderBackend, nil
	}
	for _, name := range []string{"pdftoppm", "mutool"} {
		if d.hasBinary(ctx, name) {
			return name, nil
		}
	}
	return "", fmt.Errorf("no PDF renderer found; %s", documentInstallHint())
}

// hasBinary checks the executor's environment. A local executor uses
// the host PATH; a Docker executor probes inside the container, since a
// host binary says nothing about the image.
func (d *documentRunner) hasBinary(ctx context.Context, name string) bool {
	if !executor.IsRemote(d.ex) {
		_, err := exec.LookPath(name)
		return err == nil
	}
	res, err := d.ex.Run(ctx, executor.Command{Command: "command -v " + name})
	return err == nil && res.ExitCode == 0
}

func (d *documentRunner) runArgv(ctx context.Context, argv []string) (executor.Result, error) {
	runner, ok := d.ex.(executor.ArgvRunner)
	if !ok {
		return executor.Result{}, fmt.Errorf("the %s executor cannot run document tools directly", d.ex.Name())
	}
	return runner.RunArgv(ctx, argv, "")
}

// tempDir creates a directory for rendered pages and returns a cleanup
// that works in the executor's namespace.
func (d *documentRunner) tempDir(ctx context.Context) (string, func(), error) {
	if !executor.IsRemote(d.ex) {
		dir, err := os.MkdirTemp("", "harness-doc-")
		if err != nil {
			return "", nil, err
		}
		return dir, func() { _ = os.RemoveAll(dir) }, nil
	}
	res, err := d.ex.Run(ctx, executor.Command{Command: "mktemp -d /tmp/harness-doc-XXXXXX"})
	if err != nil {
		return "", nil, err
	}
	dir := strings.TrimSpace(res.Output)
	if res.ExitCode != 0 || dir == "" {
		return "", nil, fmt.Errorf("create temporary directory: %s", truncateDocumentOutput(res.Output))
	}
	cleanup := func() {
		runner, ok := d.ex.(executor.ArgvRunner)
		if !ok {
			return
		}
		_, _ = runner.RunArgv(context.Background(), []string{"rm", "-rf", dir}, "")
	}
	return dir, cleanup, nil
}

func documentInstallHint() string {
	return "install poppler (pdftotext, pdftoppm) or mupdf-tools (mutool): " +
		"macOS `brew install poppler`, Debian/Ubuntu `apt-get install poppler-utils`, " +
		"Fedora `dnf install poppler-utils`; in Docker, add it to the image"
}

func truncateDocumentOutput(output string) string {
	output = strings.TrimSpace(output)
	if output == "" {
		return "(no output)"
	}
	return TruncateUTF8(output, 2000)
}

// parseDocumentPages parses a 1-based page list such as "1-3,5".
func parseDocumentPages(spec string) ([]int, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return []int{1}, nil
	}
	seen := map[int]bool{}
	var pages []int
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if first, last, ok := strings.Cut(part, "-"); ok {
			start, err := strconv.Atoi(strings.TrimSpace(first))
			if err != nil {
				return nil, fmt.Errorf("invalid page range %q", part)
			}
			end, err := strconv.Atoi(strings.TrimSpace(last))
			if err != nil {
				return nil, fmt.Errorf("invalid page range %q", part)
			}
			if start < 1 || end < start || end > documentMaxPageNumber {
				return nil, fmt.Errorf("invalid page range %q", part)
			}
			for page := start; page <= end; page++ {
				if seen[page] {
					continue
				}
				seen[page] = true
				pages = append(pages, page)
			}
			continue
		}
		page, err := strconv.Atoi(part)
		if err != nil || page < 1 || page > documentMaxPageNumber {
			return nil, fmt.Errorf("invalid page %q", part)
		}
		if seen[page] {
			continue
		}
		seen[page] = true
		pages = append(pages, page)
	}
	if len(pages) == 0 {
		return nil, fmt.Errorf("no pages selected")
	}
	if len(pages) > documentMaxRenderPages {
		return nil, fmt.Errorf("select at most %d pages (got %d)", documentMaxRenderPages, len(pages))
	}
	sort.Ints(pages)
	return pages, nil
}

// documentKind identifies a document from its bytes, not its extension.
func documentKind(data []byte) (string, error) {
	switch {
	case bytes.HasPrefix(data, []byte("%PDF-")):
		return "pdf", nil
	case bytes.HasPrefix(data, []byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}):
		return "", fmt.Errorf("legacy Office formats (.doc/.xls/.ppt) are not supported; convert to PDF or OOXML first")
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		return ooxmlKind(data)
	default:
		return "", fmt.Errorf("unsupported document format (expected PDF, DOCX, PPTX or XLSX)")
	}
}

func ooxmlKind(data []byte) (string, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("invalid zip container: %w", err)
	}
	var docx, pptx, xlsx bool
	for _, file := range reader.File {
		name := file.Name
		switch {
		case name == "word/document.xml":
			docx = true
		case strings.HasPrefix(name, "ppt/slides/slide") && strings.HasSuffix(name, ".xml"):
			pptx = true
		case name == "xl/workbook.xml":
			xlsx = true
		}
	}
	switch {
	case docx:
		return "docx", nil
	case pptx:
		return "pptx", nil
	case xlsx:
		return "xlsx", nil
	default:
		return "", fmt.Errorf("zip archive is not a DOCX, PPTX or XLSX document")
	}
}

func extractOOXML(data []byte, kind string) (string, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", fmt.Errorf("invalid zip container: %w", err)
	}
	switch kind {
	case "docx":
		part, err := readZipPart(reader, "word/document.xml")
		if err != nil {
			return "", err
		}
		return extractWordXML(part)
	case "pptx":
		return extractPowerPointXML(reader)
	case "xlsx":
		return extractWorkbookXML(reader)
	default:
		return "", fmt.Errorf("unsupported Office document %q", kind)
	}
}

func readZipPart(reader *zip.Reader, name string) ([]byte, error) {
	for _, file := range reader.File {
		if file.Name != name {
			continue
		}
		if file.UncompressedSize64 > ooxmlMaxPartBytes {
			return nil, fmt.Errorf("%s exceeds %d bytes", name, ooxmlMaxPartBytes)
		}
		rc, err := file.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		data, err := io.ReadAll(io.LimitReader(rc, ooxmlMaxPartBytes+1))
		if err != nil {
			return nil, err
		}
		if len(data) > ooxmlMaxPartBytes {
			return nil, fmt.Errorf("%s exceeds %d bytes", name, ooxmlMaxPartBytes)
		}
		return data, nil
	}
	return nil, fmt.Errorf("%s is missing from the archive", name)
}

func extractWordXML(data []byte) (string, error) {
	var out strings.Builder
	decoder := xml.NewDecoder(bytes.NewReader(data))
	inText := false
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("parse document XML: %w", err)
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "tab":
				out.WriteByte('\t')
			case "br", "cr":
				out.WriteByte('\n')
			}
		case xml.CharData:
			if inText {
				out.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p", "tr":
				out.WriteByte('\n')
			case "tc":
				out.WriteByte('\t')
			}
		}
	}
	return out.String(), nil
}

func extractPowerPointXML(reader *zip.Reader) (string, error) {
	var slides []*zip.File
	for _, file := range reader.File {
		name := file.Name
		if strings.HasPrefix(name, "ppt/slides/slide") && strings.HasSuffix(name, ".xml") {
			slides = append(slides, file)
		}
	}
	sort.Slice(slides, func(i, j int) bool {
		return slideNumber(slides[i].Name) < slideNumber(slides[j].Name)
	})
	var out strings.Builder
	total := 0
	for i, slide := range slides {
		data, err := readZipFile(slide)
		if err != nil {
			return "", err
		}
		total += len(data)
		if total > ooxmlMaxTotalBytes {
			return "", fmt.Errorf("presentation parts exceed %d bytes", ooxmlMaxTotalBytes)
		}
		text, err := extractDrawingText(data)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&out, "--- slide %d ---\n%s\n\n", i+1, strings.TrimSpace(text))
	}
	return out.String(), nil
}

func extractDrawingText(data []byte) (string, error) {
	var out strings.Builder
	decoder := xml.NewDecoder(bytes.NewReader(data))
	inText := false
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("parse slide XML: %w", err)
		}
		switch t := token.(type) {
		case xml.StartElement:
			if t.Name.Local == "t" {
				inText = true
			}
		case xml.CharData:
			if inText {
				out.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "p":
				out.WriteByte('\n')
			}
		}
	}
	return out.String(), nil
}

func slideNumber(name string) int {
	base := strings.TrimSuffix(filepath.Base(name), ".xml")
	base = strings.TrimPrefix(base, "slide")
	number, err := strconv.Atoi(base)
	if err != nil {
		return 1 << 30
	}
	return number
}

func readZipFile(file *zip.File) ([]byte, error) {
	if file.UncompressedSize64 > ooxmlMaxPartBytes {
		return nil, fmt.Errorf("%s exceeds %d bytes", file.Name, ooxmlMaxPartBytes)
	}
	rc, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, ooxmlMaxPartBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > ooxmlMaxPartBytes {
		return nil, fmt.Errorf("%s exceeds %d bytes", file.Name, ooxmlMaxPartBytes)
	}
	return data, nil
}

func extractWorkbookXML(reader *zip.Reader) (string, error) {
	shared, err := readZipPart(reader, "xl/sharedStrings.xml")
	if err != nil && !strings.Contains(err.Error(), "missing") {
		return "", err
	}
	var sharedStrings []string
	if len(shared) > 0 {
		sharedStrings, err = parseSharedStrings(shared)
		if err != nil {
			return "", err
		}
	}
	var sheets []*zip.File
	for _, file := range reader.File {
		name := file.Name
		if strings.HasPrefix(name, "xl/worksheets/sheet") && strings.HasSuffix(name, ".xml") {
			sheets = append(sheets, file)
		}
	}
	sort.Slice(sheets, func(i, j int) bool { return sheetNumber(sheets[i].Name) < sheetNumber(sheets[j].Name) })
	var out strings.Builder
	total := 0
	for i, sheet := range sheets {
		data, err := readZipFile(sheet)
		if err != nil {
			return "", err
		}
		total += len(data)
		if total > ooxmlMaxTotalBytes {
			return "", fmt.Errorf("spreadsheet parts exceed %d bytes", ooxmlMaxTotalBytes)
		}
		text, err := parseSheet(data, sharedStrings)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&out, "--- sheet %d ---\n%s\n", i+1, strings.TrimRight(text, "\n"))
	}
	return out.String(), nil
}

func sheetNumber(name string) int {
	base := strings.TrimSuffix(filepath.Base(name), ".xml")
	base = strings.TrimPrefix(base, "sheet")
	number, err := strconv.Atoi(base)
	if err != nil {
		return 1 << 30
	}
	return number
}

func parseSharedStrings(data []byte) ([]string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var values []string
	var current strings.Builder
	inSI, inText := false, false
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("parse shared strings: %w", err)
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inSI = true
				current.Reset()
			case "t":
				if inSI {
					inText = true
				}
			}
		case xml.CharData:
			if inSI && inText {
				current.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				inText = false
			case "si":
				values = append(values, current.String())
				inSI = false
			}
		}
	}
	return values, nil
}

func parseSheet(data []byte, shared []string) (string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var out strings.Builder
	var row strings.Builder
	var cellValue, cellInline strings.Builder
	cellType := ""
	inValue, inInlineText := false, false
	cellColumn := 0
	filled := 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("parse worksheet: %w", err)
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "c":
				cellType = ""
				cellColumn = 0
				for _, attr := range t.Attr {
					switch attr.Name.Local {
					case "t":
						cellType = attr.Value
					case "r":
						cellColumn = spreadsheetColumn(attr.Value)
					}
				}
				cellValue.Reset()
				cellInline.Reset()
			case "v":
				inValue = true
			case "t":
				if cellType == "inlineStr" {
					inInlineText = true
				}
			}
		case xml.CharData:
			if inValue {
				cellValue.Write(t)
			}
			if inInlineText {
				cellInline.Write(t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "v":
				inValue = false
			case "t":
				inInlineText = false
			case "c":
				value := cellValue.String()
				switch cellType {
				case "s":
					index, err := strconv.Atoi(strings.TrimSpace(value))
					if err == nil && index >= 0 && index < len(shared) {
						value = shared[index]
					}
				case "inlineStr":
					value = cellInline.String()
				case "b":
					if value == "1" {
						value = "TRUE"
					} else {
						value = "FALSE"
					}
				}
				if cellColumn < filled {
					cellColumn = filled
				}
				for filled < cellColumn {
					row.WriteByte('\t')
					filled++
				}
				row.WriteString(strings.ReplaceAll(value, "\n", " "))
				row.WriteByte('\t')
				filled++
			case "row":
				out.WriteString(strings.TrimRight(row.String(), "\t"))
				out.WriteByte('\n')
				row.Reset()
				filled = 0
			}
		}
	}
	return out.String(), nil
}

func spreadsheetColumn(ref string) int {
	column := 0
	for _, r := range ref {
		if r < 'A' || r > 'Z' {
			break
		}
		column = column*26 + int(r-'A'+1)
	}
	if column == 0 {
		return 0
	}
	return column - 1
}
