package n24

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/blazejp83/napi/internal/napi"
	"github.com/blazejp83/napi/internal/osdb"
)

// Vectors from an independent implementation of the routine decompiled
// from Napisy24.exe (FUN_00b10000).
func TestEncode(t *testing.T) {
	for in, want := range map[string]string{
		"a49d96a2edc38ba5":      "4A0121103C9B87B58DD195A1EBB1B7E1",
		"pl":                    "EFF0",
		"6244448786":            "D5E8888897ACBBBCB1B6",
		"Zażółć gęślą jaźń.mkv": "4E6485ED51E0012908B6947F3AD890452B7C37E2DA",
	} {
		if got := Encode(in); got != want {
			t.Errorf("Encode(%q) = %s, want %s", in, got, want)
		}
		if back, err := Decode(want); err != nil || back != in {
			t.Errorf("Decode(%s) = %q, %v", want, back, err)
		}
	}
	if got := Encode("film ☃.mkv"); got == "" {
		t.Error("characters outside cp1250 must not empty the field")
	}
}

// Reply headers as captured from the live server on 2026-11-28.
const (
	hdrOK2  = "OK-2|res:1920x960|time:01:54:02|fps:23.976|imdb:1517268|ilea:6|ftitle:Barbie|fyear:2023|fgenres:Adventure|fwstawil:Kielbi|ftlumacz:Jakub Kowalczyk, Tomasz Robaczewski|fkorekta:|fcover:https://m.media-amazon.com/x.jpg|fimdb:1517268|napisId:128742|lp:280938747|tlId:|tlPrc:|tlInfo:||"
	hdrOK2i = "OK-2i|res:1920x800|time:02:21:42|fps:24.000|imdb:0|ilea:1|ftitle:|fyear:|fgenres:|fwstawil:|ftlumacz:|fkorekta:|fcover:|fimdb:0|napisId:0|lp:300113963|tlId:|tlPrc:|tlInfo:||"
	hdrOK1  = "OK-1|res:1920x1040|time:02:01:49|fps:23.976|imdb:7286456|ilea:0|ftitle:Joker|fyear:2019|fgenres:|fcover:https://m.media-amazon.com/y.jpg|fimdb:7286456|ftlumacz:|tlId:|tlPrc:|tlInfo:|lp:207442505||"
	hdrOK0  = "OK-0|lp:530671832||"
	srt     = "1\r\n00:01:08,485 --> 00:01:10,320\r\nOd zarania dziejów,\r\n"
)

func zipOf(t *testing.T, files ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for i := 0; i+1 < len(files); i += 2 {
		f, _ := w.Create(files[i])
		io.WriteString(f, files[i+1])
	}
	w.Close()
	return b.Bytes()
}

func TestParseReply(t *testing.T) {
	withZip := func(h string, files ...string) []byte { return append([]byte(h), zipOf(t, files...)...) }

	r, err := parseReply(withZip(hdrOK2, "Napisy24.pl.url", "[InternetShortcut]", "Barbie.srt", srt))
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != "OK-2" || r.Title != "Barbie" || r.Year != 2023 || r.IMDbID != 1517268 ||
		r.SubtitleID != "128742" || r.Translator != "Jakub Kowalczyk, Tomasz Robaczewski" || r.Uploader != "Kielbi" {
		t.Errorf("metadata: %+v", r)
	}
	if r.FileName != "Barbie.srt" || string(r.Content) != srt {
		t.Errorf("subtitle: %q %q", r.FileName, r.Content)
	}

	r, err = parseReply(withZip(hdrOK2i, "Leave the World Behind (2023).srt", srt))
	if err != nil || r.Status != "OK-2" || r.IMDbID != 0 || r.FileName != "Leave the World Behind (2023).srt" {
		t.Errorf("OK-2i: %+v %v", r, err)
	}

	r, err = parseReply([]byte(hdrOK1))
	if !errors.Is(err, ErrNotFound) || r == nil || r.Title != "Joker" || r.IMDbID != 7286456 {
		t.Errorf("OK-1: %+v %v", r, err)
	}
	if _, err = parseReply([]byte(hdrOK0)); !errors.Is(err, ErrNotFound) {
		t.Errorf("OK-0: %v", err)
	}

	r, err = parseReply([]byte("OK-2|ftitle:It&#x27;s||PKbroken"))
	if err == nil || errors.Is(err, ErrNotFound) || r.Title != "It's" {
		t.Errorf("broken zip: %+v %v", r, err)
	}
	if _, err = parseReply(withZip(hdrOK2, "Napisy24.pl.url", "x", "readme.nfo", "y")); err == nil {
		t.Error("archive without subtitles must be an error")
	}
	for _, bad := range []string{"", "<html>500</html>", "login error", "OK-2|no end"} {
		if _, err := parseReply([]byte(bad)); err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestCheck(t *testing.T) {
	var got map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/run/CheckSub2.php" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		_, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		mr := multipart.NewReader(r.Body, params["boundary"])
		got = map[string]string{}
		for {
			p, err := mr.NextPart()
			if err != nil {
				break
			}
			v, _ := io.ReadAll(p)
			got[p.FormName()] = string(v)
		}
		w.Write(append([]byte(hdrOK2), zipOf(t, "Barbie.srt", srt)...))
	}))
	defer srv.Close()

	c := NewClient(srv.URL+"/run/", "1.2.3")
	r, err := c.Check(context.Background(), Query{MovieHash: "a49d96a2edc38ba5", NapiHash: "2367954358f0e3111379feeb93498dc7",
		Size: 6244448786, FileName: "Barbie.2023.1080p.WEB.h264-ETHEL.mkv"})
	if err != nil || string(r.Content) != srt {
		t.Fatalf("Check: %+v %v", r, err)
	}
	want := map[string]string{"postAction": "CheckSub", "postVer": "napi 1.2.3", "fh": "4A0121103C9B87B58DD195A1EBB1B7E1",
		"fs": "D5E8888897ACBBBCB1B6", "nl": "EFF0"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("field %s = %q, want %q", k, got[k], v)
		}
	}
	if n, _ := Decode(got["fn"]); n != "Barbie.2023.1080p.WEB.h264-ETHEL.mkv" {
		t.Errorf("fn decodes to %q", n)
	}
	if m, _ := Decode(got["md"]); m != "2367954358f0e3111379feeb93498dc7" {
		t.Errorf("md decodes to %q", m)
	}
}

func TestCheckServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer srv.Close()
	_, err := NewClient(srv.URL+"/", "dev").Check(context.Background(), Query{MovieHash: "0"})
	var tmp *napi.TemporaryError
	if !errors.As(err, &tmp) {
		t.Errorf("want TemporaryError, got %v", err)
	}
}

// TestLive queries napisy24.pl; set NAPI_LIVE=1 and N24_VIDEO to a film
// Napisy24 has subtitles for.
func TestLive(t *testing.T) {
	video := os.Getenv("N24_VIDEO")
	if os.Getenv("NAPI_LIVE") == "" || video == "" {
		t.Skip("set NAPI_LIVE=1 and N24_VIDEO")
	}
	fh, size, err := osdb.FileHash(video)
	if err != nil {
		t.Fatal(err)
	}
	md, _ := napi.FileHash(video)
	r, err := NewClient("", "test").Check(context.Background(), Query{MovieHash: fh, NapiHash: md, Size: size, FileName: video[strings.LastIndexAny(video, `/\`)+1:]})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Content) < 1000 {
		t.Errorf("short subtitles: %d bytes", len(r.Content))
	}
	t.Logf("%s (%d) imdb %d: %s, %d bytes", r.Title, r.Year, r.IMDbID, r.FileName, len(r.Content))
}
