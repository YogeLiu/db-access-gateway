package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yogel/db-access-gateway/internal/control"
)

func TestValidateUserUpdate(t *testing.T) {
	for _, tc := range []struct {
		name, payload, role string
		wantError           bool
	}{
		{"rename user", `{"username":" new-login ","display_name":" 新名字 ","status":"disabled"}`, "user", false},
		{"clear display name", `{"display_name":""}`, "user", false},
		{"status only", `{"status":"disabled"}`, "user", false},
		{"password only", `{"password":"new-password"}`, "user", false},
		{"blank login", `{"username":"  "}`, "user", true},
		{"long login", `{"username":"` + strings.Repeat("a", 81) + `"}`, "user", true},
		{"long name", `{"display_name":"` + strings.Repeat("中", 121) + `"}`, "user", true},
		{"unicode name", `{"display_name":"` + strings.Repeat("中", 120) + `"}`, "user", false},
		{"invalid status", `{"status":"deleted"}`, "user", true},
		{"rename admin", `{"username":"another-admin"}`, "admin", true},
		{"edit admin name", `{"username":"admin","display_name":"管理员"}`, "admin", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body userUpdateRequest
			if err := json.Unmarshal([]byte(tc.payload), &body); err != nil {
				t.Fatal(err)
			}
			update, err := validateUserUpdate(body, control.Principal{Username: "admin", Role: tc.role})
			if (err != nil) != tc.wantError {
				t.Fatalf("error = %v, wantError = %v", err, tc.wantError)
			}
			if err != nil {
				return
			}
			if (update.Username == nil) != (body.Username == nil) || (update.DisplayName == nil) != (body.DisplayName == nil) || (update.Status == nil) != (body.Status == "") {
				t.Fatal("omitted fields must remain unchanged")
			}
			if body.Username != nil && *update.Username != strings.TrimSpace(*body.Username) {
				t.Fatal("username was not trimmed")
			}
			if body.DisplayName != nil && *update.DisplayName != strings.TrimSpace(*body.DisplayName) {
				t.Fatal("display name was not trimmed or cleared")
			}
			if update.PasswordHash != nil {
				t.Fatal("profile validation must not change password")
			}
		})
	}
}
