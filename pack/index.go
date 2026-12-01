package pack

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Index is a discoverable list of packs.
//
// Installing a pack already worked; finding one did not. An index is the
// answer to "what is available for this kind of work", separate from the
// artifact registry: it carries the metadata a person searches (domain,
// description, tags) and the requirements that decide whether the pack can run
// here at all.
type Index struct {
	SchemaVersion int          `json:"schema_version"`
	GeneratedAt   string       `json:"generated_at,omitempty"`
	Packs         []IndexEntry `json:"packs"`
}

// IndexEntry is one pack's searchable metadata.
type IndexEntry struct {
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Domain      string   `json:"domain"`
	Description string   `json:"description,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	// Profile is the pack's default profile, when it names one.
	Profile  string   `json:"profile,omitempty"`
	Requires Requires `json:"requires,omitempty"`
	// Source is where the pack lives (a directory or a registry spec).
	// It is informational: `harness pack install` does the real work.
	Source string `json:"source,omitempty"`
}

// IndexSchemaVersion is the index format this build writes and reads.
const IndexSchemaVersion = 1

// BuildIndex assembles an index from pack directories.
//
// Each argument may be a pack or a directory of packs; the walk is one level
// deep on purpose, because a pack registry is a flat list and a recursive walk
// finds fixtures, examples and backups.
func BuildIndex(roots []string, now time.Time) (Index, error) {
	index := Index{SchemaVersion: IndexSchemaVersion, GeneratedAt: now.UTC().Format(time.RFC3339)}
	seen := map[string]bool{}
	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil {
			return Index{}, fmt.Errorf("pack: %w", err)
		}
		candidates := []string{root}
		if info.IsDir() {
			if _, err := os.Stat(filepath.Join(root, ManifestFile)); err == nil {
				candidates = []string{root}
			} else {
				candidates = nil
				entries, err := os.ReadDir(root)
				if err != nil {
					return Index{}, fmt.Errorf("pack: %w", err)
				}
				for _, entry := range entries {
					if entry.IsDir() && !strings.HasPrefix(entry.Name(), ".") {
						candidates = append(candidates, filepath.Join(root, entry.Name()))
					}
				}
			}
		}
		for _, candidate := range candidates {
			if _, err := os.Stat(filepath.Join(candidate, ManifestFile)); err != nil {
				continue
			}
			loaded, err := Load(candidate)
			if err != nil {
				// A broken pack is skipped, not fatal: one bad directory
				// must not hide the working ones.
				continue
			}
			if seen[loaded.Manifest.Name] {
				continue
			}
			seen[loaded.Manifest.Name] = true
			entry := IndexEntry{
				Name:        loaded.Manifest.Name,
				Version:     loaded.Manifest.Version,
				Domain:      loaded.Manifest.Domain,
				Description: loaded.Manifest.Description,
				Profile:     firstProfile(loaded.Manifest),
				Requires:    loaded.Manifest.Requires,
				Source:      loaded.Dir,
			}
			if tags := loaded.Manifest.Requires.Env; len(tags) > 0 {
				entry.Tags = append(entry.Tags, tags...)
			}
			index.Packs = append(index.Packs, entry)
		}
	}
	sort.Slice(index.Packs, func(i, j int) bool { return index.Packs[i].Name < index.Packs[j].Name })
	return index, nil
}

// firstProfile is the pack's default profile.
func firstProfile(manifest Manifest) string {
	if len(manifest.Profiles) > 0 {
		return manifest.Profiles[0]
	}
	return ""
}

// LoadIndex reads an index from a file or an https URL.
//
// Plain HTTP is allowed for loopback only, the same rule the plugin registry
// uses: an index that can be rewritten in transit is a supply-chain hole.
func LoadIndex(source string) (*Index, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return nil, fmt.Errorf("pack index: source is empty")
	}
	var data []byte
	if isHTTP(source) {
		parsed, err := url.Parse(source)
		if err != nil {
			return nil, fmt.Errorf("pack index: %w", err)
		}
		if parsed.Scheme != "https" && !isLoopback(parsed.Hostname()) {
			return nil, fmt.Errorf("pack index: plain HTTP is allowed only for loopback")
		}
		client := &http.Client{Timeout: 20 * time.Second}
		response, err := client.Get(source)
		if err != nil {
			return nil, fmt.Errorf("pack index: %w", err)
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("pack index: %s: HTTP %d", source, response.StatusCode)
		}
		data, err = io.ReadAll(io.LimitReader(response.Body, 4<<20))
		if err != nil {
			return nil, fmt.Errorf("pack index: %w", err)
		}
	} else {
		file, err := os.ReadFile(source)
		if err != nil {
			return nil, fmt.Errorf("pack index: %w", err)
		}
		data = file
	}
	var index Index
	if err := json.Unmarshal(data, &index); err != nil {
		return nil, fmt.Errorf("pack index: %s: %w", source, err)
	}
	if index.SchemaVersion == 0 {
		index.SchemaVersion = IndexSchemaVersion
	}
	if index.SchemaVersion != IndexSchemaVersion {
		return nil, fmt.Errorf("pack index: %s: unsupported schema %d", source, index.SchemaVersion)
	}
	return &index, nil
}

// Score is how well one entry matches a query.
type Score struct {
	Entry IndexEntry
	// Points is the match strength; 0 means "matched no criterion".
	Points int
}

// Search returns the entries matching the query, best first.
//
// Ranking is deliberately simple and explainable: a name match beats a domain
// match, which beats a description or tag match. Two entries with the same
// points keep their index order, so the same query always lists the same way.
func (i *Index) Search(query, domain string, tags []string) []Score {
	needle := strings.ToLower(strings.TrimSpace(query))
	wantedDomain := strings.ToLower(strings.TrimSpace(domain))
	var out []Score
	for _, entry := range i.Packs {
		if wantedDomain != "" && strings.ToLower(entry.Domain) != wantedDomain {
			continue
		}
		if len(tags) > 0 && !hasAllTags(entry, tags) {
			continue
		}
		points := 0
		name := strings.ToLower(entry.Name)
		description := strings.ToLower(entry.Description)
		switch {
		case needle == "":
			points = 1
		case name == needle:
			points = 100
		case strings.HasPrefix(name, needle):
			points = 80
		case strings.Contains(name, needle):
			points = 60
		case strings.Contains(strings.ToLower(entry.Domain), needle):
			points = 40
		}
		if needle != "" && points == 0 {
			if strings.Contains(description, needle) {
				points = 20
			} else if hasTag(entry, needle) {
				points = 10
			}
		}
		if points == 0 {
			continue
		}
		out = append(out, Score{Entry: entry, Points: points})
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].Points != out[b].Points {
			return out[a].Points > out[b].Points
		}
		return out[a].Entry.Name < out[b].Entry.Name
	})
	return out
}

// hasAllTags reports whether every wanted tag is present.
func hasAllTags(entry IndexEntry, tags []string) bool {
	for _, tag := range tags {
		if !hasTag(entry, strings.ToLower(strings.TrimSpace(tag))) {
			return false
		}
	}
	return true
}

// hasTag reports one tag, case-insensitively.
func hasTag(entry IndexEntry, tag string) bool {
	if tag == "" {
		return false
	}
	for _, existing := range entry.Tags {
		if strings.EqualFold(existing, tag) {
			return true
		}
	}
	return false
}

// WriteIndex writes an index as indented JSON.
func WriteIndex(path string, index Index) error {
	data, err := json.MarshalIndent(index, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// isHTTP reports whether a source is a URL.
func isHTTP(source string) bool {
	return strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://")
}

// isLoopback reports whether a host is local.
func isLoopback(host string) bool {
	switch strings.ToLower(host) {
	case "localhost", "127.0.0.1", "::1", "[::1]":
		return true
	}
	return false
}
