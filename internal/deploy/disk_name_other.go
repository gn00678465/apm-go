//go:build !windows

package deploy

func diskName(_, part string) string {
	return part
}
