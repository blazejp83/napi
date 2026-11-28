package n24

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
)

// Result is what Napisy24 says about a file.
type Result struct {
	Status string // "OK-0", "OK-1", "OK-2" (an "i" suffix is dropped)
	Title  string
	Year   int
	IMDbID int // numeric part of tt…, 0 if unknown
	// Translator, Correction and Uploader are the credits of the subtitles.
	Translator, Correction, Uploader string
	SubtitleID                       string // napisId, "" or "0" when unknown
	// FileName and Content are the subtitle file from the ZIP (OK-2 only),
	// in its original encoding. FileName shows which release it was made for.
	FileName string
	Content  []byte
}

// subtitleExts are the ZIP entries taken as subtitles; the archive can also
// hold a Napisy24.pl.url shortcut.
var subtitleExts = map[string]bool{".srt": true, ".txt": true, ".sub": true, ".ass": true,
	".ssa": true, ".vtt": true, ".mpl": true, ".smi": true}

// parseReply reads "OK-2|key:value|…||" followed, for OK-2, by a ZIP.
func parseReply(data []byte) (*Result, error) {
	end := bytes.Index(data, []byte("||"))
	if end < 0 || !bytes.HasPrefix(data, []byte("OK-")) {
		return nil, fmt.Errorf("unexpected Napisy24 reply %q", preview(data))
	}
	header := string(data[:end])
	status, rest, _ := strings.Cut(header, "|")
	r := &Result{Status: strings.TrimSuffix(status, "i")}
	fields := map[string]string{}
	for _, kv := range strings.Split(rest, "|") {
		if k, v, ok := strings.Cut(kv, ":"); ok {
			fields[k] = strings.ReplaceAll(strings.TrimSpace(v), "&#x27;", "'")
		}
	}
	r.Title = fields["ftitle"]
	r.Year, _ = strconv.Atoi(fields["fyear"])
	r.IMDbID, _ = strconv.Atoi(fields["fimdb"])
	if r.IMDbID == 0 {
		r.IMDbID, _ = strconv.Atoi(fields["imdb"])
	}
	r.Translator, r.Correction, r.Uploader = fields["ftlumacz"], fields["fkorekta"], fields["fwstawil"]
	r.SubtitleID = fields["napisId"]

	switch r.Status {
	case "OK-2":
	case "OK-0", "OK-1":
		return r, ErrNotFound
	default:
		return nil, fmt.Errorf("unexpected Napisy24 status %q", status)
	}
	zipData := data[end+2:]
	if !bytes.HasPrefix(zipData, []byte("PK")) {
		return r, fmt.Errorf("Napisy24 reply has no subtitle archive")
	}
	zr, err := zip.NewReader(bytes.NewReader(zipData), int64(len(zipData)))
	if err != nil {
		return r, fmt.Errorf("Napisy24 subtitle archive: %w", err)
	}
	for _, f := range zr.File {
		if f.FileInfo().IsDir() || !subtitleExts[strings.ToLower(path.Ext(f.Name))] {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return r, fmt.Errorf("Napisy24 subtitle archive: %w", err)
		}
		content, err := io.ReadAll(io.LimitReader(rc, 8<<20))
		rc.Close()
		if err != nil {
			return r, fmt.Errorf("Napisy24 subtitle archive: %w", err)
		}
		r.FileName, r.Content = path.Base(f.Name), content
		return r, nil
	}
	return r, fmt.Errorf("Napisy24 subtitle archive holds no subtitles")
}

func preview(b []byte) string {
	if len(b) > 80 {
		b = b[:80]
	}
	return string(b)
}
