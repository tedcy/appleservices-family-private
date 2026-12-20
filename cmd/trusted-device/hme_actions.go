package main

import (
	"context"
	"strings"
	"time"

	"github.com/Laky-64/appleservices/icloud"
	"github.com/Laky-64/appleservices/internal/control"
)

// Alias operations cannot change the account-wide forwarding target. The two
// explicit forwarding commands are handled separately by the worker.
type hmeAliasClient interface {
	List(context.Context) (*icloud.HideMyEmailInfo, error)
	Generate(context.Context, string) (string, error)
	Reserve(context.Context, string, string, string) error
	Update(context.Context, string, string, string) error
	SetActive(context.Context, string, bool) error
	Delete(context.Context, string) error
}

func hmeAliasAction(ctx, actionCtx context.Context, client hmeAliasClient, info *icloud.HideMyEmailInfo, action, alias, label, note string, pendingCandidate *string) (control.Result, bool) {
	switch action {
	case "hme-list", "hme-auto-forward":
		// Keep the retired internal action as a read-only compatibility alias.
		return control.Result{OK: true, Message: "已读取隐藏邮件地址", Stage: "hme-list", HideMyEmail: info}, true
	case "hme-generate":
		candidate, err := client.Generate(ctx, "zh-cn")
		if err != nil {
			return control.Result{Message: "Apple 未返回可用的候选地址", Stage: "hme-generate"}, true
		}
		*pendingCandidate = candidate
		return control.Result{OK: true, Message: "Apple 已生成候选地址；确认后才会正式创建", Stage: "hme-candidate", HideMyEmail: info, HMECandidate: candidate}, true
	case "hme-reserve":
		if *pendingCandidate == "" || !strings.EqualFold(alias, *pendingCandidate) || label == "" {
			return control.Result{Message: "候选地址或标签绑定无效，请重新生成", Stage: "hme-binding"}, true
		}
		if err := client.Reserve(ctx, *pendingCandidate, label, note); err != nil {
			// An uncertain reserve is reconciled by reading, never by replaying it.
			readbackCtx, stop := context.WithTimeout(actionCtx, 25*time.Second)
			readback, readbackErr := client.List(readbackCtx)
			stop()
			if readbackErr == nil && reservedAliasPresent(readback, *pendingCandidate, label, note) {
				*pendingCandidate = ""
				return control.Result{OK: true, Message: "隐藏邮件地址已创建并通过实时列表回读", Stage: "hme-reserve-reconciled", HideMyEmail: readback}, true
			}
			return control.Result{Message: "候选地址未确认创建；请刷新列表后核对，不要重复提交", Stage: "hme-reserve"}, true
		}
		*pendingCandidate = ""
	case "hme-update":
		if alias == "" || label == "" {
			return control.Result{Message: "邮箱和标签不能为空", Stage: "hme-validation"}, true
		}
		if err := client.Update(ctx, alias, label, note); err != nil {
			return control.Result{Message: "标签或备忘录更新未完成", Stage: "hme-update"}, true
		}
	case "hme-deactivate":
		if err := client.SetActive(ctx, alias, false); err != nil {
			return control.Result{Message: "邮箱停用未完成", Stage: "hme-deactivate"}, true
		}
	case "hme-reactivate":
		if err := client.SetActive(ctx, alias, true); err != nil {
			return control.Result{Message: "邮箱恢复未完成", Stage: "hme-reactivate"}, true
		}
	case "hme-delete":
		if err := client.Delete(ctx, alias); err != nil {
			return control.Result{Message: "永久删除未完成；必须先停用并刷新状态", Stage: "hme-delete"}, true
		}
	default:
		return control.Result{}, false
	}
	readback, err := client.List(ctx)
	if err != nil {
		return control.Result{Message: "操作已提交，但列表回读未完成；请勿重复操作", Stage: "hme-readback"}, true
	}
	messages := map[string]string{"hme-reserve": "隐藏邮件地址已创建并通过列表回读", "hme-update": "标签和备忘录已更新", "hme-deactivate": "隐藏邮件地址已停用", "hme-reactivate": "隐藏邮件地址已恢复", "hme-delete": "隐藏邮件地址已永久删除"}
	return control.Result{OK: true, Message: messages[action], Stage: action + "-completed", HideMyEmail: readback}, true
}
