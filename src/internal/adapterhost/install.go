package adapterhost

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/webong/ext/pkg/ext-go/cengine/pledge"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/host/store"
	"github.com/webong/ext/pkg/ext-go/cengine/pledge/storelayout"
	"github.com/webong/ext/pkg/ext-go/engine/plugin"
	packagekit "github.com/webong/ext/pkg/ext-go/engine/plugin/package"
)

const (
	indexSuffix           = ".ctxadapter.json"
	maxIndexBytes   int64 = 1 << 20
	downloadTimeout       = 2 * time.Minute
)

var archiveLimits = store.Limits{MaxArchiveBytes: 256 << 20, MaxTreeBytes: 512 << 20, MaxTreeFiles: 4097}

// InstallSource installs an adapter from a directory, a package archive or a
// platform index. A remote source needs sha256. Installing never trusts.
func (s *Store) InstallSource(source, sha256 string) (*Adapter, error) {
	if sha256 != "" {
		if decoded, err := hex.DecodeString(sha256); err != nil || len(decoded) != 32 {
			return nil, errors.New("SHA-256 must contain 64 hexadecimal characters")
		}
	}
	if strings.HasPrefix(source, "http://") {
		return nil, errors.New("adapter packages must be downloaded over HTTPS")
	}
	if strings.HasPrefix(source, "https://") && sha256 == "" {
		return nil, errors.New("a remote adapter requires --sha256")
	}
	if isIndex(source) {
		return s.installIndex(source, sha256)
	}
	if !strings.HasPrefix(source, "https://") {
		info, err := os.Lstat(source)
		if err != nil {
			return nil, err
		}
		if info.IsDir() {
			if sha256 != "" {
				return nil, errors.New("--sha256 applies to adapter archives, not directories")
			}
			return s.Install(source)
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("adapter source must be a directory or regular archive")
		}
	}
	return s.installArchive(source, sha256, "")
}

func isIndex(source string) bool {
	if parsed, err := url.Parse(source); err == nil && parsed.Scheme == "https" {
		source = parsed.Path
	}
	return strings.HasSuffix(source, indexSuffix)
}

// fetch downloads an HTTPS source into directory, or returns a local path.
func fetch(source, directory string, limit int64) (string, error) {
	if !strings.HasPrefix(source, "https://") {
		return source, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), downloadTimeout)
	defer cancel()
	path := filepath.Join(directory, "download")
	if err := store.Download(ctx, nil, source, path, limit); err != nil {
		return "", fmt.Errorf("adapter download: %w", err)
	}
	return path, nil
}

func verifyFile(path, sha256 string) (string, error) {
	digest, err := pledge.FileDigest(path)
	if err != nil {
		return "", err
	}
	if sha256 != "" && !strings.EqualFold(digest, sha256) {
		return "", fmt.Errorf("%w: adapter SHA-256 mismatch", plugin.ErrMismatch)
	}
	return digest, nil
}

// installArchive extracts a sealed package archive for this platform and
// installs it. A local archive needs no pinned digest.
func (s *Store) installArchive(source, sha256, name string) (*Adapter, error) {
	work, err := os.MkdirTemp("", "cymonkey-adapter-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	path, err := fetch(source, work, archiveLimits.MaxArchiveBytes)
	if err != nil {
		return nil, err
	}
	digest, err := verifyFile(path, sha256)
	if err != nil {
		return nil, err
	}
	root, err := store.ExtractArchiveWithLayout(path, digest, filepath.Join(work, "package"), archiveLimits, storelayout.Ext())
	if err != nil {
		return nil, fmt.Errorf("adapter archive: %w", err)
	}
	manifest, _, err := readManifest(root)
	if err != nil {
		return nil, err
	}
	if manifest.Descriptor.Identity.Revision == "" {
		return nil, errors.New("adapter archive holds an unsealed manifest")
	}
	if name != "" && manifest.Name() != name {
		return nil, errors.New("adapter package name does not match its index")
	}
	for _, artifact := range manifest.Artifacts {
		if artifact.OS != "" && artifact.OS != runtime.GOOS || artifact.Arch != "" && artifact.Arch != runtime.GOARCH {
			return nil, fmt.Errorf("adapter package targets %s/%s, this machine is %s/%s", artifact.OS, artifact.Arch, runtime.GOOS, runtime.GOARCH)
		}
	}
	return s.Install(root)
}

func (s *Store) installIndex(source, sha256 string) (*Adapter, error) {
	work, err := os.MkdirTemp("", "cymonkey-adapter-index-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	path, err := fetch(source, work, maxIndexBytes)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxIndexBytes {
		return nil, errors.New("adapter index exceeds its size limit or is not a regular file")
	}
	if _, err := verifyFile(path, sha256); err != nil {
		return nil, err
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var index struct {
		FormatVersion int    `json:"format_version"`
		Name          string `json:"name"`
		Packages      map[string]struct {
			URL    string `json:"url"`
			SHA256 string `json:"sha256"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(contents, &index); err != nil {
		return nil, fmt.Errorf("invalid adapter index: %w", err)
	}
	if index.FormatVersion != 1 || !validName.MatchString(index.Name) {
		return nil, errors.New("adapter index has invalid metadata")
	}
	target := runtime.GOOS + "/" + runtime.GOARCH
	location, ok := index.Packages[target]
	if !ok {
		return nil, fmt.Errorf("adapter %s has no package for %s", index.Name, target)
	}
	if location.URL == "" || location.SHA256 == "" || isIndex(location.URL) {
		return nil, errors.New("adapter index has an invalid package reference")
	}
	reference := location.URL
	switch {
	case strings.HasPrefix(source, "https://"):
		base, err := url.Parse(source)
		if err != nil {
			return nil, err
		}
		resolved, err := base.Parse(location.URL)
		if err != nil {
			return nil, err
		}
		if resolved.Scheme != "https" || resolved.User != nil {
			return nil, errors.New("remote adapter index must reference an HTTPS package")
		}
		reference = resolved.String()
	case !strings.HasPrefix(location.URL, "https://"):
		if !plugin.PortablePath(location.URL) {
			return nil, errors.New("local adapter index has an invalid package path")
		}
		reference = filepath.Join(filepath.Dir(source), filepath.FromSlash(location.URL))
	}
	return s.installArchive(reference, location.SHA256, index.Name)
}

// Install copies an adapter directory into the store. A source directory holds
// a template, which the engine seals for this platform; a sealed package must
// match its manifest.
func (s *Store) Install(source string) (*Adapter, error) {
	work, err := os.MkdirTemp("", "cymonkey-adapter-stage-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)
	staged := filepath.Join(work, "package")
	if err := os.CopyFS(staged, os.DirFS(source)); err != nil {
		return nil, fmt.Errorf("copy adapter: %w", err)
	}
	if err := seal(staged); err != nil {
		return nil, err
	}
	packages, err := s.packages()
	if err != nil {
		return nil, err
	}
	// Read the package as an adapter before it reaches the store.
	manifest, _, err := readManifest(staged)
	if err != nil {
		return nil, err
	}
	if _, err := fromInstalled(store.Installed{Manifest: manifest, Directory: staged}); err != nil {
		return nil, err
	}
	if _, err := packages.InstallWithOptions(staged, store.CopyOptions{PreserveExecutableArtifacts: true}); err != nil {
		return nil, err
	}
	return s.Load(manifest.Name())
}

func readManifest(directory string) (packagekit.Manifest, string, error) {
	var manifest packagekit.Manifest
	path, err := storelayout.Ext().Locate(directory)
	if err != nil {
		return manifest, "", fmt.Errorf("adapter manifest: %w", err)
	}
	contents, err := os.ReadFile(filepath.Join(directory, path))
	if err != nil {
		return manifest, "", err
	}
	if err := plugin.Decode(contents, &manifest); err != nil {
		return manifest, "", fmt.Errorf("adapter manifest %s: %w", path, err)
	}
	return manifest, path, nil
}

// seal turns the template in directory into a sealed manifest for this
// platform. The launcher for the other kind of system is left out, and every
// other file is listed so that the seal covers the whole directory.
func seal(directory string) error {
	manifest, manifestPath, err := readManifest(directory)
	if err != nil {
		return err
	}
	if manifest.Descriptor.Identity.Revision != "" {
		return nil
	}
	drop := "main.windows"
	if runtime.GOOS == "windows" && slices.ContainsFunc(manifest.Entrypoints, func(e packagekit.Entrypoint) bool { return e.Name == drop }) {
		drop = "main"
	}
	for i, entry := range manifest.Entrypoints {
		if entry.Name != drop {
			continue
		}
		manifest.Entrypoints = slices.Delete(manifest.Entrypoints, i, i+1)
		if j := slices.IndexFunc(manifest.Artifacts, func(a packagekit.Artifact) bool { return a.Name == entry.Artifact }); j >= 0 {
			if err := os.Remove(filepath.Join(directory, filepath.FromSlash(manifest.Artifacts[j].Path))); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			manifest.Artifacts = slices.Delete(manifest.Artifacts, j, j+1)
		}
		break
	}
	listed := map[string]bool{manifestPath: true}
	for i := range manifest.Artifacts {
		artifact := &manifest.Artifacts[i]
		listed[artifact.Path] = true
		if info, err := os.Lstat(filepath.Join(directory, filepath.FromSlash(artifact.Path))); err != nil {
			return fmt.Errorf("adapter artifact %s: %w", artifact.Name, err)
		} else if info.IsDir() {
			artifact.Kind = packagekit.ArtifactTree
		}
	}
	extra := 0
	err = fs.WalkDir(os.DirFS(directory), ".", func(path string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir():
			if listed[path] {
				return fs.SkipDir
			}
		case !entry.Type().IsRegular():
			return fmt.Errorf("adapter file %s is not a regular file", path)
		case !listed[path]:
			extra++
			manifest.Artifacts = append(manifest.Artifacts, packagekit.Artifact{Name: "extra-" + strconv.Itoa(extra), Path: path})
		}
		return nil
	})
	if err != nil {
		return err
	}
	template, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	sealed, err := pledge.SealPackage(pledge.SealOptions{
		Manifest: template, Root: directory, ManifestPath: manifestPath, OS: runtime.GOOS, Arch: runtime.GOARCH,
	})
	if err != nil {
		return fmt.Errorf("seal adapter: %w", err)
	}
	return os.WriteFile(filepath.Join(directory, manifestPath), sealed, 0o644)
}
