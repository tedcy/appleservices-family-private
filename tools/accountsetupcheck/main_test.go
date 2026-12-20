package main

import (
	"strings"
	"testing"
)

func TestTermsCountryMustMatchBeforeSubmission(t *testing.T) {
	for _, actual := range []string{"US", "TR", "CN"} {
		for _, target := range []string{"US", "TR"} {
			err := checkTermsCountry(actual, target)
			if actual == target {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "update not submitted") {
				t.Fatalf("mismatch %s/%s did not block submission: %v", actual, target, err)
			}
		}
	}
}
