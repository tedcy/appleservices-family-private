package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/Laky-64/appleservices/internal/accountstate"
	"github.com/Laky-64/appleservices/internal/control"
)

// serveHMECode reuses the dashboard's account binding and existing code paths.
// It never approves a notification, starts an account worker, or returns a PAKE code.
func (s *Server) serveHMECode(w http.ResponseWriter, r *http.Request) {
	var input struct {
		AppleID string `json:"apple_id"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	appleID := strings.TrimSpace(input.AppleID)
	var selected *Account
	matches := 0
	s.accountsMu.Lock()
	for _, a := range s.accounts {
		if a != nil && appleID != "" && strings.EqualFold(strings.TrimSpace(a.AppleID), appleID) {
			selected = a
			matches++
		}
	}
	s.accountsMu.Unlock()
	result := control.Result{Stage: "hme-code-account-missing", Message: "Apple dashboard 中未找到该 Apple ID，请检查本地账号列表"}
	if matches > 1 {
		result.Stage = "hme-code-account-ambiguous"
		result.Message = "Apple dashboard 中该 Apple ID 匹配到多个账号，请先处理重复记录"
	}
	if matches == 1 {
		result.Stage = "hme-code-unavailable"
		status := s.readStatusFrom(selected.Dir)
		if accountstate.Restricted(status.State) {
			result.Message = accountstate.Message(status.State)
		} else if status.Running {
			ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
			defer cancel()
			if err := s.callFor(ctx, selected.Dir, "/action", control.Action{Action: "code"}, &result); err != nil {
				result = control.Result{Stage: "hme-code-worker", Message: "账号后台取码未完成，可在 dashboard 查看该账号状态"}
			}
		} else {
			result = s.localDeviceCodeAction(r.Context(), selected)
		}
		if result.OK {
			valid := len(result.Code) == 6 && strings.IndexFunc(result.Code, func(c rune) bool { return c < '0' || c > '9' }) < 0
			if result.CodeKind == "circle" {
				result = control.Result{Stage: "hme-code-pairing", Message: "返回的是设备配对码，不能用于网页授权，请在浏览器手动取验证码"}
			} else if !valid || result.HideAt.Before(time.Now()) || (result.CodeKind != "" && result.CodeKind != "local-device") {
				result = control.Result{Stage: "hme-code-unavailable", Message: "未取得有效的本机验证码，请检查该账号的设备配置"}
			} else {
				result.AccountID = selected.ID
				result.CodeKind = "local-device"
			}
		}
	}
	if !result.OK {
		result.Code = ""
		result.CodeKind = ""
		result.HideAt = time.Time{}
		if result.Stage == "" {
			result.Stage = "hme-code-unavailable"
		}
	}
	// Keep the response narrow even if the worker grows other result fields.
	json.NewEncoder(w).Encode(struct {
		OK        bool      `json:"ok"`
		Code      string    `json:"code,omitempty"`
		AccountID string    `json:"account_id,omitempty"`
		CodeKind  string    `json:"code_kind,omitempty"`
		HideAt    time.Time `json:"hide_at"`
		Message   string    `json:"message,omitempty"`
		Stage     string    `json:"stage,omitempty"`
	}{result.OK, result.Code, result.AccountID, result.CodeKind, result.HideAt, result.Message, result.Stage})
}
