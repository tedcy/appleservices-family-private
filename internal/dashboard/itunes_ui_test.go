package dashboard

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestITunesCountrySelectionAndCacheIsolation(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required for the WebUI behavior test")
	}
	source, err := os.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	s := string(source)
	start, end := strings.Index(s, "let itunesCountryAccount"), strings.Index(s, "function renderStoreRegion")
	if start < 0 || end <= start {
		t.Fatal("iTunes UI helpers missing")
	}
	script := s[start:end] + `
const assert = require('node:assert/strict');
const tr = {selected:'account-a', store_region_code:'TR', itunes_store:{target_country:'TR', onboarded:true}};
assert.equal(itunesTargetCountry(tr), 'TR');
assert.equal(itunesAction('check', tr), 'itunes-check-tr');
assert.equal(itunesAction('onboard', tr), 'itunes-onboard-tr');
assert.equal(itunesStateForCountry(tr, 'TR').onboarded, true);
assert.equal(itunesStateForCountry(tr, 'US'), null);
itunesCountryChoice = 'US';
assert.equal(itunesAction('onboard', tr), 'itunes-onboard-us');
const legacy = {selected:'account-b', itunes_store:{onboarded:true}};
assert.equal(itunesTargetCountry(legacy), 'US');
assert.equal(itunesStateForCountry(legacy, 'US').onboarded, true);
assert.equal(itunesStateForCountry(legacy, 'TR'), null);
assert.equal(itunesTargetCountry({...legacy, selected:'account-c', store_region_code:'DE'}), 'US');
assert.equal(itunesTargetCountry(tr), 'TR');
`
	if output, err := exec.Command(node, "-e", script).CombinedOutput(); err != nil {
		t.Fatalf("WebUI behavior failed: %v\n%.1200s", err, output)
	}
}
