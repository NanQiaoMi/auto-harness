package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/NanQiaoMi/auto-harness/audit"
	"github.com/NanQiaoMi/auto-harness/config"
)

const auditUsage = `usage: harness audit <command> [options]

commands:
  verify [options] [path]  check the hash chain and report the first break
  tail [-n N] [path]       print the most recent entries (JSON per line)

path defaults to ~/.harness/audit/audit.jsonl.

The log is append-only JSONL with a hash chain: each entry carries the previous
entry's hash. verify reports where a rewritten, removed or reordered entry
breaks the chain, and reads every rotated generation next to path
(audit.000001.jsonl, audit.000002.jsonl, ...) as one chain. The report lists the
files that make up the log and the file that holds the first break. It is
tamper evidence, not tamper proof.

Removing old generations is recorded in the chain: before deleting anything,
keep_files writes an audit/prune entry that names the removed sequence range
and the hash it ended at. verify treats a chain that starts above entry 1 as a
prune only when such an entry covers exactly that range, and reports missing
history otherwise.

Logs pruned by a release that predates that record have no entry to find. They
fail verification by default; -allow-legacy-prune accepts a log with no prune
entry at all (never one whose entries disagree with where the chain starts):

  verify -allow-legacy-prune [path]
`

// runAuditCommand handles "harness audit ...".
func runAuditCommand(args []string) (int, error) {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, auditUsage)
		return 1, nil
	}
	command, rest := args[0], args[1:]
	switch command {
	case "verify":
		return runAuditVerify(rest)
	case "tail":
		return runAuditTail(rest)
	case "help", "-h", "--help":
		fmt.Fprint(os.Stdout, auditUsage)
		return 0, nil
	default:
		return 1, fmt.Errorf("unknown audit command %q\n\n%s", command, auditUsage)
	}
}

// auditPath resolves the optional positional path.
func auditPath(args []string) (string, error) {
	switch len(args) {
	case 0:
		return (&config.AuditConfig{}).FilePath(), nil
	case 1:
		return args[0], nil
	}
	return "", fmt.Errorf("at most one path is accepted")
}

func runAuditVerify(args []string) (int, error) {
	allowLegacyPrune := false
	var positional []string
	for _, arg := range args {
		switch {
		case arg == "-allow-legacy-prune" || arg == "--allow-legacy-prune":
			allowLegacyPrune = true
		case len(arg) > 1 && strings.HasPrefix(arg, "-"):
			return 1, fmt.Errorf("unknown option %q", arg)
		default:
			positional = append(positional, arg)
		}
	}
	path, err := auditPath(positional)
	if err != nil {
		return 1, err
	}
	report, verifyErr := audit.VerifyWithOptions(path, audit.VerifyOptions{AllowLegacyPrune: allowLegacyPrune})
	if verifyErr != nil {
		return 1, verifyErr
	}
	encoded, marshalErr := json.MarshalIndent(report, "", "  ")
	if marshalErr != nil {
		return 1, marshalErr
	}
	fmt.Println(string(encoded))
	if report.LegacyPrune {
		// Accepted, but on the operator's word rather than on a record:
		// say so, because the report alone reads like a recorded prune.
		fmt.Fprintf(os.Stderr, "audit verify: -allow-legacy-prune accepted missing history before entry %d: no prune record explains it\n", report.FirstSeq)
	}
	if !report.Valid {
		where := report.BrokenFile
		if where == "" {
			where = path
		}
		return 1, fmt.Errorf("the chain is broken at entry %d in %s: %s", report.BrokenAt, where, report.Problem)
	}
	return 0, nil
}

func runAuditTail(args []string) (int, error) {
	limit := 20
	var positional []string
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg == "-n" || arg == "--n":
			if index+1 >= len(args) {
				return 1, fmt.Errorf("-n needs a value")
			}
			index++
			if _, err := fmt.Sscanf(args[index], "%d", &limit); err != nil {
				return 1, fmt.Errorf("-n needs a number")
			}
		case strings.HasPrefix(arg, "-n="):
			if _, err := fmt.Sscanf(strings.TrimPrefix(arg, "-n="), "%d", &limit); err != nil {
				return 1, fmt.Errorf("-n needs a number")
			}
		case strings.HasPrefix(arg, "-"):
			return 1, fmt.Errorf("unknown option %q", arg)
		default:
			positional = append(positional, arg)
		}
	}
	path, err := auditPath(positional)
	if err != nil {
		return 1, err
	}
	entries, err := audit.Tail(path, limit)
	if err != nil {
		return 1, err
	}
	if len(entries) == 0 {
		fmt.Printf("no entries in %s or its rotated files\n", path)
		return 0, nil
	}
	encoder := json.NewEncoder(os.Stdout)
	for _, entry := range entries {
		if err := encoder.Encode(entry); err != nil && err != io.EOF {
			return 1, err
		}
	}
	return 0, nil
}
