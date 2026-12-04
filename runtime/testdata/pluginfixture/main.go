// Command pluginfixture is a minimal process plugin used by the plugin
// load benchmark (BenchmarkPluginLoad). It speaks the real extension
// protocol through extsdk: it answers the manifest handshake with one
// tool and exits on shutdown or stdin EOF.
//
// The plugin and tool names come from HARNESS_PLUGIN_NAME so that N
// copies register N distinct tools.
package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"

	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/sdk/go/extsdk"
)

func main() {
	name := os.Getenv("HARNESS_PLUGIN_NAME")
	if name == "" {
		name = "pluginfixture"
	}
	server := extsdk.NewServer(name, "plugin load benchmark fixture")
	server.RegisterTool(ext.ManifestTool{
		Name:        strings.ReplaceAll(name, "-", "_") + "_ping",
		Description: "Answers pong.",
	}, func(context.Context, string, json.RawMessage) ext.ToolResult {
		return ext.ToolResult{Content: "pong"}
	})
	if err := server.ServeStdio(context.Background()); err != nil {
		os.Exit(1)
	}
}
