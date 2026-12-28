package bundle

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"slices"
)

var errBesideFiles = errors.New("it holds a comment or other data beside its files")

func readZipEntries(data []byte, each func(name string, r io.Reader) error) error {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return err
	}
	var filesAlone bytes.Buffer
	zw := zip.NewWriter(&filesAlone)
	for _, e := range zr.File {
		if e.Comment != "" || !isTimestamp(e.Extra) {
			return errBesideFiles
		}
		if err := zw.Copy(e); err != nil {
			return err
		}
		if e.FileInfo().IsDir() {
			continue
		}
		r, err := e.Open()
		if err != nil {
			return err
		}
		err = each(e.Name, r)
		r.Close()
		if err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	if !bytes.Equal(filesAlone.Bytes(), data) {
		return errBesideFiles
	}
	return nil
}

func isTimestamp(extra []byte) bool {
	return len(extra) == 0 || len(extra) == 9 && bytes.HasPrefix(extra, []byte{0x55, 0x54, 5, 0, 1})
}

var writtenPAXKeys = []string{"path", "size", "uid", "gid", "uname", "gname", "mtime"}

func readTarGzEntries(data []byte, each func(name string, r io.Reader) error) error {
	file := bytes.NewReader(data)
	gz, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	gz.Multistream(false)
	if gz.Comment != "" || gz.Name != "" || len(gz.Extra) > 0 {
		return errBesideFiles
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		for key := range hdr.PAXRecords {
			if !slices.Contains(writtenPAXKeys, key) {
				return errBesideFiles
			}
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if err := each(hdr.Name, tr); err != nil {
			return err
		}
	}
	rest, err := io.ReadAll(gz)
	if err != nil {
		return err
	}
	if file.Len() > 0 || len(bytes.Trim(rest, "\x00")) > 0 {
		return errBesideFiles
	}
	return nil
}
