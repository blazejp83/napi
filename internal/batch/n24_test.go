package batch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/blazejp83/napi/internal/config"
	"github.com/blazejp83/napi/internal/n24"
	"github.com/blazejp83/napi/internal/osdb"
)

// fakeN24 serves subtitles keyed by moviehash; err, when set, is returned
// for every other file.
type fakeN24 struct {
	mu      sync.Mutex
	subs    map[string]string
	err     error
	queries []n24.Query
}

func (f *fakeN24) Check(_ context.Context, q n24.Query) (*n24.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queries = append(f.queries, q)
	if s, ok := f.subs[q.MovieHash]; ok {
		return &n24.Result{Status: "OK-2", FileName: "x.srt", Content: []byte(s)}, nil
	}
	if f.err != nil {
		return nil, f.err
	}
	return &n24.Result{Status: "OK-1", Title: "Known"}, n24.ErrNotFound
}

// bigVideo writes a sparse file large enough for Napisy24 (10 MiB+), with a
// distinct start so hashes differ.
func bigVideo(t *testing.T, path string) string {
	t.Helper()
	write(t, path, "video "+path)
	if err := os.Truncate(path, n24.MinSize+1<<20); err != nil {
		t.Fatal(err)
	}
	return path
}

const plSRT = "1\r\n00:00:01,000 --> 00:00:02,000\r\nCześć\r\n"

func TestNapisy24Hit(t *testing.T) {
	dir := t.TempDir()
	v := bigVideo(t, filepath.Join(dir, "Film.mkv"))
	fn := &fakeN24{subs: map[string]string{osHash(t, v): plSRT}}
	fo := &fakeOS{}
	cfg := config.Default()
	r := &Runner{Config: cfg, Client: &fakeAPI{}, N24: fn, OS: fo}
	res := r.Run(context.Background(), []string{v})[0]
	if res.Status != Downloaded || res.Source != FromN24 || res.Lang != "PL" {
		t.Fatalf("result %+v", res)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "Film.pol.srt")); !strings.Contains(string(b), "Cześć") {
		t.Errorf("Film.pol.srt = %q", b)
	}
	q := fn.queries[0]
	if q.FileName != "Film.mkv" || q.Size != n24.MinSize+1<<20 || q.NapiHash != hashOf(t, v) {
		t.Errorf("query %+v", q)
	}
	if len(fo.queries) != 0 {
		t.Errorf("OpenSubtitles asked after a Napisy24 hit: %v", fo.queries)
	}
}

func TestNapisy24SkippedForSmallFilesAndEnglish(t *testing.T) {
	dir := t.TempDir()
	small := write(t, filepath.Join(dir, "Small.mkv"), "tiny")
	big := bigVideo(t, filepath.Join(dir, "Big.mkv"))
	fn := &fakeN24{}

	r := &Runner{Config: config.Default(), Client: &fakeAPI{}, N24: fn}
	if res := r.Run(context.Background(), []string{small})[0]; res.Status != NotFound {
		t.Errorf("small: %+v", res)
	}
	cfg := config.Default()
	cfg.Languages = []string{"ENG"}
	r = &Runner{Config: cfg, Client: &fakeAPI{}, N24: fn}
	r.Run(context.Background(), []string{big})
	if len(fn.queries) != 0 {
		t.Errorf("Napisy24 asked for a small file or English: %+v", fn.queries)
	}
}

// A failing Napisy24 must not fail the video: OpenSubtitles still runs, and
// after three errors in a row Napisy24 is left out for the rest of the run.
func TestNapisy24ErrorsFallThrough(t *testing.T) {
	dir := t.TempDir()
	var videos []string
	for _, n := range []string{"A.mkv", "B.mkv", "C.mkv", "D.mkv"} {
		videos = append(videos, bigVideo(t, filepath.Join(dir, n)))
	}
	fn := &fakeN24{err: errors.New("unexpected Napisy24 reply \"<html>\"")}
	fo := &fakeOS{
		byHash: map[string][]osdb.Subtitle{osHash(t, videos[0]): {{ID: "1", Language: "pl", MovieHashMatch: true, Files: []osdb.File{{ID: 7}}}}},
		files:  map[int]string{7: plSRT},
	}
	cfg := config.Default()
	cfg.Jobs = 1
	cfg.Sync = false
	r := &Runner{Config: cfg, Client: &fakeAPI{}, N24: fn, OS: fo}
	results := r.Run(context.Background(), videos)

	if a := results[0]; a.Status != Downloaded || a.Source != FromOS || !strings.Contains(a.Warning, "Napisy24") {
		t.Errorf("A: %+v", a)
	}
	if len(fn.queries) != 3 {
		t.Errorf("Napisy24 asked %d times, want 3 before it is turned off", len(fn.queries))
	}
	if d := results[3]; d.Status != NotFound || !strings.Contains(d.Warning, "turned off") {
		t.Errorf("D: %+v", d)
	}
	// Each video's moviehash was computed once and shared with OpenSubtitles.
	if len(fo.queries) != 4 || fo.queries[0].MovieHash != osHash(t, videos[0]) {
		t.Errorf("OpenSubtitles queries %+v", fo.queries)
	}
}

// Napisy24 can return subtitles made for another release; one whose length
// does not fit the video is not saved.
func TestNapisy24WrongLength(t *testing.T) {
	fixture, err := os.ReadFile("../media/testdata/fps_25.mkv")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	v := write(t, filepath.Join(dir, "Short.mkv"), string(fixture))
	if err := os.Truncate(v, n24.MinSize+1<<20); err != nil {
		t.Fatal(err)
	}
	long := plSRT + "\r\n2\r\n01:30:00,000 --> 01:30:02,000\r\nKoniec\r\n"
	fn := &fakeN24{subs: map[string]string{osHash(t, v): long}}
	r := &Runner{Config: config.Default(), Client: &fakeAPI{}, N24: fn}
	res := r.Run(context.Background(), []string{v})[0]
	if res.Status != NotFound || !strings.Contains(res.Warning, "does not fit") {
		t.Errorf("result %+v", res)
	}
}
