package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// EngineConfig is everything that decides how llama-server is started.
type EngineConfig struct {
	ModelID    string
	ModelPath  string
	VisionPath string // empty = no image support loaded
	Ctx        int
	Threads    int
	BatchThr   int
}

type EngineStatus struct {
	State      string `json:"state"` // off | extracting | loading | ready | error
	ModelID    string `json:"modelId"`
	Vision     bool   `json:"vision"`
	Error      string `json:"error,omitempty"`
	Since      int64  `json:"since"`
	ExpectSecs int    `json:"expectSecs"`
	RSSBytes   int64  `json:"rssBytes"`
	Threads    int    `json:"threads"`
	Ctx        int    `json:"ctx"`
}

type Engine struct {
	dataDir string
	zipData []byte

	mu     sync.Mutex
	cfg    EngineConfig
	cmd    *exec.Cmd
	port   int
	apiKey string
	status EngineStatus
	logBuf *ringBuffer
	gen    int // increments on every (re)start
	ready  chan struct{}
	busy   sync.Mutex // one generation at a time
}

func NewEngine(dataDir string, zipData []byte) *Engine {
	return &Engine{dataDir: dataDir, zipData: zipData, status: EngineStatus{State: "off"}, logBuf: newRing(64 << 10), ready: make(chan struct{})}
}

func (e *Engine) Status() EngineStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := e.status
	if e.cmd != nil && e.cmd.Process != nil && st.State == "ready" {
		st.RSSBytes = processRSS(e.cmd.Process.Pid)
	}
	return st
}

func (e *Engine) Config() EngineConfig {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cfg
}

func (e *Engine) BaseURL() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return fmt.Sprintf("http://127.0.0.1:%d", e.port)
}

func (e *Engine) APIKey() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.apiKey
}

func (e *Engine) Log() string { return e.logBuf.String() }

// binDir extracts the embedded engine (once per engine version).
func (e *Engine) binDir() (string, error) {
	if len(e.zipData) == 0 {
		if p := os.Getenv("HAVEN_ENGINE_DIR"); p != "" {
			return p, nil
		}
		return "", errors.New("this build has no engine inside it")
	}
	sum := sha256.Sum256(e.zipData)
	dir := filepath.Join(e.dataDir, "engine", hex.EncodeToString(sum[:6]))
	if _, err := os.Stat(filepath.Join(dir, ".complete")); err == nil {
		return dir, nil
	}
	e.setState("extracting", "")
	_ = os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	zr, err := zip.NewReader(bytes.NewReader(e.zipData), int64(len(e.zipData)))
	if err != nil {
		return "", err
	}
	for _, f := range zr.File {
		name := filepath.Base(f.Name)
		if f.FileInfo().IsDir() || name == "." || name == ".." {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		out, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			rc.Close()
			return "", err
		}
		_, err = io.Copy(out, rc)
		rc.Close()
		out.Close()
		if err != nil {
			return "", err
		}
	}
	_ = os.WriteFile(filepath.Join(dir, ".complete"), []byte(version), 0o644)
	// remove older engine versions
	if entries, err := os.ReadDir(filepath.Join(e.dataDir, "engine")); err == nil {
		for _, en := range entries {
			if en.IsDir() && en.Name() != filepath.Base(dir) {
				_ = os.RemoveAll(filepath.Join(e.dataDir, "engine", en.Name()))
			}
		}
	}
	return dir, nil
}

func (e *Engine) setState(state, errMsg string) {
	e.mu.Lock()
	e.status.State = state
	e.status.Error = errMsg
	e.status.Since = now()
	e.mu.Unlock()
}

func freePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// Ensure starts (or restarts) the engine if cfg differs from the running one.
// It returns immediately; use WaitReady to block.
func (e *Engine) Ensure(cfg EngineConfig) {
	e.mu.Lock()
	same := e.cfg == cfg && e.cmd != nil && (e.status.State == "ready" || e.status.State == "loading" || e.status.State == "extracting")
	e.mu.Unlock()
	if same {
		return
	}
	e.Restart(cfg)
}

func (e *Engine) Restart(cfg EngineConfig) {
	e.Stop()
	e.mu.Lock()
	e.gen++
	gen := e.gen
	e.cfg = cfg
	e.ready = make(chan struct{})
	expect := 4
	if st, err := os.Stat(cfg.ModelPath); err == nil {
		expect += int(st.Size() / (400 << 20)) // ~400 MB/s from an SSD, plus warm-up
	}
	e.status = EngineStatus{State: "loading", ModelID: cfg.ModelID, Vision: cfg.VisionPath != "", Since: now(), ExpectSecs: expect, Threads: cfg.Threads, Ctx: cfg.Ctx}
	e.mu.Unlock()
	go e.run(gen, cfg)
}

func (e *Engine) run(gen int, cfg EngineConfig) {
	fail := func(msg string) {
		e.mu.Lock()
		if e.gen == gen {
			e.status.State, e.status.Error, e.status.Since = "error", msg, now()
		}
		e.mu.Unlock()
	}
	dir, err := e.binDir()
	if err != nil {
		fail("Couldn't prepare the AI engine: " + err.Error())
		return
	}
	e.mu.Lock()
	if e.gen != gen {
		e.mu.Unlock()
		return
	}
	e.status.State = "loading"
	e.mu.Unlock()

	port, err := freePort()
	if err != nil {
		fail(err.Error())
		return
	}
	exe := filepath.Join(dir, "llama-server")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	args := []string{
		"-m", cfg.ModelPath,
		"--host", "127.0.0.1", "--port", strconv.Itoa(port),
		"-c", strconv.Itoa(cfg.Ctx),
		"-np", "1", // one conversation at a time keeps memory low
		"--cache-ram", "256", // small prompt cache (default 8 GB would blow the budget)
		"-lm", "none", // read the model into RAM once (mmap + repacking would hold it twice)
		"--jinja",
		"--reasoning-format", "deepseek",
		"--no-webui",
	}
	if cfg.Threads > 0 {
		args = append(args, "-t", strconv.Itoa(cfg.Threads))
	}
	if cfg.BatchThr > 0 {
		args = append(args, "-tb", strconv.Itoa(cfg.BatchThr))
	}
	if cfg.VisionPath != "" {
		// Picture reading adds ~0.9 GB; an 8-bit conversation cache wins back
		// ~0.25 GB so the whole app stays under 8 GB.
		args = append(args, "--mmproj", cfg.VisionPath, "--image-max-tokens", "768", "-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0")
	}
	// Only Haven may talk to the engine (it also refuses web pages' requests).
	key := make([]byte, 16)
	_, _ = rand.Read(key)
	apiKey := hex.EncodeToString(key)
	args = append(args, "--api-key", apiKey)
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	cmd.Stdout = e.logBuf
	cmd.Stderr = e.logBuf
	hideConsole(cmd)
	fmt.Fprintf(e.logBuf, "\n--- %s starting %s %s\n", time.Now().Format(time.RFC3339), filepath.Base(exe), strings.Join(args[:len(args)-2], " "))
	if err := cmd.Start(); err != nil {
		fail("Couldn't start the AI engine: " + err.Error())
		return
	}
	attachToJob(cmd)
	e.mu.Lock()
	if e.gen != gen {
		e.mu.Unlock()
		_ = cmd.Process.Kill()
		return
	}
	e.cmd, e.port, e.apiKey = cmd, port, apiKey
	e.mu.Unlock()

	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	client := &http.Client{Timeout: 2 * time.Second}
	tick := time.NewTicker(300 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-exited:
			msg := "The AI engine stopped while loading the model."
			if tail := lastLines(e.logBuf.String(), 4); tail != "" {
				msg += " " + explainEngineLog(tail)
			}
			_ = err
			fail(msg)
			e.mu.Lock()
			if e.gen == gen {
				e.cmd = nil
			}
			e.mu.Unlock()
			return
		case <-tick.C:
			resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
			if err != nil {
				continue
			}
			resp.Body.Close()
			if resp.StatusCode == 200 {
				e.mu.Lock()
				if e.gen == gen {
					e.status.State, e.status.Since = "ready", now()
					close(e.ready)
				}
				e.mu.Unlock()
				go e.watch(gen, exited)
				return
			}
		}
	}
}

func (e *Engine) watch(gen int, exited chan error) {
	<-exited
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.gen == gen && e.cmd != nil {
		e.cmd = nil
		e.status.State, e.status.Since = "error", now()
		e.status.Error = "The AI engine stopped unexpectedly. " + explainEngineLog(lastLines(e.logBuf.String(), 4))
	}
}

func explainEngineLog(tail string) string {
	l := strings.ToLower(tail)
	switch {
	case strings.Contains(l, "failed to allocate") || strings.Contains(l, "out of memory") || strings.Contains(l, "bad_alloc"):
		return "Your PC ran out of free memory. Close some programs, or pick a smaller model or shorter memory in Settings."
	case strings.Contains(l, "failed to load model") || strings.Contains(l, "invalid magic") || strings.Contains(l, "unknown model architecture"):
		return "The model file couldn't be read. Try deleting and downloading it again."
	}
	return ""
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// WaitReady blocks until the engine is ready, fails, or ctx ends.
func (e *Engine) WaitReady(ctx context.Context) error {
	for {
		e.mu.Lock()
		ch, st := e.ready, e.status
		e.mu.Unlock()
		switch st.State {
		case "ready":
			return nil
		case "error":
			return errors.New(st.Error)
		case "off":
			return errors.New("no model is loaded")
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (e *Engine) Stop() {
	e.mu.Lock()
	cmd := e.cmd
	e.cmd = nil
	e.gen++
	e.status = EngineStatus{State: "off", Since: now()}
	e.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
		done := make(chan struct{})
		go func() { _, _ = cmd.Process.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}
}

// ---------- small ring buffer for the engine log ----------

type ringBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func newRing(max int) *ringBuffer { return &ringBuffer{max: max} }

func (r *ringBuffer) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, p...)
	if len(r.buf) > r.max {
		r.buf = append([]byte{}, r.buf[len(r.buf)-r.max:]...)
	}
	return len(p), nil
}

func (r *ringBuffer) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return string(r.buf)
}
