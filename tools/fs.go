package tools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/NanQiaoMi/auto-harness/executor"
	"github.com/NanQiaoMi/auto-harness/llm"
)

// fileReadLimit caps Read output (lines).
const (
	defaultReadLimit = 2000
	maxReadLimit     = 10000
	maxToolOutput    = 30000 // chars
)

// truncate caps oversized tool output, marking the cut point.
func truncate(s string) string {
	if len(s) <= maxToolOutput {
		return s
	}
	return s[:maxToolOutput] + fmt.Sprintf("\n... [truncated, %d chars total]", len(s))
}

func decodeArgs(args json.RawMessage, v any) error {
	if len(args) == 0 {
		return fmt.Errorf("missing arguments")
	}
	if err := json.Unmarshal(args, v); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

// NewReadTool returns the file-reading tool.
func NewReadTool() *Tool {
	return newReadTool("")
}

// NewReadToolAt returns a read tool rooted at a workspace. Relative
// paths resolve from root and a path outside it is rejected.
func NewReadToolAt(root string) *Tool {
	return newReadTool(root)
}

// NewReadToolWithExecutor returns a read tool whose bytes come from the
// executor. A Docker executor makes root a container path; the tool
// then resolves paths lexically because host symlinks say nothing about
// the container filesystem.
func NewReadToolWithExecutor(ex executor.Executor, root string) *Tool {
	return newReadToolWith(root, ex)
}

// NewReadToolWithReadRoots returns a read tool rooted at a workspace
// that may also read a set of extra roots outside it.
//
// The roots are the directories the run itself loaded — the skill
// directories, whose SKILL.md files a model is asked to read — not an
// arbitrary list a caller can extend from a path it was handed. They
// are read-only: write and edit keep the workspace-only rule, and a
// path is accepted only when it resolves (symlinks included) inside one
// of them.
func NewReadToolWithReadRoots(ex executor.Executor, root string, readRoots []string) *Tool {
	return newReadToolWithRoots(root, ex, readRoots)
}

// readCacheEntry records the content identity of one read range.
//
// The hash is authoritative: mtime and size are kept for diagnostics
// (and for a future stat fast path), but a file that was touched without
// changing still counts as unchanged. The cache lives in the tool
// instance and is cleared by the agent when the earlier result may no
// longer be in context.
type readCacheEntry struct {
	hash  [sha256.Size]byte
	mtime time.Time
	size  int64
}

type readCache struct {
	mu      sync.Mutex
	entries map[string]readCacheEntry
}

func newReadCache() *readCache {
	return &readCache{entries: map[string]readCacheEntry{}}
}

// check reports whether the range still has the given content and records
// the current identity either way.
func (c *readCache) check(key string, hash [sha256.Size]byte, entry readCacheEntry) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	previous, ok := c.entries[key]
	c.entries[key] = entry
	return ok && previous.hash == hash
}

func (c *readCache) reset() {
	c.mu.Lock()
	clear(c.entries)
	c.mu.Unlock()
}

func readCacheKey(path string, offset, limit int) string {
	return fmt.Sprintf("%s\x00%d\x00%d", filepath.Clean(path), offset, limit)
}

func newReadTool(root string) *Tool {
	return newReadToolWith(root, executor.NewLocal(root))
}

func newReadToolWith(root string, ex executor.Executor) *Tool {
	return newReadToolWithRoots(root, ex, nil)
}

func newReadToolWithRoots(root string, ex executor.Executor, readRoots []string) *Tool {
	if ex == nil {
		ex = executor.NewLocal(root)
	}
	cache := newReadCache()
	return &Tool{
		Name:          "read",
		Label:         "Read File",
		ReadOnly:      true,
		Description:   "Read a UTF-8 text file or supported image (PNG, JPEG, WebP, GIF). Text files return line-numbered content (up to 2000 lines by default); image files are attached for visual inspection.",
		PromptSnippet: "read: read a text file or image (optional offset/limit for text)",
		PromptGuidelines: []string{
			"Use read to inspect files (or images) before editing or referencing them.",
			"For large text files, read only the range you need with offset/limit.",
		},
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Absolute or workspace-relative path of the file to read",
				},
				"offset": map[string]any{
					"type":        "integer",
					"description": "1-based line number to start reading from (optional)",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum number of lines to read (optional, default 2000)",
				},
			},
			"required": []string{"path"},
		},
		ResetRetained: cache.reset,
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(Update)) (Result, error) {
			var params struct {
				Path   string `json:"path"`
				Offset int    `json:"offset"`
				Limit  int    `json:"limit"`
			}
			if err := decodeArgs(args, &params); err != nil {
				return Result{Content: err.Error(), IsError: true}, nil
			}
			path, err := resolveToolPathWithReadRoots(root, params.Path, ex, readRoots)
			if err != nil {
				return Result{Content: err.Error(), IsError: true}, nil
			}
			data, err := ex.ReadFile(ctx, path)
			if err != nil {
				return Result{Content: fmt.Sprintf("read %s: %v", path, err), IsError: true}, nil
			}
			if llm.DetectImageMIME(data) != "" {
				if len(data) > llm.MaxImageBytes {
					return Result{Content: fmt.Sprintf("read %s: image exceeds %d bytes (%d bytes)",
						path, llm.MaxImageBytes, len(data)), IsError: true}, nil
				}
				img, imgErr := llm.ImageFromBytes(data, "", filepath.Base(path))
				if imgErr != nil {
					return Result{Content: fmt.Sprintf("read %s: %v", path, imgErr), IsError: true}, nil
				}
				return Result{
					Content: fmt.Sprintf("Read image %s (%s, %dx%d, %d bytes)",
						filepath.Base(path), img.MediaType, img.Width, img.Height, img.ByteSize),
					Images: []llm.Image{img},
				}, nil
			}
			lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
			offset := params.Offset
			if offset < 1 {
				offset = 1
			}
			limit := params.Limit
			if limit <= 0 {
				limit = defaultReadLimit
			}
			if limit > maxReadLimit {
				limit = maxReadLimit
			}
			start := offset - 1
			if start > len(lines) {
				start = len(lines)
			}
			end := start + limit
			if end > len(lines) {
				end = len(lines)
			}

			// A repeated read of the same range with identical content is
			// answered with a short marker. The previous read is in this
			// request by construction; the agent clears the cache whenever
			// it may have been compacted or trimmed away.
			hash := sha256.Sum256(data)
			key := readCacheKey(path, offset, limit)
			entry := readCacheEntry{hash: hash, size: int64(len(data))}
			if info, statErr := ex.Stat(ctx, path); statErr == nil {
				entry.mtime = info.ModTime
				entry.size = info.Size
			}
			if cache.check(key, hash, entry) {
				where := fmt.Sprintf("lines %d-%d of %d, %d bytes", start+1, end, len(lines), len(data))
				if end <= start {
					where = fmt.Sprintf("no lines in range, %d bytes", len(data))
				}
				return Result{Content: fmt.Sprintf(
					"unchanged: %s (content identical to your previous read; %s; sha256=%x)",
					path, where, hash[:6])}, nil
			}

			var b strings.Builder
			for i := start; i < end; i++ {
				fmt.Fprintf(&b, "%6d\t%s\n", i+1, lines[i])
			}
			return Result{Content: truncate(b.String())}, nil
		},
	}
}

// NewWriteTool returns the file-writing tool.
func NewWriteTool() *Tool {
	return newWriteTool("")
}

// NewWriteToolAt returns a write tool rooted at a workspace.
func NewWriteToolAt(root string) *Tool {
	return newWriteTool(root)
}

// NewWriteToolWithExecutor returns a write tool whose bytes go to the
// executor.
func NewWriteToolWithExecutor(ex executor.Executor, root string) *Tool {
	return newWriteToolWith(root, ex)
}

func newWriteTool(root string) *Tool {
	return newWriteToolWith(root, executor.NewLocal(root))
}

func newWriteToolWith(root string, ex executor.Executor) *Tool {
	if ex == nil {
		ex = executor.NewLocal(root)
	}
	return &Tool{
		Name:          "write",
		Label:         "Write File",
		Description:   "Write a UTF-8 text file, creating parent directories as needed. Overwrites existing content.",
		PromptSnippet: "write: create or overwrite a text file",
		PromptGuidelines: []string{
			"Use write to create new files or fully replace file content.",
			"For partial changes prefer the edit tool.",
		},
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Absolute or workspace-relative path of the file to write",
				},
				"content": map[string]any{
					"type":        "string",
					"description": "Full file content to write",
				},
			},
			"required": []string{"path", "content"},
		},
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(Update)) (Result, error) {
			var params struct {
				Path    string `json:"path"`
				Content string `json:"content"`
			}
			if err := decodeArgs(args, &params); err != nil {
				return Result{Content: err.Error(), IsError: true}, nil
			}
			path, err := resolveToolPath(root, params.Path, ex)
			if err != nil {
				return Result{Content: err.Error(), IsError: true}, nil
			}
			// The write takes the file's queue, so it cannot interleave
			// with an edit of the same file.
			var writeErr error
			err = WithFileMutation(path, func() error {
				if wErr := ex.WriteFile(ctx, path, []byte(params.Content), 0o644); wErr != nil {
					writeErr = fmt.Errorf("write %s: %w", path, wErr)
				}
				return nil
			})
			if writeErr != nil {
				return Result{Content: writeErr.Error(), IsError: true}, nil
			}
			if err != nil {
				return Result{Content: fmt.Sprintf("write %s: %v", path, err), IsError: true}, nil
			}
			return Result{Content: fmt.Sprintf("Wrote %d bytes to %s", len(params.Content), path)}, nil
		},
	}
}

// NewEditTool returns the exact string replacement tool.
func NewEditTool() *Tool {
	return newEditTool("")
}

// NewEditToolAt returns an edit tool rooted at a workspace.
func NewEditToolAt(root string) *Tool {
	return newEditTool(root)
}

// NewEditToolWithExecutor returns an edit tool that reads and writes
// through the executor. The read-modify-write still holds the file's
// mutation queue, so two edits in one turn cannot interleave.
func NewEditToolWithExecutor(ex executor.Executor, root string) *Tool {
	return newEditToolWith(root, ex)
}

func newEditTool(root string) *Tool {
	return newEditToolWith(root, executor.NewLocal(root))
}

func newEditToolWith(root string, ex executor.Executor) *Tool {
	if ex == nil {
		ex = executor.NewLocal(root)
	}
	return &Tool{
		Name:          "edit",
		Label:         "Edit File",
		Description:   "Replace an exact string in a file. Fails if old_string is not found or is not unique unless replace_all is true.",
		PromptSnippet: "edit: exact string replacement in an existing file",
		PromptGuidelines: []string{
			"old_string must match the file exactly, including whitespace.",
			"Include enough surrounding context to make old_string unique.",
		},
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "Absolute or workspace-relative path of the file to edit",
				},
				"old_string": map[string]any{
					"type":        "string",
					"description": "Exact text to replace (must appear exactly once unless replace_all)",
				},
				"new_string": map[string]any{
					"type":        "string",
					"description": "Replacement text",
				},
				"replace_all": map[string]any{
					"type":        "boolean",
					"description": "Replace every occurrence of old_string (default false)",
				},
			},
			"required": []string{"path", "old_string", "new_string"},
		},
		Execute: func(ctx context.Context, callID string, args json.RawMessage, onUpdate func(Update)) (Result, error) {
			var params struct {
				Path       string `json:"path"`
				OldString  string `json:"old_string"`
				NewString  string `json:"new_string"`
				ReplaceAll bool   `json:"replace_all"`
			}
			if err := decodeArgs(args, &params); err != nil {
				return Result{Content: err.Error(), IsError: true}, nil
			}
			path, err := resolveToolPath(root, params.Path, ex)
			if err != nil {
				return Result{Content: err.Error(), IsError: true}, nil
			}
			// The edit takes the file's queue: it reads the file and
			// writes it back, and a write of the same file must not
			// slip in between.
			var editErr error
			var replaced int
			err = WithFileMutation(path, func() error {
				data, readErr := ex.ReadFile(ctx, path)
				if readErr != nil {
					editErr = fmt.Errorf("edit %s: %w", path, readErr)
					return nil
				}
				content := string(data)
				count := strings.Count(content, params.OldString)
				switch {
				case count == 0:
					editErr = fmt.Errorf("edit %s: old_string not found", path)
					return nil
				case count > 1 && !params.ReplaceAll:
					editErr = fmt.Errorf("edit %s: old_string occurs %d times; add context to make it unique or set replace_all", path, count)
					return nil
				}
				var updated string
				if params.ReplaceAll {
					updated = strings.ReplaceAll(content, params.OldString, params.NewString)
					replaced = count
				} else {
					updated = strings.Replace(content, params.OldString, params.NewString, 1)
					replaced = 1
				}
				if wErr := ex.WriteFile(ctx, path, []byte(updated), 0o644); wErr != nil {
					editErr = fmt.Errorf("edit %s: %w", path, wErr)
				}
				return nil
			})
			if editErr != nil {
				return Result{Content: editErr.Error(), IsError: true}, nil
			}
			if err != nil {
				return Result{Content: fmt.Sprintf("edit %s: %v", path, err), IsError: true}, nil
			}
			return Result{Content: fmt.Sprintf("Replaced %d occurrence(s) in %s", replaced, path)}, nil
		},
	}
}

// ResolveToolPath applies the tool layer's containment rule to a path.
//
// It is exported for the other surfaces that read the same workspace: the
// MCP server's resources (harness mcp-serve) resolves a resource URI with
// this function, so a file it can open is a file the read tool could open
// and a path outside the workspace is refused with the same message. Two
// rules would drift, and the second one is the one nobody tests.
func ResolveToolPath(root, path string, ex executor.Executor) (string, error) {
	return resolveToolPath(root, path, ex)
}

// resolveToolPath picks the containment rule for the executor. A remote
// root (container or ssh host) is a path the host does not have, so symlink
// resolution must not run: containment is lexical. The local executor keeps
// the historical symlink-safe rule.
func resolveToolPath(root, path string, ex executor.Executor) (string, error) {
	if executor.IsRemote(ex) {
		return resolveContainerPath(root, path)
	}
	return resolveWorkspacePath(root, path)
}

// resolveToolPathWithReadRoots applies the containment rule with extra
// read-only roots.
//
// The workspace rule answers first, so every path the plain tool accepts
// is accepted here too. A path it refuses is accepted only when the
// resolved path lands inside one of readRoots: the same symlink-safe
// containment check the workspace gets, run against a second root list.
// A remote executor ignores the extra roots — its paths live in the
// container or on the other host, where a host directory is not a path
// it can open — so a remote run keeps the workspace-only rule.
func resolveToolPathWithReadRoots(root, path string, ex executor.Executor, readRoots []string) (string, error) {
	if root == "" || len(readRoots) == 0 || executor.IsRemote(ex) {
		return resolveToolPath(root, path, ex)
	}
	resolved, err := resolveToolPath(root, path, ex)
	if err == nil {
		return resolved, nil
	}
	if strings.TrimSpace(path) == "" {
		// An empty path is not a root: never let it fall through to the
		// read-only list.
		return "", err
	}
	// The workspace message is what the caller sees when nothing matches:
	// a read root must never turn a refusal into a different one, or a
	// probe could tell "outside everything" from "outside the workspace".
	if inside, ok := resolveUnderReadRoots(root, path, readRoots); ok {
		return inside, nil
	}
	return "", err
}

// resolveUnderReadRoots reports whether path resolves inside one of the
// extra read-only roots, and returns the path to hand the executor.
//
// The answer uses the real path on both sides, so a symlink inside a
// skill directory that points at /etc, at the user's home or at some
// other directory outside the roots is refused exactly like a symlink
// leaving the workspace. A root that cannot be resolved (it is gone, or
// it is a dangling symlink) contains nothing.
func resolveUnderReadRoots(root, path string, readRoots []string) (string, bool) {
	candidate := path
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(root, filepath.FromSlash(candidate))
	}
	absPath, err := filepath.Abs(candidate)
	if err != nil {
		return "", false
	}
	realPath, err := resolveSymlinkPath(absPath)
	if err != nil {
		// A dangling symlink is refused by the workspace rule already;
		// it is not inside a read-only root either.
		return "", false
	}
	for _, extra := range readRoots {
		if strings.TrimSpace(extra) == "" {
			continue
		}
		absExtra, err := filepath.Abs(extra)
		if err != nil {
			continue
		}
		realRoot, err := filepath.EvalSymlinks(absExtra)
		if err != nil {
			continue
		}
		if withinRoot(realRoot, realPath) {
			return absPath, true
		}
	}
	return "", false
}

// withinRoot reports whether path is root or below it. Both are real
// paths: the caller resolved the symlinks first.
func withinRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// resolveContainerPath resolves a path inside a container workspace
// without touching the host filesystem.
func resolveContainerPath(root, path string) (string, error) {
	if root == "" {
		return path, nil
	}
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("path must not be empty")
	}
	candidate := path
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(root, filepath.FromSlash(candidate))
	}
	candidate = filepath.Clean(candidate)
	cleanRoot := filepath.Clean(root)
	rel, err := filepath.Rel(cleanRoot, candidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %s is outside the delegated workspace %s", path, root)
	}
	return candidate, nil
}

// resolveWorkspacePath resolves path against root and rejects escapes.
// With an empty root, the path is returned unchanged for the primary
// agent's historical behavior.
func resolveWorkspacePath(root, path string) (string, error) {
	if root == "" {
		return path, nil
	}
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("path must not be empty")
	}
	candidate := path
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(root, filepath.FromSlash(candidate))
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	absPath, err := filepath.Abs(candidate)
	if err != nil {
		return "", err
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return "", fmt.Errorf("resolve workspace %s: %w", absRoot, err)
	}
	realPath, err := resolveSymlinkPath(absPath)
	if err != nil {
		return "", fmt.Errorf("resolve path %s: %w", path, err)
	}
	rel, err := filepath.Rel(realRoot, realPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %s is outside the delegated workspace %s", path, absRoot)
	}
	return absPath, nil
}

// resolveSymlinkPath resolves the existing prefix of path and appends
// the not-yet-created suffix. A dangling symlink is an error rather than
// a missing file: writing through it could create a file outside the
// workspace after the containment check.
func resolveSymlinkPath(path string) (string, error) {
	path = filepath.Clean(path)
	current := path
	var suffix []string
	for {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return filepath.Clean(resolved), nil
		}
		if _, statErr := os.Lstat(current); statErr == nil {
			return "", err
		} else if !os.IsNotExist(statErr) {
			return "", statErr
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", err
		}
		suffix = append(suffix, filepath.Base(current))
		current = parent
	}
}
