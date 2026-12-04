package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/fnv"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

//go:embed ui_index.html
var uiIndexHTML []byte

const defaultUIListen = "127.0.0.1:8080"

const uiHelp = `Usage:
  amf ui [flags]

Starts a local read-only web server for live monitoring of active and past
amf runs, agent logs, pipeline artifacts, amf auto plans and repo memory.
Prints the server URL to stdout and serves until interrupted (Ctrl-C).

The dashboard streams live updates from <checkout>/.amf/ and the repo's
memory store without contacting GitHub, changing files or taking the repo
lock:
  - active runner status (.amf/watch.lock) and worktrees (.amf/worktrees/)
  - run summaries and structured event streams (.amf/runs/<run_id>/)
  - pipeline plans and evaluation rounds (.amf/runs/issue-<N>/)
  - live redacted agent logs (.amf/logs/)
  - saved amf auto progress and checkpoints (.amf/auto/state.json)
  - issues, pull requests and runs from repo memory (amf-memory/)

--listen sets the TCP address to bind (default 127.0.0.1:8080; use
127.0.0.1:0 to pick a free port). --memory-backend and --memory-dir select
the repo memory store to read, as for amf run and amf memory.
`

type uiFlags struct {
	listen *string
	memory *memoryOptions
}

func addUIFlags(fs *flag.FlagSet) uiFlags {
	return uiFlags{
		listen: fs.String("listen", defaultUIListen, "HTTP listen address"),
		memory: addMemoryFlags(fs),
	}
}

func cmdUI(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newCommandFlags("ui", stderr)
	f := addUIFlags(fs)
	pos, err := parseArgs(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return errUsage
	}
	if len(pos) != 0 {
		fmt.Fprintln(stderr, "usage: amf ui [--listen addr] [--memory-backend backend] [--memory-dir dir]")
		return errUsage
	}
	addr := strings.TrimSpace(*f.listen)
	if addr == "" {
		return errors.New("--listen can't be empty")
	}
	if err := f.memory.check(); err != nil {
		return err
	}

	root, cfg, err := resolveUIRoot(ctx)
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	defer ln.Close()

	url := uiListenerURL(ln.Addr().String())
	if _, err := fmt.Fprintln(stdout, url); err != nil {
		return err
	}
	progress(ctx, stderr, "amf: live monitor at %s (Ctrl-C to stop)\n", url)

	ui := newUIServer(root, cfg, *f.memory)
	srv := &http.Server{
		Handler:           ui.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ln)
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		<-errCh
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

func uiListenerURL(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "http://" + addr
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// resolveUIRoot locates the checkout or directory to monitor without cloning
// a repository or requiring a GitHub token.
func resolveUIRoot(ctx context.Context) (string, Config, error) {
	cfg, cfgErr := loadConfig(envPaths(ctx)...)
	if cfgErr != nil && cfg.APIURL == "" {
		// A malformed .env or disallowed repo settings key has an empty APIURL.
		return "", Config{}, cfgErr
	}
	var root string
	if paths.CloneDir != "" {
		root = paths.CloneDir
	} else if top, err := git(ctx, ".", "rev-parse", "--show-toplevel"); err == nil {
		root = top
	} else if cfg.Repo != "" && validRepo(cfg.Repo) == nil {
		if dir, err := cloneDirFor(cfg.Repo); err == nil {
			if st, err := os.Stat(dir); err == nil && st.IsDir() {
				root = dir
			}
		}
	}
	if root == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", Config{}, err
		}
		root = wd
	}
	if cfg.Repo == "" || validRepo(cfg.Repo) != nil {
		if origin, err := git(ctx, root, "remote", "get-url", "origin"); err == nil {
			if r := repoFromRemote(origin); r != "" {
				cfg.Repo = r
			}
		}
	}
	return root, cfg, nil
}

type uiServer struct {
	root   string
	cfg    Config
	memory memoryOptions
	red    *redactor
}

func newUIServer(root string, cfg Config, mo memoryOptions) *uiServer {
	if cfg.APIURL == "" {
		cfg.APIURL = "https://api.github.com"
	}
	if cfg.PrimaryAgent == "" {
		cfg.PrimaryAgent = defaultPrimaryAgent
	}
	if cfg.SecondaryAgent == "" {
		cfg.SecondaryAgent = defaultSecondaryAgent
	}
	if cfg.OpencodeModel == "" {
		cfg.OpencodeModel = defaultOpencodeModel
	}
	return &uiServer{
		root:   root,
		cfg:    cfg,
		memory: mo,
		red:    configRedactor(cfg),
	}
}

func (u *uiServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", u.handleIndex)
	mux.HandleFunc("/api/state", u.handleState)
	mux.HandleFunc("/api/runs", u.handleRunDetail)
	mux.HandleFunc("/api/issues", u.handleIssueDetail)
	mux.HandleFunc("/api/logs", u.handleLogContent)
	mux.HandleFunc("/api/stream", u.handleStream)
	return mux
}

func (u *uiServer) requireReadMethod(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed: amf ui is read-only", http.StatusMethodNotAllowed)
		return false
	}
	return true
}

func (u *uiServer) handleIndex(w http.ResponseWriter, r *http.Request) {
	if !u.requireReadMethod(w, r) {
		return
	}
	if r.URL.Path != "/" && r.URL.Path != "/index.html" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(uiIndexHTML)
}

func (u *uiServer) handleState(w http.ResponseWriter, r *http.Request) {
	if !u.requireReadMethod(w, r) {
		return
	}
	writeUIJSON(w, u.snapshot(r.Context()))
}

func (u *uiServer) handleRunDetail(w http.ResponseWriter, r *http.Request) {
	if !u.requireReadMethod(w, r) {
		return
	}
	runID := strings.TrimSpace(r.URL.Query().Get("id"))
	if !isSafeSingleSegment(runID) || strings.HasPrefix(runID, "issue-") {
		http.Error(w, "invalid run id", http.StatusBadRequest)
		return
	}
	runDir := filepath.Join(u.root, ".amf", "runs", runID)
	if st, err := os.Stat(runDir); err != nil || !st.IsDir() {
		http.Error(w, "run not found", http.StatusNotFound)
		return
	}
	run, events := u.loadRunDir(runID, runDir, false)
	writeUIJSON(w, struct {
		Run    uiRun     `json:"run"`
		Events []uiEvent `json:"events"`
	}{Run: run, Events: events})
}

func (u *uiServer) handleIssueDetail(w http.ResponseWriter, r *http.Request) {
	if !u.requireReadMethod(w, r) {
		return
	}
	n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(r.URL.Query().Get("number")), "#"))
	if err != nil || n <= 0 {
		http.Error(w, "invalid issue number", http.StatusBadRequest)
		return
	}
	writeUIJSON(w, u.issueDetail(n))
}

func (u *uiServer) handleLogContent(w http.ResponseWriter, r *http.Request) {
	if !u.requireReadMethod(w, r) {
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("file"))
	if !isSafeLogFileName(name) {
		http.Error(w, "invalid log file name", http.StatusBadRequest)
		return
	}
	path := filepath.Join(u.root, ".amf", "logs", name)
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		http.Error(w, "log file not found", http.StatusNotFound)
		return
	}
	size := st.Size()
	offset, _ := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if offset < 0 || offset > size {
		offset = 0
	}
	const maxChunk = 256 << 10
	truncated := false
	if offset == 0 && size > maxChunk {
		offset = size - maxChunk
		truncated = true
	}
	f, err := os.Open(path)
	if err != nil {
		http.Error(w, "could not read log file", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			offset = 0
		}
	}
	data, _ := io.ReadAll(io.LimitReader(f, maxChunk))
	nextOffset := offset + int64(len(data))
	writeUIJSON(w, struct {
		File       string `json:"file"`
		Size       int64  `json:"size"`
		Offset     int64  `json:"offset"`
		NextOffset int64  `json:"next_offset"`
		UpdatedAt  string `json:"updated_at"`
		Content    string `json:"content"`
		Truncated  bool   `json:"truncated"`
	}{
		File:       name,
		Size:       size,
		Offset:     offset,
		NextOffset: nextOffset,
		UpdatedAt:  st.ModTime().UTC().Format(time.RFC3339),
		Content:    u.red.Redact(string(data)),
		Truncated:  truncated,
	})
}

func (u *uiServer) handleStream(w http.ResponseWriter, r *http.Request) {
	if !u.requireReadMethod(w, r) {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("Connection", "keep-alive")

	sendState := func() {
		b, err := json.Marshal(u.snapshot(r.Context()))
		if err != nil {
			return
		}
		fmt.Fprintf(w, "event: state\ndata: %s\n\n", b)
		flusher.Flush()
	}

	lastFP := u.fingerprint()
	sendState()

	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	ticks := 0
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			ticks++
			fp := u.fingerprint()
			if fp != lastFP || ticks%10 == 0 {
				lastFP = fp
				sendState()
			}
		}
	}
}

func writeUIJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	enc := json.NewEncoder(w)
	_ = enc.Encode(v)
}

func isSafeSingleSegment(s string) bool {
	return s != "" && s != "." && s != ".." &&
		filepath.Base(s) == s &&
		!strings.ContainsAny(s, `/\`) &&
		!strings.Contains(s, "..")
}

func isSafeLogFileName(s string) bool {
	return isSafeSingleSegment(s) && (strings.HasSuffix(s, ".log") || strings.HasSuffix(s, ".partial.md"))
}

// fingerprint hashes the names, sizes and modification times of the files
// under .amf/ and amf-memory/ so /api/stream pushes immediately on any change.
func (u *uiServer) fingerprint() uint64 {
	h := fnv.New64a()
	addStat := func(p string) {
		if st, err := os.Stat(p); err == nil {
			fmt.Fprintf(h, "%s:%d:%d;", p, st.Size(), st.ModTime().UnixNano())
		}
	}
	amfDir := filepath.Join(u.root, ".amf")
	addStat(filepath.Join(amfDir, "watch.lock"))
	addStat(filepath.Join(amfDir, "auto", "state.json"))
	addStat(filepath.Join(u.root, "AGENTS.md"))
	for _, sub := range []string{"logs", "worktrees", "runs"} {
		dir := filepath.Join(amfDir, sub)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			p := filepath.Join(dir, e.Name())
			addStat(p)
			if sub == "runs" && e.IsDir() {
				addStat(filepath.Join(p, "events.jsonl"))
				addStat(filepath.Join(p, "summary.json"))
				addStat(filepath.Join(p, "plan.md"))
			}
		}
	}
	if base, err := u.memory.baseDir(); err == nil {
		key := repoKey(u.cfg.APIURL, u.cfg.Repo, u.root)
		memDir := keyPath(base, key)
		addStat(memDir)
		addStat(filepath.Join(memDir, "memory.db"))
		addStat(filepath.Join(memDir, "memory.db-wal"))
		addStat(filepath.Join(memDir, "index.json"))
		addStat(filepath.Join(memDir, "runs.jsonl"))
	}
	return h.Sum64()
}

type uiState struct {
	Version   string          `json:"version"`
	Now       string          `json:"now"`
	Repo      string          `json:"repo"`
	RepoURL   string          `json:"repo_url,omitempty"`
	Root      string          `json:"root"`
	Branch    string          `json:"branch,omitempty"`
	Lock      uiLockStatus    `json:"lock"`
	Worktrees []uiWorktree    `json:"worktrees"`
	Pipeline  uiPipelineInfo  `json:"pipeline"`
	Auto      *uiAutoStatus   `json:"auto"`
	Runs      []uiRun         `json:"runs"`
	Issues    []uiIssue       `json:"issues"`
	Logs      []uiLogFile     `json:"logs"`
	Memory    uiMemorySummary `json:"memory"`
}

type uiLockStatus struct {
	Held       bool   `json:"held"`
	Stale      bool   `json:"stale"`
	Active     bool   `json:"active"`
	PID        int    `json:"pid,omitempty"`
	Host       string `json:"host,omitempty"`
	Started    string `json:"started,omitempty"`
	Command    string `json:"command,omitempty"`
	ElapsedSec int64  `json:"elapsed_sec,omitempty"`
}

type uiWorktree struct {
	Name      string `json:"name"`
	Issue     int    `json:"issue,omitempty"`
	Path      string `json:"path"`
	UpdatedAt string `json:"updated_at"`
}

type uiPipelineStage struct {
	Name  string `json:"name"`
	Agent string `json:"agent"`
	Model string `json:"model"`
	Skill string `json:"skill,omitempty"`
}

type uiPipelineInfo struct {
	Declared       bool              `json:"declared"`
	Stages         []uiPipelineStage `json:"stages"`
	PrimaryAgent   string            `json:"primary_agent"`
	SecondaryAgent string            `json:"secondary_agent"`
	OpencodeModel  string            `json:"opencode_model"`
	ReviewGate     bool              `json:"review_gate"`
	ReviewCommand  string            `json:"review_command,omitempty"`
	PRSections     bool              `json:"pr_sections"`
	Error          string            `json:"error,omitempty"`
}

type uiAutoStatus struct {
	Sentence        string      `json:"sentence"`
	Repo            string      `json:"repo"`
	Merge           string      `json:"merge"`
	Created         string      `json:"created"`
	Approved        bool        `json:"approved"`
	NoCheckpoint    bool        `json:"no_checkpoint"`
	CheckpointAfter int         `json:"checkpoint_after"`
	WaitForChecks   bool        `json:"wait_for_checks"`
	CheckpointDue   bool        `json:"checkpoint_due"`
	MergedCount     int         `json:"merged_count"`
	RemainingCount  int         `json:"remaining_count"`
	Issues          []autoIssue `json:"issues"`
	Error           string      `json:"error,omitempty"`
}

type uiStageExec struct {
	Stage      string `json:"stage"`
	Agent      string `json:"agent,omitempty"`
	Model      string `json:"model,omitempty"`
	Status     string `json:"status"`
	DurationMS int64  `json:"duration_ms,omitempty"`
	Round      int    `json:"round,omitempty"`
	Verdict    string `json:"verdict,omitempty"`
}

type uiRunIssue struct {
	Number    int           `json:"number"`
	Title     string        `json:"title,omitempty"`
	Author    string        `json:"author,omitempty"`
	Labels    []string      `json:"labels,omitempty"`
	Status    string        `json:"status"`
	Stage     string        `json:"stage,omitempty"`
	Agent     string        `json:"agent,omitempty"`
	Model     string        `json:"model,omitempty"`
	PR        int           `json:"pr,omitempty"`
	PRURL     string        `json:"pr_url,omitempty"`
	Commit    string        `json:"commit,omitempty"`
	Error     string        `json:"error,omitempty"`
	StartedAt string        `json:"started_at,omitempty"`
	UpdatedAt string        `json:"updated_at,omitempty"`
	Stages    []uiStageExec `json:"stages"`
}

type uiEvent struct {
	Index int            `json:"index"`
	Time  string         `json:"time"`
	Level string         `json:"level"`
	Event string         `json:"event"`
	Issue int            `json:"issue,omitempty"`
	Msg   string         `json:"msg"`
	Attrs map[string]any `json:"attrs,omitempty"`
}

type uiRun struct {
	RunID        string       `json:"run_id"`
	Command      string       `json:"command"`
	StartedAt    string       `json:"started_at"`
	UpdatedAt    string       `json:"updated_at"`
	Active       bool         `json:"active"`
	Final        bool         `json:"final"`
	CurrentIssue int          `json:"current_issue,omitempty"`
	CurrentStage string       `json:"current_stage,omitempty"`
	CurrentAgent string       `json:"current_agent,omitempty"`
	CurrentModel string       `json:"current_model,omitempty"`
	Summary      runSummary   `json:"summary"`
	Issues       []uiRunIssue `json:"issues"`
	EventCount   int          `json:"event_count"`
	RecentEvents []uiEvent    `json:"recent_events"`
}

type uiIssue struct {
	Number      int      `json:"number"`
	Title       string   `json:"title"`
	Body        string   `json:"body,omitempty"`
	State       string   `json:"state"`
	AMFStatus   string   `json:"amf_status"`
	Labels      []string `json:"labels,omitempty"`
	Author      string   `json:"author,omitempty"`
	URL         string   `json:"url,omitempty"`
	PRNumber    int      `json:"pr_number,omitempty"`
	PRURL       string   `json:"pr_url,omitempty"`
	PRState     string   `json:"pr_state,omitempty"`
	PRMerged    bool     `json:"pr_merged,omitempty"`
	LastRunID   string   `json:"last_run_id,omitempty"`
	LastOutcome string   `json:"last_outcome,omitempty"`
	LastAgent   string   `json:"last_agent,omitempty"`
	LastError   string   `json:"last_error,omitempty"`
	UpdatedAt   string   `json:"updated_at,omitempty"`
	HasPlan     bool     `json:"has_plan,omitempty"`
	EvalCount   int      `json:"eval_count,omitempty"`
	LogFiles    []string `json:"log_files,omitempty"`
}

type uiLogFile struct {
	Name      string `json:"name"`
	Issue     int    `json:"issue,omitempty"`
	Stage     string `json:"stage,omitempty"`
	Size      int64  `json:"size"`
	UpdatedAt string `json:"updated_at"`
	Active    bool   `json:"active"`
}

type uiMemorySummary struct {
	Backend    string `json:"backend"`
	Dir        string `json:"dir"`
	Key        string `json:"key"`
	SyncCursor string `json:"sync_cursor,omitempty"`
	IssueCount int    `json:"issue_count"`
	PRCount    int    `json:"pr_count"`
	RunCount   int    `json:"run_count"`
}

type uiEvalArtifact struct {
	Round   int    `json:"round"`
	Name    string `json:"name"`
	Content string `json:"content"`
}

type uiIssueDetail struct {
	Number       int              `json:"number"`
	Issue        uiIssue          `json:"issue"`
	PullRequests []MemPR          `json:"pull_requests"`
	Runs         []MemRun         `json:"runs"`
	Plan         string           `json:"plan,omitempty"`
	Evals        []uiEvalArtifact `json:"evals"`
	Logs         []uiLogFile      `json:"logs"`
}

func (u *uiServer) snapshot(ctx context.Context) uiState {
	st := uiState{
		Version:   buildVersion(),
		Now:       time.Now().UTC().Format(time.RFC3339),
		Repo:      u.cfg.Repo,
		Root:      u.root,
		Worktrees: []uiWorktree{},
		Runs:      []uiRun{},
		Issues:    []uiIssue{},
		Logs:      []uiLogFile{},
	}
	if u.cfg.Repo != "" && validRepo(u.cfg.Repo) == nil {
		st.RepoURL = "https://" + authHost(u.cfg.APIURL) + "/" + u.cfg.Repo
	}
	if branch, err := git(ctx, u.root, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
		st.Branch = strings.TrimSpace(branch)
	}

	st.Lock = u.readLockStatus()
	st.Worktrees = u.readWorktrees()
	st.Pipeline = u.readPipelineInfo()
	st.Auto = u.readAutoStatus()
	st.Runs = u.readRuns(st.Lock.Active)
	st.Logs = u.readLogs(st.Lock.Active)

	memKey := repoKey(u.cfg.APIURL, u.cfg.Repo, u.root)
	baseDir, _ := u.memory.baseDir()
	st.Memory = uiMemorySummary{
		Backend: u.memory.Backend,
		Dir:     baseDir,
		Key:     memKey,
	}
	memSnap, _ := readMemorySnapshot(u.memory, memKey)
	if memSnap != nil {
		st.Memory.SyncCursor = memSnap.Cursor
		st.Memory.IssueCount = len(memSnap.Issues)
		st.Memory.PRCount = len(memSnap.PRs)
		st.Memory.RunCount = len(memSnap.Runs)
	}

	st.Issues = u.mergeIssues(st.Runs, st.Auto, st.Logs, memSnap)
	return st
}

func (u *uiServer) readLockStatus() uiLockStatus {
	host, _ := os.Hostname()
	held, info, stale := readLock(lockPath(u.root), host)
	if !held {
		return uiLockStatus{}
	}
	out := uiLockStatus{
		Held:    true,
		Stale:   stale,
		Active:  !stale,
		PID:     info.PID,
		Host:    info.Host,
		Command: info.Command,
	}
	if !info.Started.IsZero() {
		out.Started = info.Started.UTC().Format(time.RFC3339)
		out.ElapsedSec = max(0, int64(time.Since(info.Started).Seconds()))
	}
	return out
}

func (u *uiServer) readWorktrees() []uiWorktree {
	dir := filepath.Join(u.root, ".amf", "worktrees")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []uiWorktree{}
	}
	out := make([]uiWorktree, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		wt := uiWorktree{
			Name: e.Name(),
			Path: filepath.Join(dir, e.Name()),
		}
		if s, ok := strings.CutPrefix(e.Name(), "issue-"); ok {
			if n, err := strconv.Atoi(s); err == nil && n > 0 {
				wt.Issue = n
			}
		}
		if info, err := e.Info(); err == nil {
			wt.UpdatedAt = info.ModTime().UTC().Format(time.RFC3339)
		}
		out = append(out, wt)
	}
	return out
}

func (u *uiServer) readPipelineInfo() uiPipelineInfo {
	primary, secondary, _ := u.cfg.agents()
	if primary == "" {
		primary = defaultPrimaryAgent
	}
	if secondary == "" {
		secondary = defaultSecondaryAgent
	}
	reviewGate, _ := parseReviewGate(u.cfg.ReviewGate)
	info := uiPipelineInfo{
		Stages:         []uiPipelineStage{},
		PrimaryAgent:   primary,
		SecondaryAgent: secondary,
		OpencodeModel:  u.cfg.OpencodeModel,
		ReviewGate:     reviewGate,
		ReviewCommand:  u.cfg.ReviewCommand,
		PRSections:     u.cfg.PRSections,
	}
	data, err := os.ReadFile(filepath.Join(u.root, "AGENTS.md"))
	if err != nil {
		return info
	}
	p, err := parsePipeline(string(data))
	if err != nil {
		info.Error = err.Error()
		return info
	}
	if p == nil {
		return info
	}
	info.Declared = true
	r := &Runner{OpencodeModel: u.cfg.OpencodeModel}
	for _, s := range p.stages() {
		model := s.model()
		if m := r.agentModel(s.Agent, s.Model); m != s.Model {
			model = m + " (OPENCODE_MODEL)"
		}
		info.Stages = append(info.Stages, uiPipelineStage{
			Name:  s.Name,
			Agent: s.Agent,
			Model: model,
			Skill: s.Skill,
		})
	}
	return info
}

func (u *uiServer) readAutoStatus() *uiAutoStatus {
	path := autoStatePath(u.root)
	st, err := loadAutoState(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return &uiAutoStatus{Error: err.Error()}
	}
	issues := st.Issues
	if issues == nil {
		issues = []autoIssue{}
	}
	return &uiAutoStatus{
		Sentence:        st.Sentence,
		Repo:            st.Repo,
		Merge:           st.Merge,
		Created:         st.Created.UTC().Format(time.RFC3339),
		Approved:        st.Approved,
		NoCheckpoint:    st.NoCheckpoint,
		CheckpointAfter: max(1, st.CheckpointAfter),
		WaitForChecks:   st.WaitForChecks,
		CheckpointDue:   st.checkpointDue(),
		MergedCount:     st.merged(),
		RemainingCount:  len(st.remaining()),
		Issues:          issues,
	}
}

func (u *uiServer) readRuns(lockActive bool) []uiRun {
	dir := filepath.Join(u.root, ".amf", "runs")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []uiRun{}
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), "issue-") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		_, err1 := os.Stat(filepath.Join(p, "events.jsonl"))
		_, err2 := os.Stat(filepath.Join(p, "summary.json"))
		if err1 == nil || err2 == nil {
			names = append(names, e.Name())
		}
	}
	slices.SortFunc(names, func(a, b string) int { return cmp.Compare(b, a) })
	out := make([]uiRun, 0, len(names))
	for i, name := range names {
		run, _ := u.loadRunDir(name, filepath.Join(dir, name), i == 0 && lockActive)
		out = append(out, run)
	}
	return out
}

func (u *uiServer) loadRunDir(runID, dir string, isActiveLock bool) (uiRun, []uiEvent) {
	run := uiRun{
		RunID:        runID,
		Command:      "run",
		Issues:       []uiRunIssue{},
		RecentEvents: []uiEvent{},
	}
	run.Summary.RunID = runID
	run.Summary.AgentMS = map[string]int64{}

	var events []uiEvent
	issueMap := map[int]*uiRunIssue{}
	var issueOrder []int
	skippedSet := map[int]bool{}

	getIssue := func(n int) *uiRunIssue {
		if n <= 0 {
			return nil
		}
		if is, ok := issueMap[n]; ok {
			return is
		}
		is := &uiRunIssue{
			Number: n,
			Status: "in-progress",
			Stages: []uiStageExec{},
		}
		issueMap[n] = is
		issueOrder = append(issueOrder, n)
		return is
	}

	upsertStage := func(is *uiRunIssue, name, agent, model, status string) *uiStageExec {
		if is == nil || name == "" {
			return nil
		}
		for i := range is.Stages {
			if is.Stages[i].Stage == name {
				if agent != "" {
					is.Stages[i].Agent = agent
				}
				if model != "" {
					is.Stages[i].Model = model
				}
				if status != "" {
					is.Stages[i].Status = status
				}
				return &is.Stages[i]
			}
		}
		is.Stages = append(is.Stages, uiStageExec{
			Stage:  name,
			Agent:  agent,
			Model:  model,
			Status: cmp.Or(status, "running"),
		})
		return &is.Stages[len(is.Stages)-1]
	}

	evPath := filepath.Join(dir, "events.jsonl")
	if data, err := os.ReadFile(evPath); err == nil {
		sc := bufio.NewScanner(bytes.NewReader(data))
		sc.Buffer(make([]byte, 256<<10), 16<<20)
		idx := 0
		for sc.Scan() {
			line := bytes.TrimSpace(sc.Bytes())
			if len(line) == 0 {
				continue
			}
			var raw map[string]any
			if err := json.Unmarshal(line, &raw); err != nil {
				continue
			}
			idx++
			ev := uiEvent{
				Index: idx,
				Time:  anyString(raw["time"]),
				Level: anyString(raw["level"]),
				Event: anyString(raw["event"]),
				Issue: anyInt(raw["issue"]),
				Msg:   anyString(raw["msg"]),
				Attrs: map[string]any{},
			}
			for k, v := range raw {
				switch k {
				case "time", "level", "event", "issue", "msg", "run_id":
				default:
					ev.Attrs[k] = v
				}
			}
			if len(ev.Attrs) == 0 {
				ev.Attrs = nil
			}
			if run.StartedAt == "" && ev.Time != "" {
				run.StartedAt = ev.Time
			}
			if ev.Time != "" {
				run.UpdatedAt = ev.Time
			}
			if ev.Level == "WARN" || ev.Level == "ERROR" {
				run.Summary.Errors++
			}

			switch {
			case strings.HasPrefix(ev.Event, "watch."):
				run.Command = "watch"
			case strings.HasPrefix(ev.Event, "auto."):
				run.Command = "auto"
			}

			is := getIssue(ev.Issue)
			if is != nil && ev.Time != "" {
				if is.StartedAt == "" {
					is.StartedAt = ev.Time
				}
				is.UpdatedAt = ev.Time
			}

			switch ev.Event {
			case "issue.picked":
				if is != nil {
					is.Title = cmp.Or(anyString(raw["title"]), is.Title)
					is.Author = cmp.Or(anyString(raw["author"]), is.Author)
					is.Labels = anyStringSlice(raw["labels"])
					is.Status = "in-progress"
					is.Stage = "claimed"
					run.CurrentIssue = is.Number
					run.CurrentStage = "claimed"
				}
			case "issue.status":
				if is != nil {
					if to := anyString(raw["to"]); to != "" && to != "none" {
						is.Status = strings.TrimPrefix(to, "amf:")
					}
				}
			case "issue.worktree":
				if is != nil {
					is.Stage = "worktree"
					run.CurrentStage = "worktree"
				}
			case "issue.agent":
				if is != nil {
					ag, md := anyString(raw["agent"]), anyString(raw["model"])
					is.Agent, is.Model, is.Stage = ag, md, "agent run"
					run.CurrentIssue, run.CurrentStage, run.CurrentAgent, run.CurrentModel = is.Number, "agent run", ag, md
					upsertStage(is, "agent run", ag, md, "running")
				}
			case "issue.stage":
				if is != nil {
					stg, ag, md := anyString(raw["stage"]), anyString(raw["agent"]), anyString(raw["model"])
					is.Stage, is.Agent, is.Model = stg, ag, md
					run.CurrentIssue, run.CurrentStage, run.CurrentAgent, run.CurrentModel = is.Number, stg, ag, md
					upsertStage(is, stg, ag, md, "running")
				}
			case "agent.start":
				if is != nil {
					stg, ag, md := anyString(raw["stage"]), anyString(raw["agent"]), anyString(raw["model"])
					upsertStage(is, stg, ag, md, "running")
				}
			case "agent.exit":
				stg := anyString(raw["stage"])
				dur := int64(anyInt(raw["duration_ms"]))
				if dur > 0 && stg != "" {
					run.Summary.AgentMS[roundSuffix.ReplaceAllString(stg, "")] += dur
				}
				if is != nil && stg != "" {
					status := "passed"
					if anyInt(raw["exit_code"]) != 0 || anyBool(raw["timed_out"]) || anyString(raw["error"]) != "" {
						status = "failed"
					}
					if se := upsertStage(is, stg, anyString(raw["agent"]), "", status); se != nil {
						se.DurationMS = dur
					}
				}
			case "issue.plan.blocked":
				if is != nil {
					upsertStage(is, "plan", "", "", "blocked")
				}
			case "issue.eval.verdict":
				if is != nil {
					rnd := anyInt(raw["round"])
					pass := anyBool(raw["pass"])
					stg := fmt.Sprintf("eval-%d", max(1, rnd))
					status, verdict := "failed", "FAIL"
					if pass {
						status, verdict = "passed", "PASS"
					}
					if se := upsertStage(is, stg, "", "", status); se != nil {
						se.Round = rnd
						se.Verdict = verdict
					}
				}
			case "review.pass":
				if is != nil {
					if se := upsertStage(is, "review", anyString(raw["agent"]), "", "passed"); se != nil {
						se.Verdict = "PASS"
					}
				}
			case "review.block":
				if is != nil {
					if se := upsertStage(is, "review", anyString(raw["agent"]), "", "blocked"); se != nil {
						se.Verdict = "BLOCK"
					}
				}
			case "issue.push":
				if is != nil {
					is.Stage = "push"
					run.CurrentStage = "push"
				}
			case "issue.pr":
				if is != nil {
					is.PR = cmp.Or(anyInt(raw["number"]), is.PR)
					is.PRURL = cmp.Or(anyString(raw["url"]), is.PRURL)
					is.Stage = "pr"
					if is.Status == "in-progress" {
						is.Status = "pr-open"
					}
					run.CurrentStage = "pr"
				}
			case "issue.merge":
				if is != nil {
					act := anyString(raw["action"])
					switch act {
					case "merging":
						is.Stage = "merging"
						run.CurrentStage = "merging"
					case "merged":
						is.Commit = cmp.Or(anyString(raw["commit"]), is.Commit)
						is.Status = "done"
						is.Stage = "merged"
					}
				}
			case "issue.done":
				run.Summary.Issues.Done++
				if is != nil {
					if pr := anyInt(raw["pr"]); pr > 0 && is.PR == 0 {
						is.PR = pr
					}
					if is.Status == "in-progress" {
						is.Status = "pr-open"
					}
					is.Stage = "done"
					if run.CurrentIssue == is.Number {
						run.CurrentIssue, run.CurrentStage, run.CurrentAgent, run.CurrentModel = 0, "", "", ""
					}
				}
			case "issue.failed":
				run.Summary.Issues.Failed++
				if is != nil {
					is.Status = "failed"
					is.Stage = "failed"
					is.Error = cmp.Or(anyString(raw["error"]), ev.Msg)
					for i := range is.Stages {
						if is.Stages[i].Status == "running" {
							is.Stages[i].Status = "failed"
						}
					}
					if run.CurrentIssue == is.Number {
						run.CurrentIssue, run.CurrentStage, run.CurrentAgent, run.CurrentModel = 0, "", "", ""
					}
				}
			case "issue.skip", "watch.skip":
				if ev.Issue > 0 && !skippedSet[ev.Issue] {
					skippedSet[ev.Issue] = true
					run.Summary.Issues.Skipped++
				}
				if is != nil && is.Title == "" && is.Stage == "" {
					is.Status = "skipped"
					is.Stage = "skipped"
					is.Error = anyString(raw["reason"])
				}
			case "github.call":
				run.Summary.GitHubCalls++
				if rl, err := strconv.Atoi(anyString(raw["ratelimit_remaining"])); err == nil {
					if run.Summary.RateLimitLowest == nil || rl < *run.Summary.RateLimitLowest {
						v := rl
						run.Summary.RateLimitLowest = &v
					}
				}
			case "git.exec":
				run.Summary.GitCalls++
			case "run.summary":
				if anyBool(raw["final"]) {
					run.Final = true
				}
			}

			events = append(events, ev)
		}
	}

	sumPath := filepath.Join(dir, "summary.json")
	if b, err := os.ReadFile(sumPath); err == nil {
		var diskSum runSummary
		if json.Unmarshal(b, &diskSum) == nil {
			run.Summary = diskSum
			if run.Summary.AgentMS == nil {
				run.Summary.AgentMS = map[string]int64{}
			}
		}
	}

	for _, n := range issueOrder {
		run.Issues = append(run.Issues, *issueMap[n])
	}
	run.EventCount = len(events)
	const maxRecent = 120
	if len(events) > maxRecent {
		run.RecentEvents = events[len(events)-maxRecent:]
	} else {
		run.RecentEvents = events
	}
	run.Active = !run.Final && isActiveLock
	return run, events
}

var logIssuePattern = regexp.MustCompile(`^issue-(\d+)(?:-(.+))?\.(?:log|partial\.md)$`)

func (u *uiServer) readLogs(lockActive bool) []uiLogFile {
	dir := filepath.Join(u.root, ".amf", "logs")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []uiLogFile{}
	}
	var out []uiLogFile
	now := time.Now()
	for _, e := range entries {
		if e.IsDir() || !isSafeLogFileName(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		lf := uiLogFile{
			Name:      e.Name(),
			Size:      info.Size(),
			UpdatedAt: info.ModTime().UTC().Format(time.RFC3339),
			Active:    lockActive && now.Sub(info.ModTime()) < 30*time.Second,
		}
		if m := logIssuePattern.FindStringSubmatch(e.Name()); m != nil {
			lf.Issue, _ = strconv.Atoi(m[1])
			lf.Stage = cmp.Or(m[2], "agent run")
		} else if s, ok := strings.CutPrefix(strings.TrimSuffix(e.Name(), ".log"), "auto-plan-"); ok {
			lf.Stage = "auto-plan (" + s + ")"
		}
		out = append(out, lf)
	}
	slices.SortFunc(out, func(a, b uiLogFile) int {
		if c := cmp.Compare(b.UpdatedAt, a.UpdatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return out
}

func (u *uiServer) mergeIssues(runs []uiRun, auto *uiAutoStatus, logs []uiLogFile, mem *memSnapshot) []uiIssue {
	byNum := map[int]*uiIssue{}
	ensure := func(n int) *uiIssue {
		if n <= 0 {
			return nil
		}
		if is, ok := byNum[n]; ok {
			return is
		}
		is := &uiIssue{
			Number:    n,
			State:     "open",
			AMFStatus: "amf:ready",
		}
		if u.cfg.Repo != "" && validRepo(u.cfg.Repo) == nil {
			is.URL = fmt.Sprintf("https://%s/%s/issues/%d", authHost(u.cfg.APIURL), u.cfg.Repo, n)
		}
		byNum[n] = is
		return is
	}

	if mem != nil {
		for _, mis := range mem.Issues {
			is := ensure(mis.Number)
			if is == nil {
				continue
			}
			is.Title = cmp.Or(mis.Title, is.Title)
			is.Body = cmp.Or(mis.Body, is.Body)
			is.State = cmp.Or(mis.State, is.State)
			is.Labels = mis.Labels
			is.Author = cmp.Or(mis.Author, is.Author)
			is.UpdatedAt = cmp.Or(mis.UpdatedAt, mis.CreatedAt)
			is.AMFStatus = amfLabelFromList(mis.Labels, mis.State)
		}
		for _, mpr := range mem.PRs {
			if mpr.Issue <= 0 {
				continue
			}
			is := ensure(mpr.Issue)
			if is != nil && mpr.Number >= is.PRNumber {
				is.PRNumber = mpr.Number
				is.PRState = mpr.State
				is.PRMerged = mpr.Merged
				if u.cfg.Repo != "" && validRepo(u.cfg.Repo) == nil {
					is.PRURL = fmt.Sprintf("https://%s/%s/pull/%d", authHost(u.cfg.APIURL), u.cfg.Repo, mpr.Number)
				}
				if mpr.Merged {
					is.AMFStatus = labelDone
				} else if mpr.State == "open" && is.AMFStatus != labelDone {
					is.AMFStatus = labelPROpen
				}
			}
		}
		for _, mr := range mem.Runs {
			is := ensure(mr.Issue)
			if is != nil && mr.ID >= is.LastRunID {
				is.LastRunID = mr.ID
				is.LastOutcome = mr.Outcome
				if len(mr.Agents) > 0 {
					is.LastAgent = mr.Agents[len(mr.Agents)-1]
				}
				is.LastError = mr.Error
			}
		}
	}

	if auto != nil {
		for _, ais := range auto.Issues {
			if ais.Number <= 0 {
				continue
			}
			is := ensure(ais.Number)
			is.Title = cmp.Or(ais.Title, is.Title)
			is.URL = cmp.Or(ais.URL, is.URL)
			if ais.PRNumber > 0 {
				is.PRNumber = ais.PRNumber
			}
			if ais.PR != "" {
				is.PRURL = ais.PR
			}
			if ais.Agent != "" {
				is.LastAgent = ais.Agent
			}
			switch ais.Status {
			case "merged":
				is.AMFStatus = labelDone
				is.PRMerged = true
			case "failed":
				is.AMFStatus = labelFailed
				is.LastError = ais.Error
			}
		}
	}

	// Overlay run events from oldest to newest so the newest run wins.
	for i := len(runs) - 1; i >= 0; i-- {
		r := runs[i]
		for _, ris := range r.Issues {
			is := ensure(ris.Number)
			if is == nil {
				continue
			}
			is.Title = cmp.Or(ris.Title, is.Title)
			is.Author = cmp.Or(ris.Author, is.Author)
			if len(ris.Labels) > 0 {
				is.Labels = ris.Labels
			}
			if ris.PR > 0 {
				is.PRNumber = ris.PR
			}
			if ris.PRURL != "" {
				is.PRURL = ris.PRURL
			}
			if ris.Agent != "" {
				is.LastAgent = ris.Agent
			}
			if ris.Error != "" {
				is.LastError = ris.Error
			}
			if ris.UpdatedAt != "" {
				is.UpdatedAt = ris.UpdatedAt
			}
			is.LastRunID = r.RunID
			switch ris.Status {
			case "done":
				is.AMFStatus = labelDone
			case "pr-open":
				is.AMFStatus = labelPROpen
			case "in-progress":
				is.AMFStatus = labelInProgress
			case "failed":
				is.AMFStatus = labelFailed
			}
		}
	}

	for _, lf := range logs {
		if lf.Issue > 0 {
			is := ensure(lf.Issue)
			is.LogFiles = append(is.LogFiles, lf.Name)
		}
	}

	// Check pipeline artifacts under .amf/runs/issue-<N>/
	runsDir := filepath.Join(u.root, ".amf", "runs")
	if entries, err := os.ReadDir(runsDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			s, ok := strings.CutPrefix(e.Name(), "issue-")
			if !ok {
				continue
			}
			n, err := strconv.Atoi(s)
			if err != nil || n <= 0 {
				continue
			}
			is := ensure(n)
			artDir := filepath.Join(runsDir, e.Name())
			if _, err := os.Stat(filepath.Join(artDir, "plan.md")); err == nil {
				is.HasPlan = true
			}
			if files, err := os.ReadDir(artDir); err == nil {
				for _, f := range files {
					if strings.HasPrefix(f.Name(), "eval-") && strings.HasSuffix(f.Name(), ".md") {
						is.EvalCount++
					}
				}
			}
		}
	}

	out := make([]uiIssue, 0, len(byNum))
	for _, is := range byNum {
		out = append(out, *is)
	}
	slices.SortFunc(out, func(a, b uiIssue) int { return b.Number - a.Number })
	return out
}

func amfLabelFromList(labels []string, state string) string {
	for _, l := range []string{labelInProgress, labelPROpen, labelDone, labelFailed, labelReady, labelAuto} {
		if slices.Contains(labels, l) {
			return l
		}
	}
	if state == "closed" {
		return "closed"
	}
	return "open"
}

var evalFilePattern = regexp.MustCompile(`^eval-(\d+)\.md$`)

func (u *uiServer) issueDetail(n int) uiIssueDetail {
	st := u.snapshot(context.Background())
	detail := uiIssueDetail{
		Number:       n,
		Issue:        uiIssue{Number: n, State: "open"},
		PullRequests: []MemPR{},
		Runs:         []MemRun{},
		Evals:        []uiEvalArtifact{},
		Logs:         []uiLogFile{},
	}
	for _, is := range st.Issues {
		if is.Number == n {
			detail.Issue = is
			break
		}
	}
	for _, lf := range st.Logs {
		if lf.Issue == n {
			detail.Logs = append(detail.Logs, lf)
		}
	}

	artDir := filepath.Join(u.root, ".amf", "runs", fmt.Sprintf("issue-%d", n))
	if b, err := os.ReadFile(filepath.Join(artDir, "plan.md")); err == nil {
		detail.Plan = u.red.Redact(string(b))
	}
	if entries, err := os.ReadDir(artDir); err == nil {
		for _, e := range entries {
			m := evalFilePattern.FindStringSubmatch(e.Name())
			if m == nil {
				continue
			}
			rnd, _ := strconv.Atoi(m[1])
			if b, err := os.ReadFile(filepath.Join(artDir, e.Name())); err == nil {
				detail.Evals = append(detail.Evals, uiEvalArtifact{
					Round:   rnd,
					Name:    e.Name(),
					Content: u.red.Redact(string(b)),
				})
			}
		}
		slices.SortFunc(detail.Evals, func(a, b uiEvalArtifact) int { return a.Round - b.Round })
	}

	memKey := repoKey(u.cfg.APIURL, u.cfg.Repo, u.root)
	if snap, err := readMemorySnapshot(u.memory, memKey); err == nil && snap != nil {
		if mis, ok := snap.Issues[n]; ok {
			detail.Issue.Body = cmp.Or(detail.Issue.Body, mis.Body)
			detail.Issue.Title = cmp.Or(detail.Issue.Title, mis.Title)
			detail.Issue.Author = cmp.Or(detail.Issue.Author, mis.Author)
		}
		for _, pr := range snap.PRs {
			if pr.Issue == n {
				detail.PullRequests = append(detail.PullRequests, pr)
			}
		}
		slices.SortFunc(detail.PullRequests, func(a, b MemPR) int { return a.Number - b.Number })
		for _, r := range snap.Runs {
			if r.Issue == n {
				detail.Runs = append(detail.Runs, r)
			}
		}
		sortRuns(detail.Runs)
	}
	return detail
}

func anyString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case fmt.Stringer:
		return x.String()
	case float64:
		return strconv.FormatInt(int64(x), 10)
	}
	return ""
}

func anyInt(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case int64:
		return int(x)
	case string:
		n, _ := strconv.Atoi(x)
		return n
	}
	return 0
}

func anyBool(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}

func anyStringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s := anyString(item); s != "" {
			out = append(out, s)
		}
	}
	return out
}
