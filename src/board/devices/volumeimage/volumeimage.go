// Package volumeimage exports and restores the contents of one local directory
// as a bounded tar.gz. Identity, authorization and retention belong to the caller.
package volumeimage

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Limits bounds decompressed archive contents during restore.
type Limits struct {
	Bytes   int64
	Entries int
}

// ExportRoot writes a gzip-compressed tar archive of the regular files and
// directories below root. It refuses symlinks and special files, so a snapshot
// cannot reach outside it, and it reads through a pinned directory handle, so
// concurrent renames cannot either.
func ExportRoot(ctx context.Context, output io.Writer, root *os.Root) error {
	if output == nil || root == nil {
		return errors.New("volume export requires an output and root")
	}
	gzipWriter := gzip.NewWriter(output)
	tarWriter := tar.NewWriter(gzipWriter)
	walkErr := fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if path == "." {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || (!info.IsDir() && !info.Mode().IsRegular()) {
			return fmt.Errorf("snapshot refuses unsupported file %q", path)
		}
		var input *os.File
		if !info.IsDir() {
			input, err = root.Open(path)
			if err != nil {
				return err
			}
			info, err = input.Stat()
			if err != nil {
				input.Close()
				return err
			}
			if !info.Mode().IsRegular() {
				input.Close()
				return errors.New("snapshot source changed type")
			}
		}
		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		header.Name = filepath.ToSlash(path)
		if info.IsDir() {
			header.Name += "/"
		}
		if err := tarWriter.WriteHeader(header); err != nil {
			if input != nil {
				input.Close()
			}
			return err
		}
		if info.IsDir() {
			return nil
		}
		_, copyErr := io.Copy(tarWriter, contextReader{ctx: ctx, reader: input})
		closeErr := input.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
	closeTarErr := tarWriter.Close()
	closeGzipErr := gzipWriter.Close()
	if walkErr != nil {
		return walkErr
	}
	if closeTarErr != nil {
		return closeTarErr
	}
	return closeGzipErr
}

// RestoreRootWithLimits restores an archive into a pinned empty directory. It
// extracts inside the directory and moves the top-level entries into place only
// after the whole archive was accepted.
func RestoreRootWithLimits(ctx context.Context, archivePath string, destination *os.Root, limits Limits) error {
	if destination == nil {
		return errors.New("volume restore requires a destination")
	}
	if limits.Bytes <= 0 || limits.Entries <= 0 {
		return errors.New("archive requires positive extraction limits")
	}
	existing, err := fs.ReadDir(destination.FS(), ".")
	if err != nil {
		return err
	}
	if len(existing) != 0 {
		return errors.New("volume restore requires an empty destination")
	}
	var key [16]byte
	if _, err = rand.Read(key[:]); err != nil {
		return err
	}
	temporary := ".restore-" + hex.EncodeToString(key[:])
	if err = destination.Mkdir(temporary, 0o700); err != nil {
		return err
	}
	defer destination.RemoveAll(temporary)
	stage, err := destination.OpenRoot(temporary)
	if err != nil {
		return err
	}
	defer stage.Close()
	archive, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer archive.Close()
	gzipReader, err := gzip.NewReader(archive)
	if err != nil {
		return fmt.Errorf("open volume snapshot: %w", err)
	}
	defer gzipReader.Close()
	tarReader := tar.NewReader(gzipReader)
	var extracted int64
	entriesRead := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read volume snapshot: %w", err)
		}
		entriesRead++
		if header.Size < 0 || header.Size > limits.Bytes-extracted || entriesRead > limits.Entries {
			return errors.New("archive extraction limit exceeded")
		}
		extracted += header.Size
		path, err := archiveDestination(header.Name)
		if err != nil {
			return err
		}
		switch header.Typeflag {
		case tar.TypeDir:
			if err := stage.MkdirAll(path, 0o700); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			if err := stage.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return err
			}
			output, err := stage.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			_, copyErr := io.Copy(output, contextReader{ctx: ctx, reader: tarReader})
			closeErr := output.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
		default:
			return fmt.Errorf("snapshot contains unsupported archive entry %q", header.Name)
		}
	}
	entries, err := fs.ReadDir(stage.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := destination.Rename(filepath.Join(temporary, entry.Name()), entry.Name()); err != nil {
			return err
		}
	}
	return nil
}

func archiveDestination(name string) (string, error) {
	if strings.ContainsRune(name, '\\') {
		return "", fmt.Errorf("snapshot archive entry %q uses a non-portable separator", name)
	}
	clean := filepath.Clean(filepath.FromSlash(name))
	if clean == "." || filepath.VolumeName(clean) != "" ||
		filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("snapshot archive entry %q escapes destination", name)
	}
	return clean, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
