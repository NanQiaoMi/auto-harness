package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/NanQiaoMi/auto-harness/pack"
)

func TestPackCommandInitValidateInstallListRemove(t *testing.T) {
	home := isolateHome(t)
	source := filepath.Join(t.TempDir(), "ops-pack")
	if code, err := runPackCommand([]string{"init", "-name", "ops-pack", source}); err != nil || code != 0 {
		t.Fatalf("pack init: code=%d err=%v", code, err)
	}
	if _, err := pack.Load(source); err != nil {
		t.Fatalf("scaffolded pack does not load: %v", err)
	}
	if code, err := runPackCommand([]string{"validate", source}); err != nil || code != 0 {
		t.Fatalf("pack validate: code=%d err=%v", code, err)
	}
	if code, err := runPackCommand([]string{"install", source}); err != nil || code != 0 {
		t.Fatalf("pack install: code=%d err=%v", code, err)
	}
	installed := filepath.Join(home, ".harness", "packs", "ops-pack", pack.ManifestFile)
	if _, err := os.Stat(installed); err != nil {
		t.Fatalf("installed manifest: %v", err)
	}
	if check := checkPacks(); check.Status != "ok" {
		t.Fatalf("doctor packs check = %+v", check)
	}
	if code, err := runPackCommand([]string{"list"}); err != nil || code != 0 {
		t.Fatalf("pack list: code=%d err=%v", code, err)
	}
	if code, err := runPackCommand([]string{"remove", "ops-pack"}); err != nil || code != 0 {
		t.Fatalf("pack remove: code=%d err=%v", code, err)
	}
	if _, err := os.Stat(filepath.Dir(installed)); !os.IsNotExist(err) {
		t.Fatalf("pack directory survived remove: %v", err)
	}
}

func TestPackCommandRejectsUnknownAction(t *testing.T) {
	isolateHome(t)
	code, err := runPackCommand([]string{"frobnicate"})
	if err == nil || code == 0 {
		t.Fatalf("unknown action: code=%d err=%v", code, err)
	}
}

func TestPackCommandValidateReportsBrokenPack(t *testing.T) {
	isolateHome(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, pack.ManifestFile),
		[]byte(`{"schema_version":1,"name":"broken","version":"x","domain":"broken","profiles":["broken"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, err := runPackCommand([]string{"validate", dir}); err == nil || code == 0 {
		t.Fatalf("invalid pack: code=%d err=%v", code, err)
	}
}

// TestPackIndexAndSearch covers discovery: build an index from the repository
// packs, then search it.
func TestPackIndexAndSearch(t *testing.T) {
	indexPath := filepath.Join(t.TempDir(), "index.json")
	if code, err := runPackCommand([]string{"index", filepath.Join("..", "..", "packs"), "-o", indexPath}); err != nil || code != 0 {
		t.Fatalf("index: %v %d", err, code)
	}
	if _, err := os.Stat(indexPath); err != nil {
		t.Fatalf("index file: %v", err)
	}
	index, err := pack.LoadIndex(indexPath)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(index.Packs) != 5 {
		t.Fatalf("packs = %d", len(index.Packs))
	}

	if code, err := runPackCommand([]string{"search", "coding", "-index", indexPath}); err != nil || code != 0 {
		t.Fatalf("search: %v %d", err, code)
	}
	if code, err := runPackCommand([]string{"search", "-index", indexPath, "-domain", "ops"}); err != nil || code != 0 {
		t.Fatalf("domain search: %v %d", err, code)
	}
	if code, err := runPackCommand([]string{"search", "x", "-index", indexPath, "-json"}); err != nil || code != 0 {
		t.Fatalf("json search: %v %d", err, code)
	}
	if code, err := runPackCommand([]string{"search", "coding"}); err == nil || code == 0 {
		t.Fatal("search without an index must fail")
	}
	if code, err := runPackCommand([]string{"search", "x", "-index", filepath.Join(t.TempDir(), "missing.json")}); err == nil || code == 0 {
		t.Fatal("a missing index must fail")
	}
	if code, err := runPackCommand([]string{"search", "x", "-index", indexPath, "-bogus"}); err == nil || code == 0 {
		t.Fatal("an unknown option must fail")
	}
}
