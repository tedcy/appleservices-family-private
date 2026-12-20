package icloud

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func fixtureTRBillingAddress() TRStoreBillingAddress {
	return TRStoreBillingAddress{FirstName: "Deniz", LastName: "Yilmaz", Street1: "Test Caddesi No: 42", City: "Istanbul", State: "İstanbul", PostalCode: "34394", PhoneAreaCode: "532", PhoneNumber: "1234567"}
}

func turkeyBillingForm() string {
	s := strings.ReplaceAll(onboardingEditAddressFixture, `<option value="42">Texas</option>`, `<option value="34">İstanbul</option>`)
	return strings.Replace(s, "</form>", `<select id="country" name="country"><option value="US">United States</option><option value="TR" selected>Türkiye</option></select><input name="nonce" type="hidden" value="keep-this"></form>`, 1)
}

func turkeySummary() string {
	return `<html><h1>Hesap Ayarları</h1><p>owner@example.test</p><p>Ödeme Türü: Yok</p><p>Test Caddesi No: 42 Istanbul İstanbul 34394 +90 532 123 45 67</p><p>Ülke/Bölge: Türkiye</p></html>`
}

func TestTRStoreOnboardingRoundTrip(t *testing.T) {
	for _, mode := range []string{"split-select", "national-text", "national-no-province"} {
		t.Run(mode, func(t *testing.T) {
			form := turkeyBillingForm()
			if mode != "split-select" {
				form = strings.Replace(form, `<input id="phone1AreaCode" name="field.phoneArea" type="tel" value="">`, "", 1)
				form = strings.Replace(form, `id="phone1Number"`, `id="phoneNumber"`, 1)
				form = strings.Replace(form, `id="postalcode"`, `id="postalCode"`, 1)
				start, end := strings.Index(form, `<select id="state"`), strings.Index(form, "</select>")
				replacement := `<input id="province" name="province" value="">`
				if mode == "national-no-province" {
					replacement = ""
				}
				form = form[:start] + replacement + form[end+len("</select>"):]
				form = strings.Replace(form, "</form>", `<select id="phoneCountryCode" name="phoneCountry"><option value="1">+1</option><option value="90">+90</option></select></form>`, 1)
				form = strings.Replace(form, `value="Done"`, `value="Bitti"`, 1)
			}
			step := 0
			s := &StoreCommerceSession{identity: &storeSession{DSID: "fixture", PasswordToken: "fixture-token", StoreFront: "143480-1,34", Pod: "51", GUID: "fixture-guid"}, frameworkEmail: "owner@example.test", client: &http.Client{Jar: mustCookieJar()}}
			s.client.Transport = testStoreTransport(func(r *http.Request) (*http.Response, error) {
				step++
				var body string
				switch step {
				case 1:
					if r.Method != "GET" || !strings.Contains(r.URL.Path, "editAddress") {
						t.Fatal("expected edit address GET")
					}
					body = form
				case 2:
					if r.Method != "POST" {
						t.Fatal("expected one form POST")
					}
					raw, _ := io.ReadAll(r.Body)
					v, _ := url.ParseQuery(string(raw))
					if v.Get("nonce") != "keep-this" || v.Get("country") != "TR" || v.Get("card-type-id") != "0" || v.Get("field.postalcode") != "34394" || v.Get("field.street1") != fixtureTRBillingAddress().Street1 {
						t.Fatalf("form fields not preserved: %v", v)
					}
					if mode == "split-select" {
						if v.Get("state") != "34" || v.Get("field.phoneArea") != "532" || v.Get("field.phoneNumber") != "1234567" {
							t.Fatal("split phone or selected province incorrect")
						}
					} else if v.Get("field.phoneNumber") != "5321234567" || v.Get("phoneCountry") != "90" {
						t.Fatal("national phone incorrect")
					}
					body = onboardingGoBackFixture
				case 3:
					if r.Method != "GET" || !strings.Contains(r.URL.Path, "accountSummary") {
						t.Fatal("expected summary readback")
					}
					body = turkeySummary()
				default:
					t.Fatal("unexpected retry")
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})
			info, err := s.OnboardTRStore(context.Background(), fixtureTRBillingAddress())
			if err != nil || info == nil || !info.Ready || info.CountryRegion != "Turkey" || step != 3 {
				t.Fatalf("round trip failed: info=%+v err=%v steps=%d", info, err, step)
			}
		})
	}
}

func TestTRBillingFormAndReadbackGuards(t *testing.T) {
	for _, tt := range []struct{ name, form, stage string }{
		{"foreign-country", strings.ReplaceAll(turkeyBillingForm(), `value="TR" selected>Türkiye`, `value="DE" selected>Germany`), "country-mismatch"},
		{"hidden-foreign-country", strings.Replace(turkeyBillingForm(), "</form>", `<input name="field.countryCode" value="US" type="hidden"></form>`, 1), "country-mismatch"},
		{"no-none", strings.ReplaceAll(strings.ReplaceAll(turkeyBillingForm(), `id="cc_none"`, `id="cc_card"`), `id="card_type_id" name="card-type-id" type="hidden" value="0"`, `name="other" value="1"`), "form-controls"},
		{"extra-terms", strings.Replace(turkeyBillingForm(), "</form>", `<input type="checkbox" name="termsAccepted"></form>`, 1), "terms-required"},
		{"unknown-province", strings.ReplaceAll(turkeyBillingForm(), "İstanbul", "Ankara"), "form-state"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := parseStoreBillingForm([]byte(tt.form), fixtureTRBillingAddress(), "İstanbul", "TR")
			var failure *StorageError
			if !errors.As(err, &failure) || failure.Stage != "itunes-onboard-"+tt.stage {
				t.Fatalf("expected %s, got %v", tt.stage, err)
			}
		})
	}
	for _, summary := range []string{
		strings.ReplaceAll(turkeySummary(), "owner@example.test", "other@example.test"),
		strings.ReplaceAll(turkeySummary(), "Türkiye", "United States"),
		strings.ReplaceAll(turkeySummary(), "34394", "34001"),
		strings.ReplaceAll(turkeySummary(), "+90 532 123 45 67", ""),
		strings.ReplaceAll(turkeySummary(), "Ödeme Türü: Yok", "Ödeme Türü: Visa"),
	} {
		if err := verifyStoreAccountSummary([]byte(summary), "owner@example.test", fixtureTRBillingAddress(), "İstanbul", "TR"); err == nil {
			t.Fatal("invalid readback accepted")
		}
	}
}

func TestGenerateTRBillingAddressAndSelectedCountryStatus(t *testing.T) {
	for i := 0; i < 20; i++ {
		addr, err := GenerateTRStoreBillingAddress("Istanbul")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := validateTRBillingAddress(addr); err != nil || !strings.HasPrefix(addr.PostalCode, "34") {
			t.Fatalf("invalid generated address: %+v %v", addr, err)
		}
	}
	for _, country := range []string{"US", "TR"} {
		info, err := parseStoreAccountSummaryStatus([]byte(turkeySummary()), "owner@example.test", country)
		if err != nil || info.Ready != (country == "TR") || info.CountryRegion != "Turkey" {
			t.Fatalf("incorrect target-specific check for %s: %+v %v", country, info, err)
		}
	}
}
