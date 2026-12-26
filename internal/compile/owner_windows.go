package compile

import "os"

func keepOwner(*os.File, os.FileInfo) {}
