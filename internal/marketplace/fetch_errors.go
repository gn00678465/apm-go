package marketplace

import (
	"fmt"

	"github.com/apm-go/apm/internal/gitops"
)

type UnreachableError struct {
	Reason string
	text   string
}

func (e *UnreachableError) Error() string { return e.text }

type RewriteRejectedError struct {
	Name   string
	Reason string
}

func (e *RewriteRejectedError) Error() string {
	return fmt.Sprintf("Failed to fetch marketplace '%s': %s. Correct the matching Git configuration, then run 'apm-go marketplace update %s' to retry.", e.Name, e.Reason, e.Name)
}

func SafeSourceURL(raw string) string { return gitops.SafeURL(raw) }
