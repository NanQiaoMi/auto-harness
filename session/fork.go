package session

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/NanQiaoMi/auto-harness/llm"
)

// ForkOptions controls how a session is forked.
type ForkOptions struct {
	// Dir is where the new session file is written.
	Dir string
	// Model is recorded in the new session's meta.
	Model string
	// Name is the display name of the new session.
	Name string
	// AtEntryID is the entry the fork branches from. When empty, the
	// current branch of the source session is copied.
	AtEntryID string
	// IncludeSummary appends a summary of the abandoned branch to the
	// forked session, so the context of the branch left behind is not
	// lost.
	IncludeSummary bool
}

// Fork creates a new session that continues the source session from
// the given entry.
//
// The new session is a separate file: the original stays untouched, so
// the forked work can diverge freely. This mirrors pi's /fork.
//
// When AtEntryID is empty the whole current branch is copied (pi's
// /clone).
func Fork(src *Session, opts ForkOptions) (*Session, error) {
	if src == nil {
		return nil, fmt.Errorf("session: cannot fork a nil session")
	}
	if opts.Dir == "" {
		opts.Dir = DefaultDir()
	}
	if err := os.MkdirAll(opts.Dir, 0o755); err != nil {
		return nil, err
	}

	// Everything the fork needs from the source tree is copied while the
	// source lock is held. The tree's maps are written by Append and the
	// other session writers under that lock, so walking the tree after
	// releasing it would race with them (and can crash the process with
	// "concurrent map read and map write"). The file I/O below works on
	// the copies only.
	//
	// Only entries that carry conversation context are copied; the
	// metadata entries (model change, leaf pointer) belong to the source
	// session. The plan is metadata too, so the snapshot that applied at
	// the fork point is taken separately.
	src.mu.Lock()
	tree := src.tree
	model := src.Meta.Model
	// The fork point: the given entry, or the current leaf.
	forkAt := opts.AtEntryID
	if forkAt == "" {
		forkAt = tree.leafID
	}
	if _, ok := tree.Entry(forkAt); !ok {
		src.mu.Unlock()
		return nil, fmt.Errorf("session: cannot fork at unknown entry %q", forkAt)
	}
	var branch []Entry
	for _, e := range tree.Path(forkAt) {
		switch e.Type {
		case EntryMessage, EntryCompaction, EntryBranchSummary:
			branch = append(branch, *e)
		}
	}
	todos := tree.TodosAt(forkAt)
	src.mu.Unlock()

	if opts.Model == "" {
		opts.Model = model
	}

	// One clock read names the fork and stamps its header, so the ID and the
	// recorded creation time cannot disagree.
	at := now().UTC()
	id, err := newSessionID(at)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(opts.Dir, id+".jsonl")
	newTree := NewTree(Header{
		Type:          "session",
		Version:       VersionTree,
		ID:            id,
		Timestamp:     at,
		ParentSession: src.Path,
	})

	// Copy the branch up to the fork point. Clearing the parent ID
	// before appending makes Append chain the copies into the same
	// shape as the source branch.
	for i := range branch {
		cp := branch[i]
		cp.ParentID = ""
		newTree.Append(&cp)
	}

	// Carry the plan snapshot that applied at the fork point into the new
	// session; the next todo update writes a fresh snapshot.
	if len(todos) > 0 {
		newTree.Append(&Entry{Type: EntryTodo, Todos: todos})
	}

	dst := &Session{
		Meta: Meta{
			ID:            id,
			CreatedAt:     newTree.Header().Timestamp,
			Model:         opts.Model,
			ParentSession: src.Path,
			Name:          opts.Name,
		},
		Path: path,
		tree: newTree,
	}
	for _, e := range newTree.Entries() {
		if e.Type == EntryMessage && e.Message != nil && len(e.Message.Images) > 0 {
			persisted, err := dst.persistImages(*e.Message)
			if err != nil {
				return nil, err
			}
			e.Message = &persisted
		}
	}
	if err := dst.open(true); err != nil {
		return nil, err
	}
	// Persist the copied entries.
	for _, e := range newTree.Entries() {
		if err := dst.writeRecord(e); err != nil {
			dst.Close()
			return nil, err
		}
	}
	if opts.Name != "" {
		if err := dst.SetName(opts.Name); err != nil {
			dst.Close()
			return nil, err
		}
	}
	dst.Messages = newTree.Messages()
	return dst, nil
}

// Clone copies the current branch of a session into a new session
// (pi's /clone).
func Clone(src *Session, opts ForkOptions) (*Session, error) {
	opts.AtEntryID = ""
	return Fork(src, opts)
}

// BranchSummary builds a summary of an abandoned branch, given the
// entries of that branch. The summarizer is supplied by the caller so
// the session package stays free of LLM dependencies.
type BranchSummary struct {
	// FromID is the leaf that was left behind.
	FromID string
	// Summary is the generated text.
	Summary string
}

// BranchMessages returns the messages of the branch ending at the given
// entry, excluding the common ancestor with the current branch.
//
// It is the input a branch summarizer needs: what the abandoned path
// did that the current path does not.
func (t *Tree) BranchMessages(fromID string) []llm.Message {
	if _, ok := t.Entry(fromID); !ok {
		return nil
	}
	// The common ancestor: walk up from the abandoned leaf until the
	// path intersects the current branch.
	current := map[string]bool{}
	for _, e := range t.CurrentPath() {
		current[e.ID] = true
	}
	common := ""
	for cur := fromID; cur != ""; {
		if current[cur] {
			common = cur
			break
		}
		e, ok := t.Entry(cur)
		if !ok {
			break
		}
		cur = e.ParentID
	}
	// Everything on the abandoned path below the common ancestor. The
	// path is root-first, so the abandoned entries are the ones after
	// the common ancestor.
	path := t.Path(fromID)
	start := 0
	if common != "" {
		for i, e := range path {
			if e.ID == common {
				start = i + 1
				break
			}
		}
	}
	var out []llm.Message
	for _, e := range path[start:] {
		if e.Type == EntryMessage && e.Message != nil {
			out = append(out, *e.Message)
		}
	}
	return out
}

// AddBranchSummary appends a summary of the abandoned branch to the
// current branch, so the context of the left-behind path reaches the
// model (pi's BranchSummaryEntry).
//
// The summary is recorded through appendEntry like every other entry, so
// a v1 session is migrated before the entry exists in memory.
func (s *Session) AddBranchSummary(fromID, summary string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := &Entry{Type: EntryBranchSummary, FromID: fromID, Summary: summary}
	return s.appendEntry(e)
}

// SetLeaf moves the session's current position to an entry, starting a
// new branch on the next append. The messages of the branch become the
// session's active transcript.
//
// The move is persisted as a leaf-pointer entry, so a reloaded session
// resumes on the branch the user was working on.
func (s *Session) SetLeaf(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Resolve the target before anything else: an unknown entry is a caller
	// mistake, and it must not rewrite a v1 file on its way to that error.
	if id != "" {
		if _, ok := s.tree.Entry(id); !ok {
			return fmt.Errorf("session: no such entry %q", id)
		}
	}
	// Then make the file writable. Both the leaf move and the pointer entry
	// change memory, and a failed migration has to leave neither behind.
	if err := s.ensureWritable(); err != nil {
		return err
	}
	// The lookup above proved the entry exists, so this cannot fail; it is
	// kept because moving the leaf is the tree operation this method is
	// about.
	if err := s.tree.SetLeaf(id); err != nil {
		return err
	}
	e := &Entry{Type: EntryLeafPointer, LeafID: id, ParentID: id}
	if err := s.appendWritableEntry(e); err != nil {
		return err
	}
	s.Messages = s.tree.Messages()
	return nil
}

// CurrentLeaf returns the entry at the current position. An empty value
// means the session is positioned before its first conversational entry.
func (s *Session) CurrentLeaf() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tree == nil {
		return ""
	}
	return s.tree.LeafID()
}

// CheckpointAnchor returns the position before the latest user turn.
//
// Automatic workspace checkpoints are taken after the assistant asked
// for a tool but before the tool ran. Restoring the parent of the latest
// user message therefore removes the whole turn instead of leaving a
// dangling assistant tool call without its result.
func (s *Session) CheckpointAnchor() string {
	anchor, _ := s.TurnBinding()
	return anchor
}

// CurrentTurn returns the entry ID of the latest user message on the
// current branch. It identifies the turn that automatic checkpoints
// belong to, which disambiguates branches created from the same parent.
func (s *Session) CurrentTurn() string {
	_, turn := s.TurnBinding()
	return turn
}

// TurnBinding returns the latest user turn and the position before it.
// Both values come from one locked snapshot so a checkpoint cannot mix
// the anchor of one turn with the ID of the next.
func (s *Session) TurnBinding() (anchor, turn string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tree == nil {
		return "", ""
	}
	path := s.tree.CurrentPath()
	for i := len(path) - 1; i >= 0; i-- {
		entry := path[i]
		if entry.Type == EntryMessage && entry.Message != nil &&
			entry.Message.Role == llm.RoleUser {
			return entry.ParentID, entry.ID
		}
	}
	return "", ""
}

// CanSetLeaf reports whether id is the empty pre-session position or an
// entry in this session.
func (s *Session) CanSetLeaf(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tree == nil {
		return false
	}
	if id == "" {
		return true
	}
	_, ok := s.tree.Entry(id)
	return ok
}

// Branch returns the entries of the current branch.
func (s *Session) Branch() []*Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tree.Branch()
}

// Compaction records a context compaction in the tree: a summary that
// stands in for the messages before firstKeptEntryID.
//
// The compaction entry joins the branch, so the model context after a
// reload is the summary plus the retained messages — the original
// messages stay in the file.
//
// A v1 session is migrated first, like every other write: the entry must
// not reach the in-memory tree before the file can hold it.
func (s *Session) Compaction(summary, firstKeptEntryID string, tokensBefore int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := &Entry{
		Type:             EntryCompaction,
		Summary:          summary,
		FirstKeptEntryID: firstKeptEntryID,
		TokensBefore:     tokensBefore,
	}
	return s.appendEntry(e)
}
