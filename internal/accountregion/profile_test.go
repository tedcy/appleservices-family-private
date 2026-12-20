package accountregion

import (
	"errors"
	"maps"
	"testing"
)

type fixedProvider map[string]string

func (p fixedProvider) Headers() (map[string]string, error) { return p, nil }

func TestAccountProfilesDoNotMutateOrShareProviderHeaders(t *testing.T) {
	base := fixedProvider{
		"x-mme-country": "US", "X-MMe-Country": "US",
		"x-apple-locale": "en_US", "ACCEPT-LANGUAGE": "en-US",
		"X-Apple-I-TimeZone": "UTC", "X-Apple-I-TimeZone-Offset": "0",
		"X-Apple-I-MD": "fixture-md", "X-Apple-I-MD-M": "fixture-mid",
		"X-Mme-Client-Info": "fixture-device", "X-Mme-Nas-Qualify": "fixture-validation",
	}
	original := maps.Clone(base)
	tr, err := Wrap(base, "TR")
	if err != nil {
		t.Fatal(err)
	}
	us, err := Wrap(base, "US")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		h, err := tr.Headers()
		if err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]string{
			"X-MMe-Country": "TR", "X-Apple-Locale": "tr_TR", "X-Apple-I-Locale": "tr_TR",
			"X-MMe-Language": "tr,tr-TR", "Accept-Language": "tr-TR,tr;q=0.9",
			"X-Apple-I-TimeZone": "Europe/Istanbul", "X-Apple-I-TimeZone-Offset": "10800",
		} {
			if Header(h, name) != want {
				t.Fatalf("%s = %q, want %q", name, Header(h, name), want)
			}
		}
		if _, stale := h["x-mme-country"]; stale {
			t.Fatal("case-variant country was retained")
		}
		if _, stale := h["ACCEPT-LANGUAGE"]; stale {
			t.Fatal("case-variant language was retained")
		}
		for _, name := range []string{"X-Apple-I-MD", "X-Apple-I-MD-M", "X-Mme-Client-Info", "X-Mme-Nas-Qualify"} {
			if h[name] != base[name] {
				t.Fatal("account region changed authentication data")
			}
		}
		h["X-Apple-I-MD"] = "caller-local-copy"
		american, err := us.Headers()
		if err != nil || american["X-MMe-Country"] != "US" || american["x-apple-locale"] != "en_US" || american["X-Apple-I-TimeZone"] != "UTC" {
			t.Fatal("Turkish requests changed a US account's legacy defaults", err)
		}
		if !maps.Equal(base, original) {
			t.Fatal("provider-owned headers changed")
		}
	}
}

type failedProvider struct{ err error }

func (p failedProvider) Headers() (map[string]string, error) { return nil, p.err }

func TestRegionRejectsUnsupportedCountryAndPreservesProviderErrors(t *testing.T) {
	for _, invalid := range []string{"", "DE", "tr", "TUR"} {
		if _, err := Wrap(fixedProvider{}, invalid); err == nil {
			t.Fatalf("accepted unsupported country %q", invalid)
		}
	}
	want := errors.New("fixture unavailable")
	provider, err := Wrap(failedProvider{want}, "TR")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.Headers(); !errors.Is(err, want) {
		t.Fatalf("provider error was lost: %v", err)
	}
}
