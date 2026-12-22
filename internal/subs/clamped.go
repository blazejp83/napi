package subs

import "time"

// DropClamped removes the cues a sync pushed before the start of the video.
// alass does not drop such cues: it moves their start to 00:00:00,000, so a
// "previously on" recap that the video does not have ends up as a pile of
// lines all shown at once at the very start. in and out are the cues before
// and after the sync, one for one; if they do not match, out is returned as
// is.
//
// A cue at 0 is dropped when the time between it and the first cue the sync
// did not clamp (scaled by the speed change the sync applied) is longer than
// what is left before that cue: its true position is then before 0. A cue
// that was at the very start all along keeps its place.
func DropClamped(in, out []Cue) []Cue {
	if len(in) != len(out) {
		return out
	}
	first := -1 // first cue not at 0
	for i, c := range out {
		if c.Start > 0 {
			first = i
			break
		}
	}
	if first <= 0 {
		return out
	}
	scale := 1.0
	last := len(out) - 1
	if din, dout := in[last].Start-in[first].Start, out[last].Start-out[first].Start; din > 0 && dout > 0 {
		scale = float64(dout) / float64(din)
	}
	const slack = 250 * time.Millisecond
	kept := make([]Cue, 0, len(out))
	for i, c := range out {
		if i < first {
			gap := time.Duration(float64(in[first].Start-in[i].Start) * scale)
			if out[first].Start-gap < -slack {
				continue
			}
		}
		kept = append(kept, c)
	}
	return kept
}
