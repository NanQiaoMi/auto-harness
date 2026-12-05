package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"unicode/utf8"
)

// This file is the server half of the resource surface: the source
// interface, the workspace-backed implementation behind harness mcp-serve,
// and the handler.
//
// A resource is a read-only view of something the server already has. For
// the harness that something is the workspace, and the rule that decides
// what is inside it is the tool layer's rule — not a second copy of it. A
// file the read tool would refuse is a file resources/read refuses, with
// the same message.

// The resource limits.
const (
	// DefaultResourceMaxBytes caps one resources/read. A larger file is an
	// error rather than a truncated body: a model that receives half a file
	// cannot tell, and the client has no way to ask for the rest.
	DefaultResourceMaxBytes int64 = 256 << 10
	// DefaultResourceMaxEntries caps one resources/list, so a repository
	// with fifty thousand files does not answer the handshake with fifty
	// thousand URIs.
	DefaultResourceMaxEntries = 200
	// DefaultResourceMaxDepth caps how many directory levels below the
	// workspace root the listing descends. A file at the root is depth 0.
	DefaultResourceMaxDepth = 4
	// resourceScanLimit caps how many files one listing inspects, so a
	// workspace built out of node_modules cannot make resources/list walk
	// the whole tree looking for the first 200 text files.
	resourceScanLimit = 2000
	// resourceSniffBytes is how much of a file the listing reads to decide
	// whether it is text. The read path checks the whole file.
	resourceSniffBytes = 512
	// resourceErrorCode is the JSON-RPC code a failed resources/read
	// reports. -32002 is the protocol's "resource not found", which is what
	// a denied path, a missing file, a binary file and an oversized file
	// all look like to the client: no contents.
	resourceErrorCode = -32002
)

// ErrInvalidResourceURI marks a URI resources/read cannot parse or does not
// serve. The server reports it as -32602 (invalid params) instead of as a
// missing resource, because the request never named a resource.
var ErrInvalidResourceURI = errors.New("invalid resource URI")

// ResourceSource lists and reads the resources a server exposes.
type ResourceSource interface {
	// ListResources returns the resources the client may see.
	ListResources(ctx context.Context) ([]Resource, error)
	// ReadResource returns one resource's contents.
	//
	// An error is reported to the client as -32002, except one that wraps
	// ErrInvalidResourceURI, which is reported as -32602.
	ReadResource(ctx context.Context, uri string) (ResourceContents, error)
}

// handleResource answers resources/list and resources/read.
func (s *Server) handleResource(ctx context.Context, message incoming) outgoing {
	switch message.Method {
	case MethodResourcesList:
		resources, err := s.opts.Resources.ListResources(ctx)
		if err != nil {
			return outgoing{ID: message.ID, Error: &RPCError{Code: -32603, Message: err.Error()}}
		}
		if resources == nil {
			// A nil slice would marshal as null; an empty array is what the
			// schema says and what clients expect.
			resources = []Resource{}
		}
		return outgoing{ID: message.ID, Result: ListResourcesResult{Resources: resources}}

	case MethodResourcesRead:
		var params ReadResourceParams
		if err := json.Unmarshal(message.Params, &params); err != nil {
			return outgoing{ID: message.ID, Error: &RPCError{Code: -32602, Message: "invalid params: " + err.Error()}}
		}
		if strings.TrimSpace(params.URI) == "" {
			return outgoing{ID: message.ID, Error: &RPCError{Code: -32602, Message: "invalid params: a resource uri is required"}}
		}
		contents, err := s.opts.Resources.ReadResource(ctx, params.URI)
		if err != nil {
			code := resourceErrorCode
			if errors.Is(err, ErrInvalidResourceURI) {
				code = -32602
			}
			return outgoing{ID: message.ID, Error: &RPCError{Code: code, Message: err.Error()}}
		}
		return outgoing{ID: message.ID, Result: ReadResourceResult{Contents: []ResourceContents{contents}}}
	}
	return unknownMethod(message)
}

// WorkspaceResources exposes the text files of a workspace as read-only
// resources.
//
// It is the resource counterpart of the read tool. Resolve must be the tool
// layer's confinement function (tools.ResolveToolPath): a URI outside the
// workspace is then refused exactly as a path outside it is refused for a
// tool call, including the message, which does not say whether the file
// exists.
//
// The surface is deliberately small. Only text files are served, bounded in
// depth, count and size; a binary or oversized file is an explicit error
// instead of a base64 blob. A client that needs one of those has the read
// tool, which is still the path for images.
type WorkspaceResources struct {
	// Root is the workspace root in the executor's path namespace: a host
	// path for a local executor, the container path for a docker executor.
	Root string
	// Remote says Root is not a host path (a container or an ssh host).
	// resources/list is then empty: the host cannot see those files, and
	// walking the host path here would list the wrong tree. resources/read
	// still answers a URI the client already knows.
	Remote bool
	// MaxBytes caps one read; zero means DefaultResourceMaxBytes.
	MaxBytes int64
	// MaxEntries caps one listing; zero means DefaultResourceMaxEntries.
	MaxEntries int
	// MaxDepth caps the walk below Root; zero means
	// DefaultResourceMaxDepth, and a negative value lists the root only.
	MaxDepth int
	// Resolve confines a request path to the workspace. It is injected so
	// this type cannot grow its own containment rule by accident; pass
	// tools.ResolveToolPath.
	Resolve func(path string) (string, error)
	// ReadFile reads a confined path in the executor's namespace. Pass the
	// executor's ReadFile so the bytes come from the same place the tools
	// read them from.
	ReadFile func(ctx context.Context, path string) ([]byte, error)
	// Logf receives diagnostics.
	Logf func(format string, args ...any)
}

// ListResources walks the workspace and returns the text files it exposes.
func (w *WorkspaceResources) ListResources(ctx context.Context) ([]Resource, error) {
	if w.Remote {
		w.logf("resources: the workspace is remote; resources/list is empty and resources/read still works")
		return nil, nil
	}
	if strings.TrimSpace(w.Root) == "" {
		return nil, fmt.Errorf("resources: no workspace root")
	}
	maxBytes := w.maxBytes()
	maxEntries := w.maxEntries()
	maxDepth := w.maxDepth()

	var out []Resource
	scanned := 0
	walkErr := filepath.WalkDir(w.Root, func(current string, entry fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			// One unreadable entry is skipped: a permission problem deep in
			// the tree must not fail the whole listing.
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if current == w.Root {
			return nil
		}
		if len(out) >= maxEntries {
			return fs.SkipAll
		}
		name := entry.Name()
		// Hidden entries and dependency trees are not the workspace's
		// documentation; hidden files are also where credentials live.
		if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		rel, relErr := filepath.Rel(w.Root, current)
		if relErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		depth := strings.Count(rel, "/")
		if entry.IsDir() {
			if depth+1 >= maxDepth {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			// A symlink is not listed: the read path would reject an escape,
			// and advertising a URI that can only fail is noise.
			return nil
		}
		info, infoErr := entry.Info()
		if infoErr != nil {
			return nil
		}
		if info.Size() > maxBytes {
			return nil
		}
		if info.Size() == 0 {
			// An empty file has no content to serve, and the wire form
			// cannot say "text, and it is empty" without the field being
			// dropped by omitempty.
			return nil
		}
		scanned++
		if scanned > resourceScanLimit {
			return fs.SkipAll
		}
		if !resourceLooksText(current) {
			return nil
		}
		size := int(info.Size())
		out = append(out, Resource{
			URI:      ResourceURI(current),
			Name:     rel,
			MimeType: MimeTypeForPath(current),
			Size:     &size,
		})
		return nil
	})
	if walkErr != nil {
		return nil, fmt.Errorf("resources: list %s: %w", w.Root, walkErr)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].URI < out[j].URI })
	return out, nil
}

// ReadResource reads one workspace file by URI.
func (w *WorkspaceResources) ReadResource(ctx context.Context, uri string) (ResourceContents, error) {
	requested, err := ParseResourceURI(uri)
	if err != nil {
		return ResourceContents{}, err
	}
	if w.Resolve == nil || w.ReadFile == nil {
		return ResourceContents{}, fmt.Errorf("resources: no workspace resolver is configured")
	}
	// The tool layer decides containment. Its message is a function of the
	// request path only, so an outside path that exists and one that does
	// not produce the same reply: the client cannot ask "does it exist?".
	resolved, err := w.Resolve(requested)
	if err != nil {
		return ResourceContents{}, err
	}
	data, err := w.ReadFile(ctx, resolved)
	if err != nil {
		return ResourceContents{}, fmt.Errorf("resource %s: %w", resolved, err)
	}
	limit := w.maxBytes()
	if int64(len(data)) > limit {
		return ResourceContents{}, fmt.Errorf(
			"resource %s: %d bytes exceeds the %d-byte read limit", resolved, len(data), limit)
	}
	if !isTextContent(data) {
		return ResourceContents{}, fmt.Errorf(
			"resource %s: binary content (%d bytes) is not served as a resource; use the read tool", resolved, len(data))
	}
	return ResourceContents{
		URI:      uri,
		MimeType: MimeTypeForPath(resolved),
		Text:     string(data),
	}, nil
}

// ResourceURI renders an executor path as the file:// URI the server lists
// and reads.
//
// The scheme is fixed at file:// followed by the absolute path in the
// executor's namespace, percent-encoded: a local workspace yields
// file:///home/user/project/README.md, a docker workspace yields
// file:///workspace/README.md. Nothing else is accepted by
// resources/read — a client that builds a URI from this function cannot
// build one the server refuses.
func ResourceURI(path string) string {
	return resourceURIFor(runtime.GOOS, path)
}

// ParseResourceURI turns a resource URI back into the executor path it
// names. It refuses anything ResourceURI would not produce: another
// scheme, a host, an empty path. A Windows drive path comes back with
// backslashes (C:\x); every other path keeps its forward slashes.
func ParseResourceURI(uri string) (string, error) {
	return parseResourceURIFor(runtime.GOOS, uri)
}

// resourceURIFor is ResourceURI for a given host OS. On Windows a drive
// path gains a leading slash, as RFC 8089 writes it: C:\x becomes
// file:///C:/x. Without it C: would sit where a URI puts the host, and
// resources/read would refuse the URI the server itself listed.
func resourceURIFor(goos, path string) string {
	slashed := toSlashFor(goos, path)
	if goos == "windows" && hasDrivePrefix(slashed) {
		slashed = "/" + slashed
	}
	return (&url.URL{Scheme: "file", Path: slashed}).String()
}

// parseResourceURIFor is ParseResourceURI for a given host OS. On
// Windows /C:/x reads back as C:\x, and the legacy file://C:/x form the
// server listed before the fix is still accepted; any other host is
// refused on every OS.
func parseResourceURIFor(goos, uri string) (string, error) {
	trimmed := strings.TrimSpace(uri)
	if trimmed == "" {
		return "", fmt.Errorf("%w: empty", ErrInvalidResourceURI)
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w %q: %v", ErrInvalidResourceURI, uri, err)
	}
	if parsed.Scheme != "file" {
		return "", fmt.Errorf("%w %q: only file:// URIs are served", ErrInvalidResourceURI, uri)
	}
	path := parsed.Path
	if parsed.Host != "" {
		if goos != "windows" || !isDrive(parsed.Host) {
			return "", fmt.Errorf("%w %q: a file URI must not name a host", ErrInvalidResourceURI, uri)
		}
		path = parsed.Host + path
	}
	if path == "" {
		return "", fmt.Errorf("%w %q: no path", ErrInvalidResourceURI, uri)
	}
	if goos == "windows" {
		if strings.HasPrefix(path, "/") && hasDrivePrefix(path[1:]) {
			path = path[1:]
		}
		// A drive path is a local Windows path: hand it to the resolver
		// with native separators, so its messages name the path the way
		// the tool layer does. A path without a drive may be a container
		// path and keeps its forward slashes.
		if hasDrivePrefix(path) {
			path = strings.ReplaceAll(path, "/", `\`)
		}
	}
	return path, nil
}

// toSlashFor is filepath.ToSlash for a given host OS: only Windows uses
// the backslash as a separator.
func toSlashFor(goos, path string) string {
	if goos == "windows" {
		return strings.ReplaceAll(path, `\`, "/")
	}
	return path
}

// isDrive reports whether s is exactly a drive designator such as C:.
func isDrive(s string) bool {
	return len(s) == 2 && s[1] == ':' && isASCIILetter(s[0])
}

// hasDrivePrefix reports whether p starts with a drive designator
// followed by a separator or nothing: C:/x or C:.
func hasDrivePrefix(p string) bool {
	return len(p) >= 2 && isDrive(p[:2]) && (len(p) == 2 || p[2] == '/')
}

func isASCIILetter(c byte) bool {
	return ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z')
}

// resourceMIMETypes maps the extensions worth naming precisely. Anything
// else is text/plain, which is what the read path already assumes: a served
// resource is UTF-8 text.
var resourceMIMETypes = map[string]string{
	".md":       "text/markdown",
	".markdown": "text/markdown",
	".txt":      "text/plain",
	".log":      "text/plain",
	".text":     "text/plain",
	".json":     "application/json",
	".jsonl":    "application/json",
	".yaml":     "text/yaml",
	".yml":      "text/yaml",
	".toml":     "text/toml",
	".csv":      "text/csv",
	".xml":      "application/xml",
	".html":     "text/html",
	".htm":      "text/html",
	".css":      "text/css",
	".js":       "text/javascript",
	".mjs":      "text/javascript",
	".ts":       "text/x-typescript",
	".tsx":      "text/x-typescript",
	".jsx":      "text/javascript",
	".go":       "text/x-go",
	".py":       "text/x-python",
	".rb":       "text/x-ruby",
	".rs":       "text/x-rust",
	".java":     "text/x-java",
	".c":        "text/x-c",
	".h":        "text/x-c",
	".cc":       "text/x-c++",
	".cpp":      "text/x-c++",
	".sh":       "text/x-sh",
	".sql":      "text/x-sql",
	".proto":    "text/plain",
	".ini":      "text/plain",
	".conf":     "text/plain",
	".env":      "text/plain",
	".mod":      "text/plain",
	".sum":      "text/plain",
}

// MimeTypeForPath guesses a resource's MIME type from its extension.
func MimeTypeForPath(path string) string {
	if mime, ok := resourceMIMETypes[strings.ToLower(filepath.Ext(path))]; ok {
		return mime
	}
	return "text/plain"
}

// isTextContent reports whether data can be served as a UTF-8 text
// resource.
func isTextContent(data []byte) bool {
	return bytes.IndexByte(data, 0) < 0 && utf8.Valid(data)
}

// resourceLooksText sniffs a file so the listing does not advertise a file
// the read path would reject as binary.
func resourceLooksText(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	prefix := make([]byte, resourceSniffBytes)
	n, _ := io.ReadFull(file, prefix)
	prefix = prefix[:n]
	if bytes.IndexByte(prefix, 0) >= 0 {
		return false
	}
	if n < resourceSniffBytes {
		return utf8.Valid(prefix)
	}
	// The cut may fall inside a multi-byte rune. That is an artifact of the
	// sniff length, not evidence of binary content, so trim the tail.
	for trim := 0; trim < utf8.UTFMax; trim++ {
		if utf8.Valid(prefix[:len(prefix)-trim]) {
			return true
		}
	}
	return false
}

func (w *WorkspaceResources) maxBytes() int64 {
	if w.MaxBytes > 0 {
		return w.MaxBytes
	}
	return DefaultResourceMaxBytes
}

func (w *WorkspaceResources) maxEntries() int {
	if w.MaxEntries > 0 {
		return w.MaxEntries
	}
	return DefaultResourceMaxEntries
}

func (w *WorkspaceResources) maxDepth() int {
	switch {
	case w.MaxDepth > 0:
		return w.MaxDepth
	case w.MaxDepth < 0:
		return 1
	default:
		return DefaultResourceMaxDepth
	}
}

func (w *WorkspaceResources) logf(format string, args ...any) {
	if w.Logf != nil {
		w.Logf(format, args...)
	}
}
