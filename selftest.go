package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// runSelfTest exercises the real app end to end: download, engine start,
// chat streaming, file attachment and storage. Used by CI on real Windows.
func runSelfTest(app *App, base string) int {
	report := map[string]any{"version": version}
	logf := func(format string, a ...any) {
		msg := fmt.Sprintf(format, a...)
		fmt.Println(msg)
		f, _ := os.OpenFile(filepath.Join(app.dataDir, "selftest.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if f != nil {
			fmt.Fprintln(f, msg)
			f.Close()
		}
	}
	fail := func(step string, err any) int {
		logf("FAIL %s: %v", step, err)
		logf("engine log tail:\n%s", lastLines(app.engine.Log(), 25))
		report["ok"], report["failed"] = false, step
		b, _ := json.MarshalIndent(report, "", " ")
		_ = os.WriteFile(filepath.Join(app.dataDir, "selftest.json"), b, 0o644)
		return 1
	}
	call := func(method, path string, body io.Reader, ctype string) (*http.Response, error) {
		req, _ := http.NewRequest(method, base+strings.TrimPrefix(path, "/"), body)
		req.Header.Set("X-Haven-Token", app.token)
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		return http.DefaultClient.Do(req)
	}

	// 1. the UI is served, with the token filled in
	resp, err := http.Get(base)
	if err != nil {
		return fail("ui", err)
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Contains(page, []byte(app.token)) {
		return fail("ui", "token missing from page")
	}
	if r, _ := http.Get(base + "api/state"); r == nil || r.StatusCode != 401 {
		return fail("auth", "state readable without token")
	}
	logf("ok   ui served, API locked without token")

	// 2. model
	if d := os.Getenv("HAVEN_TEST_MODELS_DIR"); d != "" {
		_, _ = app.store.UpdateSettings(func(s *Settings) { s.ModelsDir = d })
	}
	m := testModel
	if !fileComplete(app.modelsDir(), m.Main) {
		t0 := time.Now()
		if err := app.dl.Start(m.ID); err != nil {
			return fail("download", err)
		}
		for {
			time.Sleep(500 * time.Millisecond)
			st := app.dl.States()[m.ID]
			if st.Phase == "done" {
				break
			}
			if st.Phase == "error" {
				return fail("download", st.Error)
			}
			if time.Since(t0) > 20*time.Minute {
				return fail("download", "timeout")
			}
		}
		logf("ok   downloaded and verified %s in %s", m.Main.Name, time.Since(t0).Round(time.Second))
	}
	_, _ = app.store.UpdateSettings(func(s *Settings) { s.ModelID = m.ID; s.ContextSize = 8192 })

	// 2b. importing a model file from elsewhere: a damaged copy is refused, a good one goes in
	if err := selfTestImport(app, call, logf); err != nil {
		return fail("import", err)
	}

	// 3. engine
	t0 := time.Now()
	app.startEngineForSettings()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := app.engine.WaitReady(ctx); err != nil {
		return fail("engine", err)
	}
	report["loadSecs"] = time.Since(t0).Seconds()
	logf("ok   engine ready in %s (threads %d)", time.Since(t0).Round(100*time.Millisecond), app.engine.Config().Threads)

	// 4. chat
	ask := func(chatID string, body map[string]any) (string, Message, error) {
		b, _ := json.Marshal(body)
		r, err := call("POST", "api/chats/"+chatID+"/generate", bytes.NewReader(b), "application/json")
		if err != nil {
			return "", Message{}, err
		}
		defer r.Body.Close()
		sc := bufio.NewScanner(r.Body)
		sc.Buffer(make([]byte, 1<<20), 8<<20)
		var text strings.Builder
		var done Message
		for sc.Scan() {
			line := strings.TrimPrefix(sc.Text(), "data: ")
			var ev struct {
				T       string  `json:"t"`
				D       string  `json:"d"`
				Error   string  `json:"error"`
				Message Message `json:"message"`
			}
			if json.Unmarshal([]byte(line), &ev) != nil {
				continue
			}
			switch ev.T {
			case "c":
				text.WriteString(ev.D)
			case "error":
				return "", done, fmt.Errorf("%s", ev.Error)
			case "done":
				done = ev.Message
			}
		}
		if done.Error != "" {
			return text.String(), done, fmt.Errorf("%s", done.Error)
		}
		return text.String(), done, nil
	}
	r, err := call("POST", "api/chats", nil, "")
	if err != nil {
		return fail("create chat", err)
	}
	var chat Chat
	_ = json.NewDecoder(r.Body).Decode(&chat)
	r.Body.Close()
	text, msg, err := ask(chat.ID, map[string]any{"content": "What is the capital of France? Reply with one word."})
	if err != nil {
		return fail("chat", err)
	}
	if !strings.Contains(strings.ToLower(text), "paris") {
		return fail("chat", "unexpected answer: "+text)
	}
	report["tps"] = msg.Stats.TPS
	logf("ok   chat answered %q at %.1f tokens/s", strings.TrimSpace(text), msg.Stats.TPS)

	// 4b. "try again" keeps the earlier answer as a version
	_, msg, err = ask(chat.ID, map[string]any{"regenerate": true})
	if err != nil {
		return fail("regenerate", err)
	}
	if len(msg.Versions) != 2 || msg.Cur != 1 {
		return fail("regenerate", fmt.Sprintf("expected 2 versions, got %d (cur %d)", len(msg.Versions), msg.Cur))
	}
	logf("ok   regenerate kept both answers as versions")

	// 5. attachment
	var mb bytes.Buffer
	mw := multipart.NewWriter(&mb)
	fw, _ := mw.CreateFormFile("file", "notes.txt")
	io.WriteString(fw, "Shopping list:\n- apples\n- the secret word is PELICAN\n- bread\n")
	mw.Close()
	r, err = call("POST", "api/attachments", &mb, mw.FormDataContentType())
	if err != nil || r.StatusCode != 200 {
		return fail("attach", fmt.Sprint(err, r.Status))
	}
	var att Attachment
	_ = json.NewDecoder(r.Body).Decode(&att)
	r.Body.Close()
	text, _, err = ask(chat.ID, map[string]any{"content": "What is the secret word in my notes? One word.", "attachments": []Attachment{att}})
	if err != nil {
		return fail("attach chat", err)
	}
	if !strings.Contains(strings.ToUpper(text), "PELICAN") {
		return fail("attach chat", "didn't read the file: "+text)
	}
	logf("ok   read an attached file (%q)", strings.TrimSpace(text))

	// 6. thinking mode streams reasoning separately
	// The tiny test model sometimes thinks in circles until the length limit; that still proves the
	// reasoning stream works, which is what this step checks.
	_, msg, err = ask(chat.ID, map[string]any{"content": "What is 7 times 6? Reply with just the number.", "think": true})
	if err != nil && !(strings.Contains(err.Error(), "length limit") && msg.Reasoning != "") {
		return fail("think", err)
	}
	if msg.Reasoning == "" {
		return fail("think", "no reasoning was streamed")
	}
	if msg.Content == "" {
		logf("ok   thinking mode (%d chars of reasoning; the tiny test model hit the length limit before answering)", len(msg.Reasoning))
	} else {
		logf("ok   thinking mode (%d chars of reasoning, answer %q)", len(msg.Reasoning), firstLine(msg.Content))
	}

	// 7. saved to disk
	saved, ok := app.store.Get(chat.ID)
	if !ok || len(saved.Messages) != 6 {
		return fail("storage", fmt.Sprintf("expected 6 messages, got %d", len(saved.Messages)))
	}
	if _, err := os.Stat(filepath.Join(app.dataDir, "chats", chat.ID+".json")); err != nil {
		return fail("storage", err)
	}
	logf("ok   chat saved (%q, %d messages)", saved.Title, len(saved.Messages))

	st := app.engine.Status()
	report["engineRAM"] = st.RSSBytes
	logf("ok   engine memory %s", humanBytes(st.RSSBytes))
	app.engine.Stop()
	report["ok"] = true
	b, _ := json.MarshalIndent(report, "", " ")
	_ = os.WriteFile(filepath.Join(app.dataDir, "selftest.json"), b, 0o644)
	logf("PASS")
	return 0
}

func selfTestImport(app *App, call func(method, path string, body io.Reader, ctype string) (*http.Response, error), logf func(string, ...any)) error {
	m := testModel
	installed := filepath.Join(app.modelsDir(), m.Main.Name)
	src := filepath.Join(app.dataDir, "usb-stick", "Downloaded model.gguf")
	_ = os.MkdirAll(filepath.Dir(src), 0o755)
	data, err := os.ReadFile(installed)
	if err != nil {
		return err
	}
	run := func(path string) (*ImportState, error) {
		b, _ := json.Marshal(map[string]any{"path": path})
		r, err := call("POST", "api/models/import", bytes.NewReader(b), "application/json")
		if err != nil {
			return nil, err
		}
		body, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != 200 {
			return nil, fmt.Errorf("import refused: %s", body)
		}
		for i := 0; i < 600 && app.imp.Busy(); i++ {
			time.Sleep(200 * time.Millisecond)
		}
		return app.imp.State(), nil
	}
	// damaged: one byte changed in the middle
	bad := append([]byte{}, data...)
	bad[len(bad)/2] ^= 0x5a
	if err := os.WriteFile(src, bad, 0o644); err != nil {
		return err
	}
	// The engine may have loaded the downloaded file (it starts as a download finishes), and
	// Windows can't delete an open file: stop it and retry for a moment.
	for i := 0; ; i++ {
		app.engine.Stop()
		err := os.Remove(installed)
		if err == nil {
			break
		}
		if i == 20 {
			return err
		}
		time.Sleep(500 * time.Millisecond)
	}
	st, err := run(src)
	if err != nil {
		return err
	}
	if st.Phase != "error" || fileComplete(app.modelsDir(), m.Main) {
		return fmt.Errorf("a damaged file was accepted (%s)", st.Phase)
	}
	logf("ok   import refused a damaged copy (%s)", st.Error)
	// good copy, under another name
	if err := os.WriteFile(src, data, 0o644); err != nil {
		return err
	}
	t0 := time.Now()
	st, err = run(src)
	if err != nil {
		return err
	}
	if st.Phase != "done" || !fileComplete(app.modelsDir(), m.Main) {
		return fmt.Errorf("import failed: %s %s", st.Phase, st.Error)
	}
	_ = os.RemoveAll(filepath.Dir(src))
	logf("ok   imported and verified %s from another folder in %s", m.Main.Name, time.Since(t0).Round(100*time.Millisecond))
	return nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
