package web

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"

	"github.com/vacuumware/gitomat/internal/app"
	"github.com/vacuumware/gitomat/internal/ids"
	"github.com/vacuumware/gitomat/internal/store"
)

// Modes of a file page.
const (
	modeView    = "view"
	modePreview = "preview"
)

// filePage shows one file, or on the Files tab one folder, read from a
// commit. Notice says why it cannot be shown, or is "".
type filePage struct {
	File app.FileContent
	// Breadcrumbs lead back to the run on a run file page, or are nil on the
	// Files tab, whose project switcher already names the project.
	Breadcrumbs []crumb
	// Nav and PathCrumbs are the project switcher, tabs, and path breadcrumb
	// of the Files tab, or nil on a run file page.
	Nav        *projectNav
	PathCrumbs []crumb
	// Base is the file route that ModeLink and EntryLink add the query to.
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

// newProjectFilePage arranges the Files tab of project at path file. projects
// holds every registered project; the head of the one shown names the branch
// tip on a page whose path cannot be read.
func newProjectFilePage(projects []app.ProjectHead, project, file, mode string, c app.FileContent, err error) filePage {
	var head app.ProjectHead
	if i := slices.IndexFunc(projects, func(h app.ProjectHead) bool { return h.Project == project }); i >= 0 {
		head = projects[i]
	}
	openCount, closedCount := "", ""
	if head.Counted {
		openCount, closedCount = fmt.Sprintf(" (%d)", head.Open), fmt.Sprintf(" (%d)", head.Closed)
	}
	nav := projectNav{Tabs: projectTabs(project, filesTab, openCount, closedCount)}
	nav.Selected, nav.Projects = projectChoices(projects, project, filesTab)
	p := filePage{File: c, Nav: &nav, Base: projectFilesPath(project), Mode: mode}
	if err != nil {
		p.File = app.FileContent{Project: project, Branch: head.Branch, Commit: head.BranchSHA, Path: file}
		p.Notice = err.Error()
	}
	p.PathCrumbs = pathCrumbs(p.Base, branchHead(p.File.Branch, p.File.Commit), p.File.Path, err == nil)
	return p
}

// branchHead names a branch and the commit at its tip, if known.
func branchHead(branch, sha string) string {
	if sha == "" {
		return branch
	}
	return branch + " @ " + shortSHA(sha)
}

// maxPathCrumbs bounds the items of the path breadcrumb of a path that was
// not found. Each item links to the whole path of its folder, so the page
// grows with the square of the depth; a request can name any depth, so a
// deeper unfound path gets one item for the whole path instead. A found path
// is as deep as the repository, so it always keeps every item.
const maxPathCrumbs = 64

// pathCrumbs returns the path breadcrumb of file under the Files route base:
// the root named root, then one item per segment. Each item but the last
// links to its folder. An invalid path only links back to the root. found
// reports whether file was read from the branch.
func pathCrumbs(base, root, file string, found bool) []crumb {
	crumbs := []crumb{{Label: cmp.Or(root, "Files"), Path: base}}
	if !app.ValidPath(file) {
		return crumbs
	}
	switch {
	case file == "":
	case !found && strings.Count(file, "/") >= maxPathCrumbs:
		crumbs = append(crumbs, crumb{Label: file})
	default:
		end := -1
		for _, seg := range strings.Split(file, "/") {
			end += 1 + len(seg)
			crumbs = append(crumbs, crumb{Label: seg, Path: fileLink(base, file[:end], modeView)})
		}
	}
	crumbs[len(crumbs)-1].Path = ""
	return crumbs
}

// fileLink is the page of file under base in mode.
func fileLink(base, file, mode string) string {
	link := base + "?path=" + url.QueryEscape(file)
	if mode == modePreview {
		link += "&mode=" + modePreview
	}
	return link
}

func (p filePage) Title() string {
	switch {
	case p.File.Path != "":
		return path.Base(p.File.Path)
	case p.Nav != nil:
		return "Files"
	}
	return "File"
}

func (p filePage) Preview() bool { return p.Mode == modePreview }

// Folder reports whether the page lists a folder.
func (p filePage) Folder() bool { return p.File.Kind == app.KindFolder }

// EntryLink is the page of a folder or file entry, or "" for a symlink or
// submodule, which are never followed.
func (p filePage) EntryLink(e app.TreeEntry) string {
	if e.Kind != app.KindFolder && e.Kind != app.KindFile {
		return ""
	}
	return fileLink(p.Base, e.Path, modeView)
}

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

// readFile reads the path a file page asks for with read, and checks that the
// mode suits what it found: only a Markdown file has a preview.
func readFile(r *http.Request, read func(file string) (app.FileContent, error)) (file, mode string, c app.FileContent, err error) {
	file = r.URL.Query().Get("path")
	if mode, err = fileMode(r); err != nil {
		return file, mode, c, err
	}
	if c, err = read(file); err != nil {
		return file, mode, c, err
	}
	if mode == modePreview && !c.Markdown {
		what := "not a Markdown file"
		if c.Kind == app.KindFolder {
			what = "a folder"
		}
		err = app.Errorf(app.CodeNotFound, "%s is %s and has no preview", cmp.Or(file, "the root"), what)
	}
	return file, mode, c, err
}

// readStatus returns the HTTP status of a page whose read ended with err.
func (s *server) readStatus(err error) int {
	if err != nil {
		return s.errorStatus(err)
	}
	return http.StatusOK
}

// runFilePage shows a file as it is at the run's head_sha. A file that cannot
// be shown is explained on the page itself, which keeps its breadcrumbs.
func (s *server) runFilePage(w http.ResponseWriter, r *http.Request, ref ids.Ref) {
	file, mode, c, err := readFile(r, func(file string) (app.FileContent, error) {
		return app.RunFile(r.Context(), s.st, s.getenv, ref.String(), file)
	})
	s.render(w, r, s.readStatus(err), "file.html", newRunFilePage(ref, file, mode, c, err))
}

// projectFilesPage is the Files tab: a folder or file at the tip of the
// project's target branch. A path that cannot be shown is explained on the
// page itself, which keeps its switcher, tabs, and path breadcrumb; so is an
// invalid project name, which app.ProjectFile rejects.
func (s *server) projectFilesPage(w http.ResponseWriter, r *http.Request) {
	project := r.PathValue("project")
	heads, err := app.ProjectHeads(r.Context(), s.st, s.getenv)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	file, mode, c, err := readFile(r, func(file string) (app.FileContent, error) {
		return app.ProjectFile(r.Context(), s.st, s.getenv, project, file)
	})
	s.renderWith(w, r, heads.Overall, s.readStatus(err), "file.html", newProjectFilePage(heads.Projects, project, file, mode, c, err))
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
