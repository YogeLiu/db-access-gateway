package config

import (
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	valid := map[string]string{
		"CONTROL_DSN":  "gateway:secret@tcp(db:3306)/gateway",
		"ADMIN_TOKEN":  "12345678901234567890",
		"TOKEN_PEPPER": "12345678901234567890123456789012",
		"HTTP_ADDR":    "", "WEB_DIR": "", "TARGET_TIME_ZONE": "",
	}
	for _, tc := range []struct {
		name, key, value string
		wantErr          bool
	}{
		{name: "defaults"},
		{name: "missing dsn", key: "CONTROL_DSN", wantErr: true},
		{name: "short admin token", key: "ADMIN_TOKEN", value: "short", wantErr: true},
		{name: "short pepper", key: "TOKEN_PEPPER", value: "short", wantErr: true},
		{name: "offset", key: "TARGET_TIME_ZONE", value: "+08:00"},
		{name: "named zone", key: "TARGET_TIME_ZONE", value: "Asia/Shanghai", wantErr: true},
		{name: "injection", key: "TARGET_TIME_ZONE", value: "+08:00'", wantErr: true},
		{name: "out of range", key: "TARGET_TIME_ZONE", value: "+23:00", wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for key, value := range valid {
				t.Setenv(key, value)
			}
			if tc.key != "" {
				t.Setenv(tc.key, tc.value)
			}
			cfg, err := Load()
			if (err != nil) != tc.wantErr {
				t.Fatalf("Load error=%v, wantErr=%v", err, tc.wantErr)
			}
			if err != nil {
				return
			}
			if cfg.HTTPAddr != ":8080" || cfg.WebDir != "web/dist" {
				t.Fatalf("unexpected defaults: %+v", cfg)
			}
			if tc.key == "" {
				if cfg.TargetLocation != nil {
					t.Fatal("target time zone must be opt-in")
				}
			} else if _, offset := time.Now().In(cfg.TargetLocation).Zone(); offset != 8*3600 || cfg.TargetLocation.String() != "+08:00" {
				t.Fatalf("location=%v", cfg.TargetLocation)
			}
		})
	}
}
