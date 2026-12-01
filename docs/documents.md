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
