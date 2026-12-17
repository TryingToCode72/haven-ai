package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// ---------- data types ----------

type Attachment struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Kind  string `json:"kind"` // "image" or "text"
	Mime  string `json:"mime,omitempty"`
	Size  int64  `json:"size"`
	Chars int    `json:"chars,omitempty"` // extracted text length
	Note  string `json:"note,omitempty"`  // e.g. "first 60,000 characters"
}

type Stats struct {
	Model        string  `json:"model,omitempty"`
	PromptTokens int     `json:"promptTokens,omitempty"`
	Tokens       int     `json:"tokens,omitempty"`
	TPS          float64 `json:"tps,omitempty"`
	Ms           int64   `json:"ms,omitempty"`
	ThinkMs      int64   `json:"thinkMs,omitempty"`
}

type Message struct {
	ID          string       `json:"id"`
	Role        string       `json:"role"` // user | assistant
	Content     string       `json:"content"`
	Reasoning   string       `json:"reasoning,omitempty"`
	Attachments []Attachment `json:"attachments,omitempty"`
	Created     int64        `json:"created"`
	Stats       *Stats       `json:"stats,omitempty"`
	Stopped     bool         `json:"stopped,omitempty"`
	Error       string       `json:"error,omitempty"`
}

type Chat struct {
	ID       string    `json:"id"`
	Title    string    `json:"title"`
	Created  int64     `json:"created"`
	Updated  int64     `json:"updated"`
	Pinned   bool      `json:"pinned,omitempty"`
	Messages []Message `json:"messages"`
}

type ChatSummary struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Created int64  `json:"created"`
	Updated int64  `json:"updated"`
	Pinned  bool   `json:"pinned,omitempty"`
	Count   int    `json:"count"`
}

type Memory struct {
	ID      string `json:"id"`
	Text    string `json:"text"`
	Created int64  `json:"created"`
}

type Settings struct {
	Onboarded     bool     `json:"onboarded"`
	Theme         string   `json:"theme"`     // system | light | dark
	FontScale     float64  `json:"fontScale"` // 0.9 .. 1.25
	Name          string   `json:"name"`
	Instructions  string   `json:"instructions"`
	MemoryOn      bool     `json:"memoryOn"`
	Memories      []Memory `json:"memories"`
	ModelID       string   `json:"modelId"`
	ModelsDir     string   `json:"modelsDir"`
	ContextSize   int      `json:"contextSize"` // tokens
	Threads       int      `json:"threads"`     // 0 = auto
	Temperature   float64  `json:"temperature"` // <0 = model default
	ThinkDefault  bool     `json:"thinkDefault"`
	EnterToSend   bool     `json:"enterToSend"`
	ReduceMotion  bool     `json:"reduceMotion"`
	WindowW       int      `json:"windowW,omitempty"`
	WindowH       int      `json:"windowH,omitempty"`
	SidebarClosed bool     `json:"sidebarClosed"`
}

func defaultSettings() Settings {
	return Settings{
		Theme:       "system",
		FontScale:   1,
		MemoryOn:    true,
		Memories:    []Memory{},
		ContextSize: 16384,
		Temperature: -1,
		EnterToSend: true,
	}
}

// ---------- store ----------

type Store struct {
	dir      string
	mu       sync.Mutex
	chats    map[string]*Chat
	settings Settings
}

func newID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func now() int64 { return time.Now().UnixMilli() }

func OpenStore(dir string) (*Store, error) {
	s := &Store{dir: dir, chats: map[string]*Chat{}, settings: defaultSettings()}
	for _, d := range []string{"chats", "attachments"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			return nil, err
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "settings.json")); err == nil {
		st := defaultSettings()
		if json.Unmarshal(b, &st) == nil {
			if st.Memories == nil {
				st.Memories = []Memory{}
			}
			s.settings = st
		}
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "chats"))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, "chats", e.Name()))
		if err != nil {
			continue
		}
		var c Chat
		if json.Unmarshal(b, &c) == nil && c.ID != "" {
			s.chats[c.ID] = &c
		}
	}
	return s, nil
}

func writeJSONAtomic(path string, v any) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (s *Store) Settings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.settings
	st.Memories = append([]Memory{}, s.settings.Memories...)
	return st
}

func (s *Store) UpdateSettings(f func(*Settings)) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(&s.settings)
	if s.settings.Memories == nil {
		s.settings.Memories = []Memory{}
	}
	err := writeJSONAtomic(filepath.Join(s.dir, "settings.json"), s.settings)
	st := s.settings
	st.Memories = append([]Memory{}, s.settings.Memories...)
	return st, err
}

func (s *Store) chatPath(id string) string { return filepath.Join(s.dir, "chats", id+".json") }

func validID(id string) bool {
	if id == "" || len(id) > 64 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

func (s *Store) saveLocked(c *Chat) error { return writeJSONAtomic(s.chatPath(c.ID), c) }

func (s *Store) List() []ChatSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ChatSummary, 0, len(s.chats))
	for _, c := range s.chats {
		out = append(out, ChatSummary{c.ID, c.Title, c.Created, c.Updated, c.Pinned, len(c.Messages)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Updated > out[j].Updated })
	return out
}

func cloneChat(c *Chat) *Chat {
	cc := *c
	cc.Messages = append([]Message{}, c.Messages...)
	return &cc
}

func (s *Store) Get(id string) (*Chat, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.chats[id]
	if !ok {
		return nil, false
	}
	return cloneChat(c), true
}

func (s *Store) Create() *Chat {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := now()
	c := &Chat{ID: newID("c"), Title: "", Created: t, Updated: t, Messages: []Message{}}
	s.chats[c.ID] = c
	// not written to disk until it has a message
	return cloneChat(c)
}

// Mutate applies f to the chat and saves it.
func (s *Store) Mutate(id string, touch bool, f func(*Chat) error) (*Chat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.chats[id]
	if !ok {
		return nil, errors.New("chat not found")
	}
	if err := f(c); err != nil {
		return nil, err
	}
	if touch {
		c.Updated = now()
	}
	if len(c.Messages) > 0 {
		if err := s.saveLocked(c); err != nil {
			return nil, err
		}
	}
	return cloneChat(c), nil
}

func (s *Store) Delete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.chats, id)
	_ = os.Remove(s.chatPath(id))
	if validID(id) {
		_ = os.RemoveAll(filepath.Join(s.dir, "attachments", id))
	}
}

func (s *Store) DeleteAll() {
	s.mu.Lock()
	ids := make([]string, 0, len(s.chats))
	for id := range s.chats {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	for _, id := range ids {
		s.Delete(id)
	}
}

type SearchHit struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Updated int64  `json:"updated"`
	Snippet string `json:"snippet"`
}

func (s *Store) Search(q string) []SearchHit {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return []SearchHit{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var hits []SearchHit
	for _, c := range s.chats {
		if len(c.Messages) == 0 {
			continue
		}
		snip := ""
		found := strings.Contains(strings.ToLower(c.Title), q)
		for _, m := range c.Messages {
			lc := strings.ToLower(m.Content)
			if i := strings.Index(lc, q); i >= 0 {
				found = true
				snip = snippet(m.Content, i, len(q))
				break
			}
		}
		if found {
			hits = append(hits, SearchHit{c.ID, c.Title, c.Updated, snip})
		}
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].Updated > hits[j].Updated })
	if len(hits) > 50 {
		hits = hits[:50]
	}
	if hits == nil {
		hits = []SearchHit{}
	}
	return hits
}

func snippet(s string, i, n int) string {
	r := []rune(s)
	// convert byte index to rune index (approximate for lowercase-folded strings)
	ri := len([]rune(s[:min(i, len(s))]))
	start := max(0, ri-40)
	end := min(len(r), ri+n+80)
	out := strings.Join(strings.Fields(string(r[start:end])), " ")
	if start > 0 {
		out = "…" + out
	}
	if end < len(r) {
		out += "…"
	}
	return out
}

// Attachment files live in attachments/<chatID or "pending">/<attID>.bin and .txt
func (s *Store) attDir(chatID string) string {
	return filepath.Join(s.dir, "attachments", chatID)
}

func (s *Store) MoveAttachment(attID, toChat string) error {
	src := s.attDir("pending")
	dst := s.attDir(toChat)
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for _, ext := range []string{".bin", ".txt", ".json"} {
		p := filepath.Join(src, attID+ext)
		if _, err := os.Stat(p); err == nil {
			if err := os.Rename(p, filepath.Join(dst, attID+ext)); err != nil {
				return err
			}
		}
	}
	return nil
}

// FindAttachment looks in the chat's folder and in pending.
func (s *Store) FindAttachment(chatID, attID, ext string) string {
	for _, d := range []string{chatID, "pending"} {
		if d == "" {
			continue
		}
		p := filepath.Join(s.attDir(d), attID+ext)
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}
