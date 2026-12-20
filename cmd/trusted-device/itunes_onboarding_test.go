package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Laky-64/appleservices/icloud"
	"github.com/Laky-64/appleservices/internal/httpcapture"
	"github.com/Laky-64/appleservices/internal/itunesstatus"
)

type fakeUSStoreOnboarder struct {
	checked   int
	onboarded int
	ready     bool
	lastAddr  icloud.USStoreBillingAddress
}

type fakeTRStoreOnboarder struct {
	fakeUSStoreOnboarder
	country, resultCountry string
	failure                error
}

func (f *fakeTRStoreOnboarder) CheckTRStoreOnboarding(context.Context, func() (string, error)) (*icloud.StoreOnboardingInfo, error) {
	f.checked++
	country := f.country
	if country == "" {
		country = "Turkey"
	}
	return &icloud.StoreOnboardingInfo{Ready: f.ready, CountryRegion: country, PaymentType: "None"}, nil
}

func (f *fakeTRStoreOnboarder) OnboardTRStore(_ context.Context, addr icloud.TRStoreBillingAddress, _ func() (string, error)) (*icloud.StoreOnboardingInfo, error) {
	f.onboarded++
	f.lastAddr = addr
	if f.failure != nil {
		return nil, f.failure
	}
	country := f.resultCountry
	if country == "" {
		country = "Turkey"
	}
	return &icloud.StoreOnboardingInfo{Ready: true, CountryRegion: country, PaymentType: "None"}, nil
}

func TestTRITunesWorkerStatusAndFailures(t *testing.T) {
	for _, tt := range []struct {
		name, country, resultCountry string
		ready                        bool
		checkOnly                    bool
		failure                      error
		wantOK                       bool
		wantSubmits                  int
	}{
		{name: "missing", wantOK: true, wantSubmits: 1},
		{name: "already-ready", ready: true, wantOK: true},
		{name: "already-ready-check", ready: true, checkOnly: true, wantOK: true},
		{name: "wrong-country", country: "United States"},
		{name: "wrong-readback", resultCountry: "United States", wantSubmits: 1},
		{name: "rejected", failure: &icloud.StorageError{Stage: "itunes-onboard-submit-rejected", HTTPStatus: 400}, wantSubmits: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := httpcapture.Enable(dir, filepath.Join(dir, "traces"), "TR"); err != nil {
				t.Fatal(err)
			}
			f := &fakeTRStoreOnboarder{fakeUSStoreOnboarder: fakeUSStoreOnboarder{ready: tt.ready}, country: tt.country, resultCountry: tt.resultCountry, failure: tt.failure}
			custom := `{"street1":"Custom Test Street","city":"Ankara","state":"Ankara","postal_code":"06420","phone_area_code":"532","phone_number":"7654321"}`
			res := itunesOnboardingForCountry(context.Background(), dir, "owner@example.test", custom, "TR", tt.checkOnly, f, nil)
			_, markerErr := os.Stat(filepath.Join(dir, "onboarding-http-trace.json"))
			if markerErr != nil {
				t.Fatal("iTunes onboarding changed the global capture setting")
			}
			if res.OK != tt.wantOK || f.checked != 1 || f.onboarded != tt.wantSubmits {
				t.Fatalf("unexpected worker result: %+v checked=%d submitted=%d", res, f.checked, f.onboarded)
			}
			state, err := itunesstatus.Load(dir, "owner@example.test")
			if err != nil || state.TargetCountry != "TR" || state.Onboarded != tt.wantOK {
				t.Fatalf("incorrect target cache: %+v %v", state, err)
			}
			if !tt.wantOK && (state.Phase != "blocked" || state.Message == "") {
				t.Fatal("failure was left in progress or lost its diagnostic")
			}
			if tt.failure != nil && !strings.Contains(state.Message, "submit-rejected") {
				t.Fatal("error stage not retained")
			}
			if tt.wantSubmits > 0 && f.lastAddr.Street1 != "Custom Test Street" {
				t.Fatal("custom address was not applied")
			}
		})
	}
}

func TestTRITunesCheckDoesNotSubmitOrChangeProxy(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPLESERVICES_SOCKS_PROXY", "fixture")
	legacy := &itunesstatus.State{AppleID: "owner@example.test", Onboarded: true, Phase: "ready", CountryRegion: "United States"}
	if err := legacy.Save(dir); err != nil {
		t.Fatal(err)
	}
	f := &fakeTRStoreOnboarder{}
	res := itunesOnboardingForCountry(context.Background(), dir, "owner@example.test", "", "TR", true, f, nil)
	state, err := itunesstatus.Load(dir, "owner@example.test")
	if !res.OK || err != nil || state.Onboarded || state.TargetCountry != "TR" || state.Phase != "missing" || f.onboarded != 0 || os.Getenv("APPLESERVICES_SOCKS_PROXY") != "fixture" {
		t.Fatalf("read-only TR check failed: %+v %+v %v", res, state, err)
	}
	raw, _ := json.Marshal(state)
	if strings.Contains(string(raw), "fixture") {
		t.Fatal("network credentials leaked to status")
	}
}

func (f *fakeUSStoreOnboarder) CheckUSStoreOnboarding(context.Context, func() (string, error)) (*icloud.StoreOnboardingInfo, error) {
	f.checked++
	if f.ready {
		return &icloud.StoreOnboardingInfo{Ready: true, State: "completed", CountryRegion: "United States", PaymentType: "None"}, nil
	}
	return &icloud.StoreOnboardingInfo{Ready: false, State: "missing"}, nil
}

func (f *fakeUSStoreOnboarder) OnboardUSStore(_ context.Context, addr icloud.USStoreBillingAddress, _ func() (string, error)) (*icloud.StoreOnboardingInfo, error) {
	f.onboarded++
	f.lastAddr = addr
	f.ready = true
	return &icloud.StoreOnboardingInfo{Ready: true, State: "completed", CountryRegion: "United States", PaymentType: "None", BillingState: addr.State, PostalCode: addr.PostalCode}, nil
}

func TestStoreRegionCheckLeavesNetworkSettingsUnchanged(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPLESERVICES_SOCKS_PROXY", "fixture")
	marker := filepath.Join(dir, onboardingProxyMarkerFile)
	if err := os.WriteFile(marker, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	fake := &fakeUSStoreOnboarder{ready: true}
	res := itunesOnboardingAction(context.Background(), dir, "owner@example.test", "", true, fake, nil)
	if !res.OK || fake.checked != 1 || fake.onboarded != 0 {
		t.Fatalf("unexpected check result: %+v", res)
	}
	if _, err := os.Stat(marker); err != nil || os.Getenv("APPLESERVICES_SOCKS_PROXY") != "fixture" {
		t.Fatal("read-only check changed network settings")
	}
}

func TestITunesOnboardingActionSkipsWhenAlreadyReady(t *testing.T) {
	dir := t.TempDir()
	fake := &fakeUSStoreOnboarder{ready: true}
	res := itunesOnboardingAction(context.Background(), dir, "owner@example.test", "", false, fake, nil)
	if !res.OK || fake.checked != 1 || fake.onboarded != 0 {
		t.Fatalf("expected skip when already ready: res=%+v checked=%d onboarded=%d", res, fake.checked, fake.onboarded)
	}
	st, err := itunesstatus.Load(dir, "owner@example.test")
	if err != nil || !st.Onboarded || st.Phase != "ready" {
		t.Fatalf("unexpected persisted state: %+v err=%v", st, err)
	}
}

func TestITunesOnboardingActionOnboardsWhenMissing(t *testing.T) {
	orig := resolveUSOnboardingAddress
	resolveUSOnboardingAddress = func(context.Context) (icloud.USStoreBillingAddress, error) {
		return icloud.GenerateAddrToolUSBillingAddress("")
	}
	defer func() { resolveUSOnboardingAddress = orig }()

	dirA := t.TempDir()
	fakeA := &fakeUSStoreOnboarder{ready: false}

	checkRes := itunesOnboardingAction(context.Background(), dirA, "owner@example.test", "", true, fakeA, nil)
	if !checkRes.OK || checkRes.Stage != "itunes-onboard-missing" || fakeA.onboarded != 0 {
		t.Fatalf("unexpected check-only result: %+v onboarded=%d", checkRes, fakeA.onboarded)
	}

	resA := itunesOnboardingAction(context.Background(), dirA, "owner@example.test", "", false, fakeA, nil)
	if !resA.OK || fakeA.onboarded != 1 || fakeA.lastAddr.Street1 == "" || len(fakeA.lastAddr.PostalCode) != 5 || len(fakeA.lastAddr.PhoneAreaCode) != 3 || len(fakeA.lastAddr.PhoneNumber) != 7 {
		t.Fatalf("unexpected onboard result A: %+v addr=%+v", resA, fakeA.lastAddr)
	}
	st, err := itunesstatus.Load(dirA, "owner@example.test")
	if err != nil || !st.Onboarded || st.Phase != "ready" {
		t.Fatalf("unexpected final persisted state: %+v err=%v", st, err)
	}

	dirB := t.TempDir()
	fakeB := &fakeUSStoreOnboarder{ready: false}
	resB := itunesOnboardingAction(context.Background(), dirB, "second@example.test", "", false, fakeB, nil)
	if !resB.OK || fakeB.onboarded != 1 {
		t.Fatalf("unexpected onboard result B: %+v", resB)
	}
	if fakeA.lastAddr.Street1 == fakeB.lastAddr.Street1 && fakeA.lastAddr.PhoneNumber == fakeB.lastAddr.PhoneNumber {
		t.Fatalf("two separate accounts received identical US address and phone: %+v", fakeA.lastAddr)
	}
}
