package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Laky-64/appleservices/internal/control"
	"github.com/Laky-64/appleservices/nativeadi"
)

func TestHMECodeStoppedAccountAndMatching(t *testing.T) {
	s, err := New(Config{Dir: t.TempDir(), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer s.listener.Close()
	a := localCodeFixture(t, 11)
	s.accounts = []*Account{a}
	calls := 0
	s.generateLocalCode = func(context.Context, nativeadi.Config) (string, error) { calls++; return "123456", nil }
	request := func(appleID, token string) map[string]any {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"apple_id": appleID})
		r := httptest.NewRequest("POST", s.URL()+"/api/hme/code", strings.NewReader(string(body)))
		r.Host = s.listener.Addr().String()
		r.Header.Set("X-App-Token", token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if token == "" {
			if w.Code != 403 {
				t.Fatal("missing capability accepted")
			}
			return nil
		}
		var result map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal("bad code response")
		}
		return result
	}
	request(a.AppleID, "")
	if calls != 0 {
		t.Fatal("unauthenticated request generated a code")
	}
	result := request(strings.ToUpper(a.AppleID), s.token)
	if result["ok"] != true || result["code"] != "123456" || result["account_id"] != a.ID || calls != 1 {
		t.Fatal("stopped account did not generate a bound code")
	}
	if request("missing@example.test", s.token)["ok"] != false || calls != 1 {
		t.Fatal("unmatched account generated a code")
	}
	if err := os.Remove(filepath.Join(a.Dir, "device.json")); err != nil {
		t.Fatal(err)
	}
	result = request(a.AppleID, s.token)
	if result["ok"] != false || result["stage"] != "hme-code-unavailable" || result["code"] != nil || calls != 1 {
		t.Fatal("unavailable device was not rejected")
	}
	s.accounts = append(s.accounts, a)
	if request(a.AppleID, s.token)["ok"] != false || calls != 1 {
		t.Fatal("ambiguous account generated a code")
	}
}

func TestHMECodeRunningWorkerAndPairingRejection(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Config{Dir: t.TempDir(), Worker: executable})
	if err != nil {
		t.Fatal(err)
	}
	defer s.listener.Close()
	a := localCodeFixture(t, 12)
	s.accounts = []*Account{a}
	data, _ := json.Marshal(Status{PID: os.Getpid(), Running: true, Authenticated: true, State: "online"})
	if err := os.WriteFile(filepath.Join(a.Dir, "runtime.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	workerResult := control.Result{OK: true, Code: "654321", HideAt: time.Now().Add(time.Minute)}
	calls := 0
	worker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var action control.Action
		_ = json.NewDecoder(r.Body).Decode(&action)
		if action.Action != "code" {
			t.Error("unexpected worker action")
		}
		calls++
		json.NewEncoder(w).Encode(workerResult)
	}))
	defer worker.Close()
	data, _ = json.Marshal(control.Record{PID: os.Getpid(), URL: worker.URL, Token: strings.Repeat("a", 64)})
	if err := os.WriteFile(filepath.Join(a.Dir, "control.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	s.generateLocalCode = func(context.Context, nativeadi.Config) (string, error) {
		t.Fatal("running account opened another native runtime")
		return "", nil
	}
	for _, test := range []struct {
		name     string
		result   control.Result
		accepted bool
	}{
		{"device", workerResult, true},
		{"pairing", control.Result{OK: true, Code: "654321", CodeKind: "circle", HideAt: time.Now().Add(time.Minute)}, false},
		{"expired", control.Result{OK: true, Code: "654321", HideAt: time.Now().Add(-time.Minute)}, false},
		{"failed-with-code", control.Result{Code: "654321", HideAt: time.Now().Add(time.Minute)}, false},
	} {
		workerResult = test.result
		body, _ := json.Marshal(map[string]string{"apple_id": a.AppleID})
		r := httptest.NewRequest("POST", s.URL()+"/api/hme/code", strings.NewReader(string(body)))
		r.Host = s.listener.Addr().String()
		r.Header.Set("X-App-Token", s.token)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		var result struct {
			OK   bool   `json:"ok"`
			Code string `json:"code"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.OK != test.accepted || !test.accepted && result.Code != "" {
			t.Fatalf("%s: worker result validation failed", test.name)
		}
	}
	if calls != 4 {
		t.Fatal("running worker was not used")
	}
}
