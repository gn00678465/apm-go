package main

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestPackReadsAnArchiveToItsEnd(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		format string
		damage func(data []byte) []byte
	}{
		"tar.gz without its last bytes": {"tar.gz", func(data []byte) []byte { return data[:len(data)-8] }},
		"tar.gz with a wrong checksum": {"tar.gz", func(data []byte) []byte {
			data[len(data)-8] ^= 0xff
			return data
		}},
		"tar.gz with bytes after it": {"tar.gz", func(data []byte) []byte { return append(data, "my notes"...) }},
		"zip with a wrong checksum": {"zip", func(data []byte) []byte {
			at := bytes.Index(data, []byte("PK\x01\x02")) + 16
			binary.LittleEndian.PutUint32(data[at:], ^binary.LittleEndian.Uint32(data[at:]))
			return data
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBundlePackBox(t)
			args := []string{"pack", "--archive", "--archive-format", tc.format}
			b.succeeds(args...)
			archive := bundleDirRel + "." + tc.format
			b.write(archive, string(tc.damage([]byte(b.read(archive)))))
			b.stops([]string{"demo-1.0.0." + tc.format}, args...)
		})
	}
}
