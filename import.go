package main

// Importing a model file that was downloaded somewhere else (another PC, a
// browser, a USB stick). Files that belong to one of Haven's models are
// checked against the pinned SHA-256 before Haven uses them, so an import is
// exactly as safe as a download inside the app.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ImportMatch says what a file is and where it will go.
type ImportMatch struct {
	ModelID   string `json:"modelId"`
	ModelName string `json:"modelName"`
	Part      string `json:"part"`     // main | vision | custom
	Target    string `json:"target"`   // file name in the models folder
	Verified  bool   `json:"verified"` // checked against a pinned SHA-256
	SHA256    string `json:"-"`
	Size      int64  `json:"size"`
}

// identifyModelFile recognises Haven's model files by their exact size
// (every pinned file has a different size), whatever the file is called.
func identifyModelFile(name string, size int64) ImportMatch {
	for _, m := range append(append([]CatalogModel{}, catalog...), testModel) {
		for _, p := range []struct {
			part string
			f    ModelFile
		}{{"main", m.Main}, {"vision", m.Vision}} {
			if p.f.Name != "" && p.f.Size == size {
				return ImportMatch{ModelID: m.ID, ModelName: m.Name, Part: p.part, Target: p.f.Name, Verified: p.f.SHA256 != "", SHA256: p.f.SHA256, Size: size}
			}
		}
	}
	base := safeFileName(strings.TrimSuffix(filepath.Base(name), filepath.Ext(name)))
	return ImportMatch{ModelID: "custom:" + base + ".gguf", ModelName: base, Part: "custom", Target: base + ".gguf", Size: size}
}

func customAllowed(m ImportMatch, allow bool) error {
	switch {
	case m.Part != "custom":
		return nil
	case strings.Contains(strings.ToLower(m.Target), "mmproj"):
		return errors.New("that is a picture add-on for a model Haven doesn't know. Put it in the models folder next to its model instead")
	case !allow:
		return errors.New("that file isn't one of Haven's models")
	}
	return nil
}

// looksLikeGGUF checks the 4-byte magic at the start of every GGUF file.
func looksLikeGGUF(head []byte) bool { return len(head) >= 4 && string(head[:4]) == "GGUF" }

type ImportState struct {
	Phase     string      `json:"phase"` // copying | verifying | done | error
	Done      int64       `json:"done"`
	Total     int64       `json:"total"`
	BytesPerS float64     `json:"bytesPerSec"`
	Error     string      `json:"error,omitempty"`
	Source    string      `json:"source"`
	Moved     bool        `json:"moved,omitempty"`
	Match     ImportMatch `json:"match"`
	Started   int64       `json:"started"`
	Finished  int64       `json:"finished,omitempty"`
}

type Importer struct {
	app    *App
	mu     sync.Mutex
	st     *ImportState
	cancel context.CancelFunc
}

func (im *Importer) State() *ImportState {
	im.mu.Lock()
	defer im.mu.Unlock()
	if im.st == nil {
		return nil
	}
	s := *im.st
	return &s
}

func (im *Importer) Busy() bool {
	im.mu.Lock()
	defer im.mu.Unlock()
	return im.st != nil && (im.st.Phase == "copying" || im.st.Phase == "verifying")
}

func (im *Importer) Cancel() {
	im.mu.Lock()
	if im.cancel != nil {
		im.cancel()
	}
	im.mu.Unlock()
}

// Dismiss forgets a finished or failed import so the UI stops showing it.
func (im *Importer) Dismiss() {
	im.mu.Lock()
	if im.st != nil && im.st.Phase != "copying" && im.st.Phase != "verifying" {
		im.st = nil
	}
	im.mu.Unlock()
}

func (im *Importer) update(f func(s *ImportState)) {
	im.mu.Lock()
	if im.st != nil {
		f(im.st)
	}
	im.mu.Unlock()
}

// begin claims the importer for one job.
func (im *Importer) begin(source string, m ImportMatch) (context.Context, error) {
	im.mu.Lock()
	defer im.mu.Unlock()
	if im.st != nil && (im.st.Phase == "copying" || im.st.Phase == "verifying") {
		return nil, errors.New("another model file is being imported. Wait for it to finish")
	}
	ctx, cancel := context.WithCancel(context.Background())
	im.cancel = cancel
	im.st = &ImportState{Phase: "copying", Total: m.Size, Source: source, Match: m, Started: now()}
	return ctx, nil
}

func (im *Importer) end(err error) {
	im.mu.Lock()
	defer im.mu.Unlock()
	if im.st == nil {
		return
	}
	im.st.Finished, im.st.BytesPerS = now(), 0
	switch {
	case err == nil:
		im.st.Phase, im.st.Done = "done", im.st.Total
	case errors.Is(err, context.Canceled):
		im.st = nil // cancelled: nothing to show
	default:
		im.st.Phase, im.st.Error = "error", firstUpper(err.Error())
	}
}

// prepare checks the destination and makes room: it pauses a download of
// the same model so the two don't fight over the file.
func (im *Importer) prepare(m *ImportMatch, size int64, needSpace bool) (dir string, err error) {
	dir = im.app.modelsDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if st, err := os.Stat(filepath.Join(dir, m.Target)); err == nil && st.Size() == size {
		return dir, errAlreadyThere
	}
	if m.Part != "custom" {
		im.app.dl.Pause(m.ModelID)
	} else {
		uniqueCustomTarget(dir, m)
	}
	if needSpace {
		if free, ok := diskFree(dir); ok && free < uint64(size)+200<<20 {
			return "", fmt.Errorf("not enough disk space: the file needs %s and %s is free", humanBytes(size), humanBytes(int64(free)))
		}
	}
	return dir, nil
}

var (
	errAlreadyThere = errors.New("already there")
	errNoDialog     = errors.New("no file dialog")
)

// uniqueCustomTarget keeps an imported file from replacing a different file
// with the same name, or taking the name of one of Haven's own files.
func uniqueCustomTarget(dir string, m *ImportMatch) {
	known := map[string]bool{}
	for _, c := range append(append([]CatalogModel{}, catalog...), testModel) {
		known[strings.ToLower(c.Main.Name)], known[strings.ToLower(c.Vision.Name)] = true, true
	}
	base := strings.TrimSuffix(m.Target, ".gguf")
	for i := 2; ; i++ {
		st, err := os.Stat(filepath.Join(dir, m.Target))
		if !known[strings.ToLower(m.Target)] && (err != nil || st.Size() == m.Size) {
			break
		}
		m.Target = fmt.Sprintf("%s (%d).gguf", base, i)
	}
	m.ModelID = "custom:" + m.Target
}

// finish puts the checked file in place and tells the app a model is ready.
func (im *Importer) finish(dir string, m ImportMatch, tmp string) error {
	final := filepath.Join(dir, m.Target)
	_ = os.Remove(final)
	if err := os.Rename(tmp, final); err != nil {
		return err
	}
	_ = os.Remove(final + ".part") // a half-finished download of the same file
	im.app.modelArrived(m)
	return nil
}

// FromPath imports a file that is already on this PC (picked in the file dialog).
// move=true moves it instead of copying when it's on the same drive.
func (im *Importer) FromPath(src string, move, allowCustom bool) error {
	fi, err := os.Stat(src)
	if err != nil {
		return errors.New("Haven can't open that file")
	}
	if fi.IsDir() || fi.Size() < 1<<20 {
		return errors.New("that isn't a model file")
	}
	f, err := os.Open(src)
	if err != nil {
		return errors.New("Haven can't read that file. If it's on a USB stick, check it's still plugged in")
	}
	head := make([]byte, 4)
	_, _ = io.ReadFull(f, head)
	f.Close()
	if !looksLikeGGUF(head) {
		return errors.New("that isn't a GGUF model file")
	}
	m := identifyModelFile(fi.Name(), fi.Size())
	if err := customAllowed(m, allowCustom); err != nil {
		return err
	}
	_ = os.MkdirAll(im.app.modelsDir(), 0o755)
	move = move && sameVolume(src, im.app.modelsDir())
	dir, err := im.prepare(&m, fi.Size(), !move)
	if errors.Is(err, errAlreadyThere) {
		im.markAlreadyThere(fi.Name(), m)
		return nil
	}
	if err != nil {
		return err
	}
	ctx, err := im.begin(fi.Name(), m)
	if err != nil {
		return err
	}
	go func() {
		tmp := filepath.Join(dir, m.Target+".importing")
		var err error
		if move {
			err = im.moveAndCheck(ctx, src, tmp, m)
		} else {
			err = im.copyAndCheck(ctx, src, tmp, m)
		}
		if err == nil {
			err = im.finish(dir, m, tmp)
		}
		im.end(err)
	}()
	return nil
}

// FromStream imports a file the page sends (drag and drop, or the browser's file picker).
// It returns when the import has finished.
func (im *Importer) FromStream(r io.Reader, name string, size int64, allowCustom bool) error {
	br := &peekReader{r: r}
	head, err := br.peek(4)
	if err != nil || !looksLikeGGUF(head) {
		return errors.New("that isn't a GGUF model file")
	}
	m := identifyModelFile(name, size)
	if err := customAllowed(m, allowCustom); err != nil {
		return err
	}
	dir, err := im.prepare(&m, size, true)
	if errors.Is(err, errAlreadyThere) {
		im.markAlreadyThere(name, m)
		return nil
	}
	if err != nil {
		return err
	}
	ctx, err := im.begin(filepath.Base(name), m)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, m.Target+".importing")
	err = im.writeAndCheck(ctx, br, size, tmp, m)
	if err == nil {
		err = im.finish(dir, m, tmp)
	}
	im.end(err)
	return err
}

func (im *Importer) markAlreadyThere(source string, m ImportMatch) {
	im.mu.Lock()
	im.st = &ImportState{Phase: "done", Done: m.Size, Total: m.Size, Source: source, Match: m, Started: now(), Finished: now()}
	im.mu.Unlock()
	im.app.modelArrived(m)
}

func (im *Importer) copyAndCheck(ctx context.Context, src, tmp string, m ImportMatch) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	return im.writeAndCheck(ctx, in, m.Size, tmp, m)
}

// writeAndCheck copies r to tmp while hashing it, so the check costs no extra read.
func (im *Importer) writeAndCheck(ctx context.Context, r io.Reader, size int64, tmp string, m ImportMatch) error {
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	h := sha256.New()
	err = im.pump(ctx, r, io.MultiWriter(out, h), size)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = checkSum(m, hex.EncodeToString(h.Sum(nil)))
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// moveAndCheck moves the file (instant on the same drive), then hashes it.
// If the check fails the file goes back where it was.
func (im *Importer) moveAndCheck(ctx context.Context, src, tmp string, m ImportMatch) error {
	if err := os.Rename(src, tmp); err != nil {
		return im.copyAndCheck(ctx, src, tmp, m)
	}
	im.update(func(s *ImportState) { s.Moved = true })
	err := im.verify(ctx, tmp, m)
	if err != nil {
		_ = os.Rename(tmp, src)
	}
	return err
}

func (im *Importer) verify(ctx context.Context, path string, m ImportMatch) error {
	if !m.Verified {
		return nil
	}
	im.update(func(s *ImportState) { s.Phase, s.Done = "verifying", 0 })
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if err := im.pump(ctx, f, h, m.Size); err != nil {
		return err
	}
	return checkSum(m, hex.EncodeToString(h.Sum(nil)))
}

func checkSum(m ImportMatch, sum string) error {
	if m.Verified && !strings.EqualFold(sum, m.SHA256) {
		return fmt.Errorf("this file doesn't match the official %s file. It may be damaged or a different version. Download it again with the link in Models", m.ModelName)
	}
	return nil
}

// pump copies with progress, speed and cancellation.
func (im *Importer) pump(ctx context.Context, r io.Reader, w io.Writer, size int64) error {
	buf := make([]byte, 4<<20)
	var done, lastN int64
	lastT := time.Now()
	var rate float64
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n, rerr := r.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
			done += int64(n)
			if el := time.Since(lastT); el > 400*time.Millisecond {
				inst := float64(done-lastN) / el.Seconds()
				if rate == 0 {
					rate = inst
				} else {
					rate = rate*0.6 + inst*0.4
				}
				lastT, lastN = time.Now(), done
			}
			im.update(func(s *ImportState) { s.Done, s.BytesPerS = done, rate })
		}
		if rerr == io.EOF {
			if size > 0 && done != size {
				return errors.New("the file ended early. Copy it again and retry")
			}
			return nil
		}
		if rerr != nil {
			if errors.Is(rerr, context.Canceled) {
				return rerr
			}
			return fmt.Errorf("reading the file stopped: %v", rerr)
		}
	}
}

// peekReader lets us look at the first bytes of a stream without losing them.
type peekReader struct {
	r    io.Reader
	head []byte
}

func (p *peekReader) peek(n int) ([]byte, error) {
	p.head = make([]byte, n)
	k, err := io.ReadFull(p.r, p.head)
	p.head = p.head[:k]
	return p.head, err
}

func (p *peekReader) Read(b []byte) (int, error) {
	if len(p.head) > 0 {
		n := copy(b, p.head)
		p.head = p.head[n:]
		return n, nil
	}
	return p.r.Read(b)
}

func sameVolume(a, b string) bool {
	aa, _ := filepath.Abs(a)
	bb, _ := filepath.Abs(b)
	if va, vb := filepath.VolumeName(aa), filepath.VolumeName(bb); va != "" || vb != "" {
		return strings.EqualFold(va, vb)
	}
	return sameDevice(aa, bb)
}

// modelArrived selects and loads a model that just became complete, if
// nothing usable is selected yet. Used by downloads and imports.
func (a *App) modelArrived(m ImportMatch) {
	mm, ok := lookupModel(a.modelsDir(), m.ModelID)
	if !ok || !fileComplete(a.modelsDir(), mm.Main) {
		return // only the picture add-on arrived; the model itself isn't here yet
	}
	a.dl.mu.Lock()
	if st, ok := a.dl.state[m.ModelID]; ok && st.Phase != "downloading" && st.Phase != "verifying" {
		delete(a.dl.state, m.ModelID)
	}
	a.dl.mu.Unlock()
	if a.dl.onDone != nil {
		a.dl.onDone(m.ModelID)
	}
}
