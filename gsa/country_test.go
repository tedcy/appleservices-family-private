package gsa

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Laky-64/appleservices/internal/accountregion"
	"howett.net/plist"
)

func TestAccountCountryOnAuthenticationVerificationAndRegistrationRequests(t *testing.T) {
	for _, country := range []string{"US", "TR"} {
		for _, twoFactorProfile := range []string{"", "browser", "authkit"} {
			t.Run(country+"/"+twoFactorProfile, func(t *testing.T) {
				t.Setenv("APPLESERVICES_2FA_PROFILE", twoFactorProfile)
				t.Setenv("APPLESERVICES_2FA_DUMP_DIR", "")
				profile, _ := accountregion.Resolve(country)
				provider, err := accountregion.Wrap(headerProvider{
					"x-mme-country": "US", "X-Apple-Locale": "en_US",
					"X-Mme-Client-Info": "<fixture-Mac> <macOS;13.1;fixture> <fixture-client>",
					"X-Apple-I-MD":      "fixture-md", "X-Apple-I-MD-M": "fixture-mid",
					"X-Mme-Device-Id": "fixture-device", "X-Apple-I-TimeZone": "UTC",
					"loc": "en_US", "cou": "US",
				}, country)
				if err != nil {
					t.Fatal(err)
				}
				client := NewClient(provider)
				client.EnableNativeDeviceAuthentication()
				calls := 0
				client.transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
					calls++
					if r.Header.Get("X-Apple-I-MD") != "fixture-md" || r.Header.Get("X-Apple-I-MD-M") != "fixture-mid" {
						t.Fatal("authentication identity changed")
					}
					if country == "TR" {
						if r.Header.Get("X-MMe-Country") != "TR" || r.Header.Get("X-Apple-Locale") != "tr_TR" || r.Header.Get("X-Apple-I-TimeZone") != "Europe/Istanbul" || r.Header.Get("X-Apple-I-TimeZone-Offset") != "10800" || !strings.HasPrefix(r.Header.Get("Accept-Language"), "tr-TR") {
							t.Fatalf("TR environment was overwritten at %s", r.URL.Path)
						}
					}
					if r.URL.Path == "/grandslam/GsService2" || r.URL.Path == "/grandslam/GsService2/postdata" {
						data, _ := io.ReadAll(r.Body)
						var packet map[string]any
						if _, err := plist.Unmarshal(data, &packet); err != nil {
							t.Fatal(err)
						}
						request := packet["Request"].(map[string]any)
						if r.URL.Path == "/grandslam/GsService2" {
							cpd := request["cpd"].(map[string]any)
							if cpd["cou"] != country || cpd["loc"] != profile.Locale || cpd["X-Apple-I-MD"] != "fixture-md" {
								t.Fatal("country or identity was lost from the actual login body")
							}
						} else if request["loc"] != profile.Locale || request["ptkn"] == nil {
							t.Fatal("registration did not use the account locale and original push token")
						}
					}
					if strings.HasPrefix(r.URL.Path, "/auth/verify/phone") {
						return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
					}
					return plistResponse(t, map[string]any{"Response": map[string]any{"Status": map[string]any{"ec": int64(0)}}}), nil
				})
				for attempt := 0; attempt < 2; attempt++ {
					if attempt > 0 {
						if _, err := client.refreshAnisetteHeaders(); err != nil {
							t.Fatal(err)
						}
					}
					cpd, err := client.buildCPD()
					if err != nil {
						t.Fatal(err)
					}
					if _, err := client.doRequest(map[string]any{"o": "init", "cpd": cpd}); err != nil {
						t.Fatal(err)
					}
				}
				if err := client.RequestTrustedDeviceCode("fixture-adsid", "fixture-token"); err != nil {
					t.Fatal(err)
				}
				if err := client.SubmitTrustedDeviceCode("fixture-adsid", "fixture-token", "123456"); err != nil {
					t.Fatal(err)
				}
				if err := client.RequestSMSCodeForPhone("fixture-adsid", "fixture-token", 1); err != nil {
					t.Fatal(err)
				}
				if err := client.SubmitSMSCode("fixture-adsid", "fixture-token", "123456"); err != nil {
					t.Fatal(err)
				}
				payload := map[string]any{"adsid": "fixture-adsid", "t": map[string]any{"com.apple.gs.idms.hb": map[string]any{"token": "fixture-heartbeat"}}}
				if err := client.RegisterDevice(payload, DeviceRegistration{Name: "fixture-device", PushToken: bytes.Repeat([]byte{1}, 32)}); err != nil {
					t.Fatal(err)
				}
				if calls != 7 {
					t.Fatalf("unexpected request count %d", calls)
				}
			})
		}
	}
}
