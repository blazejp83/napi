package subsync

import "testing"

func TestPickAudio(t *testing.T) {
	a := func(index, def, comment, vi int, title string) AudioStream {
		var s AudioStream
		s.Index, s.Disposition.Default, s.Disposition.Comment, s.Disposition.VisualImpaired, s.Tags.Title = index, def, comment, vi, title
		return s
	}
	for name, c := range map[string]struct {
		in   []AudioStream
		want int
	}{
		"default first":              {[]AudioStream{a(1, 1, 0, 0, ""), a(2, 0, 0, 0, "Descriptive"), a(3, 0, 0, 0, "Commentary")}, 1},
		"default commentary skipped": {[]AudioStream{a(1, 1, 0, 0, "Director's Commentary"), a(2, 0, 0, 0, "")}, 2},
		"disposition flags":          {[]AudioStream{a(1, 0, 1, 0, ""), a(2, 0, 0, 1, ""), a(3, 0, 0, 0, "")}, 3},
		"later default":              {[]AudioStream{a(1, 0, 0, 0, "Lektor PL"), a(2, 1, 0, 0, "English")}, 2},
		"audio description":          {[]AudioStream{a(1, 1, 0, 0, "AD"), a(2, 0, 0, 0, "")}, 2},
		"all extra":                  {[]AudioStream{a(1, 0, 0, 0, "Commentary 1"), a(2, 0, 0, 0, "Commentary 2")}, 1},
	} {
		if got := PickAudio(c.in); got != c.want {
			t.Errorf("%s: PickAudio = %d, want %d", name, got, c.want)
		}
	}
}
