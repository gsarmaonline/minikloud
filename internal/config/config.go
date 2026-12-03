package config

import (
	"fmt"
	"os"
	"strings"
	"time"
)

type Config struct {
	Addr string
	// Mode is "debug" or "release"; maps onto gin's mode.
	Mode string
	// DBPath is the SQLite database file.
	DBPath string
	// ScanInterval is the time between scheduled scans; 0 disables them.
	ScanInterval time.Duration

	// AWSProfile selects a shared config profile; empty uses the default
	// credential chain (which also honours AWS_PROFILE).
	AWSProfile string
	// AWSRoleARN is an optional role to assume for scanning.
	AWSRoleARN string
	// AWSRegions limits scanning to these regions; empty scans all enabled.
	AWSRegions []string
}

func Load() (Config, error) {
	interval, err := time.ParseDuration(getenv("MINIKLOUD_SCAN_INTERVAL", "1h"))
	if err != nil {
		return Config{}, fmt.Errorf("MINIKLOUD_SCAN_INTERVAL: %w", err)
	}
	return Config{
		Addr:         getenv("MINIKLOUD_ADDR", ":8080"),
		Mode:         getenv("MINIKLOUD_MODE", "debug"),
		DBPath:       getenv("MINIKLOUD_DB", "data/minikloud.db"),
		ScanInterval: interval,
		AWSProfile:   os.Getenv("MINIKLOUD_AWS_PROFILE"),
		AWSRoleARN:   os.Getenv("MINIKLOUD_AWS_ROLE_ARN"),
		AWSRegions:   splitList(os.Getenv("MINIKLOUD_AWS_REGIONS")),
	}, nil
}

func getenv(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
