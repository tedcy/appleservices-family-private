package icloud

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const storeOnboardingUserAgent = "AppStore/3.0 (Macintosh; OS X 15.4.1; 24E263)"

var (
	usZip5Pattern      = regexp.MustCompile(`^\d{5}(?:-\d{4})?$`)
	usZipInlinePattern = regexp.MustCompile(`\b(\d{5})(?:-\d{4})?\b`)
	usPhoneInSummary   = regexp.MustCompile(`\(\d{3}\)\s*\d{7}|\b\d{3}-\d{3}-\d{4}\b`)
	usAreaCodePattern  = regexp.MustCompile(`^\d{3}$`)
	usPhoneNumPattern  = regexp.MustCompile(`^\d{7}$`)
	storePodHostRegexp = regexp.MustCompile(`^p(\d{1,5})-buy\.itunes\.apple\.com$`)
)

var usStateNames = map[string]string{
	"AL": "Alabama", "AK": "Alaska", "AZ": "Arizona", "AR": "Arkansas",
	"CA": "California", "CO": "Colorado", "CT": "Connecticut", "DE": "Delaware",
	"FL": "Florida", "GA": "Georgia", "HI": "Hawaii", "ID": "Idaho",
	"IL": "Illinois", "IN": "Indiana", "IA": "Iowa", "KS": "Kansas",
	"KY": "Kentucky", "LA": "Louisiana", "ME": "Maine", "MD": "Maryland",
	"MA": "Massachusetts", "MI": "Michigan", "MN": "Minnesota", "MS": "Mississippi",
	"MO": "Missouri", "MT": "Montana", "NE": "Nebraska", "NV": "Nevada",
	"NH": "New Hampshire", "NJ": "New Jersey", "NM": "New Mexico", "NY": "New York",
	"NC": "North Carolina", "ND": "North Dakota", "OH": "Ohio", "OK": "Oklahoma",
	"OR": "Oregon", "PA": "Pennsylvania", "RI": "Rhode Island", "SC": "South Carolina",
	"SD": "South Dakota", "TN": "Tennessee", "TX": "Texas", "UT": "Utah",
	"VT": "Vermont", "VA": "Virginia", "WA": "Washington", "WV": "West Virginia",
	"WI": "Wisconsin", "WY": "Wyoming", "DC": "District of Columbia",
}

// USStoreBillingAddress defines the US billing address submitted during
// iTunes Store / App Store payment-type None onboarding.
type USStoreBillingAddress struct {
	FirstName     string `json:"first_name,omitempty"`
	LastName      string `json:"last_name,omitempty"`
	Street1       string `json:"street1"`
	Street2       string `json:"street2,omitempty"`
	City          string `json:"city"`
	State         string `json:"state"`
	PostalCode    string `json:"postal_code"`
	PhoneAreaCode string `json:"phone_area_code"`
	PhoneNumber   string `json:"phone_number"`
}

// DefaultUSStoreBillingAddress returns a freshly generated, non-shared US
// billing address and phone number from https://addrtool.com/zh-cn/us-address.
func DefaultUSStoreBillingAddress() USStoreBillingAddress {
	if addr, err := GenerateAddrToolUSBillingAddress(""); err == nil {
		return addr
	}
	return USStoreBillingAddress{
		Street1:       "742 Evergreen Terrace",
		City:          "Portland",
		State:         "OR",
		PostalCode:    "97201",
		PhoneAreaCode: "503",
		PhoneNumber:   "5550199",
	}
}

// StoreOnboardingInfo is a redacted, value-safe summary of the US iTunes Store
// onboarding state. It never contains tokens, DSIDs, cookies, or raw HTML.
type StoreOnboardingInfo struct {
	Ready         bool   `json:"ready"`
	State         string `json:"state"`
	CountryRegion string `json:"country_region,omitempty"`
	PaymentType   string `json:"payment_type,omitempty"`
	BillingState  string `json:"billing_state,omitempty"`
	PostalCode    string `json:"postal_code,omitempty"`
}

func onboardingFailure(stage string) error {
	return &StorageError{Stage: "itunes-onboard-" + stage}
}

func normalizeUSState(raw string) (code, fullName string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", false
	}
	upper := strings.ToUpper(trimmed)
	if name, exists := usStateNames[upper]; exists {
		return upper, name, true
	}
	for k, v := range usStateNames {
		if strings.EqualFold(v, trimmed) {
			return k, v, true
		}
	}
	return "", "", false
}

func validateUSBillingAddress(addr USStoreBillingAddress) (USStoreBillingAddress, string, error) {
	addr.FirstName = strings.TrimSpace(addr.FirstName)
	addr.LastName = strings.TrimSpace(addr.LastName)
	addr.Street1 = strings.TrimSpace(addr.Street1)
	addr.Street2 = strings.TrimSpace(addr.Street2)
	addr.City = strings.TrimSpace(addr.City)
	addr.PostalCode = strings.TrimSpace(addr.PostalCode)
	addr.PhoneAreaCode = strings.TrimSpace(addr.PhoneAreaCode)
	addr.PhoneNumber = strings.TrimSpace(addr.PhoneNumber)

	if addr.Street1 == "" || len(addr.Street1) > 128 || addr.City == "" || len(addr.City) > 64 || len(addr.Street2) > 128 || len(addr.FirstName) > 64 || len(addr.LastName) > 64 {
		return USStoreBillingAddress{}, "", onboardingFailure("address-input")
	}
	stateCode, stateName, ok := normalizeUSState(addr.State)
	if !ok {
		return USStoreBillingAddress{}, "", onboardingFailure("address-state")
	}
	addr.State = stateCode
	if !usZip5Pattern.MatchString(addr.PostalCode) {
		return USStoreBillingAddress{}, "", onboardingFailure("address-zip")
	}
	if !usAreaCodePattern.MatchString(addr.PhoneAreaCode) || !usPhoneNumPattern.MatchString(addr.PhoneNumber) {
		return USStoreBillingAddress{}, "", onboardingFailure("address-phone")
	}
	return addr, stateName, nil
}

func validStoreOnboardingURL(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host != "buy.itunes.apple.com" && !storePodHostRegexp.MatchString(host) {
		return false
	}
	return strings.HasPrefix(u.Path, "/WebObjects/MZFinance.woa/wa/") || strings.HasPrefix(u.Path, "/WebObjects/MZFinance.woa/wo/")
}

func (s *StoreCommerceSession) pinPodCookie(u *url.URL) {
	if s == nil || s.client == nil || s.client.Jar == nil || u == nil {
		return
	}
	if m := storePodHostRegexp.FindStringSubmatch(strings.ToLower(u.Hostname())); m != nil {
		hostURL, err := url.Parse("https://" + strings.ToLower(u.Hostname()) + "/")
		if err == nil {
			s.client.Jar.SetCookies(hostURL, []*http.Cookie{{Name: "itspod", Value: m[1], Path: "/"}})
		}
	}
}

func (s *StoreCommerceSession) onboardingRequest(ctx context.Context, method, endpoint, referer string, body []byte) ([]byte, *url.URL, error) {
	if s == nil || s.identity == nil || s.client == nil || !s.MatchesAccount(s.identity.DSID) || s.identity.GUID == "" {
		return nil, nil, onboardingFailure("session")
	}
	currentURL, err := url.Parse(endpoint)
	if err != nil || !validStoreOnboardingURL(currentURL) {
		return nil, nil, onboardingFailure("endpoint")
	}
	client := *s.client
	client.Timeout = 30 * time.Second
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	for redirects := 0; ; redirects++ {
		s.pinPodCookie(currentURL)
		var reqBody io.Reader
		if method == http.MethodPost && len(body) > 0 {
			reqBody = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, currentURL.String(), reqBody)
		if err != nil {
			return nil, nil, onboardingFailure("request")
		}
		s.identity.setHeaders(req)
		req.Header.Set("User-Agent", storeOnboardingUserAgent)
		req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
		if referer != "" {
			req.Header.Set("Referer", referer)
		}
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, nil, onboardingFailure("transport")
		}
		data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxStoreBagBytes+1))
		resp.Body.Close()
		if readErr != nil || len(data) > maxStoreBagBytes {
			return nil, nil, &StorageError{Stage: "itunes-onboard-response", HTTPStatus: resp.StatusCode}
		}
		s.pinPodCookie(currentURL)
		if resp.StatusCode >= 300 && resp.StatusCode < 400 && resp.Header.Get("Location") != "" {
			if method != http.MethodGet || redirects >= 4 || (resp.StatusCode != http.StatusMovedPermanently && resp.StatusCode != http.StatusFound && resp.StatusCode != http.StatusTemporaryRedirect && resp.StatusCode != http.StatusPermanentRedirect) {
				return nil, nil, &StorageError{Stage: "itunes-onboard-redirect", HTTPStatus: resp.StatusCode}
			}
			nextURL, err := currentURL.Parse(resp.Header.Get("Location"))
			if err != nil || !validStoreOnboardingURL(nextURL) {
				return nil, nil, &StorageError{Stage: "itunes-onboard-redirect", HTTPStatus: resp.StatusCode}
			}
			referer = currentURL.String()
			currentURL = nextURL
			continue
		}
		if resp.StatusCode != http.StatusOK {
			return nil, nil, &StorageError{Stage: "itunes-onboard-response", HTTPStatus: resp.StatusCode}
		}
		return data, currentURL, nil
	}
}

// CheckUSStoreOnboarding reads the account's MZFinance accountSummary page
// without mutating any billing information and reports whether US iTunes Store
// onboarding is already complete.
func (s *StoreCommerceSession) CheckUSStoreOnboarding(ctx context.Context) (*StoreOnboardingInfo, error) {
	return s.CheckStoreOnboarding(ctx, "US")
}

func (s *StoreCommerceSession) CheckTRStoreOnboarding(ctx context.Context) (*StoreOnboardingInfo, error) {
	return s.CheckStoreOnboarding(ctx, "TR")
}

func (s *StoreCommerceSession) CheckStoreOnboarding(ctx context.Context, country string) (*StoreOnboardingInfo, error) {
	if storeCountryName(country) == "" {
		return nil, onboardingFailure("country-input")
	}
	if s == nil || s.identity == nil || s.client == nil || !s.MatchesAccount(s.identity.DSID) || s.identity.GUID == "" {
		return nil, onboardingFailure("session")
	}
	host := "buy.itunes.apple.com"
	if s.identity.Pod != "" {
		if _, err := strconv.ParseUint(s.identity.Pod, 10, 16); err != nil {
			return nil, onboardingFailure("pod")
		}
		host = "p" + s.identity.Pod + "-buy.itunes.apple.com"
	}
	summaryEndpoint := "https://" + host + "/WebObjects/MZFinance.woa/wa/accountSummary?guid=" + url.QueryEscape(s.identity.GUID)
	summaryHTML, finalURL, err := s.onboardingRequest(ctx, http.MethodGet, summaryEndpoint, "", nil)
	if err != nil {
		return nil, err
	}
	if finalURL != nil && strings.Contains(strings.ToLower(finalURL.Path), "signupwizard") {
		return &StoreOnboardingInfo{Ready: false, State: "missing"}, nil
	}
	return parseStoreAccountSummaryStatus(summaryHTML, s.frameworkEmail, country)
}

func parseUSAccountSummaryStatus(data []byte, expectedEmail string) (*StoreOnboardingInfo, error) {
	return parseStoreAccountSummaryStatus(data, expectedEmail, "US")
}

func parseStoreAccountSummaryStatus(data []byte, expectedEmail, country string) (*StoreOnboardingInfo, error) {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, onboardingFailure("summary-page")
	}
	text := onboardingNodeText(doc)
	lower := strings.ToLower(text)
	if strings.Contains(lower, "welcome to the app store") || strings.Contains(lower, "not yet been used with the itunes store") {
		return &StoreOnboardingInfo{Ready: false, State: "missing"}, nil
	}
	if !strings.Contains(lower, "account settings") && !strings.Contains(text, "账户设置") && !strings.Contains(text, "帳號設定") && !strings.Contains(billingText(text), "hesap ayarlari") && !strings.Contains(billingText(text), "hesap bilgileri") {
		return &StoreOnboardingInfo{Ready: false, State: "missing"}, nil
	}
	if expectedEmail != "" {
		emails := regexp.MustCompile(`[A-Za-z0-9.!#$%&'*+/=?^_`+"`"+`{|}~-]+@[A-Za-z0-9.-]+`).FindAllString(text, -1)
		matched := false
		for _, candidate := range emails {
			cleaned := strings.TrimRight(candidate, ".")
			if strings.EqualFold(cleaned, expectedEmail) {
				matched = true
			} else if !strings.HasSuffix(strings.ToLower(cleaned), "@apple.com") {
				return nil, onboardingFailure("summary-account-mismatch")
			}
		}
		if !matched {
			return nil, onboardingFailure("summary-account-binding")
		}
	}
	info := &StoreOnboardingInfo{State: "missing", CountryRegion: summaryCountry(text)}
	if strings.Contains(lower, "no credit card on file") || strings.Contains(lower, "payment type: none") || strings.Contains(billingText(text), "kayitli kredi karti yok") || strings.Contains(billingText(text), "odeme turu: yok") || strings.Contains(billingText(text), "odeme yontemi: yok") {
		info.PaymentType = "None"
	} else if strings.Contains(lower, "payment type:") || strings.Contains(billingText(text), "odeme turu:") || strings.Contains(billingText(text), "odeme yontemi:") {
		info.PaymentType = "OnFile"
	}
	if m := usZipInlinePattern.FindStringSubmatch(text); len(m) == 2 {
		info.PostalCode = m[1]
	}
	hasPhone := usPhoneInSummary.MatchString(text)
	if country == "TR" {
		hasPhone = trPhoneInSummary.MatchString(text)
	}
	if StoreRegionCode(info.CountryRegion) == country && info.PaymentType != "" && info.PostalCode != "" && hasPhone {
		info.Ready = true
		info.State = "completed"
	}
	return info, nil
}

// OnboardUSStore configures the account's US iTunes Store / App Store payment
// type (None) and US billing address via MZFinance editAddress, then verifies
// persistence through an authoritative accountSummary readback.
func (s *StoreCommerceSession) OnboardUSStore(ctx context.Context, addr USStoreBillingAddress) (*StoreOnboardingInfo, error) {
	return s.OnboardStore(ctx, "US", addr)
}

func (s *StoreCommerceSession) OnboardTRStore(ctx context.Context, addr TRStoreBillingAddress) (*StoreOnboardingInfo, error) {
	return s.OnboardStore(ctx, "TR", addr)
}

func (s *StoreCommerceSession) OnboardStore(ctx context.Context, country string, addr USStoreBillingAddress) (*StoreOnboardingInfo, error) {
	if storeCountryName(country) == "" {
		return nil, onboardingFailure("country-input")
	}
	if s == nil || s.identity == nil || s.client == nil || !s.MatchesAccount(s.identity.DSID) || s.identity.GUID == "" {
		return nil, onboardingFailure("session")
	}
	normalizedAddr, stateName, err := validateUSBillingAddress(addr)
	if country == "TR" {
		normalizedAddr, stateName, err = validateTRBillingAddress(addr)
	}
	if err != nil {
		return nil, err
	}
	host := "buy.itunes.apple.com"
	if s.identity.Pod != "" {
		if _, err := strconv.ParseUint(s.identity.Pod, 10, 16); err != nil {
			return nil, onboardingFailure("pod")
		}
		host = "p" + s.identity.Pod + "-buy.itunes.apple.com"
	}
	editEndpoint := "https://" + host + "/WebObjects/MZFinance.woa/wa/editAddress?guid=" + url.QueryEscape(s.identity.GUID)
	editHTML, editFinalURL, err := s.onboardingRequest(ctx, http.MethodGet, editEndpoint, "", nil)
	if err != nil {
		return nil, err
	}
	actionPath, formValues, err := parseStoreBillingForm(editHTML, normalizedAddr, stateName, country)
	if err != nil {
		return nil, err
	}
	postURL, err := editFinalURL.Parse(actionPath)
	if err != nil || !validStoreOnboardingURL(postURL) || postURL.RawQuery != "" {
		return nil, onboardingFailure("form-action")
	}
	postHTML, postFinalURL, err := s.onboardingRequest(ctx, http.MethodPost, postURL.String(), editFinalURL.String(), []byte(formValues.Encode()))
	if err != nil {
		return nil, err
	}
	if !isStoreBillingSubmitSuccess(postHTML, country) {
		return nil, onboardingFailure("submit-rejected")
	}
	activeHost := postFinalURL.Hostname()
	if activeHost == "" {
		activeHost = editFinalURL.Hostname()
	}
	summaryEndpoint := "https://" + activeHost + "/WebObjects/MZFinance.woa/wa/accountSummary?guid=" + url.QueryEscape(s.identity.GUID)
	summaryHTML, _, err := s.onboardingRequest(ctx, http.MethodGet, summaryEndpoint, postFinalURL.String(), nil)
	if err != nil {
		return nil, err
	}
	if err := verifyStoreAccountSummary(summaryHTML, s.frameworkEmail, normalizedAddr, stateName, country); err != nil {
		return nil, err
	}
	return &StoreOnboardingInfo{
		Ready:         true,
		State:         "completed",
		CountryRegion: storeCountryName(country),
		PaymentType:   "None",
		BillingState:  normalizedAddr.State,
		PostalCode:    normalizedAddr.PostalCode[:5],
	}, nil
}

func parseUSBillingForm(data []byte, addr USStoreBillingAddress, stateName string) (string, url.Values, error) {
	return parseStoreBillingForm(data, addr, stateName, "US")
}

func billingControlID(attrs map[string]string) string {
	id := attrs["id"]
	if id == "" {
		parts := strings.Split(attrs["name"], ".")
		id = parts[len(parts)-1]
	}
	switch strings.ToLower(id) {
	case "state", "province", "stateprovince":
		return "state"
	case "phone", "telephone", "phonenumber", "phone1number":
		return "phone1Number"
	case "phonearea", "phoneareacode", "phone1areacode":
		return "phone1AreaCode"
	case "phonecountrycode", "phone1countrycode":
		return "phoneCountryCode"
	case "country", "countrycode":
		return "country"
	case "postalcode", "zipcode":
		return "postalcode"
	}
	return id
}

func parseStoreBillingForm(data []byte, addr USStoreBillingAddress, stateName, country string) (string, url.Values, error) {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return "", nil, onboardingFailure("page")
	}
	var forms []*html.Node
	var findForms func(*html.Node, *html.Node)
	findForms = func(n, curForm *html.Node) {
		if n.Type == html.ElementNode && n.Data == "form" {
			curForm = n
		}
		if n.Type == html.ElementNode && n.Data == "input" && curForm != nil {
			for _, a := range n.Attr {
				if a.Key == "id" && a.Val == "street1" {
					forms = append(forms, curForm)
					break
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			findForms(c, curForm)
		}
	}
	findForms(doc, nil)
	if len(forms) != 1 {
		return "", nil, onboardingFailure("form")
	}
	form := forms[0]
	if actual := StoreRegionCode(summaryCountry(onboardingNodeText(doc))); actual != "" && actual != country {
		return "", nil, onboardingFailure("country-mismatch")
	}
	// Turkish pages can use one ten-digit national telephone field instead
	// of the US-style three/seven split. Inspect the supplied controls first.
	hasSplitPhone := false
	var inspectPhone func(*html.Node)
	inspectPhone = func(n *html.Node) {
		attrs := map[string]string{}
		for _, a := range n.Attr {
			attrs[strings.ToLower(a.Key)] = a.Val
		}
		if billingControlID(attrs) == "phone1AreaCode" {
			hasSplitPhone = true
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			inspectPhone(c)
		}
	}
	inspectPhone(form)
	var action, method string
	for _, a := range form.Attr {
		switch strings.ToLower(a.Key) {
		case "action":
			action = strings.TrimSpace(a.Val)
		case "method":
			method = strings.ToUpper(strings.TrimSpace(a.Val))
		}
	}
	if action == "" || (method != "" && method != http.MethodPost) {
		return "", nil, onboardingFailure("form-action")
	}

	vals := url.Values{}
	seenRequired := map[string]bool{}
	hasNonePayment := false
	hasSubmit := false
	var formErr error

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			attrs := map[string]string{}
			for _, a := range n.Attr {
				attrs[strings.ToLower(a.Key)] = a.Val
			}
			switch n.Data {
			case "input":
				name := strings.TrimSpace(attrs["name"])
				id := billingControlID(attrs)
				typ := strings.ToLower(strings.TrimSpace(attrs["type"]))
				val := attrs["value"]
				if id == "cc_none" || (name == "card-type-id" && val == "0") {
					hasNonePayment = true
				}
				if name == "" {
					break
				}
				switch typ {
				case "submit", "button":
					if !hasSubmit && (strings.EqualFold(val, "Done") || strings.EqualFold(val, "Continue") || (country == "TR" && (billingText(val) == "bitti" || billingText(val) == "devam" || billingText(val) == "kaydet" || billingText(val) == "tamam"))) {
						vals.Set(name, val)
						hasSubmit = true
					}
				case "checkbox", "radio":
					if id == "cc_none" || (name == "card-type-id" && val == "0") {
						vals.Set(name, val)
					} else if _, ok := attrs["checked"]; ok && name != "card-type-id" {
						vals.Set(name, val)
					}
					if typ == "checkbox" && strings.Contains(strings.ToLower(name+" "+id), "terms") {
						if _, checked := attrs["checked"]; !checked {
							formErr = onboardingFailure("terms-required")
						}
					}
				default:
					switch id {
					case "firstName":
						seenRequired["firstName"] = true
						if addr.FirstName != "" {
							val = addr.FirstName
						} else if strings.TrimSpace(val) == "" {
							val = "Apple"
						}
					case "lastName":
						seenRequired["lastName"] = true
						if addr.LastName != "" {
							val = addr.LastName
						} else if strings.TrimSpace(val) == "" {
							val = "User"
						}
					case "street1":
						seenRequired["street1"] = true
						val = addr.Street1
					case "street2":
						val = addr.Street2
					case "city":
						seenRequired["city"] = true
						val = addr.City
					case "postalcode":
						seenRequired["postalcode"] = true
						val = addr.PostalCode
					case "phone1AreaCode":
						seenRequired["phone1AreaCode"] = true
						val = addr.PhoneAreaCode
					case "phone1Number":
						seenRequired["phone1Number"] = true
						val = addr.PhoneNumber
						if country == "TR" && !hasSplitPhone {
							val = addr.PhoneAreaCode + addr.PhoneNumber
						}
					case "phoneCountryCode":
						val = "1"
						if country == "TR" {
							val = "90"
						}
					case "state":
						seenRequired["state"] = true
						val = addr.State
					case "country":
						if actual := StoreRegionCode(val); actual != "" && actual != country {
							formErr = onboardingFailure("country-mismatch")
						}
					case "card_type_id":
						val = "0"
						hasNonePayment = true
					}
					if name == "credit-card-type" {
						val = ""
					}
					vals.Set(name, val)
				}
			case "select":
				name := strings.TrimSpace(attrs["name"])
				id := billingControlID(attrs)
				if name == "" {
					break
				}
				selectedVal := ""
				matchedStateVal := ""
				matchedCountryVal := ""
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					if c.Type == html.ElementNode && c.Data == "option" {
						oattrs := map[string]string{}
						for _, a := range c.Attr {
							oattrs[strings.ToLower(a.Key)] = a.Val
						}
						label := strings.TrimSpace(onboardingNodeText(c))
						if _, ok := oattrs["selected"]; ok {
							selectedVal = oattrs["value"]
							if id == "country" {
								actual := StoreRegionCode(label)
								if actual == "" {
									actual = StoreRegionCode(selectedVal)
								}
								if actual != "" && actual != country {
									formErr = onboardingFailure("country-mismatch")
								}
							}
						}
						if id == "state" && (billingText(label) == billingText(stateName) || billingText(label) == billingText(addr.State) || strings.EqualFold(oattrs["value"], addr.State)) {
							matchedStateVal = oattrs["value"]
						}
						if id == "country" && (StoreRegionCode(label) == country || StoreRegionCode(oattrs["value"]) == country) {
							matchedCountryVal = oattrs["value"]
						}
						if id == "phoneCountryCode" && strings.TrimPrefix(oattrs["value"], "+") == map[string]string{"US": "1", "TR": "90"}[country] {
							matchedCountryVal = oattrs["value"]
						}
					}
				}
				if id == "state" {
					if matchedStateVal != "" && matchedStateVal != "WONoSelectionString" {
						seenRequired["state"] = true
						vals.Set(name, matchedStateVal)
					}
					if !seenRequired["state"] {
						formErr = onboardingFailure("form-state")
					}
				} else if id == "country" || id == "phoneCountryCode" {
					if matchedCountryVal == "" {
						if formErr == nil {
							formErr = onboardingFailure("form-country")
						}
					} else {
						vals.Set(name, matchedCountryVal)
					}
				} else if selectedVal != "" {
					vals.Set(name, selectedVal)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(form)
	if formErr != nil {
		return "", nil, formErr
	}

	for _, reqField := range []string{"firstName", "lastName", "street1", "city", "state", "postalcode", "phone1AreaCode", "phone1Number"} {
		if country == "TR" && (reqField == "state" || (reqField == "phone1AreaCode" && !hasSplitPhone)) {
			continue
		}
		if !seenRequired[reqField] {
			return "", nil, onboardingFailure("form-controls")
		}
	}
	if !hasNonePayment || !hasSubmit {
		return "", nil, onboardingFailure("form-controls")
	}
	return action, vals, nil
}

func isUSBillingSubmitSuccess(data []byte) bool {
	return isStoreBillingSubmitSuccess(data, "US")
}

func isStoreBillingSubmitSuccess(data []byte, country string) bool {
	s := string(data)
	if strings.Contains(s, `id="MXPerformGoBack"`) || strings.Contains(s, `<string>GoBack</string>`) {
		return true
	}
	// Some desktop flows render Account Settings directly on success.
	info, err := parseStoreAccountSummaryStatus(data, "", country)
	return err == nil && info.Ready && info.PaymentType == "None" && !strings.Contains(s, `id="street1"`)
}

func verifyUSAccountSummary(data []byte, expectedEmail string, addr USStoreBillingAddress, stateName string) error {
	return verifyStoreAccountSummary(data, expectedEmail, addr, stateName, "US")
}

func verifyStoreAccountSummary(data []byte, expectedEmail string, addr USStoreBillingAddress, stateName, country string) error {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return onboardingFailure("summary-page")
	}
	text := onboardingNodeText(doc)
	if expectedEmail != "" {
		emails := regexp.MustCompile(`[A-Za-z0-9.!#$%&'*+/=?^_`+"`"+`{|}~-]+@[A-Za-z0-9.-]+`).FindAllString(text, -1)
		matched := false
		for _, candidate := range emails {
			cleaned := strings.TrimRight(candidate, ".")
			if strings.EqualFold(cleaned, expectedEmail) {
				matched = true
			} else if !strings.HasSuffix(strings.ToLower(cleaned), "@apple.com") {
				return onboardingFailure("summary-account-mismatch")
			}
		}
		if !matched {
			return onboardingFailure("summary-account-binding")
		}
	}
	lower := strings.ToLower(text)
	if StoreRegionCode(summaryCountry(text)) != country {
		return onboardingFailure("summary-country")
	}
	info, summaryErr := parseStoreAccountSummaryStatus(data, expectedEmail, country)
	if summaryErr != nil {
		return summaryErr
	}
	if info.PaymentType != "None" {
		return onboardingFailure("summary-payment")
	}
	if !info.Ready {
		return onboardingFailure("summary-incomplete")
	}
	zip5 := addr.PostalCode[:5]
	if !strings.Contains(lower, strings.ToLower(addr.Street1)) ||
		!strings.Contains(lower, strings.ToLower(addr.City)) ||
		!strings.Contains(lower, strings.ToLower(zip5)) ||
		(!strings.Contains(billingText(text), billingText(addr.State)) && !strings.Contains(billingText(text), billingText(stateName))) {
		return onboardingFailure("summary-address")
	}
	return nil
}

func onboardingNodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
			b.WriteByte(' ')
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			if c.Data != "script" && c.Data != "style" {
				walk(c)
			}
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}
