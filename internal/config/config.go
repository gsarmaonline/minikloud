package config

import "os"

type Config struct {
	Addr string
	// Mode is "debug" or "release"; maps onto gin's mode.
	Mode string
}

func Load() Config {
	return Config{
		Addr: getenv("MINIKLOUD_ADDR", ":8080"),
		Mode: getenv("MINIKLOUD_MODE", "debug"),
	}
}

func getenv(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}
