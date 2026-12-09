package spec

import (
	"bytes"

	"gopkg.in/yaml.v3"
)

// Parse reads a spec from YAML. Omitted replicas default to 1 and an omitted
// size defaults to small, so a short file and the canonical form describe the
// same app. A bare number is accepted as a version (`16` and `"16"`).
func Parse(data []byte) (Spec, error) {
	var raw Spec
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&raw); err != nil {
		return Spec{}, err
	}
	for name, svc := range raw.Services {
		if svc.Replicas == 0 {
			svc.Replicas = 1
		}
		if svc.Size == "" {
			svc.Size = SizeSmall
		}
		raw.Services[name] = svc
	}
	return raw, nil
}

// Marshal writes the canonical spec, including secret values and attachment
// passwords. This is the copy minikloud stores.
func Marshal(s Spec) ([]byte, error) {
	return yaml.Marshal(s)
}

// MarshalPublic writes the spec for a repository. Secret values and
// attachment passwords are removed; the names stay, so the file still shows
// which variables and databases the app uses.
func MarshalPublic(s Spec) ([]byte, error) {
	s.Secrets = redact(s.Secrets)
	if len(s.Envs) > 0 {
		envs := make(map[string]Override, len(s.Envs))
		for name, o := range s.Envs {
			o.Secrets = redact(o.Secrets)
			if len(o.Services) > 0 {
				svcs := make(map[string]ServiceOverride, len(o.Services))
				for n, so := range o.Services {
					so.Secrets = redact(so.Secrets)
					svcs[n] = so
				}
				o.Services = svcs
			}
			envs[name] = o
		}
		s.Envs = envs
	}
	if len(s.Services) > 0 {
		cleared := make(map[string]Service, len(s.Services))
		for name, svc := range s.Services {
			svc.Secrets = redact(svc.Secrets)
			if svc.Build != nil && svc.Build.Token != "" {
				b := *svc.Build
				b.Token = ""
				svc.Build = &b
			}
			cleared[name] = svc
		}
		s.Services = cleared
	}
	if len(s.Attachments) > 0 {
		cleared := make(map[string]Attachment, len(s.Attachments))
		for name, a := range s.Attachments {
			a.Password = ""
			cleared[name] = a
		}
		s.Attachments = cleared
	}
	return yaml.Marshal(s)
}

func redact(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	out := make(map[string]string, len(values))
	for key := range values {
		out[key] = ""
	}
	return out
}

func (a *Attachment) UnmarshalYAML(node *yaml.Node) error {
	var fields struct {
		Engine   Engine    `yaml:"engine"`
		Version  yaml.Node `yaml:"version"`
		Username string    `yaml:"username"`
		Password string    `yaml:"password"`
		Database string    `yaml:"database"`
		Backup   *Backup   `yaml:"backup"`
	}
	if err := node.Decode(&fields); err != nil {
		return err
	}
	*a = Attachment{
		Engine:   fields.Engine,
		Version:  fields.Version.Value,
		Username: fields.Username,
		Password: fields.Password,
		Database: fields.Database,
		Backup:   fields.Backup,
	}
	return nil
}
