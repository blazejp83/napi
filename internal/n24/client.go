// Package n24 searches Napisy24.pl for subtitles that match a video file.
//
// The protocol is the one the official Napisy24 Windows client uses
// (CheckSub2.php), recovered from that client and checked against the live
// server; see docs/spec-napisy24.md. The server matches on the OpenSubtitles
// moviehash, needs no login and serves Polish subtitles only.
package n24

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strconv"
	"time"

	"github.com/blazejp83/napi/internal/napi"
)

const (
	DefaultBaseURL = "http://napisy24.pl/run/"
	userAgent      = "napi-go/0.1 (+https://github.com/blazejp83/napi)"
	// MinSize is the smallest file the official client looks up: it does not
	// hash files under 10 MiB, so neither does napi.
	MinSize = 10 * 1024 * 1024
)

// ErrNotFound means Napisy24 has no subtitles for the file. With OK-1 the
// Result returned alongside it still describes the film.
var ErrNotFound = errors.New("subtitles not found on Napisy24")

// Query identifies a video file.
type Query struct {
	MovieHash string // OpenSubtitles moviehash, 16 hex digits (the match key)
	NapiHash  string // NapiProjekt MD5 of the first 10 MiB (sent, not required)
	Size      int64
	FileName  string // base name of the video
}

// Client posts to CheckSub2.php.
type Client struct {
	BaseURL string
	// Version is sent as postVer; napi identifies itself rather than posing
	// as the official client (the server accepts any value).
	Version string
	HTTP    *http.Client
}

func NewClient(baseURL, version string) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Client{BaseURL: baseURL, Version: "napi " + version, HTTP: &http.Client{Timeout: 30 * time.Second}}
}

// Check looks a file up. It returns the subtitles with the film's details,
// ErrNotFound (possibly with details) or an error; network failures and 5xx
// replies are *napi.TemporaryError so callers can retry them.
func (c *Client) Check(ctx context.Context, q Query) (*Result, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	fields := []struct{ name, value string }{
		{"postAction", "CheckSub"},
		{"postVer", c.Version},
		{"fh", Encode(q.MovieHash)},
		{"md", Encode(q.NapiHash)},
		{"fs", Encode(strconv.FormatInt(q.Size, 10))},
		{"fn", Encode(q.FileName)},
		{"nl", Encode("pl")},
	}
	for _, f := range fields {
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"`, f.name))
		h.Set("Content-Transfer-Encoding", "8bit")
		part, err := w.CreatePart(h)
		if err != nil {
			return nil, err
		}
		io.WriteString(part, f.value)
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"CheckSub2.php", &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, &napi.TemporaryError{Err: err}
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, &napi.TemporaryError{Err: err}
	}
	if resp.StatusCode >= 500 {
		return nil, &napi.TemporaryError{Err: fmt.Errorf("Napisy24 returned HTTP %d", resp.StatusCode)}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Napisy24 returned HTTP %d", resp.StatusCode)
	}
	return parseReply(data)
}
