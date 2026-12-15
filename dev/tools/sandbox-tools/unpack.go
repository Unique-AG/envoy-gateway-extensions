package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
)

// pkgBinary returns the file called name from the payload of a macOS installer package: a xar archive whose Payload
// is a gzip-compressed cpio archive.
func pkgBinary(pkg []byte, name string) ([]byte, error) {
	payload, err := xarFile(pkg, "Payload")
	if err != nil {
		return nil, err
	}
	gz, err := gzip.NewReader(bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("open payload: %w", err)
	}
	defer gz.Close()
	cpio, err := io.ReadAll(io.LimitReader(gz, maxDownload+1))
	if err != nil {
		return nil, fmt.Errorf("read payload: %w", err)
	}
	if len(cpio) > maxDownload {
		return nil, fmt.Errorf("payload exceeds %d bytes", maxDownload)
	}
	return cpioMember(cpio, name)
}

// xarFile returns the content of a top-level file of a xar archive: a 28-byte header, a zlib-compressed XML table of
// contents and the heap that the table's offsets point into.
func xarFile(data []byte, name string) ([]byte, error) {
	const headerLen = 28
	if len(data) < headerLen || string(data[:4]) != "xar!" {
		return nil, errors.New("not a xar archive")
	}
	size := int(binary.BigEndian.Uint16(data[4:6]))
	tocLen := binary.BigEndian.Uint64(data[8:16])
	if size < headerLen || tocLen > uint64(len(data)-size) { //nolint:gosec // G115: len(data) is not negative, size is at most len(data).
		return nil, errors.New("xar header is inconsistent with the file size")
	}
	zr, err := zlib.NewReader(bytes.NewReader(data[size : size+int(tocLen)])) //nolint:gosec // G115: tocLen fits the file, checked above.
	if err != nil {
		return nil, fmt.Errorf("open xar table of contents: %w", err)
	}
	defer zr.Close()
	var toc struct {
		Files []struct {
			Name string `xml:"name"`
			Data struct {
				Offset   uint64 `xml:"offset"`
				Length   uint64 `xml:"length"`
				Encoding struct {
					Style string `xml:"style,attr"`
				} `xml:"encoding"`
			} `xml:"data"`
		} `xml:"toc>file"`
	}
	if err := xml.NewDecoder(io.LimitReader(zr, 16<<20)).Decode(&toc); err != nil {
		return nil, fmt.Errorf("read xar table of contents: %w", err)
	}
	heap := data[size+int(tocLen):] //nolint:gosec // G115: as above.
	for _, f := range toc.Files {
		if f.Name != name {
			continue
		}
		if f.Data.Offset > uint64(len(heap)) || f.Data.Length > uint64(len(heap))-f.Data.Offset {
			return nil, fmt.Errorf("xar entry %s lies outside the archive", name)
		}
		if style := f.Data.Encoding.Style; style != "application/octet-stream" {
			return nil, fmt.Errorf("xar entry %s has encoding %q, only a stored entry is supported", name, style)
		}
		return heap[f.Data.Offset : f.Data.Offset+f.Data.Length], nil
	}
	return nil, fmt.Errorf("xar archive has no %s", name)
}

// cpioMember returns the content of a regular file of an old-format ("odc", magic 070707) cpio archive: fixed
// 76-byte ASCII headers with octal fields, each followed by the file name and the content.
func cpioMember(archive []byte, name string) ([]byte, error) {
	const headerLen = 76
	octal := func(field []byte) (int, error) {
		n, err := strconv.ParseUint(string(field), 8, 31)
		if err != nil {
			return 0, fmt.Errorf("cpio header field %q: %w", field, err)
		}
		return int(n), nil
	}
	for len(archive) >= headerLen {
		if string(archive[:6]) != "070707" {
			return nil, errors.New("not an odc cpio archive")
		}
		mode, err := octal(archive[18:24])
		if err != nil {
			return nil, err
		}
		nameLen, err := octal(archive[59:65])
		if err != nil {
			return nil, err
		}
		fileLen, err := octal(archive[65:76])
		if err != nil {
			return nil, err
		}
		if nameLen < 1 || headerLen+nameLen+fileLen > len(archive) {
			return nil, errors.New("cpio entry lies outside the archive")
		}
		entry := strings.TrimPrefix(string(archive[headerLen:headerLen+nameLen-1]), "./")
		body := archive[headerLen+nameLen : headerLen+nameLen+fileLen]
		archive = archive[headerLen+nameLen+fileLen:]
		if entry == "TRAILER!!!" {
			break
		}
		if entry == name && mode&0o170000 == 0o100000 {
			return body, nil
		}
	}
	return nil, fmt.Errorf("package has no file %s", name)
}

// extractTree writes every regular file and folder of a .tar.gz below prefix into dir, which it empties first.
// Links and anything else are refused: the trees installed this way contain none.
func extractTree(archive []byte, prefix, dir string) error {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return fmt.Errorf("open archive: %w", err)
	}
	defer gz.Close()
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove %s: %w", dir, err)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open %s: %w", dir, err)
	}
	defer root.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read archive: %w", err)
		}
		name := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		rel, ok := strings.CutPrefix(name, prefix+"/")
		if !ok {
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			err = root.MkdirAll(rel, 0o750)
		case tar.TypeReg:
			err = writeTreeFile(root, rel, tr, hdr.FileInfo().Mode().Perm())
		default:
			err = fmt.Errorf("%s is neither a file nor a folder", hdr.Name)
		}
		if err != nil {
			return fmt.Errorf("extract %s: %w", hdr.Name, err)
		}
	}
}

func writeTreeFile(root *os.Root, name string, r io.Reader, mode os.FileMode) error {
	if dir := path.Dir(name); dir != "." {
		if err := root.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("create folder: %w", err)
		}
	}
	f, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create file: %w", err)
	}
	n, err := io.Copy(f, io.LimitReader(r, maxDownload+1))
	if err == nil && n > maxDownload {
		err = fmt.Errorf("exceeds %d bytes", maxDownload)
	}
	if err == nil {
		err = f.Chmod(mode | 0o600)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("write file: %w", err)
	}
	return nil
}

// digestFromAPI returns the sha256 that the GitHub API gives as the "digest" of the named asset of a release, for
// projects that publish no checksum file.
func digestFromAPI(body []byte, name string) (string, error) {
	var release struct {
		Assets []struct {
			Name   string `json:"name"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &release); err != nil {
		return "", fmt.Errorf("read the release: %w", err)
	}
	for _, a := range release.Assets {
		if a.Name != name {
			continue
		}
		sum, ok := strings.CutPrefix(a.Digest, "sha256:")
		if !ok || !sha256Pattern.MatchString(sum) {
			return "", fmt.Errorf("digest of %s is not a sha256: %q", name, a.Digest)
		}
		return sum, nil
	}
	return "", fmt.Errorf("the release has no asset %s", name)
}
