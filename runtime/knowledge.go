package runtime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/egress"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/gitkit"
	"github.com/NanQiaoMi/auto-harness/knowledge"
	"github.com/NanQiaoMi/auto-harness/tools"
	"github.com/NanQiaoMi/auto-harness/web"
)

// buildKnowledge opens the project's knowledge store and returns its
// tools. Like memory, an unusable directory disables knowledge with a
// warning instead of stopping the harness; invalid configuration still
// fails, because a typo should not silently change behavior.
func buildKnowledge(ctx context.Context, cfg *config.Config, workdir string, quiet bool, policy *egress.Policy) (*knowledge.Manager, []*tools.Tool, error) {
	var kc *config.KnowledgeConfig
	if cfg != nil {
		kc = cfg.Knowledge
	}
	if err := kc.Validate(); err != nil {
		return nil, nil, err
	}
	if !kc.IsEnabled() {
		return nil, nil, nil
	}
	root := kc.Directory()
	if root == "" {
		if !quiet {
			fmt.Fprintln(os.Stderr, "[warn] knowledge disabled: no home directory for ~/.harness/knowledge")
		}
		return nil, nil, nil
	}
	projectRoot := workdir
	if repo, err := gitkit.Repository(ctx, workdir); err == nil {
		projectRoot = repo
	}
	mgr, err := knowledge.New(knowledge.Options{
		Dir:          filepath.Join(root, knowledge.ProjectKey(projectRoot)),
		MaxDocs:      kc.DocsCap(),
		MaxFileBytes: kc.FileByteLimit(),
		Chunk: knowledge.ChunkOptions{
			Tokens:  kc.ChunkTokenizer(),
			Overlap: kc.ChunkOverlapFraction(),
		},
		SearchTokens: kc.SearchTokenLimit(),
		Fetcher:      knowledgeFetcher(cfg, policy),
	})
	if err != nil {
		if !quiet {
			fmt.Fprintf(os.Stderr, "[warn] knowledge disabled: %v\n", err)
		}
		return nil, nil, nil
	}
	return mgr, []*tools.Tool{
		tools.NewKnowledgeSearchTool(mgr),
		tools.NewKnowledgeIngestTool(mgr),
		tools.NewKnowledgeListTool(mgr),
	}, nil
}

// knowledgeFetcher builds the URL fetcher from the web fetch settings.
// An explicit webfetch:false also turns URL ingest off, so a user who
// disabled network reading does not get it back through the knowledge
// base.
func knowledgeFetcher(cfg *config.Config, policy *egress.Policy) *web.Fetcher {
	var fetchCfg *config.WebFetchConfig
	if cfg != nil && cfg.Web != nil {
		fetchCfg = cfg.Web.Fetch
	}
	if fetchCfg != nil && !fetchCfg.IsEnabled() {
		return nil
	}
	return web.NewFetcher(web.FetchOptions{
		Timeout:      fetchCfg.Timeout(),
		MaxBytes:     fetchCfg.BodyLimit(),
		MaxRedirects: fetchCfg.RedirectLimit(),
		AllowPrivate: fetchCfg.AllowsPrivate(),
		Allow:        allowFetch(policy),
	})
}

// registerKnowledgeCommands adds /knowledge. The command inspects and
// edits the local store; it never invokes the model.
func registerKnowledgeCommands(commands *ext.CommandRegistry, mgr *knowledge.Manager) {
	commands.Register("knowledge", &ext.Command{
		Description: "list, search, ingest or remove knowledge documents",
		Handler: func(ctx context.Context, args string) error {
			if mgr == nil {
				fmt.Println("knowledge is disabled")
				return nil
			}
			fields := strings.Fields(args)
			if len(fields) == 0 {
				printKnowledgeList(mgr.List(""))
				return nil
			}
			switch fields[0] {
			case "list":
				prefix := strings.TrimSpace(strings.TrimPrefix(args, "list"))
				printKnowledgeList(mgr.List(prefix))
			case "search":
				query := strings.TrimSpace(strings.TrimPrefix(args, "search"))
				if query == "" {
					return fmt.Errorf("usage: /knowledge search <words>")
				}
				hits := mgr.Search(query, "", 10, 0)
				if len(hits) == 0 {
					fmt.Printf("no knowledge matches for %q\n", query)
					return nil
				}
				for _, hit := range hits {
					fmt.Printf("%-20s %.3f  %s  %s\n", hit.Chunk.ID, hit.Score,
						hit.Chunk.Citation(), oneLineKnowledge(hit.Chunk.Text))
				}
			case "ingest":
				rest := strings.TrimSpace(strings.TrimPrefix(args, "ingest"))
				force := false
				if strings.HasSuffix(rest, " --force") {
					force = true
					rest = strings.TrimSpace(strings.TrimSuffix(rest, "--force"))
				}
				if rest == "" {
					return fmt.Errorf("usage: /knowledge ingest <path|url> [--force]")
				}
				out, err := mgr.Ingest(ctx, rest, force)
				if err != nil {
					return err
				}
				fmt.Printf("ingested %s (%s): added %d, updated %d, skipped %d, failed %d, %d chunks\n",
					out.Source, out.Kind, out.Added, out.Updated, out.Skipped, out.Failed, out.Chunks)
				for _, note := range out.Notes {
					fmt.Printf("  %s\n", note)
				}
			case "remove":
				if len(fields) < 2 {
					return fmt.Errorf("usage: /knowledge remove <docID|path|url>")
				}
				doc, found, err := mgr.Remove(fields[1])
				if err != nil {
					return err
				}
				if !found {
					return fmt.Errorf("no knowledge document %q", fields[1])
				}
				fmt.Printf("removed %s (%d chunks): %s\n", doc.DocID, doc.Chunks, doc.Location())
			default:
				return fmt.Errorf("usage: /knowledge [list [prefix] | search <words> | ingest <path|url> [--force] | remove <docID|path|url>]")
			}
			return nil
		},
	})
}

func printKnowledgeList(docs []knowledge.SourceMeta) {
	if len(docs) == 0 {
		fmt.Println("no knowledge documents")
		return
	}
	for _, doc := range docs {
		fmt.Printf("%-20s %5d chunks  %s\n", doc.DocID, doc.Chunks, doc.Location())
	}
}

func oneLineKnowledge(text string) string {
	flat := strings.Join(strings.Fields(text), " ")
	runes := []rune(flat)
	if len(runes) > 120 {
		return string(runes[:120]) + "…"
	}
	return flat
}

// knowledgeSummary is the /profile line for the knowledge base.
func knowledgeSummary(cfg *config.Config) string {
	var kc *config.KnowledgeConfig
	if cfg != nil {
		kc = cfg.Knowledge
	}
	if !kc.IsEnabled() {
		return "off"
	}
	return fmt.Sprintf("%s, chunk %d, search %d tokens", kc.Directory(), kc.ChunkTokenizer(), kc.SearchTokenLimit())
}
