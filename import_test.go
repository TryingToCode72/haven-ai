package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testApp(t *testing.T) *App {
	t.Helper()
	dir := t.TempDir()
	st, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	a := &App{dataDir: dir, store: st}
	a.dl = NewDownloader(a.modelsDir, func(id string) {
		_, _ = a.store.UpdateSettings(func(s *Settings) { s.ModelID = id })
	})
	a.imp = &Importer{app: a}
	return a
}

// fakeModel adds a small model with a real SHA-256 to the catalog for the test.
func fakeModel(t *testing.T, data []byte) CatalogModel {
	sum := sha256.Sum256(data)
	m := CatalogModel{ID: "fake-1", Name: "Fake 1", Main: ModelFile{Name: "Fake-1-Q4.gguf", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}}
	old := catalog
	catalog = append(append([]CatalogModel{}, catalog...), m)
	t.Cleanup(func() { catalog = old })
	return m
}

func ggufBytes(n int, seed byte) []byte {
	b := make([]byte, n)
	copy(b, "GGUF")
	for i := 4; i < n; i++ {
		b[i] = byte(i*7) ^ seed
	}
	return b
}

func waitImport(t *testing.T, a *App) *ImportState {
	t.Helper()
	for i := 0; i < 200; i++ {
		if !a.imp.Busy() {
			return a.imp.State()
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("import didn't finish")
	return nil
}

func TestIdentifyBySize(t *testing.T) {
	m := identifyModelFile("whatever-name.gguf", catalog[0].Main.Size)
	if m.ModelID != catalog[0].ID || m.Part != "main" || m.Target != catalog[0].Main.Name || !m.Verified {
		t.Fatalf("main not recognised: %+v", m)
	}
	v := identifyModelFile("mmproj-F16.gguf", catalog[1].Vision.Size)
	if v.ModelID != catalog[1].ID || v.Part != "vision" {
		t.Fatalf("vision not recognised: %+v", v)
	}
	c := identifyModelFile(`My: Model?.gguf`, 12345)
	if c.Part != "custom" || strings.ContainsAny(c.Target, `:?`) || !strings.HasSuffix(c.Target, ".gguf") {
		t.Fatalf("custom: %+v", c)
	}
	// every pinned file must have its own size, or identification is ambiguous
	seen := map[int64]string{}
	for _, m := range append(append([]CatalogModel{}, catalog...), testModel) {
		for _, f := range []ModelFile{m.Main, m.Vision} {
			if f.Name == "" {
				continue
			}
			if o, ok := seen[f.Size]; ok {
				t.Fatalf("%s and %s have the same size", o, f.Name)
			}
			seen[f.Size] = f.Name
		}
	}
}

func TestImportCopyVerifiesAndSelects(t *testing.T) {
	a := testApp(t)
	data := ggufBytes(3<<20, 1)
	m := fakeModel(t, data)
	src := filepath.Join(t.TempDir(), "downloaded.gguf")
	os.WriteFile(src, data, 0o644)
	if err := a.imp.FromPath(src, false, false); err != nil {
		t.Fatal(err)
	}
	st := waitImport(t, a)
	if st.Phase != "done" {
		t.Fatalf("phase %s: %s", st.Phase, st.Error)
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatal("copy removed the original")
	}
	if !fileComplete(a.modelsDir(), m.Main) {
		t.Fatal("model not installed")
	}
	if a.store.Settings().ModelID != m.ID {
		t.Fatal("imported model wasn't selected")
	}
}

func TestImportMoveSameDrive(t *testing.T) {
	a := testApp(t)
	data := ggufBytes(2<<20, 2)
	m := fakeModel(t, data)
	src := filepath.Join(a.dataDir, "elsewhere.gguf")
	os.WriteFile(src, data, 0o644)
	if err := a.imp.FromPath(src, true, false); err != nil {
		t.Fatal(err)
	}
	st := waitImport(t, a)
	if st.Phase != "done" || !st.Moved {
		t.Fatalf("phase %s moved %v %s", st.Phase, st.Moved, st.Error)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatal("moved file still at the source")
	}
	if !fileComplete(a.modelsDir(), m.Main) {
		t.Fatal("model not installed")
	}
}

func TestImportRejectsDamagedFile(t *testing.T) {
	a := testApp(t)
	data := ggufBytes(2<<20, 3)
	m := fakeModel(t, data)
	bad := append([]byte{}, data...)
	bad[1<<20] ^= 0xff
	for _, move := range []bool{false, true} {
		src := filepath.Join(a.dataDir, "bad.gguf")
		os.WriteFile(src, bad, 0o644)
		if err := a.imp.FromPath(src, move, false); err != nil {
			t.Fatal(err)
		}
		st := waitImport(t, a)
		if st.Phase != "error" || !strings.Contains(st.Error, "doesn't match") {
			t.Fatalf("move=%v: damaged file accepted: %+v", move, st)
		}
		if fileComplete(a.modelsDir(), m.Main) {
			t.Fatal("damaged file installed")
		}
		if _, err := os.Stat(src); err != nil {
			t.Fatalf("move=%v: the original was lost after a failed check", move)
		}
		left, _ := filepath.Glob(filepath.Join(a.modelsDir(), "*.importing"))
		if len(left) > 0 {
			t.Fatal("temporary file left behind")
		}
	}
}

func TestImportStreamAndCustom(t *testing.T) {
	a := testApp(t)
	data := ggufBytes(2<<20, 4)
	m := fakeModel(t, data)
	if err := a.imp.FromStream(strings.NewReader(string(data)), "x.gguf", int64(len(data)), false); err != nil {
		t.Fatal(err)
	}
	if !fileComplete(a.modelsDir(), m.Main) {
		t.Fatal("stream import failed")
	}
	if err := a.imp.FromStream(strings.NewReader("not a model at all"), "y.gguf", 18, true); err == nil {
		t.Fatal("non-GGUF accepted")
	}
	other := ggufBytes(1<<20+5, 9)
	if err := a.imp.FromStream(strings.NewReader(string(other)), "mine.gguf", int64(len(other)), false); err == nil {
		t.Fatal("unknown file accepted without asking")
	}
	if err := a.imp.FromStream(strings.NewReader(string(other)), "mine.gguf", int64(len(other)), true); err != nil {
		t.Fatal(err)
	}
	// same name, different file: must not overwrite
	other2 := ggufBytes(1<<20+7, 10)
	if err := a.imp.FromStream(strings.NewReader(string(other2)), "mine.gguf", int64(len(other2)), true); err != nil {
		t.Fatal(err)
	}
	cs := customModels(a.modelsDir())
	if len(cs) != 2 {
		t.Fatalf("expected 2 custom models, got %d", len(cs))
	}
}
