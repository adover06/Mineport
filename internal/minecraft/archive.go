package minecraft

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Limits protect the appliance's disk from hostile or broken uploads.
const (
	MaxWorldBytes = 8 << 30 // 8 GiB uncompressed
	MaxEntries    = 200000
)

var ErrUnsafeArchive = errors.New("archive contains an unsafe path")

// tarDir writes dir as a gzipped tar with paths relative to dir's parent
// (so the archive contains "<name>/...").
func tarDir(w io.Writer, dir string) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	base := filepath.Dir(dir)
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil // never archive symlinks
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(base, p)
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = filepath.ToSlash(rel)
		hdr.Uname, hdr.Gname, hdr.Uid, hdr.Gid = "", "", 0, 0
		if d.IsDir() {
			hdr.Name += "/"
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if d.Type().IsRegular() {
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			_, err = io.Copy(tw, f)
			f.Close()
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

// safeJoin resolves an archive member name under dest, rejecting absolute
// paths, "..", and anything that would escape dest.
func safeJoin(dest, name string) (string, error) {
	name = strings.ReplaceAll(name, `\`, "/")
	if path.IsAbs(name) || filepath.VolumeName(name) != "" || (len(name) > 1 && name[1] == ':') {
		return "", fmt.Errorf("%w: %q", ErrUnsafeArchive, name)
	}
	for _, part := range strings.Split(name, "/") {
		if part == ".." {
			return "", fmt.Errorf("%w: %q", ErrUnsafeArchive, name)
		}
	}
	clean := path.Clean(name)
	if clean == "." {
		return dest, nil
	}
	p := filepath.Join(dest, filepath.FromSlash(clean))
	if !strings.HasPrefix(p, dest+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q", ErrUnsafeArchive, name)
	}
	return p, nil
}

type budget struct{ bytes, entries int64 }

func (b *budget) take(n int64) error {
	b.entries++
	b.bytes += n
	if b.entries > MaxEntries {
		return errors.New("archive has too many files")
	}
	if b.bytes > MaxWorldBytes {
		return errors.New("archive is too large")
	}
	return nil
}

func writeFile(p string, r io.Reader, b *budget) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(r, MaxWorldBytes-b.bytes+1))
	cerr := f.Close()
	if err != nil {
		return err
	}
	if err := b.take(n); err != nil {
		return err
	}
	return cerr
}

// extractTarGz extracts r into dest (which must exist). Only regular files
// and directories are created; links and devices are rejected.
func extractTarGz(r io.Reader, dest string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("not a .tar.gz file: %w", err)
	}
	tr := tar.NewReader(gz)
	var b budget
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		p, err := safeJoin(dest, h.Name)
		if err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(p, 0o750); err != nil {
				return err
			}
			if err := b.take(0); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := writeFile(p, tr, &b); err != nil {
				return err
			}
		case tar.TypeXGlobalHeader, tar.TypeXHeader:
		default:
			return fmt.Errorf("%w: %q is a link or special file", ErrUnsafeArchive, h.Name)
		}
	}
}

// extractZip extracts a zip file (common for worlds shared online).
func extractZip(f *os.File, dest string) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	zr, err := zip.NewReader(f, st.Size())
	if err != nil {
		return fmt.Errorf("not a .zip file: %w", err)
	}
	var b budget
	for _, zf := range zr.File {
		p, err := safeJoin(dest, zf.Name)
		if err != nil {
			return err
		}
		mode := zf.Mode()
		switch {
		case mode.IsDir():
			if err := os.MkdirAll(p, 0o750); err != nil {
				return err
			}
			if err := b.take(0); err != nil {
				return err
			}
		case mode.IsRegular():
			rc, err := zf.Open()
			if err != nil {
				return err
			}
			err = writeFile(p, rc, &b)
			rc.Close()
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w: %q is a link or special file", ErrUnsafeArchive, zf.Name)
		}
	}
	return nil
}

// sniffArchive reports "zip" or "tgz" from magic bytes.
func sniffArchive(f *os.File) (string, error) {
	head := make([]byte, 4)
	n, _ := f.ReadAt(head, 0)
	head = head[:n]
	switch {
	case bytes.HasPrefix(head, []byte("PK\x03\x04")):
		return "zip", nil
	case bytes.HasPrefix(head, []byte{0x1f, 0x8b}):
		return "tgz", nil
	}
	return "", errors.New("unsupported file: upload a .zip or .tar.gz world")
}

// findWorldRoot returns the directory under dir that contains level.dat:
// dir itself or a single nested directory (how most zips are made).
func findWorldRoot(dir string) (string, error) {
	var found []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && d.Name() == "level.dat" {
			found = append(found, filepath.Dir(p))
		}
		rel, _ := filepath.Rel(dir, p)
		if d.IsDir() && strings.Count(rel, string(filepath.Separator)) >= 2 {
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	switch len(found) {
	case 0:
		return "", errors.New("no level.dat found: this doesn't look like a Minecraft Java world")
	case 1:
		return found[0], nil
	}
	return "", errors.New("archive contains more than one world")
}
