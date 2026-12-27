package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"io"
	"maps"
	"path/filepath"
	"strings"
	"testing"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func zipAgain(data []byte, change func(h *zip.FileHeader)) []byte {
	zr := must(zip.NewReader(bytes.NewReader(data), int64(len(data))))
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for i, e := range zr.File {
		if i == 0 {
			change(&e.FileHeader)
		}
		if err := zw.Copy(e); err != nil {
			panic(err)
		}
	}
	if err := zw.Close(); err != nil {
		panic(err)
	}
	return out.Bytes()
}

func gunzip(data []byte) []byte {
	return must(io.ReadAll(must(gzip.NewReader(bytes.NewReader(data)))))
}

func gzipOf(data []byte, header gzip.Header) []byte {
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	gz.Header = header
	if _, err := gz.Write(data); err != nil {
		panic(err)
	}
	if err := gz.Close(); err != nil {
		panic(err)
	}
	return out.Bytes()
}

func tarAgain(data []byte, change func(h *tar.Header)) []byte {
	tr := tar.NewReader(bytes.NewReader(data))
	var out bytes.Buffer
	tw := tar.NewWriter(&out)
	for i := 0; ; i++ {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if i == 0 {
			change(h)
		}
		if err := errors.Join(err, tw.WriteHeader(h)); err != nil {
			panic(err)
		}
		if _, err := io.Copy(tw, tr); err != nil {
			panic(err)
		}
	}
	if err := tw.Close(); err != nil {
		panic(err)
	}
	return out.Bytes()
}

var changedArchives = map[string]struct {
	format string
	change func(data []byte) []byte
}{
	"tar.gz without its last bytes": {"tar.gz", func(data []byte) []byte { return data[:len(data)-8] }},
	"tar.gz with a wrong checksum": {"tar.gz", func(data []byte) []byte {
		data[len(data)-8] ^= 0xff
		return data
	}},
	"tar.gz with bytes after it":        {"tar.gz", func(data []byte) []byte { return append(data, "my notes"...) }},
	"tar.gz with zeros after it":        {"tar.gz", func(data []byte) []byte { return append(data, 0, 0, 0) }},
	"tar.gz with another gzip after it": {"tar.gz", func(data []byte) []byte { return append(data, gzipOf([]byte("mine"), gzip.Header{OS: 255})...) }},
	"tar.gz with an empty gzip after it": {"tar.gz", func(data []byte) []byte {
		return append(data, gzipOf(nil, gzip.Header{OS: 255, Comment: "mine"})...)
	}},
	"tar.gz with bytes after the tar": {"tar.gz", func(data []byte) []byte {
		return gzipOf(append(gunzip(data), "my notes"...), gzip.Header{OS: 255})
	}},
	"tar.gz with a name":    {"tar.gz", func(data []byte) []byte { return gzipOf(gunzip(data), gzip.Header{OS: 255, Name: "mine"}) }},
	"tar.gz with a comment": {"tar.gz", func(data []byte) []byte { return gzipOf(gunzip(data), gzip.Header{OS: 255, Comment: "mine"}) }},
	"tar.gz with an extra field": {"tar.gz", func(data []byte) []byte {
		return gzipOf(gunzip(data), gzip.Header{OS: 255, Extra: []byte("mine")})
	}},
	"tar.gz with a comment of a file": {"tar.gz", func(data []byte) []byte {
		return gzipOf(tarAgain(gunzip(data), func(h *tar.Header) {
			h.Format, h.PAXRecords = tar.FormatPAX, map[string]string{"comment": "mine"}
		}), gzip.Header{OS: 255})
	}},
	"zip with a wrong checksum": {"zip", func(data []byte) []byte {
		at := bytes.Index(data, []byte("PK\x01\x02")) + 16
		binary.LittleEndian.PutUint32(data[at:], ^binary.LittleEndian.Uint32(data[at:]))
		return data
	}},
	"zip with a comment": {"zip", func(data []byte) []byte {
		data[len(data)-2] = 4
		return append(data, "mine"...)
	}},
	"zip with a comment of a file": {"zip", func(data []byte) []byte { return zipAgain(data, func(h *zip.FileHeader) { h.Comment = "mine" }) }},
	"zip with an extra field": {"zip", func(data []byte) []byte {
		return zipAgain(data, func(h *zip.FileHeader) { h.Extra = []byte("\xfe\xca\x04\x00mine") })
	}},
	"zip with bytes before it":      {"zip", func(data []byte) []byte { return append([]byte("mine"), data...) }},
	"zip with bytes after it":       {"zip", func(data []byte) []byte { return append(data, "mine"...) }},
	"zip with a comment, bytes off": {"zip", func(data []byte) []byte { return append(append([]byte("mine"), data...), "mine"...) }},
}

func TestPackStopsAtAnArchiveItDidNotWriteLikeThis(t *testing.T) {
	t.Parallel()
	for name, tc := range changedArchives {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBundlePackBox(t)
			args := []string{"pack", "--archive", "--archive-format", tc.format}
			b.succeeds(args...)
			archive := bundleDirRel + "." + tc.format
			b.succeeds(args...)
			b.write(archive, string(tc.change([]byte(b.read(archive)))))
			b.stops([]string{"demo-1.0.0." + tc.format}, args...)
			b.succeeds(append(args, "--force")...)
			b.noScratch()
			b.succeeds(args...)
		})
	}
}

func TestPackStopsWhenTheArchiveChangesWhileItRuns(t *testing.T) {
	t.Parallel()
	for name, tc := range changedArchives {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBundlePackBox(t)
			args := []string{"pack", "--archive", "--archive-format", tc.format}
			b.succeeds(args...)
			archive := bundleDirRel + "." + tc.format
			b.write("changed", string(tc.change([]byte(b.read(archive)))))
			b.write(".apm/agents/a.agent.md", "new text\n")
			want := b.tree()
			want["/"+archive] = want["/changed"]
			res := b.runWhile("move", archive, archive, "@"+b.path("changed"), args...)
			if text := filepath.ToSlash(res.text()); res.code != 1 || !strings.Contains(text, archive) || !strings.Contains(text, "wrote nothing") {
				t.Errorf("exit %d, want 1 and %s named\n%s", res.code, archive, text)
			}
			if got := b.tree(); !maps.Equal(got, want) {
				t.Errorf("files = %v\nwant    %v", got, want)
			}
		})
	}
}

func TestPackStopsWhenAnotherPackWroteTheArchiveMeanwhile(t *testing.T) {
	t.Parallel()
	for _, format := range []string{"zip", "tar.gz"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			b := newBundlePackBox(t)
			args := []string{"pack", "--archive", "--archive-format", format}
			archive := bundleDirRel + "." + format
			b.write(".apm/agents/a.agent.md", "their text\n")
			b.succeeds(args...)
			theirs := b.read(archive)
			b.write("theirs", theirs)
			b.write(".apm/agents/a.agent.md", "my text\n")
			b.succeeds(args...)
			res := b.runWhile("move", archive, archive, "@"+b.path("theirs"), args...)
			if res.code != 1 || b.read(archive) != theirs {
				t.Errorf("exit %d, want 1 and the archive of the other pack\n%s", res.code, res.text())
			}
			b.noScratch()
		})
	}
}
