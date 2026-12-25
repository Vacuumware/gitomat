package web

import (
	"fmt"
	"net/http"
	"net/url"
	"path"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/store"
)

// Modes of a file page.
const (
	modeView    = "view"
	modePreview = "preview"
)

// filePage shows one file read from a commit. Notice says why the file cannot
// be shown, or is "".
type filePage struct {
	File        app.FileContent
	Breadcrumbs []crumb
	// Base is the file route that ModeLink adds the query to.
	Base   string
	Mode   string
	Notice string
}

func newRunFilePage(ref ids.Ref, file, mode string, c app.FileContent, err error) filePage {
	crumbs := runCrumbs(ref.Project, store.TicketOfRun(ref.ID), ref.ID)
	crumbs[len(crumbs)-1].Path = runPath(ref.Project, ref.ID)
	p := filePage{File: c, Breadcrumbs: crumbs, Base: runFilesPath(ref.Project, ref.ID), Mode: mode}
	if err != nil {
		p.File, p.Notice = app.FileContent{Project: ref.Project, RunID: ref.ID, Path: file}, err.Error()
	}
	return p
}

func runFilesPath(project, runID string) string { return runPath(project, runID) + "/files" }

// fileLink is the page of file under base in mode.
func fileLink(base, file, mode string) string {
	link := base + "?path=" + url.QueryEscape(file)
	if mode == modePreview {
		link += "&mode=" + modePreview
	}
	return link
}

func (p filePage) Title() string {
	if p.File.Path == "" {
		return "File"
	}
	return path.Base(p.File.Path)
}

func (p filePage) Preview() bool { return p.Mode == modePreview }

// ModeLink is the page of the same file in mode.
func (p filePage) ModeLink(mode string) string { return fileLink(p.Base, p.File.Path, mode) }

// Guard is the sentence shown instead of the content of a file that is
// binary, too large, or empty, or "".
func (p filePage) Guard() string {
	switch f := p.File; {
	case f.Binary:
		return "Binary file (" + formatSize(f.Size) + "), not shown."
	case f.TooLarge:
		return "Too large to show (" + formatSize(f.Size) + ")."
	case f.Empty():
		return "This file is empty."
	}
	return ""
}

// formatSize writes a size in bytes, KiB, or MiB.
func formatSize(n int64) string {
	switch {
	case n == 1:
		return "1 byte"
	case n < 1<<10:
		return fmt.Sprintf("%d bytes", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
}

// fileMode returns the mode a file page asks for: view without a mode
// parameter, or the parameter if it names a mode.
func fileMode(r *http.Request) (string, error) {
	q := r.URL.Query()
	if !q.Has("mode") {
		return modeView, nil
	}
	mode := q.Get("mode")
	if mode == modeView || mode == modePreview {
		return mode, nil
	}
	return modeView, app.Errorf(app.CodeUsage, "invalid mode %q: must be view or preview", mode)
}

// runFilePage shows a file as it is at the run's head_sha. A file that cannot
// be shown is explained on the page itself, which keeps its breadcrumbs.
func (s *server) runFilePage(w http.ResponseWriter, r *http.Request, ref ids.Ref) {
	file := r.URL.Query().Get("path")
	var c app.FileContent
	mode, err := fileMode(r)
	if err == nil {
		c, err = app.RunFile(r.Context(), s.st, s.getenv, ref.String(), file)
	}
	if err == nil && mode == modePreview && !c.Markdown {
		err = app.Errorf(app.CodeNotFound, "%s is not a Markdown file and has no preview", file)
	}
	status := http.StatusOK
	if err != nil {
		status = s.errorStatus(err)
	}
	s.render(w, r, status, "file.html", newRunFilePage(ref, file, mode, c, err))
}

// previewRedirect keeps links to the former preview page working. Only the
// project and run are checked here; the file page checks the path.
func (s *server) previewRedirect(w http.ResponseWriter, r *http.Request, ref ids.Ref) {
	if _, err := app.RunLog(s.st, ref.String()); err != nil {
		s.fail(w, r, err)
		return
	}
	target := fileLink(runFilesPath(ref.Project, ref.ID), r.URL.Query().Get("path"), modePreview)
	http.Redirect(w, r, target, http.StatusFound)
}
