//go:build windows

package gui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/blazejp83/napi/internal/app"
	"github.com/blazejp83/napi/internal/batch"
	"github.com/blazejp83/napi/internal/config"
	"github.com/blazejp83/napi/internal/winui"
)

// Job is one piece of work in the card's queue: one Explorer launch (one
// selection) or one napiprojekt: link. Its Items are the files it covers,
// the rows of the card's list.
type Job struct {
	ID      int    `json:"id"`
	Kind    string `json:"kind"`    // get, sync, link
	Lang    string `json:"lang"`    // get: "" for the configured languages, or ENG
	Label   string `json:"label"`   // what it is about
	Status  string `json:"status"`  // queued, running, done
	Outcome string `json:"outcome"` // done: ok, partial, none, error, cancelled, kept
	Summary string `json:"summary"` // done: one line about the result
	Items   []Item `json:"items"`

	paths   []string // get: the videos; sync: subtitle files; link: the hash
	err     error    // get: the selection could not be read
	removed map[string]bool
	result  jobResult
}

// Item is one file of a job.
type Item struct {
	ResultView        // the outcome, once done
	State      string `json:"state"` // queued, running, done
	Step       string `json:"step"`  // running: what is being done

	path  string // the video, subtitle file or link hash the job works on
	video string // the video the runner reports for it
}

// autoCloseSeconds is how long the card stays after everything went well.
const autoCloseSeconds = 4

// jobsFor turns menu launches into jobs, listing the videos of selected
// folders up front so each one gets its row.
func jobsFor(groups []winui.Group, cfg config.Config) []*Job {
	var jobs []*Job
	for _, g := range groups {
		switch g.Mode {
		case "link":
			for _, hash := range g.Paths { // each click is its own job
				label := "napiprojekt:" + hash[:min(8, len(hash))] + "…"
				jobs = append(jobs, &Job{Kind: "link", Label: label, paths: []string{hash},
					Items: []Item{newItem(label, hash, "")}})
			}
		case "sync":
			j := &Job{Kind: "sync", Label: pathsLabel(g.Paths), paths: g.Paths}
			for _, p := range g.Paths {
				video, _ := batch.FindVideo(p, cfg.Extensions)
				j.Items = append(j.Items, newItem(filepath.Base(p), p, video))
			}
			jobs = append(jobs, j)
		default:
			j := &Job{Kind: "get", Lang: g.Lang, Label: pathsLabel(g.Paths)}
			j.paths, j.err = batch.Collect(g.Paths, cfg)
			for _, v := range j.paths {
				j.Items = append(j.Items, newItem(filepath.Base(v), v, v))
			}
			if len(j.Items) == 0 { // a row for the message about it
				j.Items = []Item{newItem(j.Label, "", "")}
			}
			jobs = append(jobs, j)
		}
	}
	return jobs
}

func newItem(name, path, video string) Item {
	return Item{ResultView: ResultView{Name: name}, State: "queued", path: path, video: video}
}

func (it *Item) is(path string) bool {
	return path != "" && (strings.EqualFold(path, it.path) || strings.EqualFold(path, it.video))
}

func pathsLabel(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	l := filepath.Base(paths[0])
	if len(paths) > 1 {
		l += fmt.Sprintf(" + %d", len(paths)-1)
	}
	return l
}

// enqueue adds jobs for groups and wakes the worker.
func (a *App) enqueue(groups []winui.Group) {
	jobs := jobsFor(groups, a.cfg)
	if len(jobs) == 0 {
		return
	}
	a.mu.Lock()
	for _, j := range jobs {
		a.nextID++
		j.ID, j.Status = a.nextID, "queued"
		a.jobs = append(a.jobs, j)
	}
	a.mu.Unlock()
	if a.ctx != nil {
		a.publishJobs()
	}
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// publishJobs sends the queue to the frontend, with the progress counted
// in files across all jobs.
func (a *App) publishJobs() {
	a.mu.Lock()
	list := make([]Job, len(a.jobs))
	done, total := 0, 0
	for i, j := range a.jobs {
		list[i] = *j
		list[i].Items = slices.Clone(j.Items)
		for _, it := range j.Items {
			total++
			if it.State == "done" {
				done++
			}
		}
	}
	a.mu.Unlock()
	a.setState(func(s *PanelState) {
		s.Jobs = list
		if s.Phase == "running" || s.Phase == "" {
			s.Done, s.Total = done, total
		}
	})
}

func (a *App) relabel(j *Job, label string) {
	a.mu.Lock()
	j.Label = label
	if len(j.Items) == 1 {
		j.Items[0].Name = label
	}
	a.mu.Unlock()
	a.publishJobs()
}

// track shows a runner's work on the job's rows.
func (a *App) track(j *Job, r *batch.Runner) {
	r.Skip = func(path string) bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		return j.removed[strings.ToLower(path)]
	}
	onStep := r.OnStep
	r.OnStep = func(video string, step batch.Step) {
		a.updateItem(j, video, func(it *Item) { it.State, it.Step = "running", stepText[step]+"…" })
		if onStep != nil {
			onStep(video, step)
		}
	}
	r.Progress = func(_, _ int, res batch.Result) {
		if !errors.Is(res.Err, batch.ErrRemoved) {
			a.updateItem(j, res.Video, func(it *Item) { it.complete(res) })
		}
	}
}

// updateItem changes the not yet finished row of path.
func (a *App) updateItem(j *Job, path string, f func(it *Item)) {
	a.mu.Lock()
	for i := range j.Items {
		if it := &j.Items[i]; it.State != "done" && it.is(path) {
			f(it)
			break
		}
	}
	a.mu.Unlock()
	a.publishJobs()
}

func (it *Item) complete(r batch.Result) {
	name := it.Name
	it.ResultView, it.State, it.Step = resultView(r), "done", ""
	it.Name = name
}

// settle finishes the rows a job's runner did not: a link's row with the
// result for the video it was synced to, the rest with the job's outcome.
func (j *Job) settle(res jobResult) {
	var rest []batch.Result
	for _, r := range res.results {
		matched := false
		for i := range j.Items {
			if it := &j.Items[i]; it.is(r.Video) {
				if it.State != "done" {
					it.complete(r)
				}
				matched = true
				break
			}
		}
		if !matched && j.Kind == "link" {
			rest = append(rest, r)
		}
	}
	for i := range j.Items {
		it := &j.Items[i]
		if it.State == "done" {
			continue
		}
		if len(rest) > 0 {
			it.complete(rest[0])
			rest = rest[1:]
			continue
		}
		it.State, it.Step, it.Text, it.Output = "done", "", res.msg, res.output
		it.Status = map[string]string{"ok": "ok", "partial": "ok", "none": "not-found", "kept": "exists", "cancelled": "cancelled"}[res.kind]
		if it.Status == "" {
			it.Status = "error"
		}
	}
}

// RemoveItem takes a file that has not started off the queue; a job left
// without files goes with it.
func (a *App) RemoveItem(jobID, index int) {
	a.mu.Lock()
	for ji, j := range a.jobs {
		if j.ID != jobID || index < 0 || index >= len(j.Items) || j.Items[index].State != "queued" || j.Status == "done" {
			continue
		}
		it := j.Items[index]
		if j.removed == nil {
			j.removed = map[string]bool{}
		}
		j.removed[strings.ToLower(it.path)] = true
		j.Items = slices.Delete(j.Items, index, index+1)
		if j.Status == "queued" {
			j.paths = slices.DeleteFunc(j.paths, func(p string) bool { return strings.EqualFold(p, it.path) })
			if len(j.Items) == 0 {
				a.jobs = slices.Delete(a.jobs, ji, ji+1)
			}
		}
		break
	}
	a.mu.Unlock()
	a.publishJobs()
	select { // the queue may now be finished
	case a.wake <- struct{}{}:
	default:
	}
}

// pollQueue brings in menu launches and links that arrive while the card is
// open.
func (a *App) pollQueue(ctx context.Context) {
	for ctx.Err() == nil {
		if groups := a.poll(); len(groups) > 0 {
			a.enqueue(groups)
			continue
		}
		select {
		case <-time.After(300 * time.Millisecond):
		case <-ctx.Done():
		}
	}
}

// next marks the first queued job as running and returns it.
func (a *App) next(ctx context.Context) (*Job, context.Context) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, j := range a.jobs {
		if j.Status == "queued" {
			j.Status = "running"
			jobCtx, cancel := context.WithCancel(ctx)
			a.jobCancel = cancel
			return j, jobCtx
		}
	}
	return nil, nil
}

// runQueue works through the jobs one at a time; when the queue runs dry it
// shows the outcome and waits for more.
func (a *App) runQueue(ctx context.Context) {
	idle := false
	for ctx.Err() == nil {
		j, jobCtx := a.next(ctx)
		if j == nil {
			if !idle {
				idle = true
				a.showFinal()
			}
			select {
			case <-a.wake:
			case <-ctx.Done():
				return
			}
			continue
		}
		idle = false
		a.setState(func(s *PanelState) {
			s.Phase, s.Title, s.Detail, s.Busy, s.Choices, s.Close = "running", "Przygotowuję…", j.Label, false, nil, 0
		})
		a.publishJobs()
		var res jobResult
		switch j.Kind {
		case "link":
			res = a.linkJob(jobCtx, j)
		case "sync":
			res = outcome(a.syncRound(jobCtx, j))
		default:
			res = a.getJob(jobCtx, j)
		}
		app.Remember(res.results)
		a.mu.Lock()
		a.jobCancel()
		a.jobCancel = nil
		j.Status, j.Outcome, j.Summary, j.result = "done", res.kind, res.msg, res
		j.settle(res)
		a.mu.Unlock()
		a.publishJobs()
	}
}

// showFinal shows how the queue went: one job as itself, several as a
// summary with the per-job list. A clean success closes after a few seconds.
func (a *App) showFinal() {
	a.mu.Lock()
	var done []*Job
	for _, j := range a.jobs {
		if j.Status == "done" && j.Outcome != "kept" {
			done = append(done, j)
		}
	}
	a.mu.Unlock()
	if len(done) == 0 {
		a.Close() // nothing was done: the user kept existing subtitles or picked no file
		return
	}
	var res jobResult
	if len(done) == 1 {
		res = done[0].result
	} else {
		var all []batch.Result
		worst := "ok"
		for _, j := range done {
			all = append(all, j.result.results...)
			if severity[j.Outcome] > severity[worst] {
				worst = j.Outcome
			}
		}
		res = outcome(all)
		res.kind = worst
		if (worst == "none" || worst == "cancelled") && severity[best(done)] == 0 {
			res.kind = "partial" // some jobs went well
		}
		res.msg = fmt.Sprintf("Zadania: %d. %s", len(done), res.msg)
	}
	a.finish(res.results, res.kind, res.msg, res.output)
	logPath := ""
	if len(res.results) > 0 {
		logPath = app.WriteRunLog(res.results)
	}
	a.setState(func(s *PanelState) {
		s.Log = logPath
		s.Done, s.Total = len(res.results), len(res.results)
		if res.kind == "ok" {
			s.Close = autoCloseSeconds
		}
	})
}

var severity = map[string]int{"ok": 0, "partial": 1, "none": 2, "cancelled": 3, "error": 4}

// best is the best outcome among jobs.
func best(jobs []*Job) string {
	b := "error"
	for _, j := range jobs {
		if severity[j.Outcome] < severity[b] {
			b = j.Outcome
		}
	}
	return b
}
