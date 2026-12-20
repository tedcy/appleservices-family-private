package httpcapture

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"howett.net/plist"
)

const hidden = "[redacted]"

var (
	localePattern        = regexp.MustCompile(`^[a-z]{2}([-_][A-Z]{2})?$`)
	languagePattern      = regexp.MustCompile(`^[a-zA-Z]{2}(-[a-zA-Z]{2})?(;q=0\.[0-9]{1,3})?(,[ ]*[a-zA-Z]{2}(-[a-zA-Z]{2})?(;q=0\.[0-9]{1,3})?)*$`)
	storefrontPattern    = regexp.MustCompile(`^[0-9]{6}(-[0-9]{1,2})?(,[0-9]{1,3})?$`)
	partitionHostPattern = regexp.MustCompile(`^p[0-9]{1,3}-(buy\.itunes\.apple\.com|setup\.icloud\.com|mailws\.icloud\.com|fmip\.icloud\.com)$`)
	knownKeys            = wordSet(`Header Request Response Status cpd clientInfo data result error errors code ec em errorCode statusCode httpStatus message o operation account accountInfo dsInfo country countryCode countryRegion countryName country-code country-region storeCountry region cou cc loc locale language preferredLanguage timezone timeZone tz timezoneOffset timezone-offset storefront storeFront storefrontId store-front x-apple-store-front x-mme-country x-apple-i-locale accept-language content-type content-length content-encoding location password passwd email appleID appleId accountName dsid adsid token tokens authToken idmsToken authDsPrsID dsPrsID session sessionId session-info-request session-info-response cookies cookie firstName lastName phone address postalCode state city street paymentType paymentMethod terms termsVersion version Version isActive isPaid status success ready activated onboarded requiresActivation services delegates com.apple.mobileme com.apple.gs.xcode.auth X-Apple-I-MD X-Apple-I-MD-M X-Apple-I-MD-RINFO X-Apple-I-SRL-NO X-Mme-Device-Id A M1 M2 spd s c i b u k tn sk checksum`)
	knownHosts           = wordSet(`gsa.apple.com gsa.apple.com.cn idmsa.apple.com idmsa.apple.com.cn appleid.apple.com account.apple.com setup.icloud.com setup.icloud.com.cn www.icloud.com www.icloud.com.cn www.icloud.cn www.apple.com static.ess.apple.com identity.ess.apple.com buy.itunes.apple.com auth.itunes.apple.com init.itunes.apple.com itunes.apple.com pds.ess.apple.com configuration.apple.com 127.0.0.1 localhost ::1`)
	knownPaths           = wordSet(`grandslam GsService2 auth verify trusteddevice phone sms securitycode setup ws 1 2 accountLogin accountSettings get_account_settings validate login logout signin authenticate authentication delegate delegates v1 v2 v3 bag finance WebObjects MZFinance.woa wa accountSummary bag.xml createAccount registerSuccess registerSession storefront iTunesStoreOnboarding agreeToTerms acceptTerms terms country devices services family identity validation cert-1.0.plist TDIdentityService.woa initializeValidation mail getMailConfig getAccountSettings createMailAccount getEmailAddresses status bootstrap portal appleauth signin init complete repair request submit list check`)
	knownHeaders         = wordSet(`authorization proxy-authorization cookie set-cookie user-agent accept accept-language accept-encoding content-type content-length content-encoding location connection host origin referer x-apple-store-front x-mme-country x-apple-locale x-apple-i-locale x-apple-i-timezone x-apple-i-md x-apple-i-md-m x-apple-i-md-rinfo x-apple-i-srl-no x-mme-device-id x-apple-id-session-id scnt x-apple-session-token x-apple-webservices-session-token`)
)

func wordSet(words string) map[string]bool {
	m := make(map[string]bool)
	for _, word := range strings.Fields(words) {
		m[strings.ToLower(word)] = true
	}
	return m
}

func safeComponent(v string) string {
	switch v {
	case "login", "activation", "icloud", "icloud-web", "mail", "itunes", "storeauth", "nac", "itunes-summary", "itunes-completed", "icloud-accepted":
		return v
	default:
		return "http"
	}
}

func safeMethod(v string) string {
	switch v {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS", "CONNECT":
		return v
	default:
		return "OTHER"
	}
}

func requestStage(request *http.Request, component string) string {
	path := strings.ToLower(request.URL.Path)
	switch {
	case component == "storeauth":
		return "itunes-login"
	case component == "nac":
		return "icloud-nac"
	case strings.Contains(path, "accountsummary"):
		return "itunes-summary"
	case strings.Contains(path, "register") || strings.Contains(path, "createaccount"):
		return "itunes-onboard"
	case strings.Contains(path, "terms"):
		return "icloud-terms"
	case component == "activation":
		return "icloud-delegate"
	case component == "icloud-web":
		return "icloud-web"
	default:
		return component
	}
}

func safeContentType(v string) string {
	t, _, err := mime.ParseMediaType(v)
	if err != nil {
		return "unknown"
	}
	switch t {
	case "application/json", "application/x-www-form-urlencoded", "application/x-apple-plist", "application/x-plist", "application/xml", "text/xml", "text/html", "text/plain", "application/octet-stream":
		return t
	default:
		return "other"
	}
}

func safeValue(key string, value any) any {
	key = strings.ToLower(strings.NewReplacer("-", "", "_", "").Replace(key))
	s, ok := value.(string)
	if !ok {
		if key == "ec" || key == "errorcode" || key == "statuscode" || key == "httpstatus" || key == "timezoneoffset" {
			v := string(mustJSON(value))
			if n, err := strconv.ParseInt(v, 10, 32); err == nil && (key != "timezoneoffset" || (n >= -50400 && n <= 50400)) {
				return n
			}
		}
		return hidden
	}
	if len(s) > 160 {
		return hidden
	}
	switch key {
	case "country", "cc", "countrycode", "countryregion", "countryname", "storecountry", "cou", "region", "xmmecountry":
		switch s {
		case "US", "TR", "us", "tr", "USA", "TUR", "United States", "Turkey", "Türkiye":
			return s
		}
	case "locale", "loc", "language", "preferredlanguage", "xapplelocale", "xappleilocale":
		if localePattern.MatchString(s) {
			return s
		}
	case "acceptlanguage":
		if languagePattern.MatchString(s) {
			return s
		}
	case "timezone", "tz", "xappleitimezone":
		if s == "Europe/Istanbul" || s == "America/Los_Angeles" || s == "America/New_York" || s == "UTC" {
			return s
		}
	case "timezoneoffset":
		if n, err := strconv.Atoi(s); err == nil && n >= -50400 && n <= 50400 {
			return n
		}
	case "storefront", "storefrontid", "xapplestorefront":
		if storefrontPattern.MatchString(s) {
			return s
		}
	case "ec", "errorcode", "statuscode", "httpstatus":
		if n, err := strconv.ParseInt(s, 10, 32); err == nil {
			return n
		}
	case "o", "operation":
		switch s {
		case "init", "complete", "login", "logout", "delegate", "loginDelegates", "getAccountSettings":
			return s
		}
	case "contenttype":
		return safeContentType(s)
	case "contentlength":
		if n, err := strconv.ParseUint(s, 10, 63); err == nil {
			return n
		}
	case "contentencoding":
		switch s {
		case "gzip", "br", "deflate", "identity":
			return s
		}
	}
	return hidden
}

func safeShape(value any, key string, depth int) any {
	if depth > 16 {
		return hidden
	}
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any)
		unknown := 0
		for k, item := range v {
			if knownKeys[strings.ToLower(k)] {
				out[k] = safeShape(item, k, depth+1)
			} else {
				unknown++
			}
		}
		if unknown != 0 {
			out["[other-fields]"] = unknown
		}
		return out
	case []any:
		out := make([]any, 0, min(len(v), 256))
		for _, item := range v[:min(len(v), 256)] {
			out = append(out, safeShape(item, key, depth+1))
		}
		return out
	case []string:
		out := make([]any, 0, min(len(v), 256))
		for _, item := range v[:min(len(v), 256)] {
			out = append(out, safeValue(key, item))
		}
		return out
	case time.Time, []byte:
		return hidden
	default:
		return safeValue(key, value)
	}
}

func safeHeaders(h http.Header) map[string]any {
	out := make(map[string]any)
	for k, values := range h {
		if !knownHeaders[strings.ToLower(k)] {
			out["[other-headers]"] = true
			continue
		}
		items := make([]any, 0, len(values))
		for _, value := range values {
			if strings.EqualFold(k, "Location") {
				u, err := url.Parse(value)
				if err == nil {
					items = append(items, safeURL(u))
					continue
				}
			}
			items = append(items, safeValue(k, value))
		}
		out[k] = items
	}
	return out
}

func safeURL(u *url.URL) string {
	if u == nil {
		return hidden
	}
	host := strings.ToLower(u.Hostname())
	if !knownHosts[host] && !partitionHostPattern.MatchString(host) {
		host = "[host]"
	}
	parts := strings.Split(u.Path, "/")
	for i, part := range parts {
		if part != "" && !knownPaths[strings.ToLower(part)] {
			parts[i] = hidden
		}
	}
	path := strings.Join(parts, "/")
	if u.IsAbs() {
		path = "https://" + host + path
	}
	query := make(url.Values)
	for k, values := range u.Query() {
		if !knownKeys[strings.ToLower(k)] {
			query.Set("[other-parameters]", hidden)
			continue
		}
		for _, value := range values {
			query.Add(k, formatValue(safeValue(k, value)))
		}
	}
	if len(query) != 0 {
		path += "?" + query.Encode()
	}
	return path
}

func formatValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return string(mustJSON(v))
}

func redactBody(data []byte, header http.Header) any {
	encoding := strings.TrimSpace(header.Get("Content-Encoding"))
	if encoding == "gzip" {
		reader, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return map[string]any{"omitted": "invalid_compression"}
		}
		defer reader.Close()
		data, err = io.ReadAll(io.LimitReader(reader, MaxBodyBytes+1))
		if err != nil || len(data) > MaxBodyBytes {
			return map[string]any{"omitted": "decoded_body_limit_or_error"}
		}
	} else if encoding != "" && encoding != "identity" {
		return map[string]any{"omitted": "unsupported_encoding"}
	}
	if len(data) == 0 {
		return nil
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if decoder.Decode(&value) == nil {
		var trailing any
		if decoder.Decode(&trailing) == io.EOF {
			return safeShape(value, "", 0)
		}
		return map[string]any{"omitted": "unsupported_or_invalid_body"}
	}
	trimmed := bytes.TrimSpace(data)
	if bytes.HasPrefix(trimmed, []byte("<?xml")) || bytes.HasPrefix(trimmed, []byte("<plist")) || bytes.HasPrefix(trimmed, []byte("bplist00")) {
		if _, err := plist.Unmarshal(data, &value); err == nil {
			return safeShape(value, "", 0)
		}
	}
	if safeContentType(header.Get("Content-Type")) == "application/x-www-form-urlencoded" {
		if values, err := url.ParseQuery(string(data)); err == nil {
			out := make(map[string]any, len(values))
			for k, v := range values {
				out[k] = v
			}
			return safeShape(out, "", 0)
		}
	}
	return map[string]any{"omitted": "unsupported_or_invalid_body"}
}
