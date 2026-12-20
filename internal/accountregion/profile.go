// Package accountregion carries account-local request preferences. These values
// select a client environment; they are not proof of the account's live country.
package accountregion

import (
	"errors"
	"maps"
	"strings"
)

type Profile struct {
	Country, Locale, Language, BaseLanguage, TimeZone string
	Storefront                                        string
}

func Resolve(country string) (Profile, error) {
	switch country {
	case "US":
		return Profile{"US", "en_US", "en-US", "en", "America/New_York", "143441"}, nil
	case "TR":
		return Profile{"TR", "tr_TR", "tr-TR", "tr", "Europe/Istanbul", "143480"}, nil
	default:
		return Profile{}, errors.New("account country must be US or TR")
	}
}

func Header(headers map[string]string, name string) string {
	for key, value := range headers {
		if strings.EqualFold(key, name) {
			return value
		}
	}
	return ""
}

func FromHeaders(headers map[string]string) Profile {
	country := "US"
	if Header(headers, "X-MMe-Country") == "TR" {
		country = "TR"
	}
	profile, _ := Resolve(country)
	return profile
}

func setHeader(headers map[string]string, name, value string) {
	for key := range headers {
		if strings.EqualFold(key, name) {
			delete(headers, key)
		}
	}
	headers[name] = value
}

// Apply overrides only the selected Turkish environment, leaving legacy US
// defaults at each call site intact. Callers must own the supplied map.
func (p Profile) Apply(headers map[string]string) {
	if p.Country != "TR" {
		return
	}
	for name, value := range map[string]string{
		"X-MMe-Country":             p.Country,
		"X-MMe-Language":            p.BaseLanguage + "," + p.Language,
		"Accept-Language":           p.Language + "," + p.BaseLanguage + ";q=0.9",
		"X-Apple-Locale":            p.Locale,
		"X-Apple-I-Locale":          p.Locale,
		"X-Apple-I-TimeZone":        p.TimeZone,
		"X-Apple-I-TimeZone-Offset": "10800",
	} {
		setHeader(headers, name, value)
	}
}

type Provider interface {
	Headers() (map[string]string, error)
}

type regionProvider struct {
	provider Provider
	profile  Profile
}

// Wrap copies provider-owned maps before applying the account preference.
func Wrap(provider Provider, country string) (Provider, error) {
	profile, err := Resolve(country)
	if err != nil {
		return nil, err
	}
	return regionProvider{provider, profile}, nil
}

func (p regionProvider) Headers() (map[string]string, error) {
	headers, err := p.provider.Headers()
	if err != nil {
		return nil, err
	}
	out := maps.Clone(headers)
	if out == nil {
		out = make(map[string]string)
	}
	setHeader(out, "X-MMe-Country", p.profile.Country)
	p.profile.Apply(out)
	return out, nil
}
