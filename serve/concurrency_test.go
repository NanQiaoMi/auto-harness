package serve

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// taggedBackend emits records that name their own run, so a crossed stream is
// visible instead of plausible.
type taggedBackend struct {
	records int
}

func (b *taggedBackend) Start(ctx context.Context, req StartRequest, approvals Approver, runID string) (Run, error) {
	run := newFakeRun(runID, "session-"+runID)
	records := b.records
	if records == 0 {
		records = 12
	}
	go func() {
		run.emit(`{"type":"agent_start","run":"` + runID + `"}`)
		for index := 0; index < records; index++ {
			run.emit(fmt.Sprintf(`{"type":"tick","run":%q,"i":%d}`, runID, index))
		}
		run.finish("done", "completed")
	}()
	return run, nil
}

// TestConcurrentRunsMostlyStayApart is the multi-client case the service exists
// for: several runs at once, each with its own stream.
func TestConcurrentRunsMostlyStayApart(t *testing.T) {
	backend := &taggedBackend{records: 12}
	server := New(Options{Backend: backend})
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()
	defer server.Close()
	client := httpServer.Client()

	const runs = 5
	ids := make([]string, runs)
	var wg sync.WaitGroup
	for index := 0; index < runs; index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			ids[index] = startRun(t, client, httpServer.URL, fmt.Sprintf("task %d", index))
		}(index)
	}
	wg.Wait()

	unique := map[string]bool{}
	for _, id := range ids {
		if unique[id] {
			t.Fatalf("duplicate run id %q", id)
		}
		unique[id] = true
	}

	// Every stream carries only its own run's records.
	for _, id := range ids {
		var records []string
		var streamWG sync.WaitGroup
		streamWG.Add(1)
		go func(id string) {
			defer streamWG.Done()
			records = readEvents(t, client, httpServer.URL+"/v1/runs/"+id+"/events")
		}(id)
		streamWG.Wait()
		if len(records) < 13 {
			t.Fatalf("run %s got %d records", id, len(records))
		}
		ticks := 0
		for _, record := range records {
			var decoded struct {
				Type string `json:"type"`
				Run  string `json:"run"`
			}
			if err := json.Unmarshal([]byte(record), &decoded); err != nil {
				t.Fatalf("record %q: %v", record, err)
			}
			if decoded.Run != "" && decoded.Run != id {
				t.Fatalf("run %s received a record for %s: %s", id, decoded.Run, record)
			}
			if decoded.Type == "tick" {
				ticks++
			}
		}
		if ticks != 12 {
			t.Fatalf("run %s saw %d ticks, want 12", id, ticks)
		}
	}

	// The server's counters agree that five runs happened and none is live.
	deadline := time.Now().Add(5 * time.Second)
	for {
		response, err := client.Get(httpServer.URL + "/metrics")
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(response.Body)
		response.Body.Close()
		text := string(body)
		started := metricValue(t, text, "harness_runs_started_total")
		live := metricValue(t, text, "harness_runs_live")
		finished := metricValue(t, text, "harness_runs_finished_total")
		if started == runs && finished == runs && live == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("metrics did not settle: started=%d finished=%d live=%d\n%s", started, finished, live, text)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// metricValue reads one counter from the Prometheus text.
func metricValue(t *testing.T, text, name string) int {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, name+" ") {
			continue
		}
		value, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, name+" ")))
		if err != nil {
			t.Fatalf("metric %s: %v", name, err)
		}
		return value
	}
	t.Fatalf("metric %s not found in:\n%s", name, text)
	return 0
}

// TestConcurrentApprovalsAreIsolated keeps one run's answer from landing on
// another's question.
func TestConcurrentApprovalsAreIsolated(t *testing.T) {
	backend := &askingBackend{}
	server := New(Options{Backend: backend, ApprovalTimeout: 10 * time.Second})
	httpServer := httptest.NewServer(server.Handler())
	defer httpServer.Close()
	defer server.Close()
	client := httpServer.Client()

	ids := make([]string, 2)
	var wg sync.WaitGroup
	for index := range ids {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			ids[index] = startRun(t, client, httpServer.URL, "needs approval")
		}(index)
	}
	wg.Wait()

	// Collect both questions, then answer each differently.
	var approvals []struct {
		ID    string `json:"id"`
		RunID string `json:"run_id"`
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		response, err := client.Get(httpServer.URL + "/v1/approvals")
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Approvals []struct {
				ID    string `json:"id"`
				RunID string `json:"run_id"`
			} `json:"approvals"`
		}
		_ = json.NewDecoder(response.Body).Decode(&body)
		response.Body.Close()
		if len(body.Approvals) == 2 {
			approvals = body.Approvals
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected two questions, got %d", len(body.Approvals))
		}
		time.Sleep(10 * time.Millisecond)
	}

	answers := map[string]bool{}
	for index, approval := range approvals {
		allow := index == 0
		answers[approval.RunID] = allow
		response := postJSON(t, client, httpServer.URL+"/v1/approvals/"+approval.ID, map[string]any{"allow": allow})
		response.Body.Close()
	}
	for _, id := range ids {
		records := readEvents(t, client, httpServer.URL+"/v1/runs/"+id+"/events")
		joined := strings.Join(records, "\n")
		want := fmt.Sprintf(`"allow":%t`, answers[id])
		if !strings.Contains(joined, want) {
			t.Fatalf("run %s should have been answered %s:\n%s", id, want, joined)
		}
	}
}

// askingBackend asks one question per run.
type askingBackend struct{}

func (b *askingBackend) Start(ctx context.Context, req StartRequest, approvals Approver, runID string) (Run, error) {
	run := newFakeRun(runID, "session-"+runID)
	go func() {
		run.emit(`{"type":"agent_start","run":"` + runID + `"}`)
		allow, err := approvals.Ask(context.Background(), AskRequest{Tool: "bash", Reason: "run " + runID})
		run.emit(fmt.Sprintf(`{"type":"approval_result","run":%q,"allow":%t,"error":%q}`, runID, allow, fmt.Sprint(err)))
		run.finish("done", "completed")
	}()
	return run, nil
}
