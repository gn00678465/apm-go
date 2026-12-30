package yamlcore

import (
	"bytes"
	"fmt"
	"os"
	"unicode/utf8"
)

func ReadFile(path string, forEdit bool) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil || !forEdit || utf8.Valid(data) && !bytes.ContainsRune(data, 0) {
		return data, err
	}
	encoding := "not UTF-8"
	switch {
	case bytes.HasPrefix(data, []byte{0xff, 0xfe}):
		encoding = "UTF-16 LE"
	case bytes.HasPrefix(data, []byte{0xfe, 0xff}):
		encoding = "UTF-16 BE"
	}
	return nil, fmt.Errorf("%s is %s; save it as UTF-8 and retry", path, encoding)
}
