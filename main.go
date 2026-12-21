// Haven: a private AI chat app that runs open-weight language models on your own PC.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"time"
)

const version = "1.1.0"

//go:embed all:web
var webRoot embed.FS

func defaultDataDir() string {
	if d := os.Getenv("HAVEN_DATA_DIR"); d != "" {
		return d
	}
	if runtime.GOOS == "windows" {
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "Haven")
		}
	}
	if d, err := os.UserHomeDir(); err == nil {
		if x := os.Getenv("XDG_DATA_HOME"); x != "" {
			return filepath.Join(x, "haven")
		}
		return filepath.Join(d, ".local", "share", "haven")
	}
	return "haven-data"
}

type instanceInfo struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
	PID   int    `json:"pid"`
}

// focusExisting asks an already-running Haven to come to the front.
func focusExisting(dataDir string) bool {
	b, err := os.ReadFile(filepath.Join(dataDir, "instance.json"))
	if err != nil {
		return false
	}
	var in instanceInfo
	if json.Unmarshal(b, &in) != nil || in.Port == 0 {
		return false
	}
	c := &http.Client{Timeout: 1500 * time.Millisecond}
	resp, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/api/hello", in.Port))
	if err != nil {
		return false
	}
	resp.Body.Close()
	req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/api/focus", in.Port), bytes.NewReader(nil))
	req.Header.Set("X-Haven-Token", in.Token)
	if r, err := c.Do(req); err == nil {
		r.Body.Close()
		return r.StatusCode == 200
	}
	return false
}

func main() {
	dataDirFlag := flag.String("data-dir", "", "folder for chats, settings and models")
	browser := flag.Bool("browser", false, "open in the web browser instead of the app window")
	selftest := flag.Bool("selftest", false, "download a tiny model, chat with it, and report (for testing)")
	port := flag.Int("port", 0, "port for the local web server (default: any free port)")
	flag.Parse()

	dataDir := *dataDirFlag
	if dataDir == "" {
		dataDir = defaultDataDir()
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		fatal("Haven can't create its data folder:\n" + dataDir + "\n\n" + err.Error())
	}
	logf, _ := os.OpenFile(filepath.Join(dataDir, "haven.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if logf != nil {
		log.SetOutput(logf)
	}
	log.Printf("Haven %s starting, data dir %s", version, dataDir)

	if !*selftest && focusExisting(dataDir) {
		return
	}

	store, err := OpenStore(dataDir)
	if err != nil {
		fatal("Haven can't open its data:\n" + err.Error())
	}
	go store.SweepOrphans()
	tok := make([]byte, 24)
	_, _ = rand.Read(tok)
	webFS, _ := fs.Sub(webRoot, "web")
	if d := os.Getenv("HAVEN_WEB_DIR"); d != "" { // development: edit the UI without rebuilding
		webFS = os.DirFS(d)
	}
	app := &App{dataDir: dataDir, token: hex.EncodeToString(tok), store: store, web: webFS, cancels: map[string]context.CancelFunc{}}
	app.engine = NewEngine(dataDir, engineZip)
	app.imp = &Importer{app: app}
	app.dl = NewDownloader(app.modelsDir, func(id string) {
		// first model finished: select it and load it
		st := app.store.Settings()
		if st.ModelID == "" || !modelOnDisk(app, st.ModelID) {
			_, _ = app.store.UpdateSettings(func(s *Settings) { s.ModelID = id })
		}
		if app.store.Settings().ModelID == id {
			app.startEngineForSettings()
		}
	})

	// a model file already in the folder (copied in by hand, or the selected one was deleted): use it
	if st := app.store.Settings(); st.ModelID == "" || !modelOnDisk(app, st.ModelID) {
		for _, m := range app.modelViews() {
			if m.Installed {
				_, _ = app.store.UpdateSettings(func(s *Settings) { s.ModelID = m.ID })
				break
			}
		}
	}

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		fatal("Haven can't start its local server:\n" + err.Error())
	}
	app.port = ln.Addr().(*net.TCPAddr).Port
	srv := &http.Server{Handler: app.routes(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	url := fmt.Sprintf("http://127.0.0.1:%d/", app.port)
	log.Printf("listening on %s", url)

	if *selftest {
		os.Exit(runSelfTest(app, url))
	}

	inst, _ := json.Marshal(instanceInfo{app.port, app.token, os.Getpid()})
	_ = os.WriteFile(filepath.Join(dataDir, "instance.json"), inst, 0o600)

	// load the chosen model in the background so the first answer is quick
	go app.startEngineForSettings()

	shutdown := func() {
		app.engine.Stop()
		_ = os.Remove(filepath.Join(dataDir, "instance.json"))
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}

	if !*browser && runWindow(app, url) {
		shutdown()
		return
	}
	// Browser mode (Linux, or Windows without the WebView2 runtime).
	app.browserUI = true
	_ = openURL(url + "#t=" + app.token)
	quit := make(chan struct{})
	app.onQuit = func() { close(quit) }
	app.onFocus = func() { _ = openURL(url) }
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt)
	go func() {
		// stop when the browser tab has been closed for a while
		t := time.NewTicker(30 * time.Second)
		for range t.C {
			app.mu.Lock()
			last := app.lastBeat
			app.mu.Unlock()
			if !last.IsZero() && time.Since(last) > 10*time.Minute && !app.dl.Active() {
				close(quit)
				return
			}
		}
	}()
	select {
	case <-quit:
	case <-sig:
	}
	shutdown()
}

func modelOnDisk(a *App, id string) bool {
	m, ok := lookupModel(a.modelsDir(), id)
	return ok && fileComplete(a.modelsDir(), m.Main)
}
