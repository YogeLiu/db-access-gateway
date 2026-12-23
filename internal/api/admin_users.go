package api

import (
	"errors"
	"net/http"
	"strings"

	"github.com/yogel/db-access-gateway/internal/auth"
	"github.com/yogel/db-access-gateway/internal/control"
)

func (h *AdminHandler) listUsers(w http.ResponseWriter, r *http.Request) {
	items, err := h.store.ListPrincipals(r.Context())
	respond(w, items, err)
}
func (h *AdminHandler) createUser(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	if body.Username == "" || len(body.Username) > 80 {
		writeError(w, 400, "invalid_user", "username is required and must be at most 80 characters")
		return
	}
	passwordHash, ok := hashPassword(w, body.Password)
	if !ok {
		return
	}
	item, err := h.store.CreatePrincipal(r.Context(), body.Username, strings.TrimSpace(body.DisplayName), passwordHash)
	if err != nil {
		writeError(w, 409, "user_exists", "username already exists")
		return
	}
	h.adminAudit(r.Context(), "create_user", "principal", item.ID)
	writeJSON(w, 201, item)
}

// hashPassword writes the error response itself when it returns false.
func hashPassword(w http.ResponseWriter, password string) (string, bool) {
	if !auth.ValidatePassword(password) {
		writeError(w, 400, "invalid_password", "password must be at least 8 characters and no more than 72 bytes")
		return "", false
	}
	hash, err := auth.HashPassword(password)
	if err != nil {
		writeError(w, 500, "internal", "password hashing failed")
		return "", false
	}
	return hash, true
}

func validStatus(status string) bool { return status == "active" || status == "disabled" }

type userUpdateRequest struct {
	Username    *string `json:"username"`
	DisplayName *string `json:"display_name"`
	Status      string  `json:"status"`
	Password    string  `json:"password"`
}

func validateUserUpdate(body userUpdateRequest, principal control.Principal) (control.PrincipalUpdate, error) {
	update := control.PrincipalUpdate{}
	if body.Username != nil {
		username := strings.TrimSpace(*body.Username)
		if username == "" || len(username) > 80 {
			return update, errors.New("登录账号不能为空且不超过 80 个字节")
		}
		// Startup bootstraps the administrator by its fixed login name.
		if principal.Role == "admin" && username != principal.Username {
			return update, errors.New("管理员登录账号不可修改")
		}
		update.Username = &username
	}
	if body.DisplayName != nil {
		displayName := strings.TrimSpace(*body.DisplayName)
		if len([]rune(displayName)) > 120 {
			return update, errors.New("显示名称不能超过 120 个字符")
		}
		update.DisplayName = &displayName
	}
	if body.Status != "" {
		if !validStatus(body.Status) {
			return update, errors.New("status must be active or disabled")
		}
		update.Status = &body.Status
	}
	return update, nil
}

func (h *AdminHandler) updateUser(w http.ResponseWriter, r *http.Request) {
	var body userUpdateRequest
	if !decodeJSON(w, r, &body) {
		return
	}
	principal, err := h.store.GetPrincipal(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, 404, "not_found", "user not found")
		return
	}
	update, err := validateUserUpdate(body, principal)
	if err != nil {
		code := "invalid_user"
		if body.Status != "" && !validStatus(body.Status) {
			code = "invalid_status"
		}
		writeError(w, 400, code, err.Error())
		return
	}
	if body.Password != "" {
		hash, ok := hashPassword(w, body.Password)
		if !ok {
			return
		}
		update.PasswordHash = &hash
	}
	err = h.store.UpdatePrincipal(r.Context(), principal.ID, update)
	if errors.Is(err, control.ErrUsernameExists) {
		writeError(w, 409, "user_exists", "登录账号已存在")
		return
	}
	if err != nil {
		writeStoreError(w, err, "user not found", "update failed")
		return
	}
	if update.PasswordHash != nil {
		_ = h.store.DeleteSessionsForPrincipal(r.Context(), principal.ID)
	}
	h.adminAudit(r.Context(), "update_user", "principal", principal.ID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}
