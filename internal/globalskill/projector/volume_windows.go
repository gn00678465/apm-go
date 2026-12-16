//go:build windows

package projector

import (
	"fmt"
	"strings"
)

func plainVolume(p string) (string, error) {
	var rest string
	switch {
	case strings.HasPrefix(p, `\\?\`), strings.HasPrefix(p, `\??\`):
		rest = p[4:]
	case strings.HasPrefix(p, `\\.\`):
		return "", fmt.Errorf("path %s is a device path, which apm-go does not compare with other paths", p)
	default:
		return p, nil
	}
	if len(rest) >= 2 && rest[1] == ':' && isDriveLetter(rest[0]) && (len(rest) == 2 || rest[2] == '\\') {
		if len(rest) == 2 {
			return rest + `\`, nil
		}
		return rest, nil
	}
	if len(rest) > 4 && strings.EqualFold(rest[:4], `UNC\`) {
		return `\\` + rest[4:], nil
	}
	return "", fmt.Errorf("path %s names its volume in a form apm-go does not compare with other paths", p)
}

func isDriveLetter(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}
