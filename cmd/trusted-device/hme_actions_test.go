package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Laky-64/appleservices/icloud"
	"github.com/Laky-64/appleservices/internal/control"
)

type hmeAliasFixture struct {
	info                *icloud.HideMyEmailInfo
	calls               []string
	reserveErr, listErr error
	applied, expired    bool
	forwardWrites       int
}

func newAliasFixture() *hmeAliasFixture {
	return &hmeAliasFixture{info: &icloud.HideMyEmailInfo{
		ForwardToEmails: []string{"owner@icloud.com", "owner@weakyon.com"}, SelectedForward: "owner@weakyon.com",
		Aliases: []icloud.HideMyEmailAlias{{Email: "first@icloud.com", Label: "existing", Active: true, ForwardToEmail: "owner@weakyon.com"}},
	}}
}
func (f *hmeAliasFixture) List(context.Context) (*icloud.HideMyEmailInfo, error) {
	f.calls = append(f.calls, "list")
	if f.expired {
		return nil, icloud.ErrHMEAuthenticationRequired
	}
	return f.info, f.listErr
}
func (f *hmeAliasFixture) Authenticate(context.Context, string, func(context.Context) (string, error)) error {
	f.calls = append(f.calls, "authenticate")
	f.expired = false
	return nil
}
func (f *hmeAliasFixture) Generate(context.Context, string) (string, error) {
	f.calls = append(f.calls, "generate")
	return "candidate@icloud.com", nil
}
func (f *hmeAliasFixture) Reserve(_ context.Context, email, label, note string) error {
	f.calls = append(f.calls, "reserve")
	if f.reserveErr == nil || f.applied {
		f.info.Aliases = append(f.info.Aliases, icloud.HideMyEmailAlias{Email: email, Label: label, Note: note, Active: true, ForwardToEmail: f.info.SelectedForward})
	}
	return f.reserveErr
}
func (f *hmeAliasFixture) Update(_ context.Context, email, label, note string) error {
	f.calls = append(f.calls, "update")
	for i := range f.info.Aliases {
		if f.info.Aliases[i].Email == email {
			f.info.Aliases[i].Label = label
			f.info.Aliases[i].Note = note
		}
	}
	return nil
}
func (f *hmeAliasFixture) SetActive(_ context.Context, email string, active bool) error {
	f.calls = append(f.calls, "set-active")
	for i := range f.info.Aliases {
		if f.info.Aliases[i].Email == email {
			f.info.Aliases[i].Active = active
		}
	}
	return nil
}
func (f *hmeAliasFixture) Delete(_ context.Context, email string) error {
	f.calls = append(f.calls, "delete")
	f.info.Aliases = slices.DeleteFunc(f.info.Aliases, func(alias icloud.HideMyEmailAlias) bool { return alias.Email == email })
	return nil
}
func (f *hmeAliasFixture) UpdateForwardTo(_ context.Context, target string) error {
	f.forwardWrites++
	f.info.SelectedForward = target
	return nil
}

func TestHMEAliasActionsPreserveExternalForwardingAndLegacyFiles(t *testing.T) {
	for _, legacy := range []string{"absent", "pending", "completed", "invalid"} {
		for _, action := range []string{"hme-list", "hme-auto-forward", "hme-generate", "hme-reserve", "hme-update", "hme-deactivate", "hme-reactivate", "hme-delete"} {
			t.Run(legacy+"/"+action, func(t *testing.T) {
				dir := t.TempDir()
				marker := filepath.Join(dir, "hme-forward.json")
				var before []byte
				if legacy != "absent" {
					before = []byte("invalid legacy file")
					if legacy != "invalid" {
						before, _ = json.Marshal(map[string]any{"apple_id": "owner@weakyon.com", "target": "owner@icloud.com", "done": legacy == "completed"})
					}
					if err := os.WriteFile(marker, before, 0600); err != nil {
						t.Fatal(err)
					}
				}
				f := newAliasFixture()
				// Exercise the same session/list entry used after reconnect.
				info, err := loadSyncHMESession(t.Context(), f, "synthetic", nil)
				if err != nil {
					t.Fatal(err)
				}
				pending := "candidate@icloud.com"
				alias := "first@icloud.com"
				if action == "hme-reserve" {
					alias = pending
				}
				result, handled := hmeAliasAction(t.Context(), t.Context(), f, info, action, alias, "label", "note", &pending)
				if !handled || !result.OK || result.HideMyEmail == nil {
					t.Fatalf("alias command failed: %s", result.Stage)
				}
				if f.forwardWrites != 0 || result.HideMyEmail.SelectedForward != "owner@weakyon.com" {
					t.Fatal("alias command changed account-wide forwarding")
				}
				for _, item := range result.HideMyEmail.Aliases {
					if item.ForwardToEmail != "owner@weakyon.com" {
						t.Fatal("alias forwarding changed")
					}
				}
				if action == "hme-list" || action == "hme-auto-forward" {
					if !slices.Equal(f.calls, []string{"list"}) || result.Stage != "hme-list" {
						t.Fatal("list command made extra API calls")
					}
				}
				after, err := os.ReadFile(marker)
				if legacy == "absent" {
					if !os.IsNotExist(err) {
						t.Fatal("alias command created a legacy marker")
					}
				} else if err != nil || !bytes.Equal(before, after) {
					t.Fatal("legacy marker was modified")
				}
			})
		}
	}
}

func TestHMEReserveReconcilesWithoutForwardingOrReplay(t *testing.T) {
	for _, applied := range []bool{false, true} {
		f := newAliasFixture()
		f.reserveErr = errors.New("lost reserve response")
		f.applied = applied
		pending := "candidate@icloud.com"
		result, handled := hmeAliasAction(t.Context(), t.Context(), f, f.info, "hme-reserve", pending, "label", "note", &pending)
		if !handled || result.OK != applied || f.forwardWrites != 0 || !slices.Equal(f.calls, []string{"reserve", "list"}) {
			t.Fatal("reserve reconciliation replayed or changed forwarding")
		}
		if applied && (pending != "" || result.Stage != "hme-reserve-reconciled") {
			t.Fatal("applied reserve was not reconciled")
		}
	}
}

func TestHMEReconnectAndSyncRequireManualForwardSelection(t *testing.T) {
	f := newAliasFixture()
	f.expired = true
	info, err := loadSyncHMESession(t.Context(), f, "synthetic", nil)
	if err != nil || !slices.Equal(f.calls, []string{"list", "authenticate", "list"}) {
		t.Fatal("web session did not reconnect")
	}
	pending := ""
	result, handled := hmeAliasAction(t.Context(), t.Context(), f, info, "hme-list", "", "", "", &pending)
	if !handled || !result.OK || f.forwardWrites != 0 || info.SelectedForward != "owner@weakyon.com" {
		t.Fatal("reconnect/list changed forwarding")
	}
	if _, err := serverSyncMailbox(info); err == nil || !strings.Contains(err.Error(), "手动选择") || !strings.Contains(err.Error(), "当前转发目标未修改") {
		t.Fatal("server sync did not ask for explicit forwarding setup")
	}
	if info.SelectedForward != "owner@weakyon.com" || f.forwardWrites != 0 {
		t.Fatal("sync changed forwarding")
	}
}

func TestHMEReadCompatibilityViaControl(t *testing.T) {
	server, err := control.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	for _, action := range []string{"hme-list", "hme-auto-forward"} {
		f := newAliasFixture()
		done := make(chan struct{})
		go func() {
			defer close(done)
			select {
			case command := <-server.Commands:
				info, err := loadSyncHMESession(command.Context, f, "synthetic", nil)
				if err != nil {
					command.Reply <- control.Result{Stage: "hme-session"}
					return
				}
				pending := ""
				result, _ := hmeAliasAction(command.Context, command.Context, f, info, command.Action.Action, command.Action.Code, "", "", &pending)
				command.Reply <- result
			case <-time.After(3 * time.Second):
			}
		}()
		request, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, server.Record.URL+"/action", strings.NewReader(`{"action":"`+action+`","code":"owner@icloud.com"}`))
		request.Header.Set("X-Control-Token", server.Record.Token)
		client := &http.Client{Timeout: 5 * time.Second}
		response, err := client.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		var result control.Result
		decodeErr := json.NewDecoder(response.Body).Decode(&result)
		_ = response.Body.Close()
		<-done
		if decodeErr != nil || response.StatusCode != http.StatusOK || !result.OK || result.Stage != "hme-list" || result.HideMyEmail == nil || result.HideMyEmail.SelectedForward != "owner@weakyon.com" || f.forwardWrites != 0 {
			t.Fatal("read-only action compatibility failed through control API")
		}
	}
}
