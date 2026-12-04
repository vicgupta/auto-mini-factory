package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUIValidationAndHelp(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, flag := range []string{"-h", "--help"} {
		var out, stderr bytes.Buffer
		if err := run(context.Background(), []string{"ui", flag}, nil, &out, &stderr); err != nil {
			t.Fatalf("amf ui %s: %v", flag, err)
		}
		if out.Len() != 0 || !strings.Contains(stderr.String(), "--listen") {
			t.Errorf("amf ui %s: stdout=%q, stderr=%q", flag, &out, &stderr)
		}
	}

	// Extra positional arguments are a usage error.
	var stderr bytes.Buffer
	if err := run(context.Background(), []string{"ui", "extra"}, nil, io.Discard, &stderr); !errors.Is(err, errUsage) {
		t.Errorf("amf ui extra: err = %v, want errUsage", err)
	}

	// Empty --listen and invalid --memory-backend fail before binding.
	if err := run(context.Background(), []string{"ui", "--listen", "   "}, nil, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "--listen can't be empty") {
		t.Errorf("empty --listen: err = %v", err)
	}
	if err := run(context.Background(), []string{"ui", "--memory-backend", "redis"}, nil, io.Discard, io.Discard); err == nil || !strings.Contains(err.Error(), "--memory-backend") {
		t.Errorf("invalid --memory-backend: err = %v", err)
	}
}

func TestUIServerMonitorsLiveStateAndRemainsReadOnly(t *testing.T) {
	root := t.TempDir()

	// Empty directory first: verify snapshot creates no files on disk.
	cfg := Config{
		Repo:           "vic/demo",
		APIURL:         "https://api.github.com",
		PrimaryAgent:   "codex",
		SecondaryAgent: "claudecode",
		OpencodeModel:  defaultOpencodeModel,
		ReviewGate:     "on",
		ReviewCommand:  "go test ./...",
		PRSections:     true,
		AnthropicKey:   "sk-ant-secret-token-value",
	}
	memDir := filepath.Join(root, "mem")
	ui := newUIServer(root, cfg, memoryOptions{Backend: backendSQLite, Dir: memDir})
	srv := httptest.NewServer(ui.Handler())
	defer srv.Close()

	// Ensure reading state on an empty directory creates neither .amf nor amf-memory.
	resp, err := http.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	var emptyState uiState
	if err := json.NewDecoder(resp.Body).Decode(&emptyState); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if emptyState.Repo != "vic/demo" || emptyState.Lock.Active || len(emptyState.Runs) != 0 {
		t.Fatalf("unexpected initial state: %+v", emptyState)
	}
	if _, err := os.Stat(filepath.Join(root, ".amf")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf(".amf should not be created by amf ui, got err=%v", err)
	}
	if _, err := os.Stat(memDir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("memory dir should not be created by amf ui, got err=%v", err)
	}

	// Populate AGENTS.md pipeline, active lock, worktree, auto state, run events, artifacts, logs and memory.
	agentsMD := "# Instructions\n\n## amf\n\n| Stage | Agent | Model | Skill |\n|---|---|---|---|\n| plan | claudecode | claude-opus-4 | - |\n| code | codex | default | - |\n| eval | opencode | default | - |\n"
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte(agentsMD), 0o644); err != nil {
		t.Fatal(err)
	}

	lk, err := acquireLock(root, "watch")
	if err != nil {
		t.Fatal(err)
	}
	defer lk.release()

	if err := os.MkdirAll(filepath.Join(root, ".amf", "worktrees", "issue-42"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Saved amf auto state paused at a checkpoint after 1 merge.
	autoSt := &autoState{
		Version:         autoStateVersion,
		Sentence:        "Add dark mode and live dashboard",
		Repo:            "vic/demo",
		Merge:           "squash",
		Created:         time.Now().UTC(),
		CheckpointAfter: 1,
		Issues: []autoIssue{
			{Number: 41, Title: "Add palette variables", Scope: "Define CSS vars", Acceptance: []string{"vars exist"}, Status: "merged", PR: "https://github.com/vic/demo/pull/50", PRNumber: 50, Commit: "1234567890abcdef", Agent: "codex"},
			{Number: 42, Title: "Build live dashboard", Scope: "Add amf ui command", Acceptance: []string{"serves HTTP"}, Status: "pending"},
		},
	}
	if err := saveAutoState(autoStatePath(root), autoSt); err != nil {
		t.Fatal(err)
	}

	// Create a run directory with events.jsonl.
	runID := "20261204T120000Z-a1b2c3"
	runDir := filepath.Join(root, ".amf", "runs", runID)
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	eventsJSONL := strings.Join([]string{
		`{"time":"2026-12-04T12:00:00Z","level":"INFO","msg":"watching vic/demo","run_id":"` + runID + `","event":"watch.start","repo":"vic/demo"}`,
		`{"time":"2026-12-04T12:00:01Z","level":"INFO","msg":"#42: Build live dashboard","run_id":"` + runID + `","event":"issue.picked","issue":42,"title":"Build live dashboard","author":"vic","labels":["amf:ready"]}`,
		`{"time":"2026-12-04T12:00:02Z","level":"INFO","msg":"#42: worktree","run_id":"` + runID + `","event":"issue.worktree","issue":42,"path":".amf/worktrees/issue-42","branch":"amf/issue-42","base":"main"}`,
		`{"time":"2026-12-04T12:00:03Z","level":"INFO","msg":"#42: stage plan","run_id":"` + runID + `","event":"issue.stage","issue":42,"stage":"plan","agent":"claudecode","model":"claude-opus-4"}`,
		`{"time":"2026-12-04T12:00:05Z","level":"DEBUG","msg":"plan exit","run_id":"` + runID + `","event":"agent.exit","issue":42,"stage":"plan","agent":"claudecode","exit_code":0,"duration_ms":2000}`,
		`{"time":"2026-12-04T12:00:06Z","level":"INFO","msg":"#42: stage code-1","run_id":"` + runID + `","event":"issue.stage","issue":42,"stage":"code-1","agent":"codex","model":"default"}`,
		`{"time":"2026-12-04T12:00:10Z","level":"DEBUG","msg":"code exit","run_id":"` + runID + `","event":"agent.exit","issue":42,"stage":"code-1","agent":"codex","exit_code":0,"duration_ms":4000}`,
		`{"time":"2026-12-04T12:00:11Z","level":"INFO","msg":"#42: stage eval-1","run_id":"` + runID + `","event":"issue.stage","issue":42,"stage":"eval-1","agent":"opencode","model":"opencode/big-pickle"}`,
		`{"time":"2026-12-04T12:00:13Z","level":"DEBUG","msg":"eval exit","run_id":"` + runID + `","event":"agent.exit","issue":42,"stage":"eval-1","agent":"opencode","exit_code":0,"duration_ms":2000}`,
		`{"time":"2026-12-04T12:00:13Z","level":"INFO","msg":"#42: eval round 1 PASS","run_id":"` + runID + `","event":"issue.eval.verdict","issue":42,"round":1,"pass":true,"parsed":true}`,
		`{"time":"2026-12-04T12:00:14Z","level":"INFO","msg":"#42: review gate passed","run_id":"` + runID + `","event":"review.pass","issue":42,"agent":"codex","pass":true}`,
		`{"time":"2026-12-04T12:00:15Z","level":"INFO","msg":"#42: opened PR #58","run_id":"` + runID + `","event":"issue.pr","issue":42,"action":"opened","number":58,"url":"https://github.com/vic/demo/pull/58"}`,
		`{"time":"2026-12-04T12:00:15Z","level":"DEBUG","msg":"GET /repos/{repo}/issues/{n}","run_id":"` + runID + `","event":"github.call","issue":42,"ratelimit_remaining":"4988"}`,
		`{"time":"2026-12-04T12:00:15Z","level":"DEBUG","msg":"git push","run_id":"` + runID + `","event":"git.exec","issue":42}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(runDir, "events.jsonl"), []byte(eventsJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	// Pipeline artifacts under .amf/runs/issue-42/
	artDir := filepath.Join(root, ".amf", "runs", "issue-42")
	if err := os.MkdirAll(artDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artDir, "plan.md"), []byte("## Plan\n1. Add ui.go\n2. Add tests\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artDir, "eval-1.md"), []byte("All checks pass.\nVERDICT: PASS\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Agent log under .amf/logs/
	logDir := filepath.Join(root, ".amf", "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	logContent := "Starting agent run...\nUsing secret sk-ant-secret-token-value\nFinished stage.\n"
	if err := os.WriteFile(filepath.Join(logDir, "issue-42-code-1.log"), []byte(logContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// Populate SQLite repo memory.
	memKey := repoKey(cfg.APIURL, cfg.Repo, root)
	ms, err := openMemory(ui.memory, memKey)
	if err != nil {
		t.Fatal(err)
	}
	_ = ms.UpsertIssue(MemIssue{Number: 42, Title: "Build live dashboard", Body: "Serve live UI", State: "open", Labels: []string{"amf:pr-open"}, Author: "vic"})
	_ = ms.UpsertPR(MemPR{Number: 58, Title: "Fix #42: Build live dashboard", State: "open", Issue: 42, HeadBranch: "amf/issue-42"})
	_ = ms.RecordRun(MemRun{ID: runID, Issue: 42, Command: "watch", StartedAt: "2026-12-04T12:00:01Z", Outcome: "success", Agents: []string{"codex"}, PR: 58})
	_ = ms.Close()

	// 1. Check GET / serves HTML dashboard
	res, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	htmlBytes, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusOK || !strings.Contains(string(htmlBytes), "auto-mini-factory") {
		t.Fatalf("GET / status=%d, body len=%d", res.StatusCode, len(htmlBytes))
	}

	// 2. Check GET /api/state
	res, err = http.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	var st uiState
	if err := json.NewDecoder(res.Body).Decode(&st); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	if !st.Lock.Active || st.Lock.Command != "watch" {
		t.Errorf("lock = %+v, want active watch lock", st.Lock)
	}
	if len(st.Worktrees) != 1 || st.Worktrees[0].Issue != 42 {
		t.Errorf("worktrees = %+v, want issue-42", st.Worktrees)
	}
	if !st.Pipeline.Declared || len(st.Pipeline.Stages) != 3 {
		t.Errorf("pipeline = %+v, want 3 declared stages", st.Pipeline)
	}
	if st.Auto == nil || !st.Auto.CheckpointDue || st.Auto.MergedCount != 1 || st.Auto.RemainingCount != 1 {
		t.Errorf("auto = %+v, want checkpoint due with 1 merged, 1 remaining", st.Auto)
	}
	if len(st.Runs) != 1 || !st.Runs[0].Active || st.Runs[0].Command != "watch" || st.Runs[0].CurrentIssue != 42 {
		t.Errorf("runs = %+v", st.Runs)
	}
	if st.Runs[0].Summary.GitHubCalls != 1 || st.Runs[0].Summary.GitCalls != 1 || st.Runs[0].Summary.RateLimitLowest == nil || *st.Runs[0].Summary.RateLimitLowest != 4988 {
		t.Errorf("run summary = %+v", st.Runs[0].Summary)
	}
	if st.Memory.IssueCount != 1 || st.Memory.PRCount != 1 || st.Memory.RunCount != 1 {
		t.Errorf("memory = %+v", st.Memory)
	}

	// 3. Check GET /api/runs?id=<runID>
	res, err = http.Get(srv.URL + "/api/runs?id=" + runID)
	if err != nil {
		t.Fatal(err)
	}
	var runDetail struct {
		Run    uiRun     `json:"run"`
		Events []uiEvent `json:"events"`
	}
	if err := json.NewDecoder(res.Body).Decode(&runDetail); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if len(runDetail.Events) != 14 {
		t.Errorf("run detail events = %d, want 14", len(runDetail.Events))
	}

	// 4. Check GET /api/issues?number=42
	res, err = http.Get(srv.URL + "/api/issues?number=42")
	if err != nil {
		t.Fatal(err)
	}
	var issDetail uiIssueDetail
	if err := json.NewDecoder(res.Body).Decode(&issDetail); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if !strings.Contains(issDetail.Plan, "Add ui.go") || len(issDetail.Evals) != 1 || !strings.Contains(issDetail.Evals[0].Content, "VERDICT: PASS") {
		t.Errorf("issue detail artifacts = %+v", issDetail)
	}
	if len(issDetail.PullRequests) != 1 || issDetail.PullRequests[0].Number != 58 || len(issDetail.Runs) != 1 {
		t.Errorf("issue detail memory records = %+v", issDetail)
	}

	// 5. Check GET /api/logs with incremental offset and redaction
	res, err = http.Get(srv.URL + "/api/logs?file=issue-42-code-1.log&offset=0")
	if err != nil {
		t.Fatal(err)
	}
	var logResp struct {
		File       string `json:"file"`
		Size       int64  `json:"size"`
		NextOffset int64  `json:"next_offset"`
		Content    string `json:"content"`
	}
	if err := json.NewDecoder(res.Body).Decode(&logResp); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if strings.Contains(logResp.Content, "sk-ant-secret-token-value") || !strings.Contains(logResp.Content, "[REDACTED:") {
		t.Errorf("log output was not redacted: %q", logResp.Content)
	}
	if logResp.NextOffset != int64(len(logContent)) {
		t.Errorf("next_offset = %d, want %d", logResp.NextOffset, len(logContent))
	}

	// 6. Security checks: non-GET methods and path traversal are rejected.
	postRes, err := http.Post(srv.URL+"/api/state", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	postRes.Body.Close()
	if postRes.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST status = %d, want 405", postRes.StatusCode)
	}

	for _, badURL := range []string{
		"/api/logs?file=../AGENTS.md",
		"/api/logs?file=../../etc/passwd",
		"/api/logs?file=not-a-log.txt",
		"/api/runs?id=../logs",
		"/api/runs?id=issue-42",
		"/api/issues?number=0",
	} {
		r, err := http.Get(srv.URL + badURL)
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusBadRequest {
			t.Errorf("GET %s status = %d, want 400", badURL, r.StatusCode)
		}
	}
}

func TestUICommandServesAndStopsOnContextCancel(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pr, pw := io.Pipe()
	var stderr bytes.Buffer
	done := make(chan error, 1)
	go func() {
		defer pw.Close()
		done <- run(ctx, []string{"ui", "--dir", root, "--listen", "127.0.0.1:0", "-q"}, nil, pw, &stderr)
	}()

	sc := bufio.NewScanner(pr)
	if !sc.Scan() {
		t.Fatalf("amf ui printed no URL; err=%v, stderr=%s", <-done, &stderr)
	}
	url := strings.TrimSpace(sc.Text())
	if !strings.HasPrefix(url, "http://127.0.0.1:") {
		t.Fatalf("unexpected url %q", url)
	}

	// Query SSE stream (/api/stream) for the initial event: state payload.
	reqCtx, reqCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer reqCancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, url+"/api/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	streamScanner := bufio.NewScanner(resp.Body)
	var eventLine, dataLine string
	for streamScanner.Scan() {
		line := streamScanner.Text()
		if strings.HasPrefix(line, "event: ") {
			eventLine = line
		} else if strings.HasPrefix(line, "data: ") {
			dataLine = line
			break
		}
	}
	resp.Body.Close()
	if eventLine != "event: state" || !strings.Contains(dataLine, `"root":`) {
		t.Errorf("unexpected SSE output: event=%q, data=%q", eventLine, dataLine)
	}

	cancel()
	if err := <-done; err != nil {
		t.Errorf("amf ui exit err = %v, want nil", err)
	}
	if stderr.Len() != 0 {
		t.Errorf("amf ui -q printed to stderr: %q", &stderr)
	}
}
