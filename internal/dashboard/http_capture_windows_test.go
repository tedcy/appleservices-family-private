//go:build windows

package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Laky-64/appleservices/internal/itunesstatus"
)

func captureSettingsRequest(t *testing.T, s *Server, input any) (bool, string, globalProxyPublic) {
	t.Helper()
	method := http.MethodGet
	var data []byte
	if input != nil {
		method = http.MethodPost
		data, _ = json.Marshal(input)
	}
	request := httptest.NewRequest(method, s.URL()+"/api/proxy", bytes.NewReader(data))
	request.Host = s.listener.Addr().String()
	request.Header.Set("X-App-Token", s.token)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	s.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("settings returned HTTP %d", response.Code)
	}
	if input == nil {
		var p globalProxyPublic
		if err := json.Unmarshal(response.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p.TraceSyncError == "", "", p
	}
	var result struct {
		OK      bool              `json:"ok"`
		Message string            `json:"message"`
		Proxy   globalProxyPublic `json:"proxy"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result.OK, result.Message, result.Proxy
}

func captureTestDashboard(t *testing.T) *Server {
	t.Helper()
	root := t.TempDir()
	s, err := New(Config{Dir: filepath.Join(root, "state"), Worker: filepath.Join(root, "missing-worker.exe"), MacPushSetup: filepath.Join(root, "tools", "macpush.py")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.listener.Close() })
	return s
}

func captureTestAccount(t *testing.T, s *Server, email string) *Account {
	t.Helper()
	_, id := s.addAccount(context.Background(), credentials{AppleID: email, Password: "synthetic"})
	a := s.lookup(id)
	if a == nil {
		t.Fatal("offline account fixture was not registered")
	}
	return a
}

func TestGlobalHTTPCaptureIncludesExistingAccountsAndSurvivesRestart(t *testing.T) {
	s := captureTestDashboard(t)
	ready := captureTestAccount(t, s, "ready@example.test")
	failed := captureTestAccount(t, s, "failed@example.test")
	unknown := captureTestAccount(t, s, "unknown@example.test")
	state := &itunesstatus.State{AppleID: ready.AppleID, TargetCountry: "US", CountryRegion: "United States", Phase: "ready", Onboarded: true}
	if err := state.Save(ready.Dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(failed.Dir, "runtime.json"), []byte(`{"running":false,"state":"failed"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unknown.Dir, "itunes-store-status.json"), []byte(`{`), 0600); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(ready.Dir, "itunes-store-status.json"))
	ok, message, pub := captureSettingsRequest(t, s, map[string]any{"trace_new_accounts": true, "default_country": "TR"})
	if !ok || pub.TraceSyncError != "" || !pub.TraceNewAccounts || !strings.Contains(message, "全部账号") {
		t.Fatal("global capture setting did not apply")
	}
	for _, a := range []*Account{ready, failed, unknown} {
		if _, err := os.Stat(filepath.Join(a.Dir, "onboarding-http-trace.json")); err != nil {
			t.Fatalf("existing account %s was excluded", a.ID)
		}
	}
	markerPath := filepath.Join(ready.Dir, "onboarding-http-trace.json")
	first, _ := os.ReadFile(markerPath)
	var marker map[string]any
	if err := json.Unmarshal(first, &marker); err != nil || marker["target_country"] != "US" {
		t.Fatal("capture changed the ready account's saved region")
	}
	unknownMarker, _ := os.ReadFile(filepath.Join(unknown.Dir, "onboarding-http-trace.json"))
	if err := json.Unmarshal(unknownMarker, &marker); err != nil || marker["target_country"] != "" {
		t.Fatal("unknown region blocked capture or used the global default")
	}
	added := captureTestAccount(t, s, "new@example.test")
	if _, err := os.Stat(filepath.Join(added.Dir, "onboarding-http-trace.json")); err != nil {
		t.Fatal("new account did not follow the enabled switch")
	}
	_, _, pub = captureSettingsRequest(t, s, map[string]any{"clear": true})
	if !pub.TraceNewAccounts || pub.TraceSyncError != "" {
		t.Fatal("clearing the proxy changed capture")
	}
	after, _ := os.ReadFile(markerPath)
	if !bytes.Equal(first, after) {
		t.Fatal("saving unrelated settings started a new capture")
	}
	reopened, err := New(s.config)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.listener.Close()
	after, _ = os.ReadFile(markerPath)
	if !bytes.Equal(first, after) {
		t.Fatal("dashboard restart reset an active capture")
	}
	// A reconnect retains the global setting even though the fixture worker is absent.
	_ = reopened.startAccount(context.Background(), reopened.lookup(failed.ID), credentials{AppleID: failed.AppleID, Password: "synthetic"})
	if _, err := os.Stat(filepath.Join(failed.Dir, "onboarding-http-trace.json")); err != nil {
		t.Fatal("reconnect lost capture")
	}
	afterState, _ := os.ReadFile(filepath.Join(ready.Dir, "itunes-store-status.json"))
	if !bytes.Equal(before, afterState) {
		t.Fatal("capture settings changed iTunes account state")
	}
	ok, _, pub = captureSettingsRequest(t, reopened, map[string]any{"trace_new_accounts": false})
	if !ok || pub.TraceNewAccounts {
		t.Fatal("cannot disable global capture")
	}
	for _, a := range []*Account{ready, failed, unknown, added} {
		if _, err := os.Stat(filepath.Join(a.Dir, "onboarding-http-trace.json")); !os.IsNotExist(err) {
			t.Fatalf("account %s did not stop", a.ID)
		}
	}
	later := captureTestAccount(t, reopened, "later@example.test")
	if _, err := os.Stat(filepath.Join(later.Dir, "onboarding-http-trace.json")); !os.IsNotExist(err) {
		t.Fatal("new account ignored the disabled switch")
	}
}

func TestGlobalHTTPCaptureStartupSyncAndFailureReporting(t *testing.T) {
	s := captureTestDashboard(t)
	good := captureTestAccount(t, s, "good@example.test")
	bad := captureTestAccount(t, s, "bad@example.test")
	markerPath := filepath.Join(bad.Dir, "onboarding-http-trace.json")
	if err := os.Mkdir(markerPath, 0700); err != nil {
		t.Fatal(err)
	}
	blocker := filepath.Join(markerPath, "blocked")
	if err := os.WriteFile(blocker, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	ok, message, pub := captureSettingsRequest(t, s, map[string]any{"trace_new_accounts": true})
	if ok || !pub.TraceNewAccounts || !strings.Contains(message, bad.ID) || !strings.Contains(pub.TraceSyncError, bad.ID) {
		t.Fatal("partial capture activation was reported as success")
	}
	if _, err := os.Stat(filepath.Join(good.Dir, "onboarding-http-trace.json")); err != nil {
		t.Fatal("one account failure prevented other accounts from enabling")
	}
	reopened, err := New(s.config)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.listener.Close()
	ok, _, pub = captureSettingsRequest(t, reopened, nil)
	if ok || !strings.Contains(pub.TraceSyncError, bad.ID) {
		t.Fatal("startup synchronization failure was hidden")
	}
	ok, message, pub = captureSettingsRequest(t, reopened, map[string]any{"trace_new_accounts": false})
	if ok || pub.TraceNewAccounts || !strings.Contains(message, bad.ID) {
		t.Fatal("partial capture shutdown was reported as success")
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(markerPath); err != nil {
		t.Fatal(err)
	}
	ok, _, pub = captureSettingsRequest(t, reopened, map[string]any{"trace_new_accounts": true})
	if !ok || pub.TraceSyncError != "" {
		t.Fatal("fixed capture path did not recover on save")
	}
	// Reconstruct the dashboard with the setting already enabled but markers absent.
	if err := os.Remove(markerPath); err != nil {
		t.Fatal(err)
	}
	restarted, err := New(reopened.config)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.listener.Close()
	if _, err := os.Stat(markerPath); err != nil {
		t.Fatal("startup did not enroll a previously untraced account")
	}
	// An already persisted false setting must also clean up old markers at startup.
	if err := restarted.saveGlobalProxyLocked(globalProxyConfig{DefaultCountry: "US"}); err != nil {
		t.Fatal(err)
	}
	disabled, err := New(restarted.config)
	if err != nil {
		t.Fatal(err)
	}
	defer disabled.listener.Close()
	for _, a := range []*Account{good, bad} {
		if _, err := os.Stat(filepath.Join(a.Dir, "onboarding-http-trace.json")); !os.IsNotExist(err) {
			t.Fatal("startup ignored a persisted disabled setting")
		}
	}
}
