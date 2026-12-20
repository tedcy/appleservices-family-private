# Build-only, version-checked patch. Never edits the Go module cache.
function New-StoreHTTPTraceBuildModule {
    param([string]$ProjectRoot)
    $pinned = 'v2.8.1-0.20261109170727-e0e2908dc866'
    $moduleJson = & go mod download -json "github.com/majd/ipatool/v2@$pinned"
    if ($LASTEXITCODE -ne 0) { throw 'Cannot prepare pinned Store dependency.' }
    $module = ($moduleJson -join "`n") | ConvertFrom-Json
    if ($module.Version -ne $pinned -or -not $module.Dir) { throw 'Unexpected Store dependency version.' }
    $selected = (& go list -m -f '{{.Version}}' github.com/majd/ipatool/v2)
    if ($LASTEXITCODE -ne 0 -or $selected -ne $pinned) { throw 'Store HTTP patch requires the pinned dependency version.' }
    $overlayDir = Join-Path $ProjectRoot '.cache\storeauth-http-build'
    New-Item -ItemType Directory -Path $overlayDir -Force | Out-Null
    $sourceDir = Join-Path $overlayDir 'ipatool'
    New-Item -ItemType Directory -Path $sourceDir -Force | Out-Null
    Copy-Item -Path (Join-Path $module.Dir '*') -Destination $sourceDir -Recurse -Force
    $utf8 = [Text.UTF8Encoding]::new($false)

    function Replace-StoreText([string]$Text, [string]$Before, [string]$After) {
        if (($Text.Split([string[]]@($Before), [StringSplitOptions]::None).Length - 1) -ne 1) {
            throw 'Pinned Store HTTP patch no longer matches; refusing an uninstrumented build.'
        }
        return $Text.Replace($Before, $After)
    }
    foreach ($relative in @('pkg/appstore/appstore.go', 'internal/store/backend.go', 'internal/storeauth/http_client.go', 'pkg/appstore/appstore_bag.go', 'pkg/appstore/appstore_login.go', 'pkg/appstore/appstore_native_login.go', 'internal/store/emulator/client.go', 'internal/store/emulator/runtime.go', 'internal/store/emulator/bridge.go')) {
        $original = Join-Path $module.Dir $relative
        $text = [IO.File]::ReadAllText($original).Replace("`r`n", "`n")
        if ($relative -eq 'pkg/appstore/appstore.go') {
            $text = Replace-StoreText $text 'type Args struct {' "type Region = clientregion.Profile`nvar ErrRegionConfig = clientregion.ErrConfig`n`ntype Args struct {`n`tRegion Region`n`tWrapTransport func(gohttp.RoundTripper) gohttp.RoundTripper"
            $text = Replace-StoreText $text 'type appstore struct {' "type appstore struct {`n`tregion Region"
            $text = Replace-StoreText $text 'return &appstore{' "return &appstore{`n`t`tregion: args.Region.WithDefaults(),"
            $text = Replace-StoreText $text 'store.New(args.CookieJar, macAddress)' 'store.New(args.CookieJar, macAddress, args.WrapTransport)'
            $text = Replace-StoreText $text 'authHTTP := storeauth.NewHTTPClient(args.CookieJar)' "backend.SetRegion(args.Region)`n`tauthHTTP := storeauth.NewHTTPClient(args.CookieJar)"
            $text = Replace-StoreText $text 'storeauth.NewHTTPClient(args.CookieJar)' 'storeauth.NewHTTPClient(args.CookieJar, args.WrapTransport)'
            $text = Replace-StoreText $text '"github.com/majd/ipatool/v2/internal/store"' "`"github.com/majd/ipatool/v2/internal/store`"`n`t`"github.com/majd/ipatool/v2/internal/store/clientregion`""
        } elseif ($relative -eq 'internal/store/backend.go') {
            $text = Replace-StoreText $text "type Backend struct {" "type Backend struct {`n`twrap func(http.RoundTripper) http.RoundTripper`n`tregion clientregion.Profile"
            $text = Replace-StoreText $text '"github.com/majd/ipatool/v2/internal/store/emulator"' "`"github.com/majd/ipatool/v2/internal/store/emulator`"`n`t`"github.com/majd/ipatool/v2/internal/store/clientregion`""
            $text = Replace-StoreText $text 'func New(jar http.CookieJar, macAddress func() (string, error)) *Backend {' 'func New(jar http.CookieJar, macAddress func() (string, error), wrappers ...func(http.RoundTripper) http.RoundTripper) *Backend {'
            $text = Replace-StoreText $text 'return &Backend{jar: jar, macAddress: macAddress, transport: transport, authTransport: authTransport}' "var wrap func(http.RoundTripper) http.RoundTripper`n`tif len(wrappers) > 0 { wrap = wrappers[0] }`n`treturn &Backend{jar: jar, macAddress: macAddress, transport: transport, authTransport: authTransport, wrap: wrap}"
            $text = Replace-StoreText $text 'client := &http.Client{Transport: transport, Timeout: timeout,' "var traced http.RoundTripper = transport`n`tif b.wrap != nil { traced = b.wrap(traced) }`n`tclient := &http.Client{Transport: traced, Timeout: timeout,"
            $text = Replace-StoreText $text 'return e.backend.requestTransport(emulator.Request{Operation: "authenticate"})(direct)' @'
response, err := e.backend.requestTransport(emulator.Request{Operation: "authenticate"})(direct)
        if err != nil { return nil, err }
        return e.backend.cacheRegionBag(response)
'@
            $text = Replace-StoreText $text 'input.Bag = bag' @'
input.Bag = bag
    input.Region = b.region.WithDefaults()
    if !input.Region.Valid() || (input.Operation == "authenticate" && !input.Region.MatchesBag(bag)) { return nil, clientregion.ErrConfig }
    input.Region.ApplyHeaders(input.Headers)
'@
            $text = Replace-StoreText $text '"https://init.itunes.apple.com/bag.xml?guid="' '"https://init.itunes.apple.com/bag.xml?cc=" + b.region.WithDefaults().Country + "&guid="'
            $start = $text.IndexOf("`tif strings.Contains(input.URL, `"init.itunes.apple.com/bag.xml`")")
            $end = $text.IndexOf("`n`treturn response, nil", $start)
            if ($start -lt 0 -or $end -lt 0) { throw 'Pinned bag cache patch no longer matches.' }
            $text = $text.Substring(0, $start) + "`tif strings.Contains(input.URL, `"init.itunes.apple.com/bag.xml`") { return b.cacheRegionBag(response) }`n" + $text.Substring($end)
        } elseif ($relative -eq 'internal/storeauth/http_client.go') {
            $text = Replace-StoreText $text 'func NewHTTPClient(jar http.CookieJar) *http.Client {' 'func NewHTTPClient(jar http.CookieJar, wrappers ...func(http.RoundTripper) http.RoundTripper) *http.Client {'
            $text = Replace-StoreText $text "`treturn &http.Client{`n`t`tTransport: transport," "`tvar traced http.RoundTripper = transport`n`tif len(wrappers) > 0 && wrappers[0] != nil { traced = wrappers[0](traced) }`n`treturn &http.Client{`n`t`tTransport: traced,"
            # Root installation must retain access to the concrete transport.
            $text = Replace-StoreText $text 'transport, ok := client.Transport.(*http.Transport)' 'transport, ok := unwrapHTTPTransport(client.Transport).(*http.Transport)'
            $text = Replace-StoreText $text 'client.Transport = updated' 'if w, ok := client.Transport.(interface{ Rewrap(http.RoundTripper) http.RoundTripper }); ok { client.Transport = w.Rewrap(updated) } else { client.Transport = updated }'
            $text += "`nfunc unwrapHTTPTransport(t http.RoundTripper) http.RoundTripper {`n`tif u, ok := t.(interface{ Unwrap() http.RoundTripper }); ok { return u.Unwrap() }; return t`n}`n"
        } elseif ($relative -eq 'pkg/appstore/appstore_bag.go') {
            $text = Replace-StoreText $text 'func (*appstore) bagRequest(guid string)' 'func (t *appstore) bagRequest(guid string)'
            $text = Replace-StoreText $text 'fmt.Sprintf("https://%s%s?ix=6&guid=%s", PrivateInitDomain, PrivateInitPath, guid)' 'fmt.Sprintf("https://%s%s?ix=6&cc=%s&guid=%s", PrivateInitDomain, PrivateInitPath, t.region.WithDefaults().Country, guid)'
        } elseif ($relative -eq 'pkg/appstore/appstore_login.go') {
            $text = Replace-StoreText $text 'if storefront := t.storefrontID(phoneNumberStorefrontCountryCode(email)); storefront != "" {' 't.region.WithDefaults().ApplyHeadersMap(headers)
    if storefront := t.region.WithDefaults().Storefront; storefront != "" {'
        } elseif ($relative -eq 'pkg/appstore/appstore_native_login.go') {
            $text = Replace-StoreText $text 't.authStateMu.Lock()' "if !t.region.WithDefaults().Valid() { return LoginOutput{}, ErrRegionConfig }`n`tt.authStateMu.Lock()"
            $text = Replace-StoreText $text 'if t.keychain == nil {' "t.region.WithDefaults().ApplyHeaders(headers)`n`tif t.keychain == nil {"
        } elseif ($relative -eq 'internal/store/emulator/client.go') {
            $text = Replace-StoreText $text 'type Request struct {' "type Request struct {`n`tRegion clientregion.Profile"
            $text = Replace-StoreText $text 'r.hardwareID = append' "r.region = input.Region.WithDefaults()`n`tif !r.region.Valid() { return nil, clientregion.ErrConfig }`n`tr.hardwareID = append"
            $text = Replace-StoreText $text '"howett.net/plist"' "`"howett.net/plist`"`n`t`"github.com/majd/ipatool/v2/internal/store/clientregion`""
        } elseif ($relative -eq 'internal/store/emulator/runtime.go') {
            $text = Replace-StoreText $text 'type Runtime struct {' "type Runtime struct {`n`tregion clientregion.Profile"
            $text = Replace-StoreText $text '"github.com/majd/ipatool/v2/internal/store/profile"' "`"github.com/majd/ipatool/v2/internal/store/profile`"`n`t`"github.com/majd/ipatool/v2/internal/store/clientregion`""
        } elseif ($relative -eq 'internal/store/emulator/bridge.go') {
            $text = Replace-StoreText $text 'r.New("NSString", "en-US")' 'r.New("NSString", r.region.WithDefaults().Language)'
            $text = Replace-StoreText $text 'r.New("NSLocale", "en_US")' 'r.New("NSLocale", r.region.WithDefaults().Locale)'
            $text = Replace-StoreText $text 'r.New("NSString", "en_US")' 'r.New("NSString", r.region.WithDefaults().Locale)'
            $text = Replace-StoreText $text 'r.New("NSString", "en")' 'r.New("NSString", r.region.WithDefaults().BaseLanguage)'
        }
        $patched = Join-Path $sourceDir $relative
        New-Item -ItemType Directory -Path ([IO.Path]::GetDirectoryName($patched)) -Force | Out-Null
        [IO.File]::SetAttributes($patched, [IO.FileAttributes]::Normal)
        [IO.File]::WriteAllText($patched, $text, $utf8)
    }
    foreach ($patchFile in @(@('clientregion.go.txt','internal/store/clientregion/region.go'),@('backend_region.go.txt','internal/store/backend_region.go'),@('backend_region_test.go.txt','internal/store/backend_region_test.go'))) {
        $patched = Join-Path $sourceDir $patchFile[1]
        New-Item -ItemType Directory -Path ([IO.Path]::GetDirectoryName($patched)) -Force | Out-Null
        [IO.File]::WriteAllText($patched,[IO.File]::ReadAllText((Join-Path $PSScriptRoot ('patches/'+$patchFile[0]))),$utf8)
    }
    $buildModule = Join-Path $overlayDir 'storeauth.mod'
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'go.mod') -Destination $buildModule -Force
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'go.sum') -Destination ([IO.Path]::ChangeExtension($buildModule, '.sum')) -Force
    & go mod edit -modfile $buildModule "-replace=github.com/majd/ipatool/v2=$sourceDir" "-replace=github.com/Laky-64/appleservices=$ProjectRoot"
    if ($LASTEXITCODE -ne 0) { throw 'Cannot prepare patched Store build module.' }
    return $buildModule
}
