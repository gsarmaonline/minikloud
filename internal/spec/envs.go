package spec

import (
	"fmt"
	"sort"
)

// Override is what one environment changes in the app. Everything it leaves
// out is the app's own, so an app is written once and each environment says
// only how it differs: fewer replicas in dev, another domain in staging.
type Override struct {
	Config   map[string]string          `yaml:"config,omitempty"`
	Secrets  map[string]string          `yaml:"secrets,omitempty"`
	Services map[string]ServiceOverride `yaml:"services,omitempty"`
	// Resources change the inputs of a resource in this environment, such as
	// a smaller database in dev.
	Resources map[string]ResourceOverride `yaml:"resources,omitempty"`
}

// ResourceOverride sets inputs of one resource in one environment. They
// replace the resource's own inputs of the same name.
type ResourceOverride struct {
	Vars map[string]string `yaml:"vars,omitempty"`
}

// ServiceOverride changes one service in one environment.
type ServiceOverride struct {
	// Image replaces the image, and replaces a build with it: an environment
	// can run an image that was built and tested elsewhere.
	Image string `yaml:"image,omitempty"`
	// Ref is the branch, tag or commit a built service is built from.
	Ref      string            `yaml:"ref,omitempty"`
	Replicas int               `yaml:"replicas,omitempty"`
	Size     Size              `yaml:"size,omitempty"`
	Domains  []string          `yaml:"domains,omitempty"`
	Config   map[string]string `yaml:"config,omitempty"`
	Secrets  map[string]string `yaml:"secrets,omitempty"`
}

// ForEnv returns the spec as the named environment runs it: the overrides
// applied, and no overrides left in it. An environment the spec does not
// mention gets the spec as it is.
func (s Spec) ForEnv(env string) Spec {
	o, ok := s.Envs[env]
	out := s
	out.Envs = nil
	if !ok {
		return out
	}
	out.Config, out.Secrets = mergeVars(s.Config, s.Secrets, o.Config, o.Secrets)
	if len(s.Resources) > 0 {
		out.Resources = make(map[string]Resource, len(s.Resources))
		for name, r := range s.Resources {
			if ro, ok := o.Resources[name]; ok && len(ro.Vars) > 0 {
				vars := make(map[string]string, len(r.Vars)+len(ro.Vars))
				for k, v := range r.Vars {
					vars[k] = v
				}
				for k, v := range ro.Vars {
					vars[k] = v
				}
				r.Vars = vars
			}
			out.Resources[name] = r
		}
	}
	if len(s.Services) > 0 {
		out.Services = make(map[string]Service, len(s.Services))
		for name, svc := range s.Services {
			if so, ok := o.Services[name]; ok {
				svc = svc.with(so)
			}
			out.Services[name] = svc
		}
	}
	return out
}

func (svc Service) with(o ServiceOverride) Service {
	if o.Image != "" {
		svc.Image, svc.Build = o.Image, nil
	}
	if o.Ref != "" && svc.Build != nil {
		b := *svc.Build
		b.Ref = o.Ref
		svc.Build = &b
	}
	if o.Replicas != 0 {
		svc.Replicas = o.Replicas
	}
	if o.Size != "" {
		svc.Size = o.Size
	}
	if o.Domains != nil {
		svc.Domains = o.Domains
	}
	svc.Config, svc.Secrets = mergeVars(svc.Config, svc.Secrets, o.Config, o.Secrets)
	return svc
}

// mergeVars applies an override's variables. A name set in one kind replaces
// the same name in the other, so a value can become a secret in production.
func mergeVars(config, secrets, oc, os map[string]string) (map[string]string, map[string]string) {
	if len(oc) == 0 && len(os) == 0 {
		return config, secrets
	}
	c, sec := map[string]string{}, map[string]string{}
	for k, v := range config {
		c[k] = v
	}
	for k, v := range secrets {
		sec[k] = v
	}
	for k, v := range oc {
		c[k] = v
		delete(sec, k)
	}
	for k, v := range os {
		sec[k] = v
		delete(c, k)
	}
	if len(c) == 0 {
		c = nil
	}
	if len(sec) == 0 {
		sec = nil
	}
	return c, sec
}

// EnvNames lists the environments the spec has overrides for.
func (s Spec) EnvNames() []string {
	names := make([]string, 0, len(s.Envs))
	for n := range s.Envs {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// validateEnvs checks the overrides, and that each environment's spec, with
// them applied, is itself valid.
func (s Spec) validateEnvs() Problems {
	var problems Problems
	for _, env := range s.EnvNames() {
		o := s.Envs[env]
		prefix := "environment " + env
		if !dnsLabel.MatchString(env) || len(env) > 20 {
			problems = append(problems, fmt.Sprintf("%s: the name must be a DNS label of at most 20 characters", prefix))
			continue
		}
		names := make([]string, 0, len(o.Services))
		for n := range o.Services {
			names = append(names, n)
		}
		sort.Strings(names)
		bad := false
		for _, n := range names {
			so := o.Services[n]
			svc, ok := s.Services[n]
			switch {
			case !ok:
				problems = append(problems, fmt.Sprintf("%s: unknown service %q", prefix, n))
				bad = true
			case so.Ref != "" && so.Image != "":
				problems = append(problems, fmt.Sprintf("%s: service %q sets both image and ref", prefix, n))
				bad = true
			case so.Ref != "" && svc.Build == nil:
				problems = append(problems, fmt.Sprintf("%s: service %q has no build, so it has no ref", prefix, n))
				bad = true
			case so.Replicas < 0:
				problems = append(problems, fmt.Sprintf("%s: service %q has negative replicas", prefix, n))
				bad = true
			}
		}
		if bad {
			continue
		}
		resolved := s.ForEnv(env)
		resolved.Name = s.Name
		if err := resolved.Validate(); err != nil {
			if ps, ok := err.(Problems); ok {
				for _, p := range ps {
					problems = append(problems, prefix+": "+p)
				}
			}
		}
	}
	return problems
}
