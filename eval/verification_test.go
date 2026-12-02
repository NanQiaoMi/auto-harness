package eval

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseStreamCountsVerification(t *testing.T) {
	stats := parseStream([]byte(strings.Join([]string{
		`{"type":"session"}`,
		`{"type":"verification","verification":{"phase":"start","trigger":"settle","attempt":1,"passed":false}}`,
		`{"type":"verification","verification":{"phase":"end","trigger":"settle","attempt":1,"passed":false}}`,
		`{"type":"verification","verification":{"phase":"start","trigger":"settle","attempt":2,"passed":false}}`,
		`{"type":"verification","verification":{"phase":"end","trigger":"settle","attempt":2,"passed":true}}`,
		`{"type":"verification","verification":{"phase":"final","trigger":"no_progress","attempt":2,"passed":false,"final":true}}`,
		`{"type":"agent_settled"}`,
	}, "\n")))
	if stats.VerificationRuns != 2 {
		t.Errorf("runs = %d, want 2 (the final warning is not another round)", stats.VerificationRuns)
	}
	if stats.VerificationFailures != 1 {
		t.Errorf("failures = %d, want 1", stats.VerificationFailures)
	}
	if !stats.Verified {
		t.Error("the run did not end verified")
	}
}

func TestParseStreamLastVerificationWins(t *testing.T) {
	stats := parseStream([]byte(strings.Join([]string{
		`{"type":"verification","verification":{"phase":"end","passed":true}}`,
		`{"type":"verification","verification":{"phase":"end","passed":false}}`,
	}, "\n")))
	if stats.VerificationRuns != 2 || stats.VerificationFailures != 1 || stats.Verified {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestIsolatedConfigVerification(t *testing.T) {
	var without map[string]any
	data, err := isolatedConfigJSON(false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &without); err != nil {
		t.Fatal(err)
	}
	if _, present := without["verification"]; present {
		t.Errorf("verification appeared without the flag: %#v", without["verification"])
	}

	var with map[string]any
	data, err = isolatedConfigJSON(true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &with); err != nil {
		t.Fatal(err)
	}
	verification, ok := with["verification"].(map[string]any)
	if !ok {
		t.Fatalf("verification = %#v", with["verification"])
	}
	if verification["auto_detect"] != true {
		t.Errorf("verification = %#v", verification)
	}
}
