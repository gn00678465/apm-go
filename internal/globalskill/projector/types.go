package projector

import (
	"fmt"
	"strings"
)

type TargetKey string

const (
	TargetClaude      TargetKey = "claude"
	TargetCodex       TargetKey = "codex"
	TargetAntigravity TargetKey = "antigravity"
)

func TargetKeys() []TargetKey {
	return []TargetKey{TargetClaude, TargetCodex, TargetAntigravity}
}

func (t *TargetKey) UnmarshalText(b []byte) error {
	return parseEnum(t, string(b), "target", TargetKeys()...)
}

type Mode string

const (
	ModeSymlink  Mode = "symlink"
	ModeJunction Mode = "junction"
	ModeCopy     Mode = "copy"
)

func (m *Mode) UnmarshalText(b []byte) error {
	return parseEnum(m, string(b), "projection mode", ModeSymlink, ModeJunction, ModeCopy)
}

func (m Mode) isLink() bool { return m == ModeSymlink || m == ModeJunction }

type Digest string

const digestPrefix = "sha256-"

func ParseDigest(s string) (Digest, error) {
	hexPart, ok := strings.CutPrefix(s, digestPrefix)
	if !ok || len(hexPart) != 64 {
		return "", fmt.Errorf("invalid digest %q: want %s followed by 64 lowercase hex digits", s, digestPrefix)
	}
	for _, r := range hexPart {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return "", fmt.Errorf("invalid digest %q: want %s followed by 64 lowercase hex digits", s, digestPrefix)
		}
	}
	return Digest(s), nil
}

func (d *Digest) UnmarshalText(b []byte) error {
	v, err := ParseDigest(string(b))
	if err != nil {
		return err
	}
	*d = v
	return nil
}

func parseEnum[T ~string](dst *T, s, what string, allowed ...T) error {
	for _, a := range allowed {
		if T(s) == a {
			*dst = a
			return nil
		}
	}
	names := make([]string, len(allowed))
	for i, a := range allowed {
		names[i] = string(a)
	}
	return fmt.Errorf("unknown %s %q: want one of %s", what, s, strings.Join(names, ", "))
}
