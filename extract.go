package main

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/ledongthuc/pdf"
)

const maxAttachChars = 60000 // ~15k tokens: enough for a long document, still fits the context

var textExts = map[string]bool{
	".txt": true, ".md": true, ".markdown": true, ".csv": true, ".tsv": true, ".json": true, ".jsonl": true, ".xml": true,
	".html": true, ".htm": true, ".css": true, ".js": true, ".mjs": true, ".ts": true, ".tsx": true, ".jsx": true,
	".py": true, ".go": true, ".rs": true, ".java": true, ".kt": true, ".c": true, ".h": true, ".cpp": true, ".hpp": true,
	".cc": true, ".cs": true, ".php": true, ".rb": true, ".swift": true, ".sql": true, ".sh": true, ".bat": true, ".ps1": true,
	".yaml": true, ".yml": true, ".toml": true, ".ini": true, ".cfg": true, ".conf": true, ".log": true, ".tex": true,
	".srt": true, ".vtt": true, ".rtf": false, ".lua": true, ".r": true, ".m": true, ".vue": true, ".svelte": true,
}

var imageExts = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".gif": "image/gif", ".bmp": "image/bmp"}

// classify returns "image", "text", "pdf", "docx", "xlsx" or "" (unsupported).
func classify(name string, head []byte) string {
	ext := strings.ToLower(filepath.Ext(name))
	if _, ok := imageExts[ext]; ok {
		return "image"
	}
	switch ext {
	case ".pdf":
		return "pdf"
	case ".docx":
		return "docx"
	case ".xlsx":
		return "xlsx"
	case ".pptx":
		return "pptx"
	}
	if textExts[ext] {
		return "text"
	}
	ct := http.DetectContentType(head)
	if strings.HasPrefix(ct, "image/") {
		return "image"
	}
	if strings.HasPrefix(ct, "text/") || (utf8.Valid(head) && !bytes.ContainsRune(head, 0)) {
		return "text"
	}
	return ""
}

// extractText pulls readable text out of a document.
func extractText(kind string, data []byte) (string, error) {
	switch kind {
	case "text":
		s := string(data)
		if !utf8.ValidString(s) {
			s = strings.ToValidUTF8(s, "�")
		}
		return strings.TrimPrefix(s, "\ufeff"), nil
	case "pdf":
		return pdfText(data)
	case "docx":
		return ooxmlText(data, "word/document.xml", nil)
	case "pptx":
		return ooxmlText(data, "", func(n string) bool {
			return strings.HasPrefix(n, "ppt/slides/slide") && strings.HasSuffix(n, ".xml")
		})
	case "xlsx":
		return xlsxText(data)
	}
	return "", errors.New("this file type isn't supported")
}

func pdfText(data []byte) (out string, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errors.New("this PDF couldn't be read")
		}
	}()
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", errors.New("this PDF couldn't be read (it may be protected)")
	}
	var b strings.Builder
	n := r.NumPage()
	for i := 1; i <= n; i++ {
		p := r.Page(i)
		if p.V.IsNull() {
			continue
		}
		rows, err := p.GetTextByRow()
		if err != nil {
			continue
		}
		fmt.Fprintf(&b, "\n[Page %d]\n", i)
		for _, row := range rows {
			var line strings.Builder
			for _, w := range row.Content {
				line.WriteString(w.S)
			}
			if t := strings.TrimSpace(line.String()); t != "" {
				b.WriteString(t)
				b.WriteByte('\n')
			}
		}
		if b.Len() > maxAttachChars*2 {
			break
		}
	}
	s := strings.TrimSpace(b.String())
	if len(strings.Fields(s)) < 3*n && len(s) < 40 {
		return "", errors.New("this PDF has no text layer (it's probably scanned). Attach it as a picture instead")
	}
	return s, nil
}

// ooxmlText reads Word/PowerPoint XML, keeping paragraphs.
func ooxmlText(data []byte, single string, match func(string) bool) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", errors.New("this document couldn't be opened")
	}
	var b strings.Builder
	slide := 0
	for _, f := range zr.File {
		if (single != "" && f.Name != single) || (match != nil && !match(f.Name)) {
			continue
		}
		if match != nil {
			slide++
			fmt.Fprintf(&b, "\n[Slide %d]\n", slide)
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		dec := xml.NewDecoder(io.LimitReader(rc, 50<<20))
		inText := false
		for {
			tok, err := dec.Token()
			if err != nil {
				break
			}
			switch t := tok.(type) {
			case xml.StartElement:
				switch t.Name.Local {
				case "t":
					inText = true
				case "tab":
					b.WriteByte('\t')
				case "br":
					b.WriteByte('\n')
				}
			case xml.EndElement:
				switch t.Name.Local {
				case "t":
					inText = false
				case "p":
					b.WriteByte('\n')
				}
			case xml.CharData:
				if inText {
					b.Write(t)
				}
			}
		}
		rc.Close()
	}
	return strings.TrimSpace(b.String()), nil
}

// xlsxText turns sheets into tab-separated rows.
func xlsxText(data []byte) (string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", errors.New("this spreadsheet couldn't be opened")
	}
	var shared []string
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
	}
	if f, ok := files["xl/sharedStrings.xml"]; ok {
		rc, _ := f.Open()
		dec := xml.NewDecoder(rc)
		var cur strings.Builder
		in := false
		for {
			tok, err := dec.Token()
			if err != nil {
				break
			}
			switch t := tok.(type) {
			case xml.StartElement:
				if t.Name.Local == "si" {
					cur.Reset()
				} else if t.Name.Local == "t" {
					in = true
				}
			case xml.EndElement:
				if t.Name.Local == "si" {
					shared = append(shared, cur.String())
				} else if t.Name.Local == "t" {
					in = false
				}
			case xml.CharData:
				if in {
					cur.Write(t)
				}
			}
		}
		rc.Close()
	}
	var b strings.Builder
	for i := 1; i < 200; i++ {
		f, ok := files[fmt.Sprintf("xl/worksheets/sheet%d.xml", i)]
		if !ok {
			break
		}
		fmt.Fprintf(&b, "\n[Sheet %d]\n", i)
		rc, _ := f.Open()
		dec := xml.NewDecoder(rc)
		var cellType string
		inV, inIs := false, false
		var row []string
		for {
			tok, err := dec.Token()
			if err != nil {
				break
			}
			switch t := tok.(type) {
			case xml.StartElement:
				switch t.Name.Local {
				case "row":
					row = row[:0]
				case "c":
					cellType = ""
					for _, a := range t.Attr {
						if a.Name.Local == "t" {
							cellType = a.Value
						}
					}
				case "v":
					inV = true
				case "is":
					inIs = true
				}
			case xml.EndElement:
				switch t.Name.Local {
				case "row":
					b.WriteString(strings.Join(row, "\t"))
					b.WriteByte('\n')
				case "v":
					inV = false
				case "is":
					inIs = false
				}
			case xml.CharData:
				v := string(t)
				if inV {
					if cellType == "s" {
						var idx int
						fmt.Sscanf(v, "%d", &idx)
						if idx >= 0 && idx < len(shared) {
							v = shared[idx]
						}
					}
					row = append(row, v)
				} else if inIs {
					row = append(row, v)
				}
			}
		}
		rc.Close()
		if b.Len() > maxAttachChars*2 {
			break
		}
	}
	return strings.TrimSpace(b.String()), nil
}
