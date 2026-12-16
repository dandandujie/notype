package telemetry

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// SixClocks tracks end-to-end computer-use latency across six stages,
// modeled after Freefall's benchmark telemetry.
type SixClocks struct {
	ObservationMs int64 `json:"observationMs"` // Screen capture + AX tree scan
	TransportMs   int64 `json:"transportMs"`   // Serialization / network overhead
	InferenceMs   int64 `json:"inferenceMs"`   // JEV / Planner model latency
	DispatchMs    int64 `json:"dispatchMs"`    // Safety gate + input dispatch
	AppResponseMs int64 `json:"appResponseMs"` // Post-action settle
	FeedbackMs    int64 `json:"feedbackMs"`    // Overlay / UI update
	TotalMs       int64 `json:"totalMs"`
}

// RunRecord summarizes one completed or stopped user command.
type RunRecord struct {
	ID            string    `json:"id"`
	Timestamp     time.Time `json:"timestamp"`
	Prompt        string    `json:"prompt"`
	AppName       string    `json:"appName"`
	Mode          string    `json:"mode"`
	Tier          string    `json:"tier"` // "tier0-grammar", "tier1-jev", "tier2-planner"
	Status        string    `json:"status"`
	Summary       string    `json:"summary"`
	StepsExecuted int       `json:"stepsExecuted"`
	InputTokens   int       `json:"inputTokens"`
	OutputTokens  int       `json:"outputTokens"`
	EstimatedUSD  float64   `json:"estimatedUsd"`
	Clocks        SixClocks `json:"clocks"`
}

// EstimateJEVCostUSD computes TypeSafe JEV cost ($0.042 / 1M input, $0 output).
func EstimateJEVCostUSD(inputTokens int) float64 {
	return float64(inputTokens) * 0.042 / 1_000_000.0
}

// EstimateDecisionCostUSD computes Tier 1 Decision API cost:
//   - Gemini Decision 2: $0.10 / 1M input, $0 output (paid tier; AI Studio also offers a free tier)
//   - TypeSafe JEV 1.14: $0.042 / 1M input, $0 output
func EstimateDecisionCostUSD(model string, inputTokens int) float64 {
	m := strings.ToLower(model)
	if strings.Contains(m, "gemini-decision") {
		return float64(inputTokens) * 0.10 / 1_000_000.0
	}
	return EstimateJEVCostUSD(inputTokens)
}

// EstimateLightweightPlannerCostUSD approximates fast flash-tier planner cost
// (~$0.10 / 1M input, $0.40 / 1M output).
func EstimateLightweightPlannerCostUSD(inputTokens, outputTokens int) float64 {
	return (float64(inputTokens)*0.10 + float64(outputTokens)*0.40) / 1_000_000.0
}

// Ledger appends run records to a local JSONL file.
type Ledger struct {
	mu   sync.Mutex
	path string
}

func NewLedger(dir string) (*Ledger, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &Ledger{path: filepath.Join(dir, "runs.jsonl")}, nil
}

func (l *Ledger) Append(rec RunRecord) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	_, err = f.Write(append(data, '\n'))
	return err
}

func (l *Ledger) Recent(limit int) ([]RunRecord, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if limit <= 0 {
		limit = 30
	}
	f, err := os.Open(l.path)
	if err != nil {
		if os.IsNotExist(err) {
			return []RunRecord{}, nil
		}
		return nil, err
	}
	defer f.Close()

	var all []RunRecord
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var r RunRecord
		if json.Unmarshal(sc.Bytes(), &r) == nil {
			all = append(all, r)
		}
	}
	if len(all) > limit {
		all = all[len(all)-limit:]
	}
	// Return newest first.
	for i, j := 0, len(all)-1; i < j; i, j = i+1, j-1 {
		all[i], all[j] = all[j], all[i]
	}
	return all, nil
}
