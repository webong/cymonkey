package volumeimage

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func root(t *testing.T, dir string) *os.Root {
	t.Helper()
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	return r
}

func write(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func export(t *testing.T, source string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "snapshot.tar.gz")
	output, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	if err := ExportRoot(t.Context(), output, root(t, source)); err != nil {
		t.Fatal(err)
	}
	return path
}

func archive(t *testing.T, headers ...tar.Header) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "made.tar.gz")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	compressed := gzip.NewWriter(file)
	entries := tar.NewWriter(compressed)
	for _, h := range headers {
		h.Mode = 0o600
		if err := entries.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if _, err := entries.Write(make([]byte, h.Size)); err != nil {
			t.Fatal(err)
		}
	}
	if err := entries.Close(); err != nil {
		t.Fatal(err)
	}
	if err := compressed.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

var enough = Limits{Bytes: 1 << 20, Entries: 100}

func TestExportThenRestore(t *testing.T) {
	source, destination := t.TempDir(), t.TempDir()
	write(t, filepath.Join(source, "nested", "value.txt"), []byte("kept"))
	if err := RestoreRootWithLimits(t.Context(), export(t, source), root(t, destination), enough); err != nil {
		t.Fatal(err)
	}
	if value, err := os.ReadFile(filepath.Join(destination, "nested", "value.txt")); err != nil || string(value) != "kept" {
		t.Fatalf("restored %q, %v", value, err)
	}
}

func TestExportRefusesSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need a privilege on Windows")
	}
	source := t.TempDir()
	if err := os.Symlink("/etc/hosts", filepath.Join(source, "link")); err != nil {
		t.Fatal(err)
	}
	if err := ExportRoot(t.Context(), new(discard), root(t, source)); err == nil {
		t.Fatal("a symlink was exported")
	}
}

type discard struct{}

func (*discard) Write(p []byte) (int, error) { return len(p), nil }

// A refused archive leaves the destination as it was.
func TestRestoreRefusesAndLeavesNothing(t *testing.T) {
	large := t.TempDir()
	write(t, filepath.Join(large, "large"), make([]byte, 4096))
	for name, c := range map[string]struct {
		archive string
		limits  Limits
	}{
		"parent":           {archive(t, tar.Header{Name: "ok", Size: 1}, tar.Header{Name: "../escape", Size: 1}), enough},
		"absolute":         {archive(t, tar.Header{Name: "/escape", Size: 1}), enough},
		"backslash":        {archive(t, tar.Header{Name: `nested\value`, Size: 1}), enough},
		"symlink":          {archive(t, tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc"}), enough},
		"too many bytes":   {export(t, large), Limits{Bytes: 1024, Entries: 10}},
		"too many entries": {archive(t, tar.Header{Name: "a"}, tar.Header{Name: "b"}), Limits{Bytes: 1024, Entries: 1}},
		"no limits":        {export(t, large), Limits{}},
	} {
		t.Run(name, func(t *testing.T) {
			destination := t.TempDir()
			if err := RestoreRootWithLimits(t.Context(), c.archive, root(t, destination), c.limits); err == nil {
				t.Fatal("accepted")
			}
			if entries, err := os.ReadDir(destination); err != nil || len(entries) != 0 {
				t.Fatalf("left %v, %v", entries, err)
			}
		})
	}
}

func TestRestoreNeedsAnEmptyDestination(t *testing.T) {
	source, destination := t.TempDir(), t.TempDir()
	write(t, filepath.Join(source, "new"), []byte("x"))
	write(t, filepath.Join(destination, "existing"), []byte("x"))
	if err := RestoreRootWithLimits(t.Context(), export(t, source), root(t, destination), enough); err == nil {
		t.Fatal("restored over existing files")
	}
}
