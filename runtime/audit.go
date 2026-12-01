package runtime

import (
	"fmt"
	"os"
	"strings"

	"github.com/NanQiaoMi/auto-harness/audit"
	"github.com/NanQiaoMi/auto-harness/config"
	"github.com/NanQiaoMi/auto-harness/ext"
	"github.com/NanQiaoMi/auto-harness/perm"
	"github.com/NanQiaoMi/auto-harness/secret"
)

// auditSetup owns the append-only decision log.
//
// The log is evidence, not telemetry: telemetry may sample and drop, an audit
// entry must be written before the action it describes is reported as done.
// A failure to open the log is reported once and disables it for the run
// rather than failing the run — a disk or permission problem should not stop
// the work, but it must not be silent either.
type auditSetup struct {
	logger *audit.Logger
	// redact scrubs resolved secrets from details.
	redact *secret.Redactor
}

// loadAudit opens the log when it is enabled.
func loadAudit(cfg *config.Config) *auditSetup {
	if cfg == nil || !cfg.Audit.IsEnabled() {
		return nil
	}
	path := cfg.Audit.FilePath()
	logger, err := audit.OpenWithOptions(path, audit.Options{
		MaxFileBytes: cfg.Audit.MaxFileSize(),
		KeepFiles:    cfg.Audit.KeepFileCount(),
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "[warn] audit: %v (the decision log is off for this run)\n", err)
		return nil
	}
	return &auditSetup{logger: logger}
}

// log writes one entry. It never fails the caller: an audit write error is
// reported to stderr, because losing the entry is already the damage.
func (a *auditSetup) log(kind, subject, action, detail string) {
	if a == nil || a.logger == nil {
		return
	}
	detail = a.redact.Redact(detail)
	subject = a.redact.Redact(subject)
	if _, err := a.logger.Log(kind, subject, action, detail); err != nil {
		fmt.Fprintf(os.Stderr, "[warn] audit: %v\n", err)
	}
}

// path is the log's location, for diagnostics.
func (a *auditSetup) path() string {
	if a == nil || a.logger == nil {
		return ""
	}
	return a.logger.Path()
}

// close releases the log.
func (a *auditSetup) close() error {
	if a == nil || a.logger == nil {
		return nil
	}
	return a.logger.Close()
}

// wirePermissionAudit sends the guard's decisions into the log.
//
// The hook reports data, not text: a decision is a tool name, a verdict, the
// matching rule and, for a question, the answer. Paths are recorded as the
// tool saw them (they are the target of the decision); arguments are not.
func wirePermissionAudit(setup *auditSetup, guard *perm.Guard) {
	if setup == nil || guard == nil {
		return
	}
	guard.OnDecision = func(event perm.DecisionEvent) {
		action := string(event.Decision)
		if event.Allowed != nil {
			if *event.Allowed {
				action = "approved"
			} else {
				action = "declined"
			}
		}
		detail := firstNonEmpty(event.Reason, event.Rule)
		setup.log(audit.KindPermission, event.Tool, action, detail)
	}
}

// wireToolAudit records tool executions.
//
// A permission decision says "allowed"; this says what the call then did. Both
// are needed to answer "what ran" and "who let it run".
func wireToolAudit(setup *auditSetup, bus *ext.Bus) {
	if setup == nil || bus == nil {
		return
	}
	bus.On(ext.EventToolExecutionEnd, func(e *ext.Event) error {
		if e.ToolCall == nil {
			return nil
		}
		action := "ok"
		detail := ""
		if e.ToolResult != nil && e.ToolResult.IsError {
			action = "error"
			detail = fmt.Sprintf("exit %d", e.ToolResult.ExitCode)
		}
		if e.Block {
			action = "blocked"
		}
		if e.BlockReason != "" {
			detail = e.BlockReason
		}
		setup.log(audit.KindTool, e.ToolCall.Name, action, detail)
		return nil
	})
}

// wireExtensionAudit records what was loaded.
func wireExtensionAudit(setup *auditSetup, group string, extensions []ext.Extension) {
	if setup == nil {
		return
	}
	for _, extension := range extensions {
		if extension == nil {
			continue
		}
		setup.log(audit.KindPlugin, extension.Name(), "load", group)
	}
}

// firstNonEmpty returns the first non-empty trimmed value.
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
