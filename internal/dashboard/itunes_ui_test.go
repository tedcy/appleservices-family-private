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
const pending = {selected:'account-new', itunes_store:{target_country:'TR', phase:'pending', onboarded:false}};
assert.equal(itunesTargetCountry(pending), 'TR');
assert.equal(itunesAction('check', pending), 'itunes-check-tr');
assert.equal(itunesTargetCountry({...pending, store_region_code:'US'}), 'TR');
itunesCountryChoice = 'US';
assert.equal(itunesAction('onboard', pending), 'itunes-onboard-us');
assert.equal(itunesTargetCountry({...tr, selected:'account-ready-us', store_region_code:'US'}), 'US');
assert.equal(itunesTargetCountry(tr), 'TR');
`
	if output, err := exec.Command(node, "-e", script).CombinedOutput(); err != nil {
		t.Fatalf("WebUI behavior failed: %v\n%.1200s", err, output)
	}
}

func TestNewAccountDefaultCountrySettingsUI(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is required for the WebUI behavior test")
	}
	source, err := os.ReadFile("web/app.js")
	if err != nil {
		t.Fatal(err)
	}
	start := strings.Index(string(source), "let globalProxyState")
	if start < 0 {
		t.Fatal("proxy settings UI missing")
	}
	script := `
const assert = require('node:assert/strict');
const elements = new Map(), handlers = new Map(), calls = [];
const $ = id => {
  if (!elements.has(id)) elements.set(id, {value:'', checked:false, disabled:false, classList:{toggle(){}},
    addEventListener(type, handler) { handlers.set(id + ':' + type, handler); },
    showModal() { this.open = true; }, close() { this.open = false; }});
  return elements.get(id);
};
let saved = {enabled:false, configured:false, default_country:'US'}, syncError = '';
async function api(path, body) {
  assert.equal(path, 'proxy');
  if (!body) return {...saved};
  calls.push(body);
  if (body.clear) saved = {...saved, enabled:false, configured:false};
  else saved = {...saved, enabled:body.enabled, default_country:body.default_country, trace_new_accounts:body.trace_new_accounts};
  return {ok:!syncError, message:syncError, proxy:{...saved, trace_sync_error:syncError}};
}
function notice() {} function activity() {}
` + string(source)[start:] + `
;(async () => {
  await handlers.get('proxyToggleButton:click')();
  assert.equal($('proxyDefaultCountry').value, 'US');
  $('proxyDefaultCountry').value = 'TR';
  $('proxyTraceNewAccounts').checked = true;
  await handlers.get('proxyForm:submit')({preventDefault(){}});
  assert.deepEqual(calls, [{enabled:false, proxy:'', default_country:'TR', trace_new_accounts:true}]);
  await handlers.get('proxyToggleButton:click')();
  assert.equal($('proxyDefaultCountry').value, 'TR');
  assert.equal($('proxyTraceNewAccounts').checked, true);
  assert.equal($('proxyEnabled').checked, false);
  saved.configured = true;
  renderGlobalProxy({...saved});
  await handlers.get('proxyClearButton:click')();
  assert.equal($('proxyDefaultCountry').value, 'TR');
  assert.equal($('proxyEnabled').checked, false);
  assert.equal($('proxyClearButton').disabled, true);
  assert.equal($('proxyDefaultCountry').disabled, false);
  assert.equal($('proxyTraceNewAccounts').disabled, false);
  assert.equal($('proxyTraceNewAccounts').checked, true);
  $('proxyEnabled').checked = true;
  await handlers.get('proxyForm:submit')({preventDefault(){}});
  assert.equal(calls.length, 2); // an empty proxy still cannot be enabled
  $('proxyEnabled').checked = false;
  syncError = '脱敏抓包未全部同步；12-account：无法写入采集标记';
  await handlers.get('proxyForm:submit')({preventDefault(){}});
  assert.equal($('proxyDialog').open, true);
  assert.equal($('proxyTraceError').hidden, false);
  assert.equal($('proxyTraceError').textContent, syncError);
  assert.equal($('proxyTestResult').textContent, syncError);
  saved.configured = true;
  await handlers.get('proxyClearButton:click')();
  assert.equal($('proxyTestResult').textContent, syncError);
  syncError = '';
  await handlers.get('proxyForm:submit')({preventDefault(){}});
  assert.equal($('proxyDialog').open, false);
  assert.equal($('proxyTraceError').hidden, true);
})().catch(error => { console.error(error); process.exitCode = 1; });
`
	if output, err := exec.Command(node, "-e", script).CombinedOutput(); err != nil {
		t.Fatalf("default-country UI failed: %v\n%.1200s", err, output)
	}
}
