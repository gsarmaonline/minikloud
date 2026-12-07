package compose

import (
	"fmt"
	"slices"
	"strings"

	"minikloud/internal/spec"
)

// Disposition is one result on the import review.
type Disposition string

const (
	// Mapped means the compose field is used as it is.
	Mapped Disposition = "mapped"
	// Changed means minikloud does the equivalent differently, and the
	// finding says why.
	Changed Disposition = "changed"
	// NeedsInput means the import cannot finish until the user answers.
	NeedsInput Disposition = "needs_input"
	// Unsupported means the field is refused or skipped. Blocker is set when
	// the app must not be deployed while the field remains.
	Unsupported Disposition = "unsupported"
)

// Finding is one compose field's result.
type Finding struct {
	Service     string      `json:"service,omitempty"`
	Field       string      `json:"field"`
	Disposition Disposition `json:"disposition"`
	Summary     string      `json:"summary"`
	Reason      string      `json:"reason,omitempty"`
	Blocker     bool        `json:"blocker,omitempty"`
}

// Result is a spec and the review of how it was produced.
type Result struct {
	Spec     spec.Spec
	Findings []Finding
}

// Blocked reports whether a finding forbids deploying the spec.
func (r Result) Blocked() bool {
	for _, f := range r.Findings {
		if f.Blocker {
			return true
		}
	}
	return false
}

// Deployable reports whether the spec can be deployed. A change is allowed:
// the finding already explains it. A missing answer or a blocker is not.
func (r Result) Deployable() error {
	var problems []string
	for _, f := range r.Findings {
		if f.Blocker || f.Disposition == NeedsInput {
			where := f.Field
			if f.Service != "" {
				where = f.Service + " " + f.Field
			}
			problems = append(problems, where+": "+f.Summary)
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("import is not deployable: %s", strings.Join(problems, "; "))
	}
	return r.Spec.Ready()
}

func sortFindings(findings []Finding) []Finding {
	slices.SortFunc(findings, func(a, b Finding) int {
		if c := strings.Compare(a.Service, b.Service); c != 0 {
			return c
		}
		if c := strings.Compare(a.Field, b.Field); c != 0 {
			return c
		}
		return strings.Compare(a.Summary, b.Summary)
	})
	return findings
}
