# Documents: PDF and Office files

The `document` tool gives the model two operations over a document in
the workspace:

```text
document path="reports/q2.pdf"                          # extract text
document path="reports/q2.pdf" action="render" pages="1-2"
```

`extract` returns text. `render` returns PDF pages as images attached to
the tool result, so a vision-capable model can inspect layout, charts,
tables, signatures and scanned pages directly.

## Formats

| Input | `extract` | `render` | How |
| --- | --- | --- | --- |
| PDF | Text | Page images | `pdftotext`/`mutool`, `pdftoppm`/`mutool` |
| DOCX | Paragraph text | Not supported | Standard library zip + XML |
| PPTX | Text per slide | Not supported | Standard library zip + XML |
| XLSX | Sheet rows as TSV | Not supported | Standard library zip + XML |

Format detection uses magic bytes, not the extension. The Office
formats are parsed in-process with `archive/zip` and `encoding/xml`, so
they need no external tool and no third-party dependency.

Not supported: scanned PDFs (they need OCR), encrypted PDFs (the PDF
tool reports the failure), legacy binary Office formats (`.doc`, `.xls`,
`.ppt`), and writing or converting documents. A legacy Office file is
reported with a conversion hint rather than parsed as garbage.

## Installing the PDF tools

Office extraction works without any external binary. PDF extraction and
rendering need one of:

- poppler: `pdftotext` and `pdftoppm`
- mupdf-tools: `mutool` (covers both text and rendering)

```bash
# macOS
brew install poppler

# Debian / Ubuntu
sudo apt-get install poppler-utils

# Fedora
sudo dnf install poppler-utils
```

When neither is present, the tool returns an error naming the install
command instead of silently returning an empty document. `harness
doctor` reports the same state:

```text
[warn] documents      no PDF tools found; install poppler or mupdf-tools (see docs/documents.md); Office extraction still works
[ok]   documents      PDF text: pdftotext; PDF pages: pdftoppm; Office extraction built in
```

The doctor checks the host. A Docker executor probes inside the
container, so the image must contain poppler or mupdf-tools; installing
them only on the host does not help that backend.

## Pages and limits

`pages` is a 1-based list: `"3"`, `"1-3"`, `"1-3,5"`. The default is
page 1, and one call may render at most 8 pages. `dpi` defaults to 110
and is clamped to 72–200.

- Document size: 64 MiB.
- Extracted text: 100,000 bytes, with a truncation marker.
- Rendered images: 20 MiB in total per call, plus the provider's
  10 MiB per-image limit.
- One execution: 90 seconds.

Rendering uses per-page invocations, so a page outside the document
fails with the backend's error and no partial image set. Temporary
images are written to the host temp directory for a local executor and
to `/tmp` inside the container for Docker, then removed.

## Permissions and executors

The tool is read-only: it does not change the workspace, so it is
covered by the built-in allow rule `document inspection`. A user or
project rule can still deny it. It runs through the executor's
`ArgvRunner`, like `grep`, so model-provided paths and page strings are
passed as argv and never interpreted by a shell.

For Docker, the working directory and file paths are container paths,
and both the PDF binaries and the temporary directory live in the
container.

## Evaluation

`evals/docs-core` holds two self-contained tasks:

- `pdf-extract` reads a two-page report and checks the exact facts in
  the answer. Its `setup` fails with an install hint when neither
  `pdftotext` nor `mutool` is available.
- `ooxml-extract` reads a DOCX memo and needs no external tool.

```bash
harness -eval ./evals -eval-filter docs-core
harness pack eval ./packs/docs        # the docs pack enables the tool
```

The tool's unit tests use fake PDF binaries (`pdftotext`, `pdftoppm`,
`mutool`) and generated PNG/zip fixtures, so the full path is exercised
on a machine without poppler. Real PDF output should still be checked
on a machine that has it installed.

## Boundaries

- OCR is out of scope; a scanned PDF yields "(no extractable text)" and
  the prompt rules tell the model to say so.
- XLSX extraction shows the cached cell values and converts serial
  dates as numbers; formatting, formulas and merged-cell layout are not
  reproduced.
- PPTX extraction returns slide text in slide order without charts,
  images or speaker notes.
- DOCX extraction covers the body; headers, footers, footnotes and
  tracked changes are not merged.
- Rendering is PDF-only; converting Office documents is left to the
  user or a pack that declares the conversion dependency.

---

## 附：自根 README 迁入的章节

> 迁移自根 `README.md`「文档阅读：PDF 与 Office（[tools/document.go](../tools/document.go)、[docs/documents.md](documents.md)）」：R3-1 README 瘦身时整节移入本文件，正文逐字保留（唯一改动是把链接的相对路径从仓库根改写为相对 `docs/`）；根 README 只留一句概述与链接。

### 文档阅读：PDF 与 Office（[tools/document.go](../tools/document.go)、[docs/documents.md](documents.md)）

`document` 把 PDF 和 Office 文件变成模型能读的文本或图像：

```text
document path="reports/q2.pdf"                          # 提取文本
document path="reports/q2.pdf" action="render" pages="1-2"
```

- **PDF**：文本优先 `pdftotext`、再 `mutool`；页面渲染优先 `pdftoppm`、再 `mutool`。
  页面图像直接作为工具结果附件返回，视觉模型可以看表格、图表、签名和扫描件。
- **Office 零依赖**：DOCX/PPTX/XLSX 用标准库 `archive/zip` + `encoding/xml` 解析，
  不需要 Python、LibreOffice 或第三方库；XLSX 按行列输出 TSV。
- **缺工具就明说**：没有 poppler/mupdf 时工具报错并给出 macOS/Debian/Fedora/Docker
  的安装命令；`harness doctor` 的 `documents` 检查会提前告警，Office 提取仍然可用。
- **有界**：单文件 64 MiB、文本 100k 字节、单次最多渲染 8 页、72–200 dpi、总图像
  20 MiB、90 秒超时；临时页面文件在本地临时目录或容器 `/tmp` 中，用完删除。
- **权限与执行器**：只读，内置 allow「document inspection」；通过执行器的 `ArgvRunner`
  传参，路径和页码不会被 shell 解释；Docker 下会在容器内探测并执行 PDF 工具。

扫描版 PDF 需要 OCR，本工具不做；旧版 `.doc/.xls/.ppt` 会明确提示先转换。评测见
`evals/docs-core`。
