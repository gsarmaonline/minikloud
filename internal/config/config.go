// Package config reads runtime settings from the environment.
package config

import (
	"os"
	"path/filepath"
)

type Config struct {
	Addr    string // listen address
	DataDir string // directory for the SQLite database

	// Bootstrap admin, used only when the database has no users yet.
	AdminUsername string
	AdminPassword string // empty: a random password is generated and logged

	// SecureCookies sets the Secure flag on the session cookie. Enable it
	// whenever minikloud is served over HTTPS.
	SecureCookies bool
}

func Load() Config {
	return Config{
		Addr:          env("MINIKLOUD_ADDR", ":8080"),
		DataDir:       env("MINIKLOUD_DATA_DIR", "data"),
		AdminUsername: env("MINIKLOUD_ADMIN_USERNAME", "admin"),
		AdminPassword: os.Getenv("MINIKLOUD_ADMIN_PASSWORD"),
		SecureCookies: os.Getenv("MINIKLOUD_SECURE_COOKIES") == "true",
	}
}

func (c Config) DBPath() string {
	return filepath.Join(c.DataDir, "minikloud.db")
}

// SSHKeyPath is minikloud's own SSH private key, used to reach nodes.
func (c Config) SSHKeyPath() string {
	return filepath.Join(c.DataDir, "ssh", "id_ed25519")
}

// SecretKeyPath is the key that encrypts stored node credentials.
func (c Config) SecretKeyPath() string {
	return filepath.Join(c.DataDir, "secret.key")
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
