package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/NanQiaoMi/auto-harness/executor"
)

// patchSearchRadius is how far from the recorded line a hunk's context
// may have drifted. A patch made against a slightly older file still
// applies; anything further away is reported as a conflict.
const patchSearchRadius = 100

// patchHunkHeader is the standard unified header. Combined diffs
// (@@@) are not accepted.
var patchHunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

type patchLine struct {
	kind      byte // ' ', '+' or '-'
	text      string
	noNewline bool
}

type patchHunk struct {
	oldStart int
	oldCount int
	newStart int
	newCount int
	lines    []patchLine
}

type patchFile struct {
	oldPath string
	newPath string
	newFile bool
	deleted bool
	mode    os.FileMode
	hunks   []patchHunk
}

// NewApplyPatchTool returns the unified-diff tool. It validates every
// file in the patch before writing any of them.
func NewApplyPatchTool(ex executor.Executor, root string) *Tool {
	if ex == nil {
		ex = executor.NewLocal(root)
	}
	return &Tool{
		Name:          "apply_patch",
		Label:         "Apply Patch",
		Description:   "Apply a unified diff to workspace files. Supports modifying existing files, creating new files and deleting files, across multiple files in one call. The whole patch is checked before anything is written; on any conflict no file is touched.",
		PromptSnippet: "apply_patch: apply a unified diff atomically (modify, create, delete)",
		PromptGuidelines: []string{
			"Prefer apply_patch over repeated edit calls when changing several places or files.",
			"Include enough context lines in each hunk for the location to be unique.",
			"A failed patch writes nothing; fix the reported hunk and resend the whole patch.",
		},
		ReadOnly:  false,
		Exclusive: true,
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"patch": map[string]any{
					"type":        "string",
					"description": "Unified diff with ---/+++ headers and @@ hunks (git style)",
				},
			},
			"required": []string{"patch"},
		},
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(Update)) (Result, error) {
			var params struct {
				Patch string `json:"patch"`
			}
			if err := decodeArgs(args, &params); err != nil {
				return Result{Content: err.Error(), IsError: true}, nil
			}
			if strings.TrimSpace(params.Patch) == "" {
				return Result{Content: "apply_patch: patch is required", IsError: true}, nil
			}
			files, err := parsePatch(params.Patch)
			if err != nil {
				return Result{Content: "apply_patch: " + err.Error(), IsError: true}, nil
			}
			plans, err := planPatch(ctx, ex, root, files)
			if err != nil {
				return Result{Content: "apply_patch: " + err.Error() + " (nothing was written)", IsError: true}, nil
			}
			if err := executePatchPlans(ctx, ex, plans); err != nil {
				return Result{Content: "apply_patch: " + err.Error(), IsError: true}, nil
			}
			return Result{Content: patchSummary(plans)}, nil
		},
	}
}

// parsePatch turns diff text into per-file changes. Structural lines
// accept a trailing CR (a diff pasted as CRLF text); content lines keep
// their CR, which is what makes a patch for a CRLF file match.
func parsePatch(text string) ([]patchFile, error) {
	text = strings.TrimPrefix(text, "\ufeff")
	lines := strings.Split(text, "\n")
	patchCRLF := transportCRLF(lines)

	var (
		files      []patchFile
		cur        *patchFile
		haveHeader bool
		mode       os.FileMode
	)
	reset := func() {
		cur = nil
		haveHeader = false
		mode = 0
	}
	flush := func() error {
		if cur == nil {
			return nil
		}
		if !haveHeader {
			return fmt.Errorf("unsupported diff section: only unified patches with ---/+++ headers are accepted")
		}
		switch {
		case cur.newFile && cur.deleted:
			return fmt.Errorf("a file cannot be both created and deleted")
		case cur.newFile && cur.newPath == "":
			return fmt.Errorf("created file has no path")
		case cur.deleted && cur.oldPath == "":
			return fmt.Errorf("deleted file has no path")
		case !cur.newFile && !cur.deleted:
			if cur.oldPath == "" || cur.newPath == "" {
				return fmt.Errorf("file header is incomplete")
			}
			if cur.oldPath != cur.newPath {
				return fmt.Errorf("rename from %s to %s is not supported; use a delete and a create", cur.oldPath, cur.newPath)
			}
		}
		if len(cur.hunks) == 0 {
			return fmt.Errorf("%s: the diff section has no hunks", patchDisplayPath(cur))
		}
		if cur.newFile {
			cur.mode = mode
		}
		files = append(files, *cur)
		reset()
		return nil
	}

	for i := 0; i < len(lines); i++ {
		raw := lines[i]
		line := strings.TrimSuffix(raw, "\r")
		switch {
		case strings.HasPrefix(line, "diff --git "):
			if err := flush(); err != nil {
				return nil, err
			}
			cur = &patchFile{}
		case strings.HasPrefix(line, "rename from "), strings.HasPrefix(line, "rename to "),
			strings.HasPrefix(line, "copy from "), strings.HasPrefix(line, "copy to "):
			return nil, fmt.Errorf("line %d: renames and copies are not supported", i+1)
		case strings.HasPrefix(line, "new file mode "):
			value, err := strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(line, "new file mode ")), 8, 32)
			if err != nil {
				return nil, fmt.Errorf("line %d: invalid new file mode", i+1)
			}
			mode = os.FileMode(value).Perm()
			if cur == nil {
				cur = &patchFile{}
			}
		case strings.HasPrefix(line, "Binary files ") || strings.HasPrefix(line, "GIT binary patch"):
			return nil, fmt.Errorf("line %d: binary patches are not supported", i+1)
		case strings.HasPrefix(line, "--- "):
			if haveHeader {
				if err := flush(); err != nil {
					return nil, err
				}
			}
			if cur == nil {
				cur = &patchFile{}
			}
			if i+1 >= len(lines) || !strings.HasPrefix(strings.TrimSuffix(lines[i+1], "\r"), "+++ ") {
				return nil, fmt.Errorf("line %d: expected a +++ header after ---", i+1)
			}
			oldPath, oldOK, err := patchHeaderPath(strings.TrimPrefix(line, "--- "), "old")
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", i+1, err)
			}
			newLine := strings.TrimSuffix(lines[i+1], "\r")
			newPath, newOK, err := patchHeaderPath(strings.TrimPrefix(newLine, "+++ "), "new")
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", i+2, err)
			}
			if !oldOK && !newOK {
				return nil, fmt.Errorf("line %d: both sides of the diff are /dev/null", i+1)
			}
			cur.oldPath, cur.newPath = oldPath, newPath
			cur.newFile = !oldOK
			cur.deleted = !newOK
			haveHeader = true
			i++
		case strings.HasPrefix(line, "@@"):
			if cur == nil || !haveHeader {
				return nil, fmt.Errorf("line %d: hunk outside a file header", i+1)
			}
			match := patchHunkHeader.FindStringSubmatch(line)
			if match == nil {
				return nil, fmt.Errorf("line %d: malformed hunk header %q", i+1, line)
			}
			hunk := patchHunk{
				oldStart: patchNumber(match[1]),
				oldCount: patchCount(match[2]),
				newStart: patchNumber(match[3]),
				newCount: patchCount(match[4]),
			}
			next, err := parseHunkLines(lines, i, &hunk, patchCRLF)
			if err != nil {
				return nil, err
			}
			cur.hunks = append(cur.hunks, hunk)
			i = next - 1
		}
	}
	if err := flush(); err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no file changes found in the patch")
	}
	return files, nil
}

// transportCRLF reports whether the diff itself uses CRLF line endings.
// A CR on a structural line is the giveaway; CR on a content line is
// real file content instead.
func transportCRLF(lines []string) bool {
	for _, line := range lines {
		if strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "@@") {
			if strings.HasSuffix(line, "\r") {
				return true
			}
		}
	}
	return false
}

func patchNumber(value string) int {
	n, _ := strconv.Atoi(value)
	return n
}

func patchCount(value string) int {
	if value == "" {
		return 1
	}
	n, _ := strconv.Atoi(value)
	return n
}

func patchDisplayPath(f *patchFile) string {
	if f.newPath != "" {
		return f.newPath
	}
	return f.oldPath
}

// patchHeaderPath strips the a/ or b/ prefix and the optional
// timestamp. /dev/null yields ok=false.
func patchHeaderPath(raw, side string) (string, bool, error) {
	raw = strings.TrimSpace(raw)
	if tab := strings.IndexByte(raw, '\t'); tab >= 0 {
		raw = raw[:tab]
	}
	if strings.HasPrefix(raw, "\"") || strings.HasSuffix(raw, "\"") {
		return "", false, fmt.Errorf("quoted paths are not supported")
	}
	if raw == "/dev/null" {
		return "", false, nil
	}
	prefix := "a/"
	if side == "new" {
		prefix = "b/"
	}
	raw = strings.TrimPrefix(raw, prefix)
	if raw == "" {
		return "", false, fmt.Errorf("empty path in header")
	}
	return raw, true, nil
}

// parseHunkLines reads one hunk and returns the index of the line after
// it. Counts bound the hunk, so a line that starts with --- inside a
// hunk's content cannot start a new file.
func parseHunkLines(lines []string, header int, hunk *patchHunk, patchCRLF bool) (int, error) {
	i := header + 1
	oldSeen, newSeen := 0, 0
	for i < len(lines) && (oldSeen < hunk.oldCount || newSeen < hunk.newCount) {
		raw := lines[i]
		line := strings.TrimSuffix(raw, "\r")
		if strings.HasPrefix(line, "\\") {
			if len(hunk.lines) == 0 {
				return 0, fmt.Errorf("line %d: stray no-newline marker", i+1)
			}
			hunk.lines[len(hunk.lines)-1].noNewline = true
			i++
			continue
		}
		if line == "" {
			// Some editors drop the leading space of an empty context
			// line. Accept it rather than reject an otherwise good patch.
			hunk.lines = append(hunk.lines, patchLine{kind: ' '})
			oldSeen++
			newSeen++
			i++
			continue
		}
		kind := line[0]
		if kind != ' ' && kind != '+' && kind != '-' {
			return 0, fmt.Errorf("line %d: unexpected content inside a hunk: %q", i+1, line)
		}
		text := line[1:]
		if patchCRLF {
			text = strings.TrimSuffix(text, "\r")
		}
		hunk.lines = append(hunk.lines, patchLine{kind: kind, text: text})
		switch kind {
		case ' ':
			oldSeen++
			newSeen++
		case '-':
			oldSeen++
		case '+':
			newSeen++
		}
		i++
	}
	if oldSeen != hunk.oldCount || newSeen != hunk.newCount {
		return 0, fmt.Errorf("line %d: hunk header says -%d +%d but the hunk has -%d +%d lines",
			header+1, hunk.oldCount, hunk.newCount, oldSeen, newSeen)
	}
	for i < len(lines) && strings.HasPrefix(strings.TrimSuffix(lines[i], "\r"), "\\") {
		if len(hunk.lines) > 0 {
			hunk.lines[len(hunk.lines)-1].noNewline = true
		}
		i++
	}
	return i, nil
}

// plannedWrite is one validated file operation. Nothing reaches disk
// until every file has a plan.
type plannedWrite struct {
	path    string
	display string
	data    []byte
	mode    os.FileMode
	del     bool
	created bool
	adds    int
	dels    int
}

func planPatch(ctx context.Context, ex executor.Executor, root string, files []patchFile) ([]plannedWrite, error) {
	seen := map[string]bool{}
	plans := make([]plannedWrite, 0, len(files))
	for _, f := range files {
		display := patchDisplayPath(&f)
		if isProtectedPatchPath(display) {
			return nil, fmt.Errorf("%s: protected path cannot be modified by a patch", display)
		}
		resolved, pathErr := resolveToolPath(root, display, ex)
		if pathErr != nil {
			return nil, pathErr
		}
		if seen[resolved] {
			return nil, fmt.Errorf("%s: appears more than once in the patch", display)
		}
		seen[resolved] = true

		info, statErr := ex.Stat(ctx, resolved)
		exists := statErr == nil
		if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
			return nil, statErr
		}

		plan := plannedWrite{path: resolved, display: display, mode: f.mode}
		switch {
		case f.deleted:
			if !exists {
				return nil, fmt.Errorf("%s: file to delete does not exist", display)
			}
			if info.IsDir {
				return nil, fmt.Errorf("%s: is a directory, not a file", display)
			}
			plan.del = true
			for _, hunk := range f.hunks {
				for _, line := range hunk.lines {
					if line.kind == '-' {
						plan.dels++
					}
				}
			}
		case f.newFile:
			if exists {
				return nil, fmt.Errorf("%s: file already exists; use a modification hunk instead", display)
			}
			content, err := newFileContent(&f)
			if err != nil {
				return nil, err
			}
			plan.data = []byte(content)
			plan.created = true
			for _, hunk := range f.hunks {
				for _, line := range hunk.lines {
					if line.kind == '+' {
						plan.adds++
					}
				}
			}
		default:
			if !exists {
				return nil, fmt.Errorf("%s: file does not exist", display)
			}
			if info.IsDir {
				return nil, fmt.Errorf("%s: is a directory, not a file", display)
			}
			data, readErr := ex.ReadFile(ctx, resolved)
			if readErr != nil {
				return nil, readErr
			}
			updated, err := applyHunks(&f, string(data))
			if err != nil {
				return nil, err
			}
			plan.data = []byte(updated)
			if plan.mode == 0 {
				plan.mode = info.Mode.Perm()
			}
			for _, hunk := range f.hunks {
				for _, line := range hunk.lines {
					switch line.kind {
					case '+':
						plan.adds++
					case '-':
						plan.dels++
					}
				}
			}
		}
		if plan.mode == 0 {
			plan.mode = 0o644
		}
		plans = append(plans, plan)
	}
	return plans, nil
}

// isProtectedPatchPath refuses paths that hold credentials or version
// control internals. The comparison is lexical and runs before the path
// is resolved, so no symlink trick is needed to skip it.
func isProtectedPatchPath(name string) bool {
	clean := strings.ToLower(filepath.ToSlash(path.Clean(name)))
	for _, part := range strings.Split(clean, "/") {
		switch part {
		case ".git", ".ssh", ".aws", ".gnupg", ".docker", ".kube":
			return true
		}
	}
	base := path.Base(clean)
	return base == ".env" || strings.HasPrefix(base, ".env.") || base == "id_rsa" ||
		base == "id_ed25519" || base == "credentials"
}

func newFileContent(f *patchFile) (string, error) {
	var out []string
	endNoNewline := false
	for _, hunk := range f.hunks {
		if hunk.oldCount != 0 {
			return "", fmt.Errorf("%s: a new file hunk must have an empty old side", patchDisplayPath(f))
		}
		for _, line := range hunk.lines {
			switch line.kind {
			case '+', ' ':
				out = append(out, line.text)
				endNoNewline = line.noNewline
			case '-':
				return "", fmt.Errorf("%s: a new file hunk cannot delete lines", patchDisplayPath(f))
			}
		}
	}
	content := strings.Join(out, "\n")
	if len(out) > 0 && !endNoNewline {
		content += "\n"
	}
	return content, nil
}

// applyHunks applies every hunk against the original line array. Nothing
// is written here, so a conflict at the last hunk leaves the earlier
// ones unapplied as well.
func applyHunks(f *patchFile, content string) (string, error) {
	original, trailingNewline := splitFileLines(content)
	crlf := false
	for _, line := range original {
		if strings.HasSuffix(line, "\r") {
			crlf = true
			break
		}
	}

	type outLine struct {
		text string
		noNL bool
	}
	var out []outLine
	cursor := 0
	lastFromPlus := false
	for _, hunk := range f.hunks {
		block := make([]string, 0, hunk.oldCount)
		for _, line := range hunk.lines {
			if line.kind == ' ' || line.kind == '-' {
				block = append(block, line.text)
			}
		}
		if len(block) != hunk.oldCount {
			return "", fmt.Errorf("%s: hunk @@ -%d,%d @@ has %d old lines", f.displayName(), hunk.oldStart, hunk.oldCount, len(block))
		}
		pos, err := locateHunk(original, cursor, hunk.oldStart, block, f.displayName())
		if err != nil {
			return "", err
		}
		for _, line := range original[cursor:pos] {
			out = append(out, outLine{text: line})
		}
		cursor = pos
		for _, line := range hunk.lines {
			switch line.kind {
			case ' ':
				out = append(out, outLine{text: original[cursor], noNL: line.noNewline})
				cursor++
				lastFromPlus = false
			case '-':
				cursor++
				lastFromPlus = false
			case '+':
				text := line.text
				if crlf && !strings.HasSuffix(text, "\r") {
					text += "\r"
				}
				out = append(out, outLine{text: text, noNL: line.noNewline})
				lastFromPlus = true
			}
		}
	}
	for _, line := range original[cursor:] {
		out = append(out, outLine{text: line})
	}
	if !lastFromPlus && !trailingNewline && len(out) > 0 && cursor == len(original) {
		out[len(out)-1].noNL = true
	}

	var b strings.Builder
	for i, line := range out {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(line.text)
	}
	if len(out) > 0 && !out[len(out)-1].noNL {
		b.WriteString("\n")
	}
	return b.String(), nil
}

func (f *patchFile) displayName() string {
	if f.newPath != "" {
		return f.newPath
	}
	return f.oldPath
}

func splitFileLines(content string) (lines []string, trailing bool) {
	if content == "" {
		return nil, false
	}
	trailing = strings.HasSuffix(content, "\n")
	body := strings.TrimSuffix(content, "\n")
	lines = strings.Split(body, "\n")
	return lines, trailing
}

// locateHunk finds the original position of a hunk within a window
// around its recorded line. It insists on a unique match: applying a
// hunk to the wrong identical block would silently corrupt the file.
func locateHunk(lines []string, from, oldStart int, block []string, name string) (int, error) {
	if len(block) == 0 {
		pos := oldStart
		if pos < from {
			pos = from
		}
		if pos > len(lines) {
			pos = len(lines)
		}
		return pos, nil
	}
	maxStart := len(lines) - len(block)
	if maxStart < from {
		return 0, fmt.Errorf("%s: hunk at line %d does not fit in the file", name, oldStart)
	}
	center := oldStart - 1
	if center < from {
		center = from
	}
	low := center - patchSearchRadius
	if low < from {
		low = from
	}
	high := center + patchSearchRadius
	if high > maxStart {
		high = maxStart
	}
	if low > high {
		return 0, fmt.Errorf("%s: hunk at line %d does not fit in the file", name, oldStart)
	}
	var candidates []int
	for i := low; i <= high; i++ {
		if blockMatches(lines, i, block) {
			candidates = append(candidates, i)
		}
	}
	if len(candidates) == 0 {
		return 0, fmt.Errorf("%s: hunk at line %d does not match the file (context changed or line moved more than %d lines)",
			name, oldStart, patchSearchRadius)
	}
	for _, candidate := range candidates {
		if candidate == center {
			return candidate, nil
		}
	}
	if len(candidates) > 1 {
		return 0, fmt.Errorf("%s: hunk at line %d matches %d places; add more context lines", name, oldStart, len(candidates))
	}
	return candidates[0], nil
}

func blockMatches(lines []string, at int, block []string) bool {
	if at < 0 || at+len(block) > len(lines) {
		return false
	}
	for i, want := range block {
		if !patchLineEqual(lines[at+i], want) {
			return false
		}
	}
	return true
}

// patchLineEqual tolerates a CR difference so a patch authored on an
// LF system still applies to the same CRLF file, and the other way
// around. The file's own line endings are preserved when writing.
func patchLineEqual(fileLine, patchText string) bool {
	if fileLine == patchText {
		return true
	}
	return strings.TrimSuffix(fileLine, "\r") == strings.TrimSuffix(patchText, "\r")
}

func executePatchPlans(ctx context.Context, ex executor.Executor, plans []plannedWrite) error {
	for _, plan := range plans {
		err := WithFileMutation(plan.path, func() error {
			if plan.del {
				return removePatchFile(ctx, ex, plan.path)
			}
			return ex.WriteFile(ctx, plan.path, plan.data, plan.mode)
		})
		if err != nil {
			return fmt.Errorf("%s: %w", plan.display, err)
		}
	}
	return nil
}

// removePatchFile deletes through the executor's argv capability, so
// the same path resolution and container isolation apply as for other
// file operations. There is no shell in between.
func removePatchFile(ctx context.Context, ex executor.Executor, target string) error {
	runner, ok := ex.(executor.ArgvRunner)
	if !ok {
		return fmt.Errorf("this executor cannot delete files")
	}
	ws := ex.Workspace()
	arg := target
	if ws != "" {
		if rel, err := filepath.Rel(ws, target); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			arg = rel
		}
	}
	res, err := runner.RunArgv(ctx, []string{"rm", "-f", "--", arg}, ws)
	if err != nil {
		return err
	}
	if res.ExitCode != 0 {
		return fmt.Errorf("rm exited with code %d: %s", res.ExitCode, strings.TrimSpace(res.Output))
	}
	return nil
}

func patchSummary(plans []plannedWrite) string {
	var b strings.Builder
	files := len(plans)
	adds, dels := 0, 0
	for _, plan := range plans {
		adds += plan.adds
		dels += plan.dels
	}
	fmt.Fprintf(&b, "Applied patch to %d file(s): %d insertion(s), %d deletion(s)\n", files, adds, dels)
	for _, plan := range plans {
		switch {
		case plan.del:
			fmt.Fprintf(&b, "D %s\n", plan.display)
		case plan.created:
			fmt.Fprintf(&b, "A %s (+%d)\n", plan.display, plan.adds)
		default:
			fmt.Fprintf(&b, "M %s (+%d -%d)\n", plan.display, plan.adds, plan.dels)
		}
	}
	return b.String()
}
