package main

// Backups: every chat, its attachments and your memories in one .zip, so
// Haven's history can move to another PC (or be kept safe) without internet.

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

type backupProfile struct {
	App          string   `json:"app"`
	Version      string   `json:"version"`
	Created      int64    `json:"created"`
	Name         string   `json:"name"`
	Instructions string   `json:"instructions"`
	Memories     []Memory `json:"memories"`
}

func (a *App) writeBackup(w http.ResponseWriter) {
	name := "Haven backup " + time.Now().Format("2006-01-02") + ".zip"
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	zw := zip.NewWriter(w)
	defer zw.Close()
	st := a.store.Settings()
	prof := backupProfile{App: "haven", Version: version, Created: now(), Name: st.Name, Instructions: st.Instructions, Memories: st.Memories}
	if f, err := zw.Create("profile.json"); err == nil {
		_ = json.NewEncoder(f).Encode(prof)
	}
	for _, sum := range a.store.List() {
		c, ok := a.store.Get(sum.ID)
		if !ok || len(c.Messages) == 0 {
			continue
		}
		if f, err := zw.Create("chats/" + c.ID + ".json"); err == nil {
			_ = json.NewEncoder(f).Encode(c)
		}
		for _, m := range c.Messages {
			for _, at := range m.Attachments {
				for _, ext := range []string{".bin", ".txt"} {
					p := a.store.FindAttachment(c.ID, at.ID, ext)
					if p == "" {
						continue
					}
					src, err := os.Open(p)
					if err != nil {
						continue
					}
					hdr := &zip.FileHeader{Name: "attachments/" + c.ID + "/" + at.ID + ext, Method: zip.Store}
					if ext == ".txt" {
						hdr.Method = zip.Deflate
					}
					if f, err := zw.CreateHeader(hdr); err == nil {
						_, _ = io.Copy(f, src)
					}
					src.Close()
				}
			}
		}
	}
}

type restoreResult struct {
	Chats    int `json:"chats"`
	Skipped  int `json:"skipped"`
	Memories int `json:"memories"`
}

// restoreBackup adds the chats in a backup. Chats that are already here are
// left alone, so restoring twice is harmless.
func (a *App) restoreBackup(zipPath string) (restoreResult, error) {
	var res restoreResult
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return res, errors.New("that isn't a Haven backup file")
	}
	defer zr.Close()
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	pf, ok := files["profile.json"]
	if !ok {
		return res, errors.New("that isn't a Haven backup file")
	}
	var prof backupProfile
	if err := readZipJSON(pf, &prof); err != nil || prof.App != "haven" {
		return res, errors.New("that isn't a Haven backup file")
	}
	for name, f := range files {
		if !strings.HasPrefix(name, "chats/") || !strings.HasSuffix(name, ".json") {
			continue
		}
		var c Chat
		if readZipJSON(f, &c) != nil || !validID(c.ID) || len(c.Messages) == 0 {
			continue
		}
		c.Temp = false
		// attachments first, so a restored chat never points at missing files
		for _, m := range c.Messages {
			for _, at := range m.Attachments {
				if !validID(at.ID) {
					continue
				}
				for _, ext := range []string{".bin", ".txt"} {
					if af, ok := files[path.Join("attachments", c.ID, at.ID+ext)]; ok {
						_ = extractZipFile(af, filepath.Join(a.store.attDir(c.ID), at.ID+ext))
					}
				}
			}
		}
		if a.store.Add(&c) {
			res.Chats++
		} else {
			res.Skipped++
		}
	}
	_, err = a.store.UpdateSettings(func(s *Settings) {
		have := map[string]bool{}
		for _, m := range s.Memories {
			have[strings.ToLower(strings.TrimSpace(m.Text))] = true
		}
		for _, m := range prof.Memories {
			k := strings.ToLower(strings.TrimSpace(m.Text))
			if k != "" && !have[k] {
				have[k] = true
				s.Memories = append(s.Memories, Memory{ID: newID("mem"), Text: m.Text, Created: m.Created})
				res.Memories++
			}
		}
		if strings.TrimSpace(s.Name) == "" {
			s.Name = prof.Name
		}
		if strings.TrimSpace(s.Instructions) == "" {
			s.Instructions = prof.Instructions
		}
	})
	return res, err
}

func readZipJSON(f *zip.File, v any) error {
	if f.UncompressedSize64 > 64<<20 {
		return errors.New("too large")
	}
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	return json.NewDecoder(r).Decode(v)
}

func extractZipFile(f *zip.File, dst string) error {
	if f.UncompressedSize64 > 64<<20 {
		return fmt.Errorf("%s is too large", f.Name)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, io.LimitReader(r, 64<<20))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}
