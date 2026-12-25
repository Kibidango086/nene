package shell

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"path"
	"strings"
	"time"
)

func (s *Shell) cmdTar(_ context.Context, args []string, _ string) (string, string, int) {
	mode := byte(0)
	archive := ""
	gzipMode := false
	verbose := false
	targetDir := ""
	var operands []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && len(a) > 1 && !strings.HasPrefix(a, "--") {
			flags := a[1:]
			for j := 0; j < len(flags); j++ {
				switch flags[j] {
				case 'c', 'x', 't':
					mode = flags[j]
				case 'z':
					gzipMode = true
				case 'v':
					verbose = true
				case 'f':
					if j+1 < len(flags) {
						archive = flags[j+1:]
						j = len(flags)
					} else if i+1 < len(args) {
						i++
						archive = args[i]
					}
				case 'C':
					if j+1 < len(flags) {
						targetDir = flags[j+1:]
						j = len(flags)
					} else if i+1 < len(args) {
						i++
						targetDir = args[i]
					}
				default:
					// ignore common flags like p, m, O, etc.
				}
			}
			continue
		}
		operands = append(operands, a)
	}
	if mode == 0 {
		return "", "tar: one of -c, -x, -t is required\n", 2
	}
	if archive == "" {
		return "", "tar: -f ARCHIVE is required\n", 2
	}
	switch mode {
	case 'c':
		return s.tarCreate(archive, operands, gzipMode, verbose)
	case 't':
		return s.tarList(archive, verbose)
	case 'x':
		return s.tarExtract(archive, targetDir, verbose)
	}
	return "", "tar: unsupported mode\n", 2
}

func (s *Shell) tarCreate(archive string, inputs []string, useGzip, verbose bool) (string, string, int) {
	if len(inputs) == 0 {
		return "", "tar: no files to archive\n", 2
	}
	var buf bytes.Buffer
	var tw *tar.Writer
	var gw *gzip.Writer
	if useGzip {
		gw = gzip.NewWriter(&buf)
		tw = tar.NewWriter(gw)
	} else {
		tw = tar.NewWriter(&buf)
	}
	now := time.Now()
	addFile := func(full, name string) error {
		data, err := s.fs.ReadFile(full)
		if err != nil {
			return err
		}
		hdr := &tar.Header{
			Name:     strings.TrimPrefix(name, "/"),
			Mode:     0o644,
			Size:     int64(len(data)),
			ModTime:  now,
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		_, err = tw.Write(data)
		return err
	}
	addDir := func(name string) error {
		hdr := &tar.Header{
			Name:     strings.TrimSuffix(strings.TrimPrefix(name, "/"), "/") + "/",
			Mode:     0o755,
			ModTime:  now,
			Typeflag: tar.TypeDir,
		}
		return tw.WriteHeader(hdr)
	}
	var addPath func(full, name string) error
	addPath = func(full, name string) error {
		if data, err := s.fs.ReadFile(full); err == nil {
			_ = data
			_ = verbose
			return addFile(full, name)
		}
		entries, err := s.fs.ReadDir(full)
		if err != nil {
			return err
		}
		if err := addDir(name); err != nil {
			return err
		}
		for _, e := range entries {
			if err := addPath(e.Path, path.Join(name, e.Name)); err != nil {
				return err
			}
		}
		return nil
	}
	for _, in := range inputs {
		clean := strings.TrimPrefix(path.Clean(in), "./")
		full := s.resolve(in)
		if err := addPath(full, clean); err != nil {
			return "", "tar: " + in + ": " + err.Error() + "\n", 1
		}
	}
	if err := tw.Close(); err != nil {
		return "", "tar: " + err.Error() + "\n", 1
	}
	if gw != nil {
		if err := gw.Close(); err != nil {
			return "", "tar: " + err.Error() + "\n", 1
		}
	}
	if err := s.fs.WriteFile(s.resolve(archive), buf.Bytes()); err != nil {
		return "", "tar: " + archive + ": " + err.Error() + "\n", 1
	}
	return "", "", 0
}

func (s *Shell) openTar(archive string) (*tar.Reader, func(), string, int) {
	raw, err := s.fs.ReadFile(s.resolve(archive))
	if err != nil {
		return nil, nil, "tar: " + archive + ": " + err.Error() + "\n", 1
	}
	var r io.Reader = bytes.NewReader(raw)
	cleanup := func() {}
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		gr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, nil, "tar: " + err.Error() + "\n", 1
		}
		r = gr
		cleanup = func() { _ = gr.Close() }
	}
	return tar.NewReader(r), cleanup, "", 0
}

func (s *Shell) tarList(archive string, verbose bool) (string, string, int) {
	tr, cleanup, errOut, code := s.openTar(archive)
	if code != 0 {
		return "", errOut, code
	}
	defer cleanup()
	var sb strings.Builder
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", "tar: " + err.Error() + "\n", 1
		}
		if verbose {
			fmt.Fprintf(&sb, "%s %8d %s\n", hdr.FileInfo().Mode(), hdr.Size, hdr.Name)
		} else {
			sb.WriteString(hdr.Name + "\n")
		}
	}
	return sb.String(), "", 0
}

func (s *Shell) tarExtract(archive, targetDir string, verbose bool) (string, string, int) {
	tr, cleanup, errOut, code := s.openTar(archive)
	if code != 0 {
		return "", errOut, code
	}
	defer cleanup()
	base := "."
	if targetDir != "" {
		base = targetDir
	}
	if err := s.fs.MkdirAll(s.resolve(base)); err != nil {
		return "", "tar: " + err.Error() + "\n", 1
	}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", "tar: " + err.Error() + "\n", 1
		}
		clean := path.Clean(hdr.Name)
		if clean == "." || clean == "/" || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
			continue
		}
		dest := s.resolve(path.Join(base, clean))
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := s.fs.MkdirAll(dest); err != nil {
				return "", "tar: " + hdr.Name + ": " + err.Error() + "\n", 1
			}
			_ = verbose
		case tar.TypeReg, tar.TypeRegA:
			data, err := io.ReadAll(tr)
			if err != nil {
				return "", "tar: " + hdr.Name + ": " + err.Error() + "\n", 1
			}
			if err := s.fs.WriteFile(dest, data); err != nil {
				return "", "tar: " + hdr.Name + ": " + err.Error() + "\n", 1
			}
			_ = verbose
		}
	}
	return "", "", 0
}
