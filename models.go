package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type ModelFile struct {
	URL    string `json:"url,omitempty"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"-"`
}

type Sampling struct {
	Temp, TopP     float64
	TopK           int
	MinP, Presence float64
}

type CatalogModel struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Family      string    `json:"family"`
	Tagline     string    `json:"tagline"`
	Description string    `json:"description"`
	Badge       string    `json:"badge,omitempty"`
	RAMGB       float64   `json:"ramGB"`       // typical RAM in use, text only, 16k context
	VisionRAMGB float64   `json:"visionRamGB"` // extra RAM once image support is loaded
	Speed       string    `json:"speed"`       // rough words/second on a 12th-gen i5
	Quality     int       `json:"quality"`     // 1..5 for the UI
	SpeedScore  int       `json:"speedScore"`  // 1..5 for the UI
	License     string    `json:"license"`
	Main        ModelFile `json:"main"`
	Vision      ModelFile `json:"vision"`
	Think       bool      `json:"think"` // supports a thinking mode
	Chat        Sampling  `json:"-"`
	Thinking    Sampling  `json:"-"`
	Custom      bool      `json:"custom,omitempty"`
}

func hf(repo, rev, file string) string {
	return "https://huggingface.co/" + repo + "/resolve/" + rev + "/" + file + "?download=true"
}

// Pinned to exact repository revisions so the SHA-256 checks always match.
var catalog = []CatalogModel{
	{
		ID: "qwen3.5-9b", Name: "Qwen3.5 9B", Family: "Qwen3.5 by Alibaba",
		Tagline:     "Smartest. Best for writing, reasoning, coding and documents.",
		Description: "The strongest model that fits in 8 GB. Well above GPT-3.5 on reasoning, maths and coding tests. Reads images too.",
		Badge:       "Recommended", RAMGB: 6.6, VisionRAMGB: 0.6, Speed: "about 4 words/s", Quality: 5, SpeedScore: 2, License: "Apache 2.0",
		Main:   ModelFile{hf("unsloth/Qwen3.5-9B-GGUF", "3885219b6810b007914f3a7950a8d1b469d598a5", "Qwen3.5-9B-Q4_K_M.gguf"), "Qwen3.5-9B-Q4_K_M.gguf", 5680522464, "03b74727a860a56338e042c4420bb3f04b2fec5734175f4cb9fa853daf52b7e8"},
		Vision: ModelFile{hf("unsloth/Qwen3.5-9B-GGUF", "3885219b6810b007914f3a7950a8d1b469d598a5", "mmproj-F16.gguf"), "Qwen3.5-9B-mmproj-F16.gguf", 918166080, "f70dc3509053962b0d0d3ee8a7eacebf5d60aa560cad78254ae8698516ae029f"},
		Think:  true,
		Chat:   Sampling{0.7, 0.8, 20, 0, 1.5}, Thinking: Sampling{1.0, 0.95, 20, 0, 1.5},
	},
	{
		ID: "gemma-4-e4b", Name: "Gemma 4 E4B", Family: "Gemma 4 by Google",
		Tagline:     "Quick and friendly. Great for everyday chat and languages.",
		Description: "Google's efficient Gemma 4 model. About twice as fast as Qwen3.5 9B and good at everyday chat and many languages, but weaker at hard reasoning and maths. Reads images too.",
		RAMGB:       5.9, VisionRAMGB: 1.0, Speed: "about 8 words/s", Quality: 3, SpeedScore: 5, License: "Apache 2.0",
		Main:   ModelFile{hf("unsloth/gemma-4-E4B-it-GGUF", "bfc15c382204943c3a8fff0c750b94ae2364d7a3", "gemma-4-E4B-it-Q4_K_M.gguf"), "gemma-4-E4B-it-Q4_K_M.gguf", 4977171584, "85a896a047553e842f25297ee5b031d64ff30147d9c4af17b1e4b394cd1fab87"},
		Vision: ModelFile{hf("unsloth/gemma-4-E4B-it-GGUF", "bfc15c382204943c3a8fff0c750b94ae2364d7a3", "mmproj-F16.gguf"), "gemma-4-E4B-it-mmproj-F16.gguf", 990372672, "ddf46c21d7078e95338cfc22306b19b276a29a5ad089023449dd54d4b6170a51"},
		Think:  true,
		Chat:   Sampling{1.0, 0.95, 64, 0, 0}, Thinking: Sampling{1.0, 0.95, 64, 0, 0},
	},
	{
		ID: "qwen3.5-4b", Name: "Qwen3.5 4B", Family: "Qwen3.5 by Alibaba",
		Tagline:     "Lightest. Needs the least memory, for older or busy PCs.",
		Description: "Uses about 4 GB of memory and answers faster than the 9B. Still ahead of GPT-3.5 on most tests, and better than Gemma 4 E4B at reasoning and maths. Reads images too.",
		RAMGB:       4.2, VisionRAMGB: 0.7, Speed: "about 6 words/s", Quality: 4, SpeedScore: 4, License: "Apache 2.0",
		Main:   ModelFile{hf("unsloth/Qwen3.5-4B-GGUF", "e87f176479d0855a907a41277aca2f8ee7a09523", "Qwen3.5-4B-Q4_K_M.gguf"), "Qwen3.5-4B-Q4_K_M.gguf", 2740937888, "00fe7986ff5f6b463e62455821146049db6f9313603938a70800d1fb69ef11a4"},
		Vision: ModelFile{hf("unsloth/Qwen3.5-4B-GGUF", "e87f176479d0855a907a41277aca2f8ee7a09523", "mmproj-F16.gguf"), "Qwen3.5-4B-mmproj-F16.gguf", 672423616, "cd88edcf8d031894960bb0c9c5b9b7e1fea6ebee02b9f7ce925a00d12891f864"},
		Think:  true,
		Chat:   Sampling{0.7, 0.8, 20, 0, 1.5}, Thinking: Sampling{1.0, 0.95, 20, 0, 1.5},
	},
}

// A tiny model used only by the self-test (not shown in the app).
var testModel = CatalogModel{
	ID: "qwen3.5-0.8b", Name: "Qwen3.5 0.8B (test)", Family: "Qwen3.5", RAMGB: 1, Quality: 1, SpeedScore: 5,
	Main:  ModelFile{hf("unsloth/Qwen3.5-0.8B-GGUF", "6ab461498e2023f6e3c1baea90a8f0fe38ab64d0", "Qwen3.5-0.8B-Q4_K_M.gguf"), "Qwen3.5-0.8B-Q4_K_M.gguf", 532517120, "bd258782e35f7f458f8aced1adc053e6e92e89bc735ba3be89d38a06121dc517"},
	Think: true, Chat: Sampling{0.7, 0.8, 20, 0, 1.5}, Thinking: Sampling{1.0, 0.95, 20, 0, 1.5},
}

// ---------- download manager ----------

type DLState struct {
	ModelID   string  `json:"modelId"`
	Phase     string  `json:"phase"` // queued | downloading | verifying | paused | error | done
	Done      int64   `json:"done"`
	Total     int64   `json:"total"`
	BytesPerS float64 `json:"bytesPerSec"`
	Error     string  `json:"error,omitempty"`
	File      string  `json:"file,omitempty"`
}

type Downloader struct {
	mu     sync.Mutex
	state  map[string]*DLState
	cancel map[string]context.CancelFunc
	dir    func() string
	onDone func(modelID string)
	client *http.Client
}

func NewDownloader(dir func() string, onDone func(string)) *Downloader {
	return &Downloader{
		state: map[string]*DLState{}, cancel: map[string]context.CancelFunc{}, dir: dir, onDone: onDone,
		client: &http.Client{Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 60 * time.Second}},
	}
}

func findModel(id string) (CatalogModel, bool) {
	for _, m := range catalog {
		if m.ID == id {
			return m, true
		}
	}
	if id == testModel.ID {
		return testModel, true
	}
	return CatalogModel{}, false
}

func fileComplete(dir string, f ModelFile) bool {
	if f.Name == "" {
		return true
	}
	st, err := os.Stat(filepath.Join(dir, f.Name))
	return err == nil && (f.Size == 0 || st.Size() == f.Size)
}

func (d *Downloader) States() map[string]DLState {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]DLState{}
	for k, v := range d.state {
		out[k] = *v
	}
	return out
}

func (d *Downloader) Active() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, v := range d.state {
		if v.Phase == "downloading" || v.Phase == "verifying" || v.Phase == "queued" {
			return true
		}
	}
	return false
}

// Start downloads the model's main file and its vision add-on (resumable).
func (d *Downloader) Start(id string) error {
	m, ok := findModel(id)
	if !ok {
		return errors.New("unknown model")
	}
	d.mu.Lock()
	if st, ok := d.state[id]; ok && (st.Phase == "downloading" || st.Phase == "verifying" || st.Phase == "queued") {
		d.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.cancel[id] = cancel
	total := m.Main.Size + m.Vision.Size
	d.state[id] = &DLState{ModelID: id, Phase: "queued", Total: total}
	d.mu.Unlock()

	go func() {
		dir := d.dir()
		err := os.MkdirAll(dir, 0o755)
		if err == nil {
			if need := total - d.presentBytes(dir, m); need > 0 {
				if free, ok := diskFree(dir); ok && free < uint64(need)+200<<20 {
					err = fmt.Errorf("not enough disk space: %s needed, %s free", humanBytes(need), humanBytes(int64(free)))
				}
			}
		}
		var base int64
		for _, f := range []ModelFile{m.Main, m.Vision} {
			if err != nil || f.Name == "" {
				break
			}
			err = d.fetch(ctx, id, dir, f, base)
			base += f.Size
		}
		d.mu.Lock()
		st := d.state[id]
		switch {
		case err == nil:
			st.Phase, st.Done = "done", st.Total
		case ctx.Err() != nil:
			st.Phase, st.BytesPerS = "paused", 0
		default:
			st.Phase, st.Error, st.BytesPerS = "error", err.Error(), 0
		}
		d.mu.Unlock()
		if err == nil && d.onDone != nil {
			d.onDone(id)
		}
	}()
	return nil
}

func (d *Downloader) presentBytes(dir string, m CatalogModel) int64 {
	var n int64
	for _, f := range []ModelFile{m.Main, m.Vision} {
		if f.Name == "" {
			continue
		}
		if fileComplete(dir, f) {
			n += f.Size
		} else if st, err := os.Stat(filepath.Join(dir, f.Name+".part")); err == nil {
			n += st.Size()
		}
	}
	return n
}

func (d *Downloader) Pause(id string) {
	d.mu.Lock()
	if c, ok := d.cancel[id]; ok {
		c()
	}
	d.mu.Unlock()
}

// Remove deletes the model's files, including partial downloads.
func (d *Downloader) Remove(id string) error {
	m, ok := findModel(id)
	if !ok {
		return errors.New("unknown model")
	}
	d.Pause(id)
	time.Sleep(150 * time.Millisecond)
	dir := d.dir()
	for _, f := range []ModelFile{m.Main, m.Vision} {
		if f.Name == "" {
			continue
		}
		_ = os.Remove(filepath.Join(dir, f.Name))
		_ = os.Remove(filepath.Join(dir, f.Name+".part"))
	}
	d.mu.Lock()
	delete(d.state, id)
	d.mu.Unlock()
	return nil
}

func (d *Downloader) setPhase(id, phase string) {
	d.mu.Lock()
	if st, ok := d.state[id]; ok {
		st.Phase = phase
	}
	d.mu.Unlock()
}

func (d *Downloader) fetch(ctx context.Context, id, dir string, f ModelFile, base int64) error {
	final := filepath.Join(dir, f.Name)
	if fileComplete(dir, f) {
		d.mu.Lock()
		d.state[id].Done = base + f.Size
		d.mu.Unlock()
		return nil
	}
	part := final + ".part"
	var have int64
	if st, err := os.Stat(part); err == nil {
		have = st.Size()
	}
	if have > f.Size {
		_ = os.Remove(part)
		have = 0
	}
	d.mu.Lock()
	d.state[id].File = f.Name
	d.mu.Unlock()

	var lastErr error
	for attempt := 0; attempt < 6; attempt++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt*attempt) * time.Second):
			}
			if st, err := os.Stat(part); err == nil {
				have = st.Size()
			}
		}
		if have < f.Size {
			d.setPhase(id, "downloading")
			lastErr = d.fetchRange(ctx, id, f, part, have, base)
			if lastErr != nil {
				continue
			}
		}
		// verify
		d.setPhase(id, "verifying")
		if f.SHA256 != "" {
			sum, err := hashFile(ctx, part)
			if err != nil {
				return err
			}
			if !strings.EqualFold(sum, f.SHA256) {
				_ = os.Remove(part)
				have = 0
				lastErr = errors.New("the download was damaged, retrying")
				continue
			}
		}
		if err := os.Rename(part, final); err != nil {
			return err
		}
		return nil
	}
	if lastErr == nil {
		lastErr = errors.New("download failed")
	}
	return lastErr
}

func (d *Downloader) fetchRange(ctx context.Context, id string, f ModelFile, part string, have, base int64) error {
	req, err := http.NewRequestWithContext(ctx, "GET", f.URL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Haven/"+version)
	if have > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", have))
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return friendlyNetErr(err)
	}
	defer resp.Body.Close()
	flags := os.O_CREATE | os.O_WRONLY
	switch resp.StatusCode {
	case http.StatusPartialContent:
		flags |= os.O_APPEND
	case http.StatusOK:
		have = 0
		flags |= os.O_TRUNC
	default:
		return fmt.Errorf("the download server answered %s", resp.Status)
	}
	out, err := os.OpenFile(part, flags, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()
	buf := make([]byte, 1<<20)
	lastT := time.Now()
	var lastN int64 = have
	var rate float64
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				return werr
			}
			have += int64(n)
			if el := time.Since(lastT); el > 500*time.Millisecond {
				inst := float64(have-lastN) / el.Seconds()
				if rate == 0 {
					rate = inst
				} else {
					rate = rate*0.7 + inst*0.3
				}
				lastT, lastN = time.Now(), have
			}
			d.mu.Lock()
			st := d.state[id]
			st.Done, st.BytesPerS = base+have, rate
			d.mu.Unlock()
		}
		if rerr == io.EOF {
			if have < f.Size {
				return errors.New("connection closed early")
			}
			return nil
		}
		if rerr != nil {
			return friendlyNetErr(rerr)
		}
	}
}

func friendlyNetErr(err error) error {
	if errors.Is(err, context.Canceled) {
		return err
	}
	s := err.Error()
	switch {
	case strings.Contains(s, "no such host"), strings.Contains(s, "dial tcp"):
		return errors.New("can't reach the internet. Check your connection and try again")
	case strings.Contains(s, "timeout"):
		return errors.New("the connection timed out. It will resume where it stopped")
	}
	return err
}

func hashFile(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 4<<20)
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		n, err := f.Read(buf)
		h.Write(buf[:n])
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func humanBytes(n int64) string {
	f := float64(n)
	switch {
	case f >= 1e9:
		return fmt.Sprintf("%.1f GB", f/1e9)
	case f >= 1e6:
		return fmt.Sprintf("%.0f MB", f/1e6)
	default:
		return fmt.Sprintf("%.0f KB", f/1e3)
	}
}

// customModels lists other .gguf files the user dropped in the models folder.
func customModels(dir string) []CatalogModel {
	known := map[string]bool{}
	for _, m := range append(catalog, testModel) {
		known[strings.ToLower(m.Main.Name)] = true
		known[strings.ToLower(m.Vision.Name)] = true
	}
	entries, _ := os.ReadDir(dir)
	var out []CatalogModel
	for _, e := range entries {
		n := e.Name()
		ln := strings.ToLower(n)
		if e.IsDir() || !strings.HasSuffix(ln, ".gguf") || known[ln] || strings.Contains(ln, "mmproj") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		base := strings.TrimSuffix(n, filepath.Ext(n))
		cm := CatalogModel{
			ID: "custom:" + n, Name: base, Family: "Your own model", Custom: true,
			Tagline: "Added from your models folder.", Description: "A GGUF model file you placed in the models folder.",
			RAMGB: float64(info.Size())/1e9 + 0.8, Quality: 0, SpeedScore: 0, License: "See the model's own licence",
			Main: ModelFile{Name: n, Size: info.Size()}, Chat: Sampling{0.7, 0.9, 40, 0.05, 0}, Thinking: Sampling{0.6, 0.95, 20, 0, 0},
		}
		// matching vision file: <base>.mmproj.gguf or mmproj-<base>.gguf
		for _, cand := range []string{base + ".mmproj.gguf", "mmproj-" + base + ".gguf", base + "-mmproj.gguf"} {
			if st, err := os.Stat(filepath.Join(dir, cand)); err == nil {
				cm.Vision = ModelFile{Name: cand, Size: st.Size()}
			}
		}
		out = append(out, cm)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func lookupModel(dir, id string) (CatalogModel, bool) {
	if m, ok := findModel(id); ok {
		return m, true
	}
	if strings.HasPrefix(id, "custom:") {
		for _, m := range customModels(dir) {
			if m.ID == id {
				return m, true
			}
		}
	}
	return CatalogModel{}, false
}
