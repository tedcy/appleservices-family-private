package icloud

import (
	"fmt"
	"regexp"
	"strings"
)

// TRStoreBillingAddress uses the same split telephone fields as the US form.
type TRStoreBillingAddress = USStoreBillingAddress

var trPhoneInSummary = regexp.MustCompile(`(?:\+?90[\s().-]*|0)?\(?5[0-9]{2}\)?[\s.-]*[0-9]{3}[\s.-]*[0-9]{2}[\s.-]*[0-9]{2}\b`)
var trPostalCode = regexp.MustCompile(`^[0-9]{5}$`)
var trPhoneAreaCode = regexp.MustCompile(`^5[0-9]{2}$`)

func storeCountryName(country string) string {
	switch country {
	case "US":
		return "United States"
	case "TR":
		return "Turkey"
	default:
		return ""
	}
}

func billingText(value string) string {
	return strings.ToLower(strings.NewReplacer("İ", "I", "ı", "i", "ş", "s", "Ş", "S", "ğ", "g", "Ğ", "G", "ü", "u", "Ü", "U", "ö", "o", "Ö", "O", "ç", "c", "Ç", "C").Replace(strings.TrimSpace(value)))
}

// GenerateTRStoreBillingAddress creates local sample data using the field
// formats described by 1ktools' Turkey address generator. It calls no service.
func GenerateTRStoreBillingAddress(stateFilter string) (TRStoreBillingAddress, error) {
	cities := []struct{ name, prefix string }{{"İstanbul", "34"}, {"Ankara", "06"}, {"İzmir", "35"}, {"Antalya", "07"}, {"Bursa", "16"}}
	if stateFilter != "" {
		found := false
		for _, city := range cities {
			if billingText(city.name) == billingText(stateFilter) || city.prefix == stateFilter {
				cities = []struct{ name, prefix string }{city}
				found = true
				break
			}
		}
		if !found {
			return TRStoreBillingAddress{}, onboardingFailure("address-state")
		}
	}
	cityIndex, err := cryptoRandIndex(len(cities))
	if err != nil {
		return TRStoreBillingAddress{}, onboardingFailure("address-rng")
	}
	city := cities[cityIndex]
	streetNames := []string{"Atatürk Caddesi", "Cumhuriyet Caddesi", "İstiklal Caddesi", "Barış Sokak"}
	streetIndex, err := cryptoRandIndex(len(streetNames))
	if err != nil {
		return TRStoreBillingAddress{}, onboardingFailure("address-rng")
	}
	values := make([]int, 4)
	for i, bounds := range [][2]int{{1, 200}, {0, 999}, {500, 599}, {1000000, 9999999}} {
		values[i], err = cryptoRandRange(bounds[0], bounds[1])
		if err != nil {
			return TRStoreBillingAddress{}, onboardingFailure("address-rng")
		}
	}
	return TRStoreBillingAddress{
		FirstName: "Deniz", LastName: "Yilmaz",
		Street1: fmt.Sprintf("%s No: %d", streetNames[streetIndex], values[0]),
		City:    city.name, State: city.name, PostalCode: fmt.Sprintf("%s%03d", city.prefix, values[1]),
		PhoneAreaCode: fmt.Sprintf("%03d", values[2]), PhoneNumber: fmt.Sprintf("%07d", values[3]),
	}, nil
}

func validateTRBillingAddress(addr TRStoreBillingAddress) (TRStoreBillingAddress, string, error) {
	addr.FirstName, addr.LastName = strings.TrimSpace(addr.FirstName), strings.TrimSpace(addr.LastName)
	addr.Street1, addr.Street2 = strings.TrimSpace(addr.Street1), strings.TrimSpace(addr.Street2)
	addr.City, addr.State, addr.PostalCode = strings.TrimSpace(addr.City), strings.TrimSpace(addr.State), strings.TrimSpace(addr.PostalCode)
	addr.PhoneAreaCode, addr.PhoneNumber = strings.TrimSpace(addr.PhoneAreaCode), strings.TrimSpace(addr.PhoneNumber)
	if addr.Street1 == "" || len(addr.Street1) > 128 || addr.City == "" || len(addr.City) > 64 || len(addr.Street2) > 128 || len(addr.FirstName) > 64 || len(addr.LastName) > 64 {
		return TRStoreBillingAddress{}, "", onboardingFailure("address-input")
	}
	if addr.State == "" || len(addr.State) > 64 {
		return TRStoreBillingAddress{}, "", onboardingFailure("address-state")
	}
	if !trPostalCode.MatchString(addr.PostalCode) {
		return TRStoreBillingAddress{}, "", onboardingFailure("address-zip")
	}
	if !trPhoneAreaCode.MatchString(addr.PhoneAreaCode) || !usPhoneNumPattern.MatchString(addr.PhoneNumber) {
		return TRStoreBillingAddress{}, "", onboardingFailure("address-phone")
	}
	return addr, addr.State, nil
}
