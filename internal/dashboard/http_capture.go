package dashboard

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Laky-64/appleservices/internal/httpcapture"
	"github.com/Laky-64/appleservices/internal/itunesstatus"
)

// The caller holds proxyMu so a settings save cannot race account enrollment.
func (s *Server) applyHTTPTraceLocked(account *Account, enabled bool) error {
	var err error
	if enabled {
		country := ""
		if state, stateErr := itunesstatus.Load(account.Dir, account.AppleID); stateErr == nil {
			country = state.TargetCountry
		}
		err = httpcapture.Enable(account.Dir, filepath.Join(s.activationRoot(), ".cache", "new-account-traces", account.ID), country)
	} else {
		err = httpcapture.Stop(account.Dir)
	}
	if s.traceSyncErrors == nil {
		s.traceSyncErrors = make(map[string]string)
	}
	delete(s.traceSyncErrors, account.ID)
	if err != nil {
		reason := "无法创建抓包目录或写入采集标记，请检查路径及写权限"
		if !enabled {
			reason = "无法移除采集标记，请检查账号目录写权限"
		}
		if errors.Is(err, os.ErrPermission) {
			reason = "采集标记同步被拒绝，请检查账号及抓包目录写权限"
		} else if errors.Is(err, os.ErrNotExist) {
			reason = "账号或抓包目录不存在"
		}
		s.traceSyncErrors[account.ID] = reason
		return errors.New(reason)
	}
	return nil
}

func (s *Server) syncHTTPTraceLocked(enabled bool) {
	s.accountsMu.Lock()
	accounts := append([]*Account(nil), s.accounts...)
	s.accountsMu.Unlock()
	s.traceSyncErrors = make(map[string]string)
	for _, account := range accounts {
		if account != nil {
			_ = s.applyHTTPTraceLocked(account, enabled)
		}
	}
}

func (s *Server) syncAccountHTTPTrace(account *Account) error {
	s.proxyMu.Lock()
	defer s.proxyMu.Unlock()
	cfg, err := s.loadGlobalProxyLocked()
	if err != nil {
		return err
	}
	return s.applyHTTPTraceLocked(account, cfg.TraceNewAccounts)
}

func (s *Server) traceSyncErrorLocked() string {
	if len(s.traceSyncErrors) == 0 {
		return ""
	}
	ids := make([]string, 0, len(s.traceSyncErrors))
	for id := range s.traceSyncErrors {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	items := make([]string, 0, len(ids))
	for _, id := range ids {
		items = append(items, id+"："+s.traceSyncErrors[id])
	}
	return "脱敏抓包未全部同步；" + strings.Join(items, "；")
}
