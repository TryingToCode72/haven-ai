package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

type GenerateRequest struct {
	Content     string       `json:"content"`
	Attachments []Attachment `json:"attachments"`
	Think       bool         `json:"think"`
	Regenerate  bool         `json:"regenerate"`
	EditID      string       `json:"editId"`
}

type event map[string]any

// sse writes one Server-Sent Event and flushes it.
type sse struct {
	w http.ResponseWriter
	f http.Flusher
}

func (s sse) send(ev event) {
	b, _ := json.Marshal(ev)
	fmt.Fprintf(s.w, "data: %s\n\n", b)
	if s.f != nil {
		s.f.Flush()
	}
}

var reMdStrip = regexp.MustCompile("[`*_#>\\[\\]]+")

func makeTitle(content string, atts []Attachment) string {
	t := strings.TrimSpace(content)
	if i := strings.IndexByte(t, '\n'); i >= 0 {
		t = t[:i]
	}
	t = strings.Join(strings.Fields(reMdStrip.ReplaceAllString(t, "")), " ")
	if t == "" && len(atts) > 0 {
		t = atts[0].Name
	}
	if t == "" {
		return "New chat"
	}
	if utf8.RuneCountInString(t) > 52 {
		r := []rune(t)[:52]
		s := string(r)
		if i := strings.LastIndexByte(s, ' '); i > 24 {
			s = s[:i]
		}
		t = strings.TrimRight(s, " ,.;:-") + "…"
	}
	// capitalise first letter
	r := []rune(t)
	if len(r) > 0 && r[0] >= 'a' && r[0] <= 'z' {
		r[0] -= 32
	}
	return string(r)
}

func (a *App) systemPrompt(m CatalogModel, st Settings, hasVision bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "You are Haven, a helpful, friendly and precise AI assistant. You run privately on the user's own computer (model: %s), so nothing they share leaves their PC. You can't browse the internet or see files unless the user attaches them.", m.Name)
	fmt.Fprintf(&b, "\nToday is %s.", time.Now().Format("Monday, 2 January 2006"))
	b.WriteString("\nAnswer in the user's language. Use Markdown when it helps: short paragraphs, headings for long answers, lists, tables, and fenced code blocks with a language tag. Write formulas in LaTeX between $...$ or $$...$$ (plain numbers and prices need no LaTeX). Be direct; don't pad answers.")
	if !hasVision {
		b.WriteString("\nYou can't see images in this conversation.")
	}
	if s, ok := styles[st.Style]; ok {
		b.WriteString("\n\nAnswer style: ")
		b.WriteString(s)
	}
	if n := strings.TrimSpace(st.Name); n != "" {
		fmt.Fprintf(&b, "\nThe user's name is %s.", n)
	}
	if ins := strings.TrimSpace(st.Instructions); ins != "" {
		b.WriteString("\n\nThe user's custom instructions (follow them):\n")
		b.WriteString(ins)
	}
	if st.MemoryOn && len(st.Memories) > 0 {
		b.WriteString("\n\nThings the user asked you to remember about them:")
		for _, mem := range st.Memories {
			b.WriteString("\n- ")
			b.WriteString(mem.Text)
		}
	}
	return b.String()
}

// styles change how answers are written (chosen from the composer).
var styles = map[string]string{
	"concise":     "Be brief. Give the answer first in as few words as it needs, then stop. No introductions, no summaries, no follow-up offers.",
	"explanatory": "Teach. Explain the reasoning step by step, define terms the first time they appear, and add a short example where it helps understanding.",
	"formal":      "Write in a clear, professional and polished tone suitable for business documents. Use complete sentences and avoid slang and emoji.",
	"simple":      "Use plain, everyday words and short sentences, as if writing for someone reading in their second language. Avoid jargon; if a technical term is needed, explain it.",
}

// estimateTokens is deliberately conservative (about 3 characters per token).
func estimateTokens(s string) int { return len(s)/3 + 4 }

const imageTokens = 800

func (a *App) attachmentText(chatID string, att Attachment) string {
	p := a.store.FindAttachment(chatID, att.ID, ".txt")
	if p == "" {
		return ""
	}
	b, _ := os.ReadFile(p)
	return string(b)
}

func (a *App) imageDataURL(chatID string, att Attachment) string {
	p := a.store.FindAttachment(chatID, att.ID, ".bin")
	if p == "" {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	mime := att.Mime
	if mime == "" {
		mime = "image/png"
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(b)
}

type apiMsg struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

// buildMessages turns the chat into OpenAI-style messages that fit the context.
func (a *App) buildMessages(chat *Chat, sys string, ctxTokens, reserve int, vision bool) ([]apiMsg, int) {
	budget := ctxTokens - reserve - estimateTokens(sys)
	type built struct {
		msg    apiMsg
		tokens int
	}
	var rev []built
	used := 0
	for i := len(chat.Messages) - 1; i >= 0; i-- {
		m := chat.Messages[i]
		if m.Role == "assistant" && strings.TrimSpace(m.Content) == "" {
			continue
		}
		last := i == len(chat.Messages)-1
		var bm built
		if m.Role == "user" {
			var docs strings.Builder
			var images []string
			for _, att := range m.Attachments {
				switch att.Kind {
				case "text":
					txt := a.attachmentText(chat.ID, att)
					if !last && len(txt) > 4000 && used > budget/2 {
						// older long documents get shortened when space runs low
						txt = txt[:4000] + "\n[...document shortened to save memory...]"
					}
					fmt.Fprintf(&docs, "<document name=%q>\n%s\n</document>\n\n", att.Name, txt)
				case "image":
					if vision {
						if u := a.imageDataURL(chat.ID, att); u != "" {
							images = append(images, u)
						}
					} else {
						fmt.Fprintf(&docs, "[The user attached an image, %q, but image support isn't available with this model.]\n\n", att.Name)
					}
				}
			}
			text := docs.String() + m.Content
			bm.tokens = estimateTokens(text) + len(images)*imageTokens
			if len(images) > 0 {
				parts := []map[string]any{}
				for _, u := range images {
					parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": u}})
				}
				parts = append(parts, map[string]any{"type": "text", "text": text})
				bm.msg = apiMsg{"user", parts}
			} else {
				bm.msg = apiMsg{"user", text}
			}
			if last && used+bm.tokens > budget && len(images) == 0 {
				// The newest message alone is too long: cut its text to fit.
				keep := max(2000, (budget-used)*3)
				if keep < len(text) {
					text = text[:keep] + "\n[...cut here: the rest didn't fit in the model's memory...]"
					bm.msg.Content = text
					bm.tokens = estimateTokens(text)
				}
			}
		} else {
			bm.msg = apiMsg{"assistant", m.Content}
			bm.tokens = estimateTokens(m.Content)
		}
		if !last && used+bm.tokens > budget {
			break
		}
		used += bm.tokens
		rev = append(rev, bm)
	}
	out := []apiMsg{{"system", sys}}
	// the first kept message must be a user message
	for len(rev) > 0 && rev[len(rev)-1].msg.Role != "user" {
		rev = rev[:len(rev)-1]
	}
	for i := len(rev) - 1; i >= 0; i-- {
		out = append(out, rev[i].msg)
	}
	return out, used
}

func chatHasImages(c *Chat) bool {
	for _, m := range c.Messages {
		for _, at := range m.Attachments {
			if at.Kind == "image" {
				return true
			}
		}
	}
	return false
}

// generate handles one send/regenerate/edit and streams the reply.
func (a *App) generate(w http.ResponseWriter, r *http.Request, chatID string) {
	var req GenerateRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		httpError(w, 400, "bad request")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	fl, _ := w.(http.Flusher)
	out := sse{w, fl}

	st := a.store.Settings()
	model, ok := lookupModel(a.modelsDir(), st.ModelID)
	if !ok || !fileComplete(a.modelsDir(), model.Main) {
		out.send(event{"t": "error", "error": "No model is ready yet. Download one in Models first."})
		return
	}

	// 1. record the user's turn
	var userMsg Message
	var prevAnswer *Message // the answer being regenerated: it becomes an earlier version
	chat, err := a.store.Mutate(chatID, true, func(c *Chat) error {
		switch {
		case req.Regenerate:
			// drop everything after the last user message
			for len(c.Messages) > 0 && c.Messages[len(c.Messages)-1].Role != "user" {
				if prevAnswer == nil && c.Messages[len(c.Messages)-1].Content != "" {
					p := c.Messages[len(c.Messages)-1]
					prevAnswer = &p
				}
				c.Messages = c.Messages[:len(c.Messages)-1]
			}
			if len(c.Messages) == 0 {
				return errors.New("nothing to regenerate")
			}
			userMsg = c.Messages[len(c.Messages)-1]
		case req.EditID != "":
			idx := -1
			for i, m := range c.Messages {
				if m.ID == req.EditID && m.Role == "user" {
					idx = i
				}
			}
			if idx < 0 {
				return errors.New("message not found")
			}
			userMsg = c.Messages[idx]
			userMsg.Content = req.Content
			userMsg.Created = now()
			c.Messages = append(c.Messages[:idx], userMsg)
		default:
			if strings.TrimSpace(req.Content) == "" && len(req.Attachments) == 0 {
				return errors.New("empty message")
			}
			for _, at := range req.Attachments {
				if !validID(at.ID) {
					return errors.New("bad attachment")
				}
				_ = a.store.MoveAttachment(at.ID, c.ID)
			}
			userMsg = Message{ID: newID("m"), Role: "user", Content: req.Content, Attachments: req.Attachments, Created: now()}
			c.Messages = append(c.Messages, userMsg)
		}
		if c.Title == "" {
			c.Title = makeTitle(c.Messages[0].Content, c.Messages[0].Attachments)
		}
		return nil
	})
	if err != nil {
		out.send(event{"t": "error", "error": err.Error()})
		return
	}
	asst := Message{ID: newID("m"), Role: "assistant", Created: now(), Stats: &Stats{Model: model.Name}}
	out.send(event{"t": "start", "user": userMsg, "assistant": asst, "title": chat.Title})

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	a.setCancel(chatID, cancel)
	defer a.setCancel(chatID, nil)

	// 2. one generation at a time
	if !a.engine.busy.TryLock() {
		out.send(event{"t": "status", "s": "queued"})
		for !a.engine.busy.TryLock() {
			select {
			case <-ctx.Done():
				return
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
	defer a.engine.busy.Unlock()

	// 3. make sure the right engine is running (with image support if needed)
	needVision := chatHasImages(chat) && model.Vision.Name != "" && fileComplete(a.modelsDir(), model.Vision)
	cfg := a.engineConfig(st, model, needVision || a.engine.Config().VisionPath != "" && a.engine.Config().ModelID == model.ID)
	if a.engine.Config() != cfg || a.engine.Status().State != "ready" {
		a.engine.Ensure(cfg)
	}
	if a.engine.Status().State != "ready" {
		s := "loading"
		if needVision && !a.engine.Status().Vision {
			s = "vision"
		}
		out.send(event{"t": "status", "s": s, "expect": a.engine.Status().ExpectSecs})
		if err := a.engine.WaitReady(ctx); err != nil {
			a.finishWithError(chatID, asst, prevAnswer, out, err)
			return
		}
	}

	// 4. build the prompt
	think := req.Think && model.Think
	maxTok := 4096
	if think {
		maxTok = 8192
	}
	reserve := min(maxTok, cfg.Ctx/3)
	sys := a.systemPrompt(model, st, cfg.VisionPath != "")
	msgs, _ := a.buildMessages(chat, sys, cfg.Ctx, reserve, cfg.VisionPath != "")
	samp := model.Chat
	if think {
		samp = model.Thinking
	}
	temp := samp.Temp
	if st.Temperature >= 0 {
		temp = st.Temperature
	}
	body := map[string]any{
		"messages":             msgs,
		"stream":               true,
		"return_progress":      true,
		"temperature":          temp,
		"top_p":                samp.TopP,
		"top_k":                samp.TopK,
		"min_p":                samp.MinP,
		"presence_penalty":     samp.Presence,
		"max_tokens":           reserve,
		"timings_per_token":    false,
		"chat_template_kwargs": map[string]any{"enable_thinking": think},
		"cache_prompt":         true,
	}
	bb, _ := json.Marshal(body)
	hreq, _ := http.NewRequestWithContext(ctx, "POST", a.engine.BaseURL()+"/v1/chat/completions", bytes.NewReader(bb))
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Authorization", "Bearer "+a.engine.APIKey())
	start := time.Now()
	resp, err := http.DefaultClient.Do(hreq)
	if err != nil {
		a.finishWithError(chatID, asst, prevAnswer, out, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		b := new(bytes.Buffer)
		b.ReadFrom(resp.Body)
		_ = json.Unmarshal(b.Bytes(), &e)
		msg := e.Error.Message
		if msg == "" {
			msg = strings.TrimSpace(b.String())
		}
		if strings.Contains(msg, "exceeds the available context") || strings.Contains(msg, "context size") {
			msg = "This conversation is too long for the model's memory. Start a new chat, or raise the memory size in Settings."
		}
		a.finishWithError(chatID, asst, prevAnswer, out, errors.New(msg))
		return
	}

	// 5. stream tokens through
	var content, reasoning strings.Builder
	var thinkStart, thinkEnd time.Time
	lastFlush := time.Now()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	var final struct {
		Timings *struct {
			PromptN  int     `json:"prompt_n"`
			PredN    int     `json:"predicted_n"`
			PredPerS float64 `json:"predicted_per_second"`
			PredMs   float64 `json:"predicted_ms"`
			PromptMs float64 `json:"prompt_ms"`
		} `json:"timings"`
	}
	pendingC, pendingR := "", ""
	flush := func() {
		if pendingR != "" {
			out.send(event{"t": "r", "d": pendingR})
			pendingR = ""
		}
		if pendingC != "" {
			out.send(event{"t": "c", "d": pendingC})
			pendingC = ""
		}
		lastFlush = time.Now()
	}
	finish := ""
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					Reasoning string `json:"reasoning_content"`
				} `json:"delta"`
				Finish *string `json:"finish_reason"`
			} `json:"choices"`
			Progress *struct {
				Total     int `json:"total"`
				Cache     int `json:"cache"`
				Processed int `json:"processed"`
			} `json:"prompt_progress"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		if chunk.Progress != nil && chunk.Progress.Total > 0 {
			todo := chunk.Progress.Total - chunk.Progress.Cache
			if todo > 64 {
				out.send(event{"t": "status", "s": "reading", "done": chunk.Progress.Processed - chunk.Progress.Cache, "total": todo})
			}
		}
		_ = json.Unmarshal([]byte(data), &final)
		for _, ch := range chunk.Choices {
			if d := ch.Delta.Reasoning; d != "" {
				if thinkStart.IsZero() {
					thinkStart = time.Now()
				}
				reasoning.WriteString(d)
				pendingR += d
			}
			if d := ch.Delta.Content; d != "" {
				if !thinkStart.IsZero() && thinkEnd.IsZero() {
					thinkEnd = time.Now()
				}
				content.WriteString(d)
				pendingC += d
			}
			if ch.Finish != nil {
				finish = *ch.Finish
			}
		}
		if time.Since(lastFlush) > 40*time.Millisecond {
			flush()
		}
	}
	flush()
	stopped := ctx.Err() != nil
	asst.Content = strings.TrimSpace(content.String())
	asst.Reasoning = strings.TrimSpace(reasoning.String())
	asst.Stopped = stopped
	if !thinkStart.IsZero() {
		if thinkEnd.IsZero() {
			thinkEnd = time.Now()
		}
		asst.Stats.ThinkMs = thinkEnd.Sub(thinkStart).Milliseconds()
	}
	asst.Stats.Ms = time.Since(start).Milliseconds()
	if final.Timings != nil {
		asst.Stats.Tokens = final.Timings.PredN
		asst.Stats.TPS = final.Timings.PredPerS
		asst.Stats.PromptTokens = final.Timings.PromptN
	}
	if finish == "length" && !stopped {
		asst.Error = "The reply hit its length limit. Ask it to continue if you need more."
	}
	if err := sc.Err(); err != nil && !stopped && asst.Content == "" {
		asst.Error = "The engine stopped answering: " + err.Error()
	}
	if asst.Content == "" && asst.Reasoning == "" && asst.Error == "" && !stopped {
		asst.Error = "The model returned an empty answer. Try again."
	}
	if asst.Content != "" {
		asst = addVersion(prevAnswer, asst)
	} else if prevAnswer != nil {
		// nothing new came out: keep the earlier answer, with a note
		keep := *prevAnswer
		keep.Error = asst.Error
		if keep.Error == "" && stopped {
			keep.Error = "Stopped before a new answer was written. This is the earlier answer."
		}
		asst = keep
	}
	_, _ = a.store.Mutate(chatID, true, func(c *Chat) error {
		c.Messages = append(c.Messages, asst)
		return nil
	})
	// the client may have gone away when stopped; write anyway (ignored if closed)
	out.send(event{"t": "done", "message": asst})
}

func (a *App) finishWithError(chatID string, asst Message, prev *Message, out sse, err error) {
	if errors.Is(err, context.Canceled) {
		asst.Stopped = true
		asst.Error = ""
	} else {
		asst.Error = err.Error()
	}
	if prev != nil {
		// regenerating failed: the earlier answer stays
		keep := *prev
		keep.Error = asst.Error
		asst = keep
	}
	_, _ = a.store.Mutate(chatID, true, func(c *Chat) error {
		c.Messages = append(c.Messages, asst)
		return nil
	})
	out.send(event{"t": "done", "message": asst})
}

func (a *App) engineConfig(st Settings, m CatalogModel, vision bool) EngineConfig {
	dir := a.modelsDir()
	cfg := EngineConfig{ModelID: m.ID, ModelPath: filepath.Join(dir, m.Main.Name), Ctx: st.ContextSize}
	if cfg.Ctx < 2048 {
		cfg.Ctx = 16384
	}
	if vision && m.Vision.Name != "" && fileComplete(dir, m.Vision) {
		cfg.VisionPath = filepath.Join(dir, m.Vision.Name)
	}
	phys, perf := cpuCores()
	if st.Threads > 0 {
		cfg.Threads = st.Threads
	} else if perf > 0 {
		// Generation is limited by memory speed: the fast cores are enough,
		// and leaving the rest free keeps the PC responsive.
		cfg.Threads = max(perf, min(4, phys))
	}
	if phys > 0 {
		cfg.BatchThr = phys // reading the prompt benefits from every core
	}
	return cfg
}
