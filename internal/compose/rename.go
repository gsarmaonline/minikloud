package compose

import (
	"fmt"
	"regexp"
	"slices"

	"minikloud/internal/spec"
)

type rename struct {
	from, to string
	re       *regexp.Regexp
}

// renameHosts rewrites references to a renamed service. In Compose the
// service name is a hostname, so DATABASE_URL=postgres://u:p@my_db/app works
// there. The service becomes my-db here, and the old name would not resolve.
// Config and secret values, commands, entrypoints, health commands and
// mounted files are rewritten, each with a finding.
func renameHosts(s *spec.Spec, canon map[string]string) []Finding {
	var renames []rename
	for _, original := range sortedKeys(canon) {
		if to := canon[original]; to != original {
			// A hostname ends at anything that cannot be part of one. A dot
			// before it means it is part of a longer domain name.
			re := regexp.MustCompile(`(^|[^A-Za-z0-9_.-])` + regexp.QuoteMeta(original) + `($|[^A-Za-z0-9_-])`)
			renames = append(renames, rename{from: original, to: to, re: re})
		}
	}
	if len(renames) == 0 {
		return nil
	}

	var findings []Finding
	note := func(service, field, where string, hit []rename) {
		for _, r := range hit {
			findings = append(findings, Finding{
				Service:     service,
				Field:       field,
				Disposition: Changed,
				Summary:     fmt.Sprintf("Hostname %s in %s is now %s.", r.from, where, r.to),
				Reason:      fmt.Sprintf("Service %s was renamed, so references to it were rewritten.", r.from),
			})
		}
	}
	rewriteMap := func(service string, values map[string]string) {
		for _, key := range sortedKeys(values) {
			value, hit := rewriteHosts(values[key], renames)
			values[key] = value
			note(service, "environment", key, hit)
		}
	}
	rewriteList := func(service, field string, values []string) {
		var all []rename
		for i, v := range values {
			value, hit := rewriteHosts(v, renames)
			values[i] = value
			for _, r := range hit {
				if !slices.ContainsFunc(all, func(a rename) bool { return a.from == r.from }) {
					all = append(all, r)
				}
			}
		}
		note(service, field, "the "+field, all)
	}

	rewriteMap("", s.Config)
	rewriteMap("", s.Secrets)
	for _, name := range sortedKeys(s.Services) {
		svc := s.Services[name]
		rewriteMap(name, svc.Config)
		rewriteMap(name, svc.Secrets)
		rewriteList(name, "command", svc.Command)
		rewriteList(name, "entrypoint", svc.Entrypoint)
		if svc.Health != nil {
			rewriteList(name, "healthcheck", svc.Health.Command)
		}
		for i, f := range svc.Files {
			content, hit := rewriteHosts(f.Content, renames)
			svc.Files[i].Content = content
			note(name, "volumes", f.Path, hit)
		}
		s.Services[name] = svc
	}
	return findings
}

// rewriteHosts replaces each renamed hostname in value and reports which
// renames applied.
func rewriteHosts(value string, renames []rename) (string, []rename) {
	var hit []rename
	for _, r := range renames {
		changed := false
		// Adjacent matches share a delimiter, so repeat until stable.
		for {
			next := r.re.ReplaceAllString(value, "${1}"+r.to+"${2}")
			if next == value {
				break
			}
			value = next
			changed = true
		}
		if changed {
			hit = append(hit, r)
		}
	}
	return value, hit
}
