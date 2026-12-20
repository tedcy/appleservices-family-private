package itunesstatus

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestLegacyIntentIsIgnoredAndBindingPreserved(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, statusFileName)
	if err := os.WriteFile(path, []byte(`{"apple_id":"owner@example.test","phase":"pending","auto_onboard":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	state, err := Load(dir, "OWNER@example.test")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if state.Onboarded || state.Phase != "pending" || state.TargetCountry != "US" {
		t.Fatalf("unexpected initial state: %+v", state)
	}
	if _, err := Load(dir, "other@example.test"); err == nil {
		t.Fatal("mismatched account binding accepted")
	}

	state.Onboarded = true
	state.Phase = "ready"
	state.CountryRegion = "United States"
	state.PaymentType = "None"
	if err := state.Save(dir); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || bytes.Contains(data, []byte("auto_onboard")) {
		t.Fatal("legacy automatic onboarding flag was retained")
	}
	reloaded, err := Load(dir, "owner@example.test")
	if err != nil || !reloaded.Onboarded || reloaded.Phase != "ready" || reloaded.CountryRegion != "United States" {
		t.Fatalf("reloaded state corrupted: %+v %v", reloaded, err)
	}
}

func TestTargetCountryRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s := &State{AppleID: "owner@example.test", TargetCountry: "TR", CountryRegion: "Turkey", Onboarded: true, Phase: "ready"}
	if err := s.Save(dir); err != nil {
		t.Fatal(err)
	}
	got, err := Load(dir, s.AppleID)
	if err != nil || got.TargetCountry != "TR" || !got.Onboarded {
		t.Fatalf("lost TR cache: %+v %v", got, err)
	}
	s.TargetCountry = "DE"
	if err := s.Save(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir, s.AppleID); err == nil {
		t.Fatal("unsupported target accepted")
	}
}

func TestCountryUsesOnlyTheBoundAccountState(t *testing.T) {
	dir := t.TempDir()
	const owner = "owner@example.test"
	if country, err := Country(dir, owner); err != nil || country != "US" {
		t.Fatalf("legacy default: %q %v", country, err)
	}
	state := &State{AppleID: owner, TargetCountry: "TR", Phase: "pending"}
	if err := state.Save(dir); err != nil {
		t.Fatal(err)
	}
	if country, err := Country(dir, owner); err != nil || country != "TR" {
		t.Fatalf("saved TR target: %q %v", country, err)
	}
	if _, err := Country(dir, "other@example.test"); err == nil {
		t.Fatal("another account's target was accepted")
	}
	for _, invalid := range []string{`{`, `{"apple_id":"owner@example.test","phase":"pending","target_country":"DE"}`} {
		if err := os.WriteFile(filepath.Join(dir, statusFileName), []byte(invalid), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Country(dir, owner); err == nil {
			t.Fatal("invalid state silently defaulted to US")
		}
	}
}
