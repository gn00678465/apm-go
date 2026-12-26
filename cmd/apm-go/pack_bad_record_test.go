package main

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

const bundleDirRel = "build/demo-1.0.0"

func hexOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func TestPackTakesNoBadRecordForItsOwn(t *testing.T) {
	t.Parallel()
	secret := hexOf("private\n")
	for name, record := range map[string]string{
		"a path above":              "    private.txt: " + secret + "\n    ../other: " + secret + "\n",
		"a path above, further in":  "    private.txt: " + secret + "\n    a/../../other: " + secret + "\n",
		"an absolute path":          "    private.txt: " + secret + "\n    /other: " + secret + "\n",
		"a drive":                   "    private.txt: " + secret + "\n    'C:/other': " + secret + "\n",
		"a hash that is none":       "    private.txt: " + secret + "\n    other: abc\n",
		"a hash that is too long":   "    private.txt: " + secret + "\n    other: " + secret + "00\n",
		"no file of the list there": "    gone.txt: " + secret + "\n",
	} {
		lock := "lockfile_version: '1'\ndependencies: []\npack:\n  format: plugin\n  bundle_files:\n" + record
		files := [][2]string{{"demo-1.0.0/apm.lock.yaml", lock}}
		if !strings.HasPrefix(name, "no file") {
			files = append(files, [2]string{"demo-1.0.0/private.txt", "private\n"})
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newBundlePackBox(t)
			for _, f := range files {
				b.write("build/"+f[0], f[1])
			}
			b.stops([]string{"demo-1.0.0"}, "pack")
			for format, write := range map[string]func(*testing.T, string, [][2]string){"zip": writeZip, "tar.gz": writeTarGz} {
				b := newBundlePackBox(t)
				b.write("build/keep", "")
				write(t, b.path(bundleDirRel+"."+format), files)
				b.stops([]string{"demo-1.0.0." + format}, "pack", "--archive", "--archive-format", format)
			}
		})
	}
}
