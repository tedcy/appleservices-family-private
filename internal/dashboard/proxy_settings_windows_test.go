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

func TestGlobalProxySettingsLifecycle(t *testing.T) {
	dir := t.TempDir()
	srv, err := New(Config{Dir: dir, Port: 0})
	if err != nil {
		t.Fatalf("New server: %v", err)
	}
	defer srv.listener.Close()

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var reader *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			reader = bytes.NewReader(raw)
		} else {
			reader = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, srv.URL()+path, reader)
		req.Host = srv.listener.Addr().String()
		req.Header.Set("X-App-Token", srv.token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}

	// 1. Initially disabled and unconfigured.
	rec := doReq("GET", "/api/proxy", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/proxy status=%d body=%s", rec.Code, rec.Body.String())
	}
	var pub globalProxyPublic
	if err := json.Unmarshal(rec.Body.Bytes(), &pub); err != nil {
		t.Fatalf("decode GET /api/proxy: %v", err)
	}
	if pub.Enabled || pub.Configured || pub.DefaultCountry != "US" || pub.TraceNewAccounts {
		t.Fatalf("expected initial unconfigured/disabled, got %+v", pub)
	}
	if srv.effectiveGlobalProxy() != "" {
		t.Fatalf("expected empty effectiveGlobalProxy initially")
	}
	// Country can be saved before any proxy exists, and invalid input is rejected.
	rec = doReq("POST", "/api/proxy", map[string]any{"trace_new_accounts": true})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"trace_new_accounts":true`) {
		t.Fatal("capture-only setting could not be saved without a proxy")
	}
	rec = doReq("POST", "/api/proxy", map[string]any{"default_country": "TR"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"default_country":"TR"`) {
		t.Fatalf("country-only save failed: %d %s", rec.Code, rec.Body.String())
	}
	for _, invalid := range []string{"", "FR", "tr"} {
		rec = doReq("POST", "/api/proxy", map[string]any{"default_country": invalid})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid country %q was accepted", invalid)
		}
	}

	// 2. Save 1024proxy format and enable.
	enabled := true
	secretPass := "superSecretProxyPass99"
	rec = doReq("POST", "/api/proxy", map[string]any{
		"enabled": enabled,
		"proxy":   "us.1024proxy.io:3000:user-us-ca:" + secretPass,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/proxy enable status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secretPass) {
		t.Fatalf("POST /api/proxy leaked proxy password in response")
	}
	if got := srv.effectiveGlobalProxy(); got != "socks5://user-us-ca:"+secretPass+"@us.1024proxy.io:3000" {
		t.Fatalf("effectiveGlobalProxy = %q", got)
	}
	// Verify file on disk is DPAPI encrypted and does not contain plaintext password.
	onDisk, err := os.ReadFile(filepath.Join(dir, globalProxyFileName))
	if err != nil {
		t.Fatalf("read DPAPI file: %v", err)
	}
	if bytes.Contains(onDisk, []byte(secretPass)) {
		t.Fatalf("DPAPI file on disk contains plaintext password")
	}

	// 3. GET /api/proxy returns host/user without password.
	rec = doReq("GET", "/api/proxy", nil)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), secretPass) {
		t.Fatalf("GET /api/proxy failed or leaked password: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pub); err != nil {
		t.Fatalf("decode GET: %v", err)
	}
	if !pub.Enabled || !pub.Configured || !pub.PasswordSaved || pub.Host != "us.1024proxy.io:3000" || pub.DefaultCountry != "TR" {
		t.Fatalf("unexpected public proxy state: %+v", pub)
	}

	// 4. Verify scoping: existing account dir without marker does NOT use proxy;
	// new account dir with onboarding marker DOES use proxy until cleared.
	existingDir := t.TempDir()
	newDir := t.TempDir()
	if got := srv.effectiveProxyForDir(existingDir, "old@example.com"); got != "" {
		t.Fatalf("existing account should not use onboarding proxy, got %q", got)
	}
	if err := markOnboardingProxy(newDir); err != nil {
		t.Fatalf("markOnboardingProxy: %v", err)
	}
	if got := srv.effectiveProxyForDir(newDir, "new@example.com"); got == "" {
		t.Fatalf("new onboarding account should use proxy")
	}
	clearOnboardingProxy(newDir)
	if got := srv.effectiveProxyForDir(newDir, "new@example.com"); got != "" {
		t.Fatalf("cleared onboarding account should return to direct, got %q", got)
	}

	// 5. Disable without re-sending proxy URL: preserves saved config, turns effective proxy off.
	rec = doReq("POST", "/api/proxy", map[string]any{"enabled": false})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/proxy disable status=%d body=%s", rec.Code, rec.Body.String())
	}
	if srv.effectiveGlobalProxy() != "" {
		t.Fatalf("expected empty effectiveGlobalProxy after disable")
	}
	// Re-enable without re-sending proxy URL: restores saved proxy.
	rec = doReq("POST", "/api/proxy", map[string]any{"enabled": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/proxy re-enable status=%d body=%s", rec.Code, rec.Body.String())
	}
	if srv.effectiveGlobalProxy() == "" {
		t.Fatalf("expected saved proxy restored after re-enable")
	}

	// Clear removes the proxy credentials while retaining the independent country.
	rec = doReq("POST", "/api/proxy", map[string]any{"clear": true})
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/proxy clear status=%d body=%s", rec.Code, rec.Body.String())
	}
	if srv.effectiveGlobalProxy() != "" {
		t.Fatalf("expected empty effectiveGlobalProxy after clear")
	}
	cfg, err := srv.loadGlobalProxyLocked()
	if err != nil || cfg.Enabled || cfg.RawURL != "" || cfg.DefaultCountry != "TR" || !cfg.TraceNewAccounts {
		t.Fatalf("clear lost the country or retained proxy credentials: %+v %v", cfg, err)
	}
	rec = doReq("GET", "/api/proxy", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"default_country":"TR"`) || strings.Contains(rec.Body.String(), "user-us-ca") {
		t.Fatal("public state after clear was not country-only")
	}
}

func TestLegacyProxySettingsDefaultToUS(t *testing.T) {
	srv, err := New(Config{Dir: t.TempDir(), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.listener.Close()
	sealed, err := protectGlobalProxy([]byte(`{"version":1,"enabled":false,"raw_url":""}`), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(srv.globalProxyPath(), sealed, 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := srv.loadGlobalProxyLocked()
	if err != nil || cfg.DefaultCountry != "US" || publicFromGlobalProxy(cfg).DefaultCountry != "US" {
		t.Fatalf("legacy default: %+v %v", cfg, err)
	}
}

func TestNewAccountCountrySurvivesDefaultChangesAndRestart(t *testing.T) {
	root := t.TempDir()
	config := Config{Dir: root, Worker: filepath.Join(root, "missing-worker.exe"), MacPushSetup: filepath.Join(root, "tools", "macpush.py"), Port: 0}
	srv, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.listener.Close()
	_, oldID := srv.addAccount(context.Background(), credentials{AppleID: "old@example.test", Password: "synthetic"})
	old := srv.lookup(oldID)
	if old == nil {
		t.Fatal("could not register offline fixture")
	}
	ready := &itunesstatus.State{AppleID: old.AppleID, TargetCountry: "US", CountryRegion: "United States", Phase: "ready", Onboarded: true}
	if err := ready.Save(old.Dir); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(old.Dir, "itunes-store-status.json")
	before, err := os.ReadFile(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.saveGlobalProxyLocked(globalProxyConfig{DefaultCountry: "TR", TraceNewAccounts: true}); err != nil {
		t.Fatal(err)
	}
	_, newID := srv.addAccount(context.Background(), credentials{AppleID: "new@example.test", Password: "synthetic"})
	newAccount := srv.lookup(newID)
	if newAccount == nil {
		t.Fatal("could not add account with country-only config")
	}
	marker := filepath.Join(newAccount.Dir, "onboarding-http-trace.json")
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("new account did not get a capture marker")
	}
	if _, err := os.Stat(filepath.Join(old.Dir, "onboarding-http-trace.json")); !os.IsNotExist(err) {
		t.Fatal("existing account was enrolled in capture")
	}
	if err := srv.saveGlobalProxyLocked(globalProxyConfig{DefaultCountry: "US"}); err != nil {
		t.Fatal(err)
	}
	// A duplicate add must not overwrite the new account's original TR target.
	if _, id := srv.addAccount(context.Background(), credentials{AppleID: newAccount.AppleID, Password: "synthetic"}); id != newID {
		t.Fatal("duplicate account was not retained")
	}
	reopened, err := New(config)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.listener.Close()
	restored := reopened.lookup(newID)
	if restored == nil {
		t.Fatal("new account did not survive restart")
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("capture marker did not survive settings changes and restart")
	}
	_, laterID := reopened.addAccount(context.Background(), credentials{AppleID: "later@example.test", Password: "synthetic"})
	if later := reopened.lookup(laterID); later == nil {
		t.Fatal("later account missing")
	} else if _, err := os.Stat(filepath.Join(later.Dir, "onboarding-http-trace.json")); !os.IsNotExist(err) {
		t.Fatal("disabled capture was enabled for a later account")
	}
	state, err := itunesstatus.Load(restored.Dir, restored.AppleID)
	if err != nil || state.TargetCountry != "TR" || state.Phase != "pending" || state.Onboarded {
		t.Fatalf("new account target was lost: %+v %v", state, err)
	}
	if country, err := activationTargetCountry(restored.Dir, restored.AppleID); err != nil || country != "TR" {
		t.Fatalf("manual activation retry lost TR target: %q %v", country, err)
	}
	after, err := os.ReadFile(oldPath)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("changing defaults modified an already onboarded account")
	}
}
