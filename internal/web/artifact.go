package web

import (
	"io"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/vacuumware/gitomat/internal/ids"
)

const maxArtifact = 10 << 20

// imageTypes maps the served file extensions to the content they must have.
var imageTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".webp": "image/webp",
	".gif":  "image/gif",
}

func imageType(name string) string {
	return imageTypes[strings.ToLower(filepath.Ext(name))]
}

// artifact serves an image an agent left in the run's artifacts directory.
// Agents control names and content, so both must agree on an image type.
func (s *server) artifact(w http.ResponseWriter, r *http.Request, ref ids.Ref) {
	name := r.PathValue("file")
	want := imageType(name)
	if want == "" {
		http.Error(w, "only image artifacts are served", http.StatusUnsupportedMediaType)
		return
	}
	dir, err := s.st.OpenArtifacts(ref.Project, ref.ID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer dir.Close()
	// Opening a named pipe would block, so the type is checked beforehand.
	if info, err := dir.Lstat(name); err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	f, err := dir.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxArtifact+1))
	switch {
	case err != nil:
		s.fail(w, r, err)
	case len(data) > maxArtifact:
		http.Error(w, "artifact exceeds 10 MiB", http.StatusRequestEntityTooLarge)
	case http.DetectContentType(data) != want:
		http.Error(w, "artifact content does not match its extension", http.StatusUnsupportedMediaType)
	default:
		w.Header().Set("Content-Type", want)
		w.Write(data)
	}
}
