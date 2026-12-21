package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

type App struct {
	dataDir  string
	token    string
	store    *Store
	engine   *Engine
	dl       *Downloader
	imp      *Importer
	previews previewStore
	web      fs.FS
	port     int

	mu        sync.Mutex
	cancels   map[string]context.CancelFunc
	lastBeat  time.Time
	onFocus   func()
	onQuit    func()
	onTheme   func(dark bool)
	browserUI bool
}

func (a *App) modelsDir() string {
	if d := strings.TrimSpace(a.store.Settings().ModelsDir); d != "" {
		return d
	}
	return filepath.Join(a.dataDir, "models")
}

func (a *App) setCancel(chatID string, c context.CancelFunc) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c == nil {
		delete(a.cancels, chatID)
	} else {
		a.cancels[chatID] = c
	}
}

func (a *App) isGenerating(chatID string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	_, ok := a.cancels[chatID]
	return ok
}

func (a *App) generating() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := []string{}
	for k := range a.cancels {
		out = append(out, k)
	}
	return out
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func httpError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// guard blocks other websites (and DNS-rebinding tricks) from talking to Haven.
func (a *App) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.Host)
		if host == "" {
			host = r.Host
		}
		if host != "127.0.0.1" && host != "localhost" {
			http.Error(w, "forbidden", 403)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/hello" {
			tok := r.Header.Get("X-Haven-Token")
			if tok == "" {
				tok = r.URL.Query().Get("token")
			}
			if subtle.ConstantTimeCompare([]byte(tok), []byte(a.token)) != 1 {
				httpError(w, 401, "unauthorized")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

type ModelView struct {
	CatalogModel
	Installed     bool     `json:"installed"`
	VisionReady   bool     `json:"visionReady"`
	DiskBytes     int64    `json:"diskBytes"`
	Download      *DLState `json:"download,omitempty"`
	DownloadBytes int64    `json:"downloadBytes"`
}

func (a *App) modelViews() []ModelView {
	dir := a.modelsDir()
	states := a.dl.States()
	var out []ModelView
	all := append([]CatalogModel{}, catalog...)
	if os.Getenv("HAVEN_SHOW_TEST_MODEL") == "1" { // development: the tiny self-test model
		all = append(all, testModel)
	}
	all = append(all, customModels(dir)...)
	for _, m := range all {
		v := ModelView{CatalogModel: m, Installed: fileComplete(dir, m.Main), VisionReady: m.Vision.Name != "" && fileComplete(dir, m.Vision)}
		v.DownloadBytes = m.Main.Size + m.Vision.Size
		if v.Installed {
			v.DiskBytes += m.Main.Size
		}
		if v.VisionReady {
			v.DiskBytes += m.Vision.Size
		}
		if st, ok := states[m.ID]; ok && st.Phase != "done" {
			s := st
			v.Download = &s
		} else if !v.Installed {
			// a partial download left from an earlier session
			if have := a.dl.presentBytes(dir, m); have > 0 && have < v.DownloadBytes {
				v.Download = &DLState{ModelID: m.ID, Phase: "paused", Done: have, Total: v.DownloadBytes}
			}
		}
		out = append(out, v)
	}
	return out
}

func (a *App) state() map[string]any {
	total, avail := memInfo()
	phys, perf := cpuCores()
	free, _ := diskFree(a.dataDir)
	if d := a.modelsDir(); d != "" {
		_ = os.MkdirAll(d, 0o755)
		if f, ok := diskFree(d); ok {
			free = f
		}
	}
	return map[string]any{
		"version":    version,
		"settings":   a.store.Settings(),
		"engine":     a.engine.Status(),
		"models":     a.modelViews(),
		"generating": a.generating(),
		"import":     a.imp.State(),
		"system": map[string]any{
			"ramTotal": total, "ramAvail": avail, "cores": phys, "perfCores": perf, "logical": runtime.NumCPU(),
			"diskFree": free, "os": runtime.GOOS, "dataDir": a.dataDir, "modelsDir": a.modelsDir(), "browserUI": a.browserUI,
		},
	}
}

// startEngineForSettings loads the chosen model if it's on disk.
func (a *App) startEngineForSettings() {
	st := a.store.Settings()
	m, ok := lookupModel(a.modelsDir(), st.ModelID)
	if !ok || !fileComplete(a.modelsDir(), m.Main) {
		a.engine.Stop()
		return
	}
	a.engine.Ensure(a.engineConfig(st, m, false))
}

func (a *App) routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/hello", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"app": "haven", "version": version})
	})
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, a.state()) })

	mux.HandleFunc("PUT /api/settings", func(w http.ResponseWriter, r *http.Request) {
		var in map[string]json.RawMessage
		if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&in); err != nil {
			httpError(w, 400, "bad settings")
			return
		}
		before := a.store.Settings()
		st, err := a.store.UpdateSettings(func(s *Settings) {
			b, _ := json.Marshal(s)
			var cur map[string]json.RawMessage
			_ = json.Unmarshal(b, &cur)
			for k, v := range in {
				if k == "memories" {
					continue // managed through /api/memories
				}
				cur[k] = v
			}
			nb, _ := json.Marshal(cur)
			_ = json.Unmarshal(nb, s)
			s.FontScale = clampF(s.FontScale, 0.85, 1.3)
			if s.ContextSize != 0 {
				s.ContextSize = clampI(s.ContextSize, 4096, 65536)
			}
			if s.Threads < 0 {
				s.Threads = 0
			}
		})
		if err != nil {
			httpError(w, 500, err.Error())
			return
		}
		if before.ModelID != st.ModelID || before.ContextSize != st.ContextSize || before.Threads != st.Threads || before.ModelsDir != st.ModelsDir {
			go a.startEngineForSettings()
		}
		if a.onTheme != nil && before.Theme != st.Theme {
			// window chrome follows the theme; the page tells us the resolved value
		}
		writeJSON(w, st)
	})

	mux.HandleFunc("POST /api/theme", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Dark bool }
		_ = json.NewDecoder(io.LimitReader(r.Body, 1024)).Decode(&in)
		if a.onTheme != nil {
			a.onTheme(in.Dark)
		}
		writeJSON(w, map[string]bool{"ok": true})
	})

	// --- memories ---
	mux.HandleFunc("POST /api/memories", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Text string }
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in)
		t := strings.TrimSpace(in.Text)
		if t == "" {
			httpError(w, 400, "empty")
			return
		}
		if len(t) > 500 {
			t = t[:500]
		}
		st, err := a.store.UpdateSettings(func(s *Settings) {
			s.Memories = append(s.Memories, Memory{ID: newID("mem"), Text: t, Created: now()})
		})
		if err != nil {
			httpError(w, 500, err.Error())
			return
		}
		writeJSON(w, st)
	})
	mux.HandleFunc("DELETE /api/memories/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		st, _ := a.store.UpdateSettings(func(s *Settings) {
			out := s.Memories[:0]
			for _, m := range s.Memories {
				if m.ID != id && id != "all" {
					out = append(out, m)
				}
			}
			s.Memories = out
		})
		writeJSON(w, st)
	})

	// --- chats ---
	mux.HandleFunc("GET /api/chats", func(w http.ResponseWriter, r *http.Request) {
		list := a.store.List()
		out := list[:0]
		for _, c := range list {
			if c.Count > 0 {
				out = append(out, c)
			}
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("POST /api/chats", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, a.store.Create(r.URL.Query().Get("temp") == "1"))
	})
	mux.HandleFunc("POST /api/chats/{id}/branch", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			MessageID string `json:"messageId"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<14)).Decode(&in)
		c, err := a.store.Branch(r.PathValue("id"), in.MessageID)
		if err != nil {
			httpError(w, 400, firstUpper(err.Error())+".")
			return
		}
		writeJSON(w, c)
	})
	mux.HandleFunc("PATCH /api/chats/{id}/messages/{mid}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Version *int `json:"version"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<14)).Decode(&in)
		if a.isGenerating(r.PathValue("id")) {
			httpError(w, 409, "Wait for the answer to finish.")
			return
		}
		var out Message
		_, err := a.store.Mutate(r.PathValue("id"), false, func(c *Chat) error {
			for i := range c.Messages {
				if c.Messages[i].ID == r.PathValue("mid") {
					if in.Version == nil || !c.Messages[i].showVersion(*in.Version) {
						return errors.New("no such version")
					}
					out = c.Messages[i]
					return nil
				}
			}
			return errors.New("message not found")
		})
		if err != nil {
			httpError(w, 400, firstUpper(err.Error())+".")
			return
		}
		writeJSON(w, out)
	})
	mux.HandleFunc("GET /api/chats/{id}", func(w http.ResponseWriter, r *http.Request) {
		c, ok := a.store.Get(r.PathValue("id"))
		if !ok {
			httpError(w, 404, "chat not found")
			return
		}
		writeJSON(w, c)
	})
	mux.HandleFunc("PATCH /api/chats/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Title  *string `json:"title"`
			Pinned *bool   `json:"pinned"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in)
		c, err := a.store.Mutate(r.PathValue("id"), false, func(c *Chat) error {
			if in.Title != nil {
				t := strings.TrimSpace(*in.Title)
				if t == "" {
					return errors.New("empty title")
				}
				if len(t) > 120 {
					t = t[:120]
				}
				c.Title = t
			}
			if in.Pinned != nil {
				c.Pinned = *in.Pinned
			}
			return nil
		})
		if err != nil {
			httpError(w, 400, err.Error())
			return
		}
		writeJSON(w, c)
	})
	mux.HandleFunc("DELETE /api/chats/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if id == "all" {
			a.store.DeleteAll()
		} else {
			a.store.Delete(id)
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/chats/{id}/generate", func(w http.ResponseWriter, r *http.Request) {
		a.generate(w, r, r.PathValue("id"))
	})
	mux.HandleFunc("POST /api/chats/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		c := a.cancels[r.PathValue("id")]
		a.mu.Unlock()
		if c != nil {
			c()
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/chats/{id}/export", func(w http.ResponseWriter, r *http.Request) {
		c, ok := a.store.Get(r.PathValue("id"))
		if !ok {
			httpError(w, 404, "chat not found")
			return
		}
		var b strings.Builder
		fmt.Fprintf(&b, "# %s\n\n_Exported from Haven, %s_\n\n", c.Title, time.Now().Format("2 Jan 2006 15:04"))
		for _, m := range c.Messages {
			who := "**You**"
			if m.Role == "assistant" {
				who = "**Haven**"
			}
			fmt.Fprintf(&b, "%s\n\n", who)
			for _, at := range m.Attachments {
				fmt.Fprintf(&b, "_Attached: %s_\n\n", at.Name)
			}
			fmt.Fprintf(&b, "%s\n\n---\n\n", m.Content)
		}
		name := safeFileName(c.Title) + ".md"
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Content-Disposition", "attachment; filename=\""+name+"\"")
		io.WriteString(w, b.String())
	})
	mux.HandleFunc("GET /api/backup", func(w http.ResponseWriter, r *http.Request) { a.writeBackup(w) })
	mux.HandleFunc("POST /api/restore", func(w http.ResponseWriter, r *http.Request) {
		tmp, err := os.CreateTemp(a.dataDir, "restore-*.zip")
		if err != nil {
			httpError(w, 500, err.Error())
			return
		}
		defer os.Remove(tmp.Name())
		_, err = io.Copy(tmp, http.MaxBytesReader(w, r.Body, 8<<30))
		tmp.Close()
		if err != nil {
			httpError(w, 400, "Couldn't read the backup file.")
			return
		}
		res, err := a.restoreBackup(tmp.Name())
		if err != nil {
			httpError(w, 400, firstUpper(err.Error())+".")
			return
		}
		writeJSON(w, res)
	})

	// --- previews of HTML/SVG code from answers, in a locked-down sandbox ---
	mux.HandleFunc("POST /api/preview", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			HTML string `json:"html"`
			Lang string `json:"lang"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&in); err != nil {
			httpError(w, 400, "bad preview")
			return
		}
		writeJSON(w, map[string]string{"id": a.previews.put(in.HTML, in.Lang)})
	})
	mux.HandleFunc("GET /preview/{id}", func(w http.ResponseWriter, r *http.Request) {
		html, ok := a.previews.get(r.PathValue("id"))
		if !ok {
			http.Error(w, "This preview has expired.", 404)
			return
		}
		// No same-origin, no network: the code can draw and run, but can't reach Haven or the internet.
		w.Header().Set("Content-Security-Policy", "sandbox allow-scripts allow-forms; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		io.WriteString(w, html)
	})

	mux.HandleFunc("GET /api/search", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, a.store.Search(r.URL.Query().Get("q")))
	})

	// --- attachments ---
	mux.HandleFunc("POST /api/attachments", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 64<<20)
		file, hdr, err := r.FormFile("file")
		if err != nil {
			httpError(w, 400, "That file is too large (the limit is 64 MB).")
			return
		}
		defer file.Close()
		data, err := io.ReadAll(file)
		if err != nil {
			httpError(w, 400, "Couldn't read that file.")
			return
		}
		name := filepath.Base(hdr.Filename)
		head := data[:min(len(data), 512)]
		kind := classify(name, head)
		att := Attachment{ID: newID("a"), Name: name, Size: int64(len(data))}
		dir := a.store.attDir("pending")
		_ = os.MkdirAll(dir, 0o755)
		switch kind {
		case "":
			httpError(w, 415, "Haven can read text, code, PDF, Word, Excel and PowerPoint files, and pictures. This file type isn't supported.")
			return
		case "image":
			if len(data) > 20<<20 {
				httpError(w, 400, "That picture is too large (the limit is 20 MB).")
				return
			}
			img, err := normaliseImage(data)
			if err != nil {
				httpError(w, 400, firstUpper(err.Error())+".")
				return
			}
			att.Kind = "image"
			att.Mime = "image/jpeg"
			if err := os.WriteFile(filepath.Join(dir, att.ID+".bin"), img, 0o644); err != nil {
				httpError(w, 500, err.Error())
				return
			}
		default:
			txt, err := extractText(kind, data)
			if err != nil {
				httpError(w, 400, firstUpper(err.Error())+".")
				return
			}
			if strings.TrimSpace(txt) == "" {
				httpError(w, 400, "That file has no readable text.")
				return
			}
			if r := []rune(txt); len(r) > maxAttachChars {
				txt = string(r[:maxAttachChars]) + "\n[...the rest of the file was left out because it's very long...]"
				att.Note = fmt.Sprintf("first %d,000 characters", maxAttachChars/1000)
			}
			att.Kind = "text"
			att.Chars = len([]rune(txt))
			if err := os.WriteFile(filepath.Join(dir, att.ID+".txt"), []byte(txt), 0o644); err != nil {
				httpError(w, 500, err.Error())
				return
			}
		}
		writeJSON(w, att)
	})
	mux.HandleFunc("GET /api/attachments/{chat}/{id}", func(w http.ResponseWriter, r *http.Request) {
		chat, id := r.PathValue("chat"), r.PathValue("id")
		if !validID(chat) || !validID(id) {
			httpError(w, 400, "bad id")
			return
		}
		p := a.store.FindAttachment(chat, id, ".bin")
		if p == "" {
			p = a.store.FindAttachment(chat, id, ".txt")
			if p == "" {
				httpError(w, 404, "not found")
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		} else {
			b, _ := os.ReadFile(p)
			ct := http.DetectContentType(b)
			if !strings.HasPrefix(ct, "image/") {
				ct = "application/octet-stream"
			}
			w.Header().Set("Content-Type", ct)
		}
		w.Header().Set("Cache-Control", "private, max-age=86400")
		http.ServeFile(w, r, p)
	})

	// --- models & engine ---
	// --- importing a model file downloaded elsewhere ---
	type pickReply struct {
		Cancelled bool         `json:"cancelled,omitempty"`
		Path      string       `json:"path,omitempty"`
		Name      string       `json:"name,omitempty"`
		Size      int64        `json:"size,omitempty"`
		GGUF      bool         `json:"gguf"`
		Match     *ImportMatch `json:"match,omitempty"`
		SameDrive bool         `json:"sameDrive"`
		Installed bool         `json:"installed"`
		DiskFree  uint64       `json:"diskFree"`
	}
	describe := func(path, name string, size int64, head []byte) pickReply {
		m := identifyModelFile(name, size)
		rep := pickReply{Path: path, Name: name, Size: size, GGUF: looksLikeGGUF(head), Match: &m}
		_ = os.MkdirAll(a.modelsDir(), 0o755)
		if path != "" {
			rep.SameDrive = sameVolume(path, a.modelsDir())
		}
		if st, err := os.Stat(filepath.Join(a.modelsDir(), m.Target)); err == nil && st.Size() == size && m.Part != "custom" {
			rep.Installed = true
		}
		rep.DiskFree, _ = diskFree(a.modelsDir())
		return rep
	}
	mux.HandleFunc("POST /api/models/import/pick", func(w http.ResponseWriter, r *http.Request) {
		p, err := pickModelFile()
		if errors.Is(err, errNoDialog) {
			httpError(w, 501, "no file dialog")
			return
		}
		if err != nil {
			httpError(w, 500, firstUpper(err.Error())+".")
			return
		}
		if p == "" {
			writeJSON(w, pickReply{Cancelled: true})
			return
		}
		fi, err := os.Stat(p)
		if err != nil {
			httpError(w, 400, "Haven can't open that file.")
			return
		}
		head := make([]byte, 4)
		if f, err := os.Open(p); err == nil {
			_, _ = io.ReadFull(f, head)
			f.Close()
		}
		writeJSON(w, describe(p, fi.Name(), fi.Size(), head))
	})
	mux.HandleFunc("POST /api/models/import/check", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<14)).Decode(&in)
		rep := describe("", filepath.Base(in.Name), in.Size, []byte("GGUF"))
		rep.GGUF = strings.HasSuffix(strings.ToLower(in.Name), ".gguf")
		writeJSON(w, rep)
	})
	mux.HandleFunc("POST /api/models/import", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Path        string `json:"path"`
			Move        bool   `json:"move"`
			AllowCustom bool   `json:"allowCustom"`
		}
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<16)).Decode(&in)
		if err := a.imp.FromPath(in.Path, in.Move, in.AllowCustom); err != nil {
			httpError(w, 400, firstUpper(err.Error())+".")
			return
		}
		writeJSON(w, a.imp.State())
	})
	mux.HandleFunc("PUT /api/models/import/upload", func(w http.ResponseWriter, r *http.Request) {
		name := filepath.Base(r.URL.Query().Get("name"))
		if r.ContentLength <= 0 {
			httpError(w, 411, "The file size is missing.")
			return
		}
		if err := a.imp.FromStream(r.Body, name, r.ContentLength, r.URL.Query().Get("custom") == "1"); err != nil {
			httpError(w, 400, firstUpper(err.Error())+".")
			return
		}
		writeJSON(w, a.imp.State())
	})
	mux.HandleFunc("POST /api/models/import/cancel", func(w http.ResponseWriter, r *http.Request) {
		a.imp.Cancel()
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/models/import/dismiss", func(w http.ResponseWriter, r *http.Request) {
		a.imp.Dismiss()
		writeJSON(w, map[string]bool{"ok": true})
	})

	mux.HandleFunc("POST /api/models/{id}/download", func(w http.ResponseWriter, r *http.Request) {
		if err := a.dl.Start(r.PathValue("id")); err != nil {
			httpError(w, 400, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/models/{id}/pause", func(w http.ResponseWriter, r *http.Request) {
		a.dl.Pause(r.PathValue("id"))
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("DELETE /api/models/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		st := a.store.Settings()
		if strings.HasPrefix(id, "custom:") {
			httpError(w, 400, "Remove your own model files from the models folder.")
			return
		}
		if st.ModelID == id {
			a.engine.Stop()
		}
		if err := a.dl.Remove(id); err != nil {
			httpError(w, 400, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/models/{id}/use", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		m, ok := lookupModel(a.modelsDir(), id)
		if !ok || !fileComplete(a.modelsDir(), m.Main) {
			httpError(w, 400, "That model isn't downloaded yet.")
			return
		}
		_, _ = a.store.UpdateSettings(func(s *Settings) { s.ModelID = id })
		go a.startEngineForSettings()
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/engine/restart", func(w http.ResponseWriter, r *http.Request) {
		a.engine.Stop()
		go a.startEngineForSettings()
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("GET /api/engine/log", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, a.engine.Log())
	})

	// --- desktop helpers ---
	mux.HandleFunc("POST /api/open", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ URL, What string }
		_ = json.NewDecoder(io.LimitReader(r.Body, 1<<14)).Decode(&in)
		var err error
		switch in.What {
		case "data":
			err = openFolder(a.dataDir)
		case "models":
			_ = os.MkdirAll(a.modelsDir(), 0o755)
			err = openFolder(a.modelsDir())
		default:
			if !(strings.HasPrefix(in.URL, "https://") || strings.HasPrefix(in.URL, "http://")) {
				httpError(w, 400, "only web links can be opened")
				return
			}
			err = openURL(in.URL)
		}
		if err != nil {
			httpError(w, 500, err.Error())
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.lastBeat = time.Now()
		a.mu.Unlock()
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/focus", func(w http.ResponseWriter, r *http.Request) {
		if a.onFocus != nil {
			a.onFocus()
		}
		writeJSON(w, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/quit", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]bool{"ok": true})
		if a.onQuit != nil {
			go func() { time.Sleep(200 * time.Millisecond); a.onQuit() }()
		}
	})

	// --- the web app ---
	static := http.FileServerFS(a.web)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			b, err := fs.ReadFile(a.web, "index.html")
			if err != nil {
				http.Error(w, "missing UI", 500)
				return
			}
			html := strings.Replace(string(b), "__HAVEN_TOKEN__", a.token, 1)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; script-src 'self'; font-src 'self' data:; connect-src 'self'; frame-ancestors 'none'")
			io.WriteString(w, html)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		static.ServeHTTP(w, r)
	})
	return a.guard(mux)
}

// previewStore keeps the last few previews in memory.
type previewStore struct {
	mu    sync.Mutex
	items map[string]string
	order []string
}

func (p *previewStore) put(src, lang string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.items == nil {
		p.items = map[string]string{}
	}
	id := newID("p")
	if lang == "svg" || (!strings.Contains(strings.ToLower(src), "<html") && strings.HasPrefix(strings.TrimSpace(src), "<svg")) {
		src = `<!doctype html><meta charset="utf-8"><style>html,body{margin:0;height:100%;display:grid;place-items:center;background:#fff}svg{max-width:100%;max-height:100vh}</style>` + src
	} else if !strings.Contains(strings.ToLower(src), "<meta charset") {
		src = `<meta charset="utf-8">` + src
	}
	p.items[id] = src
	p.order = append(p.order, id)
	for len(p.order) > 12 {
		delete(p.items, p.order[0])
		p.order = p.order[1:]
	}
	return id
}

func (p *previewStore) get(id string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.items[id]
	return s, ok
}

func clampF(v, lo, hi float64) float64 {
	if v == 0 {
		return 1
	}
	return min(hi, max(lo, v))
}
func clampI(v, lo, hi int) int { return min(hi, max(lo, v)) }

func firstUpper(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	if r[0] >= 'a' && r[0] <= 'z' {
		r[0] -= 32
	}
	return string(r)
}

func safeFileName(s string) string {
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"/\|?*`, r) || r < 32 {
			return '-'
		}
		return r
	}, s)
	s = strings.TrimSpace(strings.TrimRight(s, "…. "))
	if s == "" {
		s = "chat"
	}
	if len(s) > 80 {
		s = s[:80]
	}
	return s
}
