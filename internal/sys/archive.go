package sys

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/kapilash/palup/internal/archivebudget"
)

type archiveLink struct {
	name   string
	target string
	hard   bool
}

type extractor struct {
	root  *os.Root
	total int64
	count int64
	links []archiveLink
}

func archivePath(name string) (string, error) {
	if strings.ContainsAny(name, `\:`) || !filepath.IsLocal(filepath.FromSlash(name)) {
		return "", fmt.Errorf("unsafe archive path %q", name)
	}
	return filepath.FromSlash(path.Clean(name)), nil
}

func Extract(archive, format, destination string) error {
	root, err := os.OpenRoot(destination)
	if err != nil {
		return err
	}
	defer root.Close()
	e := extractor{root: root}
	switch format {
	case "tar.gz":
		err = e.tar(archive)
	case "zip":
		err = e.zip(archive)
	default:
		return fmt.Errorf("unsupported archive format %q", format)
	}
	if err != nil {
		return err
	}
	// Links are created last so no archive file can be written through one.
	for _, link := range e.links {
		if link.hard {
			err = root.Link(link.target, link.name)
		} else {
			err = root.Symlink(link.target, link.name)
		}
		if err != nil {
			return err
		}
	}
	for _, link := range e.links {
		if _, err := root.Stat(link.name); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("invalid archive link %q: %w", link.name, err)
		}
	}
	return nil
}

func (e *extractor) reserve(size int64) error {
	total, count, ok := archivebudget.Admit(e.total, e.count, size)
	if !ok {
		return fmt.Errorf("archive exceeds extraction limits")
	}
	e.total, e.count = total, count
	return nil
}

func (e *extractor) entry(name string, mode fs.FileMode, size int64, body io.Reader) error {
	local, err := archivePath(name)
	if err != nil {
		return err
	}
	if err := e.reserve(size); err != nil {
		return err
	}
	if mode.IsDir() {
		return e.root.MkdirAll(local, 0755)
	}
	if err := e.root.MkdirAll(filepath.Dir(local), 0755); err != nil {
		return err
	}
	if mode&fs.ModeSymlink != 0 {
		if size > 4096 {
			return fmt.Errorf("archive link target too long")
		}
		target, err := io.ReadAll(io.LimitReader(body, 4097))
		if err != nil {
			return err
		}
		return e.link(name, string(target), false)
	}
	if !mode.IsRegular() {
		return fmt.Errorf("unsupported archive entry %q", name)
	}
	perm := fs.FileMode(0644)
	if mode&0111 != 0 {
		perm = 0755
	}
	f, err := e.root.OpenFile(local, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(f, io.LimitReader(body, size+1))
	closeErr := f.Close()
	if copyErr != nil {
		return copyErr
	}
	if n != size {
		return fmt.Errorf("incorrect size for archive entry %q", name)
	}
	return closeErr
}

func (e *extractor) link(name, target string, hard bool) error {
	local, err := archivePath(name)
	if err != nil {
		return err
	}
	if strings.ContainsAny(target, `\:`) || path.IsAbs(target) || target == "" {
		return fmt.Errorf("unsafe archive link %q -> %q", name, target)
	}
	resolved := target
	if !hard {
		resolved = path.Join(path.Dir(name), target)
	}
	if _, err := archivePath(resolved); err != nil {
		return err
	}
	if err := e.root.MkdirAll(filepath.Dir(local), 0755); err != nil {
		return err
	}
	e.links = append(e.links, archiveLink{local, filepath.FromSlash(target), hard})
	return nil
}

func (e *extractor) tar(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			const paddingLimit = 1 << 20
			n, err := io.Copy(io.Discard, io.LimitReader(gz, paddingLimit+1))
			if n > paddingLimit {
				return fmt.Errorf("archive exceeds trailing padding limit")
			}
			return err
		}
		if err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeXGlobalHeader:
			continue
		case tar.TypeReg, tar.TypeRegA, tar.TypeDir:
			err = e.entry(h.Name, h.FileInfo().Mode(), h.Size, tr)
		case tar.TypeSymlink, tar.TypeLink:
			if err := e.reserve(0); err != nil {
				return err
			}
			err = e.link(h.Name, h.Linkname, h.Typeflag == tar.TypeLink)
		default:
			err = fmt.Errorf("unsupported tar entry %q (type %d)", h.Name, h.Typeflag)
		}
		if err != nil {
			return err
		}
	}
}

func (e *extractor) zip(file string) error {
	z, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	for _, f := range z.File {
		if f.UncompressedSize64 > archivebudget.MaxBytes {
			return fmt.Errorf("archive exceeds extraction limits")
		}
		body, err := f.Open()
		if err != nil {
			return err
		}
		err = e.entry(f.Name, f.Mode(), int64(f.UncompressedSize64), body)
		closeErr := body.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}
