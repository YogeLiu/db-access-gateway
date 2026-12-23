package config

import (
	"errors"
	"os"
	"strings"
	"time"
)

type Config struct {
	HTTPAddr    string
	ControlDSN  string
	AdminToken  string
	TokenPepper string
	WebDir      string
	// TargetLocation is nil when target sessions keep the server's time zone.
	TargetLocation  *time.Location
	ShutdownTimeout time.Duration
}

func Load() (Config, error) {
	cfg := Config{
		HTTPAddr:        envOr("HTTP_ADDR", ":8080"),
		ControlDSN:      strings.TrimSpace(os.Getenv("CONTROL_DSN")),
		AdminToken:      strings.TrimSpace(os.Getenv("ADMIN_TOKEN")),
		TokenPepper:     strings.TrimSpace(os.Getenv("TOKEN_PEPPER")),
		WebDir:          envOr("WEB_DIR", "web/dist"),
		ShutdownTimeout: 10 * time.Second,
	}
	if cfg.ControlDSN == "" {
		return Config{}, errors.New("CONTROL_DSN is required")
	}
	if len(cfg.AdminToken) < 20 {
		return Config{}, errors.New("ADMIN_TOKEN must contain at least 20 characters")
	}
	if len(cfg.TokenPepper) < 32 {
		return Config{}, errors.New("TOKEN_PEPPER must contain at least 32 characters")
	}
	location, err := parseUTCOffset(strings.TrimSpace(os.Getenv("TARGET_TIME_ZONE")))
	if err != nil {
		return Config{}, err
	}
	cfg.TargetLocation = location
	return cfg, nil
}

// parseUTCOffset accepts only offsets such as +08:00: named zones would require
// time zone tables on every target server.
func parseUTCOffset(value string) (*time.Location, error) {
	if value == "" {
		return nil, nil
	}
	parsed, err := time.Parse("-07:00", value)
	if err != nil {
		return nil, errors.New("TARGET_TIME_ZONE must be a UTC offset such as +08:00")
	}
	_, seconds := parsed.Zone()
	if seconds < -12*3600 || seconds > 13*3600 {
		return nil, errors.New("TARGET_TIME_ZONE must be between -12:00 and +13:00")
	}
	return time.FixedZone(value, seconds), nil
}

func envOr(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}
