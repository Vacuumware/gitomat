# 0006 — File Viewer: Plan

Two slices, one ticket each, in order. Each leaves `gm` working and can be merged on its own. Neither changes events, replay, phases, gate rules, or any protected path.

## Slice 1 — Reader and Run File Page (Ticket 1)
1. `internal/gitx`: add the tree-listing function (`ls-tree -z -l <commit>:<dir>`, no pathspec) and `Change.IsRegular()`; carry `IsRegular` on `FilePatch`.
2. `internal/app`:
   - Add the pure helpers (path validation, binary rule, entry order, line split) with table-driven tests.
   - Add `TreeEntry`, `FileContent`, `ProjectFile`, and `RunFile` (`spec.md` §6). Replace `RunPreview` with `RunFile`.
3. `internal/web`:
   - Add `GET /projects/<p>/runs/<r>/files` and turn `…/preview` into the redirect.
   - Replace `preview.html` with one `file.html` used by both pages: breadcrumbs or path line, the `Preview | View` toggle, and the file view.
   - Diff card: **View** on regular files, **Preview** and **View** on `.md` files.
4. `gm.css`: `gm-code` and `gm-line` with the line-number counter, in light and dark, with the existing colour variables.
5. Tests: `spec.md` §7, except the Files tab. Replace the old Preview tests with the redirect test of `specs/0003-web-ui/spec.md` §8 and the run file page tests of `spec.md` §7.

## Slice 2 — Files Tab (Ticket 2)
1. `internal/web`: add `GET /projects/<p>/files`, the `Files` tab on the project page only, switcher rows leading to `/files` on Files pages, the path breadcrumb, and the folder listing. Reuse `file.html` for files.
2. `gm.css`: listing rows at least 48 px high; the path breadcrumb wraps.
3. Tests: the Files tab cases of `spec.md` §7, zero JavaScript on every new page.

## Spec Updates
`specs/0003-web-ui/spec.md` §5, §6, and the Preview tests of §8 point to this spec as part of this spec ticket.

## Verification
For every slice:
1. Run `go test -count=1 ./...`, `go vet ./...`, and `gofmt -l .` (must print nothing).
2. Old run pages and `…/preview?path=` links still open.

After Slice 1, on a run that changes a `.md` file and a `.go` file and deletes a file:
1. The `.go` file has **View**, the `.md` file **Preview** and **View**, the deleted file nothing.
2. **View** shows line numbers that are not copied with the text.

After Slice 2, on a phone through Tailscale:
1. `/projects/gitomat` → `Files` → `specs/` → `0003-web-ui/` → `spec.md`, then back to the root through the path breadcrumb.
2. `/` has no `Files` tab.
3. A binary file and a file over 1 MiB show their sentence. Light and dark mode, and no page scrolls sideways.
