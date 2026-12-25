package web

import (
	"testing"

	"github.com/vacuumware/gitomat/internal/app"
)

func TestFileGuard(t *testing.T) {
	for _, c := range []struct {
		file app.FileContent
		want string
	}{
		{app.FileContent{Kind: app.KindFile, Size: 0}, "This file is empty."},
		{app.FileContent{Kind: app.KindFile, Size: 1, Binary: true}, "Binary file (1 byte), not shown."},
		{app.FileContent{Kind: app.KindFile, Size: 1023, Binary: true}, "Binary file (1023 bytes), not shown."},
		{app.FileContent{Kind: app.KindFile, Size: 1536, Binary: true}, "Binary file (1.5 KiB), not shown."},
		{app.FileContent{Kind: app.KindFile, Size: 3 << 20, TooLarge: true}, "Too large to show (3.0 MiB)."},
		{app.FileContent{Kind: app.KindFile, Size: 2, Text: "x\n"}, ""},
	} {
		if got := (filePage{File: c.file}).Guard(); got != c.want {
			t.Errorf("Guard of %+v = %q, want %q", c.file, got, c.want)
		}
	}
}
