# 0006 — File Viewer: Specification

This spec extends `specs/0003-web-ui/spec.md` §5 (Pages and Routes) and replaces its §6 **Preview page**. Everything else there still applies, including the HTTP hardening, the CSP, zero JavaScript, phone-first layout, and 48 px tap targets.

Items marked **(proposal)** go beyond the scope agreed with HC. §8 lists them.

## 1. Sources
A file or folder is always read from Git objects at one commit, never from a worktree or any other place on disk.

| Page | Commit |
|---|---|
| Project `Files` tab | the tip of the project's target branch, resolved when the page renders |
| Run file page | the run's recorded `head_sha` |

The page names the commit it read: `<branch> @ <short-sha>` for the project, `<short head_sha>` for a run. Links carry only the path, so a folder tapped after the branch moved shows the new tip.

## 2. Paths
A path is a repository-relative path in the `path` query parameter. The empty path is the root folder.

- **Valid**: non-empty segments separated by `/`, with no leading or trailing `/`, no `.` or `..` segment, and no NUL byte. Anything else is a 400.
- **Lookup**: `gm` lists the parent tree as `git ls-tree -z -l <commit>:<parent>` (or `<commit>^{tree}` for the root) and picks the entry whose name equals the last segment exactly. No pathspec is passed to Git, so `*`, `:`, and leading `-` have no special meaning. A missing segment anywhere is a 404. So is a parent that is not a folder (a file, symlink, or submodule): `gm` walks the parents from the root and checks that each is a tree before listing it, so a failed `ls-tree` is a 500 only when the commit itself cannot be read.
- **Entry kinds** come from the tree entry:
  | Mode / type | Kind | Shown as |
  |---|---|---|
  | `040000 tree` | folder | link to its listing |
  | `100644` or `100755 blob` | file | link to its view |
  | `120000 blob` | symlink | plain name with a `symlink` label, no link |
  | `160000 commit` | submodule | plain name with a `submodule` label, no link |
- A symlink or submodule path asked for directly is a 404. Symlinks are never followed.

## 3. Reading a File
- **Size guard**: the blob size comes from `ls-tree -l`. Git prints `-` as the size of folders and submodules; only blob sizes are parsed, and every other entry carries no size. A file over **1 MiB** is not read; the page says `Too large to show (<size>).`
- **Binary guard**: a file with a NUL byte in its first 8000 bytes (Git's own rule) is binary; the page says `Binary file (<size>), not shown.` Any other file is text; invalid UTF-8 bytes are shown as `U+FFFD`, and a NUL byte past the first 8000 is shown as `U+FFFD` too, so no NUL reaches the HTML.
- An empty file says `This file is empty.`
- **Markdown**: a file whose name ends in `.md` is Markdown. Its **Preview** uses `internal/markdown` unchanged, including its 256 KiB limit, above which the text is shown escaped. The guards come first in both modes: a binary, too large, or empty `.md` file shows its guard sentence in Preview as in View. Links are built from the tree entry alone, so building them never reads a blob.

## 4. Pages and Routes

| Method & path | Page |
|---|---|
| `GET /projects/<p>/files?path=<path>` | Project `Files` tab: a folder listing or a file at the branch tip |
| `GET /projects/<p>/runs/<r>/files?path=<file>` | A file at the run's `head_sha` |
| `GET /projects/<p>/runs/<r>/preview?path=<file>` | `302` to `…/runs/<r>/files?path=<file>&mode=preview`, so old links keep working. The project and run are checked first, as on every run route; the path is not |

- `mode` is `view` (the default) or `preview`. Any other value is a 400. `mode=preview` on a folder or a non-Markdown file is a 404.
- An invalid project name is a 400, an unregistered project or unknown run is a 404, and a target branch that cannot be read is a 500. A run without a `head_sha` has no files: 404. Errors render the page with the error as a notice, like the workflow pages.
- No other route is added. There is no route that writes, and no raw or download route.

### Files tab
- The project page's tabs become `Open (n) | Closed (n) | Files`. `Files` links to `/projects/<p>/files` and is marked `aria-current="page"` on every Files page. `/` keeps only `Open` and `Closed`.
- The page keeps the project page's project switcher and, like the project page, has no page breadcrumbs. On a Files page, each project row of the switcher leads to that project's `/files`; `All projects` leads to `/`.
- Below the tabs, one **path breadcrumb** line: `<branch> @ <short-sha> / specs / 0003-web-ui / spec.md`. Every item but the last links to its folder listing (the first to the root); the last is plain text with `aria-current="page"`. It uses the same markup and styles as the page breadcrumbs (`<nav aria-label="Path">`, an ordered list), but wraps instead of being cut, so a long path stays readable.
- **Folder**: one row per entry, folders first, then the other entries, each group in Git's tree order. A folder shows `name/`. Rows are at least 48 px high. An empty root says `This branch has no files.`
- **File**: the file view (§5).

### Run file page
- Breadcrumb: `<project> / <ticket-num> / <run-num>` above the file path title, all three items linked to the project, ticket, and run, with the markup and styles of the page breadcrumbs (`specs/0003-web-ui/spec.md` §5). Then the file path title with `at <short head_sha>`, and the file view (§5).
- Any file that exists at `head_sha` can be shown, not only changed ones; the diff links only to changed ones.

### Diff links
In the run page's **Diff** card, each changed file that still exists at `head_sha` as a regular file (mode `100644` or `100755`) gets a **View** link to `…/runs/<r>/files?path=<file>`. A `.md` file gets **Preview** (`&mode=preview`) and **View**. Deleted files, symlinks, and submodules get no link.

## 5. File View
- A **toggle** line above the content, for `.md` files only: `Preview | View`, two ordinary links with `aria-current="page"` on the current mode.
- **View**: the whole text in one `<pre class="gm-code">`, one `<span class="gm-line">` per line. Line numbers come from a CSS counter in `::before`, so they are not part of copied text and add no markup. The box scrolls sideways on its own; the page does not.
- **Preview**: the rendered Markdown in the existing `gm-md` block.
- No highlighting, no line anchors, no JavaScript. The guards of §3 replace the content with their sentence.

## 6. Read Models (`internal/app`)
Both pages call one shared reader; the run page's diff already comes from `app.RunDiff`.

```go
// TreeEntry is one entry of a folder listing.
type TreeEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Kind string `json:"kind"` // folder | file | symlink | submodule
}

// FileContent is one file or folder read from a commit.
type FileContent struct {
	Project  string      `json:"project"`
	RunID    string      `json:"run_id,omitempty"`
	Branch   string      `json:"branch,omitempty"`
	Commit   string      `json:"commit"`
	Path     string      `json:"path"`
	Kind     string      `json:"kind"`              // folder | file
	Entries  []TreeEntry `json:"entries,omitempty"` // folder only
	Size     int64       `json:"size,omitempty"`
	Binary   bool        `json:"binary,omitempty"`
	TooLarge bool        `json:"too_large,omitempty"`
	Markdown bool        `json:"markdown,omitempty"`
	Text     string      `json:"text,omitempty"`    // file only, empty if binary or too large
}
```

- **`app.ProjectFile(ctx, st, getenv, project, path)`** reads at the branch tip.
- **`app.RunFile(ctx, st, getenv, ref, path)`** reads at the run's `head_sha`, and only for kind `file`. It replaces `app.RunPreview`.
- **Pure helpers**, tested without Git: path validation (§2), the binary rule (§3), entry ordering, and splitting text into lines.
- **`internal/gitx`** gains one function that lists a tree as entries (name, mode, type, object ID, size) and reuses `Blob` to read content. `Change` gains `IsRegular()`, and `FilePatch` carries it next to `IsMarkdown`.

## 7. Tests
All tests use temporary state directories, local repositories, and fake runners, as today.

- **Paths** (pure): root, nested, `..`, `.`, empty segments, leading or trailing `/`, NUL, names with spaces, `*`, `:`, and a leading `-`.
- **Binary rule** (pure): NUL inside and after the first 8000 bytes (after: text, with the NUL shown as `U+FFFD`), invalid UTF-8, empty text.
- **Tree listing** (`internal/gitx`): the `-` size of folders and submodules is not a parse error.
- **Reader** (`internal/app`): folder listing order and kinds, including a symlink and a submodule; file at branch tip and at `head_sha`; 404 for missing paths, folders as files, symlinks, submodules, and a run without `head_sha`; a file over 1 MiB is not read; a file under a symlinked folder is a 404; a worktree file that is not committed is never shown.
- **Web routes** (`httptest`): `Files` tab on `/projects/<p>` only; tab marked current; switcher rows lead to each project's `/files`; no page breadcrumbs on Files pages; path breadcrumb items and links; `mode` 400 and 404 cases; 400 for invalid paths; old `/preview` redirect.
- **Run page**: **View** on added and changed regular files, **Preview** and **View** on `.md` files, no link on deleted files, symlinks, and submodules.
- **Run file page**: an added, a changed, and an unchanged file at `head_sha` all open; 404 for a deleted file, a symlink, and a path under a file or symlink; 400 for `../` and the other invalid paths; Preview of a non-Markdown file is a 404; a binary `.md` file shows the binary sentence in Preview.
- **Old route**: `/preview?path=<file>` is a `302` to `…/files?path=<file>&mode=preview` without checking the path; the checks happen on the destination. An invalid run name is still a 400 and an unknown run a 404. The existing case in `internal/web/web_test.go` that expects `…/preview` with no `path` to be a 404 changes to expect the `302` (to `…/files?path=&mode=preview`, which then answers 404).
- **File view**: one `gm-line` per line, no line numbers in the text, toggle only on `.md` files, guard sentences for binary, too large, and empty files.
- **Zero JavaScript**: every new page has no `<script>`, `on…=` attribute, `style=` attribute, or meta refresh, and sends the existing CSP. A file containing `<script>` is shown as escaped, visible, non-executable text in both View and Preview (Preview keeps the existing renderer's rule of showing raw HTML as text).

## 8. Proposals Beyond HC's Decisions
None of these blocks the work. They are built as written unless HC objects when approving this spec:
1. The run file page shows any file at `head_sha`, not only changed ones (§4), so the rule is the same for both sources.
2. The old `/preview` route becomes a redirect, and `app.RunPreview` is replaced by `app.RunFile` (§4, §6).
3. Limits: 1 MiB for View, Git's NUL rule for binary (§3).
4. No CLI command; `FileContent` carries JSON tags so one can be added later without a new read model.
