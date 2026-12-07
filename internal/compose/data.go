package compose

import (
	"fmt"
	"strings"

	"github.com/compose-spec/compose-go/v2/types"
	"github.com/distribution/reference"

	"minikloud/internal/spec"
)

func dataImage(image string) (spec.Engine, string, bool) {
	if image == "" {
		return "", "", false
	}
	ref, err := reference.ParseDockerRef(image)
	if err != nil {
		return "", "", false
	}
	base := reference.FamiliarName(ref)
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	var engine spec.Engine
	switch base {
	case "postgres", "postgresql":
		engine = spec.EnginePostgres
	case "mysql":
		engine = spec.EngineMySQL
	case "mariadb":
		engine = spec.EngineMariaDB
	case "redis":
		engine = spec.EngineRedis
	case "valkey":
		engine = spec.EngineValkey
	default:
		return "", "", false
	}
	version := ""
	if tagged, ok := ref.(reference.Tagged); ok {
		version = major(tagged.Tag())
	}
	return engine, version, true
}

func major(tag string) string {
	i := 0
	for i < len(tag) && tag[i] >= '0' && tag[i] <= '9' {
		i++
	}
	if i == 0 {
		return ""
	}
	return tag[:i]
}

func convertData(svc types.ServiceConfig, name string) (spec.Attachment, []Finding) {
	engine, version, _ := dataImage(svc.Image)
	attachment := spec.Attachment{Engine: engine, Version: version}
	var findings []Finding

	findings = append(findings, Finding{
		Service:     name,
		Field:       "image",
		Disposition: Mapped,
		Summary:     fmt.Sprintf("Managed %s %s, not a container.", engine, versionLabel(version)),
		Reason:      fmt.Sprintf("Image %s is a database minikloud runs itself.", svc.Image),
	})
	if version == "" {
		findings = append(findings, Finding{
			Service:     name,
			Field:       "image",
			Disposition: NeedsInput,
			Summary:     fmt.Sprintf("Image %s has no major version.", svc.Image),
			Reason:      "Set a major version, for example 16.",
		})
	}
	if !engine.Provisionable() {
		findings = append(findings, Finding{
			Service:     name,
			Field:       "image",
			Disposition: Unsupported,
			Blocker:     true,
			Summary:     fmt.Sprintf("%s is recognized and is not available yet.", engine),
			Reason:      "Postgres and Redis can be created. This engine cannot.",
		})
	}
	if svc.Build != nil {
		findings = append(findings, Finding{
			Service:     name,
			Field:       "build",
			Disposition: Changed,
			Summary:     "The build is not used.",
			Reason:      "A managed database is not built from a Dockerfile.",
		})
	}

	switch engine {
	case spec.EnginePostgres:
		user, userSet := env(svc, "POSTGRES_USER")
		password, passSet := env(svc, "POSTGRES_PASSWORD")
		database, dbSet := env(svc, "POSTGRES_DB")
		if !userSet || user == "" {
			user = "postgres"
		}
		if !dbSet || database == "" {
			database = user
		}
		attachment.Username = user
		attachment.Password = password
		attachment.Database = database
		if userSet && passSet && dbSet {
			findings = append(findings, Finding{
				Service:     name,
				Field:       "environment",
				Disposition: Mapped,
				Summary:     "The database keeps the user, password and database name.",
			})
		} else {
			var notes []string
			if !userSet {
				notes = append(notes, "POSTGRES_USER was unset, so the user is "+user)
			}
			if !dbSet {
				notes = append(notes, "POSTGRES_DB was unset, so the database name is "+database)
			}
			if !passSet {
				notes = append(notes, "No POSTGRES_PASSWORD was set, so minikloud will generate one")
			}
			reason := strings.Join(notes, ". ")
			if reason != "" {
				reason += "."
			}
			findings = append(findings, Finding{
				Service:     name,
				Field:       "environment",
				Disposition: Changed,
				Summary: fmt.Sprintf("The database user is %s and the database name is %s.",
					user, database),
				Reason: reason,
			})
		}
	case spec.EngineMySQL, spec.EngineMariaDB:
		user, userOK := firstEnv(svc, "MARIADB_USER", "MYSQL_USER")
		password, passOK := firstEnv(svc, "MARIADB_PASSWORD", "MYSQL_PASSWORD")
		db, dbOK := firstEnv(svc, "MARIADB_DATABASE", "MYSQL_DATABASE")
		root, rootOK := firstEnv(svc, "MARIADB_ROOT_PASSWORD", "MYSQL_ROOT_PASSWORD")
		if !userOK && rootOK {
			user = "root"
			password = root
			findings = append(findings, Finding{
				Service:     name,
				Field:       "environment",
				Disposition: Changed,
				Summary:     "The database uses the root account.",
				Reason:      "MYSQL_USER was not set, so the root password is the credential that is kept.",
			})
		} else if userOK || passOK || dbOK {
			findings = append(findings, Finding{
				Service:     name,
				Field:       "environment",
				Disposition: Mapped,
				Summary:     "The database keeps the user, password and database name.",
			})
		}
		attachment.Username = user
		attachment.Password = password
		attachment.Database = db
	case spec.EngineRedis, spec.EngineValkey:
		if password, ok := env(svc, "REDIS_PASSWORD"); ok {
			attachment.Password = password
			findings = append(findings, Finding{
				Service:     name,
				Field:       "environment",
				Disposition: Mapped,
				Summary:     "The instance keeps REDIS_PASSWORD.",
			})
		} else if password, ok := requirePass(svc); ok {
			attachment.Password = password
			findings = append(findings, Finding{
				Service:     name,
				Field:       "command",
				Disposition: Changed,
				Summary:     "The password is taken from requirepass.",
				Reason:      "The managed instance uses that password, and the command is not copied.",
			})
		} else {
			findings = append(findings, Finding{
				Service:     name,
				Field:       "environment",
				Disposition: Mapped,
				Summary:     "No password was set, so the instance will not require one.",
			})
		}
	}

	var ignored []string
	for _, key := range sortedKeys(svc.Environment) {
		if consumedEnv(engine, key) {
			continue
		}
		ignored = append(ignored, key)
	}
	if len(ignored) > 0 {
		findings = append(findings, Finding{
			Service:     name,
			Field:       "environment",
			Disposition: Unsupported,
			Summary:     "These variables are not applied to the managed database: " + strings.Join(ignored, ", ") + ".",
			Reason:      "minikloud manages the database configuration.",
		})
	}
	if len(svc.Volumes) > 0 {
		findings = append(findings, Finding{
			Service:     name,
			Field:       "volumes",
			Disposition: Changed,
			Summary:     "The volume is not used. minikloud manages storage for this database.",
		})
	}
	if len(svc.Ports) > 0 && engine.Port() != 0 {
		findings = append(findings, Finding{
			Service:     name,
			Field:       "ports",
			Disposition: Changed,
			Summary:     fmt.Sprintf("The database is not published. Other services reach it at %s:%d.", name, engine.Port()),
			Reason:      "A managed database has no host port. The service name stays as the hostname.",
		})
	} else if engine.Port() != 0 {
		findings = append(findings, Finding{
			Service:     name,
			Field:       "ports",
			Disposition: Mapped,
			Summary:     fmt.Sprintf("Other services reach it at %s:%d.", name, engine.Port()),
		})
	}
	return attachment, findings
}

func versionLabel(version string) string {
	if version == "" {
		return "with no version"
	}
	return version
}

func consumedEnv(engine spec.Engine, key string) bool {
	switch engine {
	case spec.EnginePostgres:
		return key == "POSTGRES_USER" || key == "POSTGRES_PASSWORD" || key == "POSTGRES_DB"
	case spec.EngineMySQL, spec.EngineMariaDB:
		switch key {
		case "MYSQL_USER", "MYSQL_PASSWORD", "MYSQL_DATABASE", "MYSQL_ROOT_PASSWORD",
			"MARIADB_USER", "MARIADB_PASSWORD", "MARIADB_DATABASE", "MARIADB_ROOT_PASSWORD":
			return true
		}
	case spec.EngineRedis, spec.EngineValkey:
		return key == "REDIS_PASSWORD"
	}
	return false
}

func env(svc types.ServiceConfig, key string) (string, bool) {
	value, ok := svc.Environment[key]
	if !ok || value == nil {
		return "", false
	}
	return *value, true
}

func firstEnv(svc types.ServiceConfig, keys ...string) (string, bool) {
	for _, key := range keys {
		if value, ok := env(svc, key); ok {
			return value, true
		}
	}
	return "", false
}

func requirePass(svc types.ServiceConfig) (string, bool) {
	args := append(append([]string{}, svc.Entrypoint...), svc.Command...)
	for i, arg := range args {
		if arg == "--requirepass" && i+1 < len(args) {
			return args[i+1], true
		}
		if strings.HasPrefix(arg, "--requirepass=") {
			return strings.TrimPrefix(arg, "--requirepass="), true
		}
	}
	return "", false
}
