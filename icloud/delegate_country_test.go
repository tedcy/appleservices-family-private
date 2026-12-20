package icloud

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"howett.net/plist"
)

func TestDelegateKeepsAccountCountryAndValidationData(t *testing.T) {
	for _, country := range []string{"US", "TR"} {
		t.Run(country, func(t *testing.T) {
			t.Setenv("APPLESERVICES_DELEGATE_PATH", "v2")
			t.Setenv("APPLESERVICES_NAC_VALIDATION_FILE", "")
			t.Setenv("APPLESERVICES_DELEGATE_DUMP", "")
			expectedLanguage, expectedZone := "en-US", "America/New_York"
			if country == "TR" {
				expectedLanguage, expectedZone = "tr-TR", "Europe/Istanbul"
			}
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				data, _ := io.ReadAll(r.Body)
				var body map[string]any
				if _, err := plist.Unmarshal(data, &body); err != nil {
					t.Error(err)
				}
				info, _ := body["userInfo"].(map[string]any)
				if info["language"] != expectedLanguage || info["timezone"] != expectedZone {
					t.Errorf("delegate environment does not match %s", country)
				}
				if r.Header.Get("X-MMe-Country") != country || r.Header.Get("X-Mme-Nas-Qualify") != "fixture-validation" || r.Header.Get("X-Apple-I-MD") != "fixture-md" || !strings.HasPrefix(r.Header.Get("X-Mme-Client-Info"), "<fixture-Mac>") {
					t.Error("delegate country or authentication identity changed")
				}
				response, _ := plist.Marshal(map[string]any{"ErrorID": "ICLOUD_INVALID_DEVICE_TOKEN"}, plist.XMLFormat)
				w.WriteHeader(400)
				_, _ = w.Write(response)
			}))
			defer server.Close()
			t.Setenv("APPLESERVICES_ICLOUD_SETUP", server.URL)
			headers := map[string]string{"X-MMe-Country": country, "Accept-Language": "en-US", "X-Apple-I-MD": "fixture-md", "X-Mme-Client-Info": "<fixture-Mac> <macOS;fixture;fixture> <fixture-client>", "X-Mme-Nas-Qualify": "fixture-validation"}
			if _, err := FetchDelegateTokens(headers, "owner@example.test", "fixture-adsid", "fixture-pet"); err == nil || calls != 1 {
				t.Fatal("fixture failure was accepted or retried", err)
			}
			if headers["Accept-Language"] != "en-US" {
				t.Fatal("delegate changed the caller's map")
			}
		})
	}
}
