package authoring

import "os"

func SetTempWriteForTest(write func(f *os.File, data []byte) error) (restore func()) {
	prev := writeTemp
	writeTemp = write
	return func() { writeTemp = prev }
}
